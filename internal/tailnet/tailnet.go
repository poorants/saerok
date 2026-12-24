// Package tailnet serves HTTP to the devices of one Tailscale network and
// identifies every caller by their Tailscale account. It asks the installed
// tailscale program, so there is no password or key of its own to keep.
package tailnet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

// Where the program is on a Mac when it is not on the PATH, which a background
// service there does not inherit.
var macCLIs = []string{
	"/Applications/Tailscale.app/Contents/MacOS/Tailscale",
	"/opt/homebrew/bin/tailscale",
	"/usr/local/bin/tailscale",
}

const remember = time.Minute // how long an answer about a device is reused

// Node is this device in its tailnet.
type Node struct {
	Addr    netip.Addr
	Name    string // the full name, as in home.tail1234.ts.net
	Owner   string // the account it belongs to; empty for a tagged device
	id      string
	command func(ctx context.Context, args ...string) ([]byte, error)
}

func tailscale(ctx context.Context, args ...string) ([]byte, error) {
	name, err := exec.LookPath("tailscale")
	if err != nil {
		i := slices.IndexFunc(macCLIs, func(p string) bool { _, err := os.Stat(p); return err == nil })
		if i < 0 {
			return nil, errors.New("the tailscale program was not found; install Tailscale and sign in first")
		}
		name = macCLIs[i]
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		err = fmt.Errorf("tailscale %s: %s", args[0], strings.TrimSpace(string(exit.Stderr)))
	}
	return out, err
}

// Self asks Tailscale about this device.
func Self(ctx context.Context) (*Node, error) { return self(ctx, tailscale) }

func self(ctx context.Context, command func(context.Context, ...string) ([]byte, error)) (*Node, error) {
	out, err := command(ctx, "status", "--json")
	if err != nil {
		return nil, err
	}
	var st struct {
		BackendState string
		Self         struct {
			DNSName      string
			TailscaleIPs []netip.Addr
		}
	}
	if err := json.Unmarshal(out, &st); err != nil {
		return nil, fmt.Errorf("tailscale status: %w", err)
	}
	if st.BackendState != "Running" || len(st.Self.TailscaleIPs) == 0 {
		return nil, fmt.Errorf("Tailscale is not connected (state %q); run tailscale up", st.BackendState)
	}
	n := &Node{Addr: st.Self.TailscaleIPs[0], Name: strings.TrimSuffix(st.Self.DNSName, "."), command: command}
	me, err := n.whois(ctx, n.Addr)
	if err != nil {
		return nil, err
	}
	n.id, n.Owner = me.ID, me.Login
	return n, nil
}

// Caller is the device a request came from and whose it is.
type Caller struct {
	ID     string   // Tailscale's own id of the device
	Device string   // its short name
	Login  string   // the account; empty for a tagged device
	Tags   []string // as in tag:ci
}

// Names are what the caller can be let in as: the account, or each tag.
func (c Caller) Names() []string {
	if c.Login != "" {
		return []string{c.Login}
	}
	return c.Tags
}

func (n *Node) whois(ctx context.Context, a netip.Addr) (Caller, error) {
	out, err := n.command(ctx, "whois", "--json", a.String())
	if err != nil {
		return Caller{}, err
	}
	var w struct {
		Node struct {
			StableID, Name string
			Tags           []string
		}
		UserProfile struct{ LoginName string }
	}
	if err := json.Unmarshal(out, &w); err != nil {
		return Caller{}, fmt.Errorf("tailscale whois: %w", err)
	}
	if w.Node.StableID == "" {
		return Caller{}, errors.New("tailscale whois: no device")
	}
	c := Caller{ID: w.Node.StableID, Login: strings.ToLower(w.UserProfile.LoginName), Tags: w.Node.Tags}
	c.Device, _, _ = strings.Cut(w.Node.Name, ".")
	if len(c.Tags) > 0 {
		c.Login = "" // a tagged device belongs to no person
	}
	return c, nil
}

// Guard passes on requests that come from another device of the tailnet, and
// says whose device it is. Whether that person may come in is next's to decide.
//
// Requests from this device itself are refused. Tailscale can name the device
// but not which of its local users is asking, so on a shared machine anyone
// could pass for the owner. On this device "saerok mcp" and "saerok ui" use the
// same database.
func (n *Node) Guard(next func(http.ResponseWriter, *http.Request, Caller)) http.Handler {
	type entry struct {
		Caller
		until time.Time
	}
	var mu sync.Mutex
	known := map[netip.Addr]entry{}
	lookup := func(ctx context.Context, a netip.Addr) (Caller, error) {
		mu.Lock()
		e, ok := known[a]
		mu.Unlock()
		if ok && time.Now().Before(e.until) {
			return e.Caller, nil
		}
		c, err := n.whois(ctx, a)
		if err != nil {
			return c, err
		}
		mu.Lock()
		if len(known) > 1000 {
			clear(known)
		}
		known[a] = entry{c, time.Now().Add(remember)}
		mu.Unlock()
		return c, nil
	}
	short, _, _ := strings.Cut(n.Name, ".")
	hosts := []string{n.Addr.String(), strings.ToLower(n.Name), strings.ToLower(short)}
	// A web page open on an allowed device must not reach the server through
	// that device's browser: refuse cross-origin calls, and names that are not
	// ours (DNS rebinding).
	origin := http.NewCrossOriginProtection()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if !slices.Contains(hosts, strings.ToLower(host)) {
			http.Error(w, "unknown host name", http.StatusForbidden)
			return
		}
		if err := origin.Check(r); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		from, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil {
			http.Error(w, "unknown address", http.StatusForbidden)
			return
		}
		c, err := lookup(r.Context(), from.Addr().Unmap())
		switch {
		case err != nil:
			http.Error(w, "Tailscale does not know this device", http.StatusForbidden)
		case c.ID == n.id:
			http.Error(w, "On the server itself, use saerok ui for the page and saerok mcp for an agent.", http.StatusForbidden)
		default:
			next(w, r, c)
		}
	})
}
