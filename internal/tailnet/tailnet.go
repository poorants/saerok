// Package tailnet serves HTTP to the devices of one Tailscale network and
// identifies every caller by their Tailscale account. It asks the installed
// tailscale program, so there is no password or key of its own to keep.
package tailnet

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log"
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

const (
	remember = time.Minute    // how long an answer about a device is reused
	renew    = 12 * time.Hour // how often to look for a newer certificate
)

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
	wait := 10 * time.Second
	if args[0] == "cert" { // the first one is ordered from Let's Encrypt
		wait = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	// The Mac app is also the command line program, and without a terminal, as
	// in a background service, it takes itself for the app.
	cmd.Env = append(os.Environ(), "TAILSCALE_BE_CLI=1")
	out, err := cmd.Output()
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

// Certificate returns what a TLS server needs to prove this device's name. The
// certificate comes from Tailscale, which renews it; it is asked again twice a
// day. The key is only kept in memory.
func (n *Node) Certificate(ctx context.Context) (func(*tls.ClientHelloInfo) (*tls.Certificate, error), error) {
	fetch := func() (*tls.Certificate, error) {
		out, err := n.command(ctx, "cert", "--cert-file=-", "--key-file=-", n.Name)
		if err != nil {
			return nil, fmt.Errorf("%w (HTTPS has to be on in the DNS page of the Tailscale console, and this needs root or the account named by tailscale set --operator)", err)
		}
		c, err := tls.X509KeyPair(out, out)
		return &c, err
	}
	current, err := fetch()
	if err != nil {
		return nil, err
	}
	var mu sync.Mutex
	next := time.Now().Add(renew)
	return func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		mu.Lock()
		defer mu.Unlock()
		if time.Now().After(next) {
			next = time.Now().Add(renew)
			go func() { // whoever is connecting does not wait for it
				c, err := fetch()
				if err != nil {
					log.Print("renewing the certificate: ", err)
					return
				}
				mu.Lock()
				defer mu.Unlock()
				current = c
			}()
		}
		return current, nil
	}, nil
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
