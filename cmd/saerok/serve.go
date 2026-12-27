package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/poorants/saerok/internal/connector"
	"github.com/poorants/saerok/internal/mcpserver"
	"github.com/poorants/saerok/internal/store"
	"github.com/poorants/saerok/internal/tailnet"
	"github.com/poorants/saerok/internal/web"
)

const defaultPort = 7236

var errTagged = errors.New("this device is tagged, so it belongs to no one; name yourself with --owner you@example.com")

// serve shares the database with the other devices of the tailnet, to agents
// and as a web page. It listens on the Tailscale address only, never on the
// local network or the internet.
func serve(ctx context.Context, s *store.Store, db string, port int, owner string, https bool) error {
	node, err := tailnet.Self(ctx)
	if err != nil {
		return err
	}
	if owner = strings.ToLower(owner); owner == "" {
		owner = node.Owner
	}
	if owner == "" {
		return errTagged
	}
	if port == 0 {
		port = defaultPort
	}
	scheme := "http"
	var secure *tls.Config
	if https {
		scheme = "https"
		cert, err := node.Certificate(ctx)
		if err != nil {
			return err
		}
		secure = &tls.Config{GetCertificate: cert}
	}
	l, err := net.Listen("tcp", net.JoinHostPort(node.Addr.String(), strconv.Itoa(port)))
	if err != nil {
		return err
	}
	address := fmt.Sprintf("%s://%s:%d", scheme, node.Name, port)
	fmt.Printf("Saerok is running for %s.\n\n%s", owner, addresses(address))
	out, err := connector.Open(ctx, db)
	if err != nil {
		return err
	}
	defer out.Close()
	c, _, err := out.Settings(ctx)
	if err != nil {
		return err
	}
	if c.Home != address { // the connector sends browsers here
		if c.Home = address; out.Save(ctx, c) != nil {
			log.Print("connector: its settings do not fit any more; see ", address, "/outside")
		}
	}
	members, err := s.Members(ctx)
	if err != nil {
		return err
	}
	admins := []string{owner} // the owner may be another one than last time
	for _, m := range members {
		if m.Role == store.Admin {
			admins = append(admins, m.ID)
		}
	}
	if err := out.KeepOnly(ctx, admins); err != nil {
		return err
	}
	kept := make(chan struct{})
	go func() { keepConnector(ctx, out, db); close(kept) }()
	defer func() { <-kept }()
	n := &notice{db: db}
	go n.watch(ctx)
	return listen(ctx, l, secure, alive(node.Guard(shared(s, out, owner, address, n))))
}

func addresses(address string) string {
	return fmt.Sprintf(`  Web page   %s
  Agents     claude mcp add --transport http --scope user saerok %s/mcp

Open the page or run the command on any of your other devices.
`, address, address)
}

// logTo sends everything this program says to a file, for a system that keeps
// no output of what it starts. It begins again once the file is large.
func logTo(file string) error {
	mode := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if i, err := os.Stat(file); err == nil && i.Size() > 1<<20 {
		mode |= os.O_TRUNC
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(file, mode, 0o600)
	if err != nil {
		return err
	}
	os.Stdout, os.Stderr = f, f
	log.SetOutput(f)
	return nil
}

// alive answers a monitor, on this device too, without saying anything about
// what is here.
func alive(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			fmt.Fprintln(w, "ok")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func listen(ctx context.Context, l net.Listener, secure *tls.Config, h http.Handler) error {
	srv := &http.Server{Handler: h, TLSConfig: secure, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(stop)
	}()
	serve := srv.Serve
	if secure != nil {
		serve = func(l net.Listener) error { return srv.ServeTLS(l, "", "") }
	}
	if err := serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

type userKey struct{}

func userOf(r *http.Request) web.User {
	u, _ := r.Context().Value(userKey{}).(web.User)
	return u
}

// shared answers a device of the tailnet, once it is clear whose it is: the
// owner, or someone the owner let in.
func shared(s *store.Store, out *connector.State, owner, address string, n *notice) func(http.ResponseWriter, *http.Request, tailnet.Caller) {
	door := &door{refused: map[string]web.Refusal{}, seen: map[string]time.Time{}}
	tools := mcpserver.New(s, version, `curl -sS --fail-with-body --data-binary "@FILE" -H "Content-Type: application/octet-stream" `+address+"/image")
	tell, err := connector.NewWatch(1)
	if err != nil {
		log.Print(err) // the connector says so too, on its page
		tell = nil
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", http.MaxBytesHandler(mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		u := userOf(r)
		return tools.For(u.Name, web.Allows(u.Role, store.Editor))
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}), 16<<20))
	mux.Handle("/", web.New(web.Config{Store: s, Version: version, Program: program(), User: userOf, Address: address + "/mcp", Owner: owner, Refusals: door.refusals, Update: n.text, Outside: out, Home: address, Runs: connectorRuns, Alert: func(text string) { tell.Alert(text, text) }}))
	return func(w http.ResponseWriter, r *http.Request, c tailnet.Caller) {
		u, err := roleOf(r.Context(), s, owner, c)
		if err != nil {
			log.Print("looking up ", c.Device, ": ", err)
			http.Error(w, "Saerok could not look up who you are", http.StatusInternalServerError)
			return
		}
		if u.Role == "" {
			door.refuse(c)
			http.Error(w, "This Saerok belongs to "+owner+". They can let you in on its People page.", http.StatusForbidden)
			return
		}
		if door.first(c.ID) {
			if err := s.SeeDevice(r.Context(), c.ID, c.Device, strings.Join(c.Names(), ", ")); err != nil {
				log.Print("noting ", c.Device, ": ", err)
			}
		}
		mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey{}, u)))
	}
}

// roleOf is asked for every request, so letting someone in or shutting them
// out counts at once.
func roleOf(ctx context.Context, s *store.Store, owner string, c tailnet.Caller) (web.User, error) {
	if c.Login == owner {
		return web.User{Name: owner, Role: store.Admin}, nil
	}
	members, err := s.Members(ctx)
	if err != nil {
		return web.User{}, err
	}
	var u web.User
	for _, m := range members {
		// A device may carry several tags; the one that allows the most counts.
		if slices.Contains(c.Names(), m.ID) && (u.Role == "" || web.Allows(m.Role, u.Role)) {
			u = web.User{Name: m.ID, Role: m.Role}
		}
	}
	if c.Login == "" && u.Name != "" {
		u.Name += " (" + c.Device + ")" // a tag alone does not say which machine
	}
	return u, nil
}

// door remembers who was turned away, and which devices were noted lately.
type door struct {
	mu      sync.Mutex
	refused map[string]web.Refusal
	seen    map[string]time.Time
}

func (d *door) refuse(c tailnet.Caller) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.refused) >= 50 {
		clear(d.refused)
	}
	for _, n := range c.Names() {
		d.refused[n] = web.Refusal{ID: n, Device: c.Device, At: time.Now().UTC().Format(time.RFC3339)}
	}
}

func (d *door) first(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if time.Since(d.seen[id]) < 5*time.Minute {
		return false
	}
	d.seen[id] = time.Now()
	return true
}

func (d *door) refusals() []web.Refusal {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []web.Refusal
	for _, r := range d.refused {
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b web.Refusal) int { return strings.Compare(b.At+b.ID, a.At+a.ID) })
	return out
}
