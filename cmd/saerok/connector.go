package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/poorants/saerok/internal/mcpserver"
	"github.com/poorants/saerok/internal/store"
)

const connectorUsage = `usage: saerok connector (--share PATH | --all) [--hide PATH] --allow WHO <who signs people in> [options]

Lets a hosted app, such as a connector in claude.ai, search and read a part of
the documents. It answers on this device only: a tunnel or proxy of yours makes
it public. See docs/connector.md.

  --share PATH   what may be read: owner, owner/repo, owner/repo/area, … (repeat for more)
  --all          every document may be read, in place of --share
  --hide PATH    what may not, although it would be shared (repeat for more)
  --list         print the documents this lets out, and stop
  --allow WHO    the email address, or the subject, of who may come in (repeat for more)

Who signs people in, one of:
  --cf-team URL --aud TAG  Cloudflare Access with Managed OAuth: your team's address,
                           https://TEAM.cloudflareaccess.com, and the application's AUD tag
  --issuer URL --url URL   any OAuth 2.1 server that gives out JWTs: its address, and the public
                           address of this server, as in https://kb.example.com/mcp

  --from WHERE   where requests may come from: claude (default), any, or an address
                 range such as 192.0.2.0/24 (repeat for more)
  --limit KB     how much may be read in an hour (400); in a day, four times that
  --alert PROGRAM  run this, with a line of text on its input, when someone comes in after
                 a quiet time, is refused after signing in, or reaches the limit
  --port N       port on 127.0.0.1 (7237)
  --db FILE      the database to use, before SAEROK_DB
`

// Where Claude's connectors call from, as Anthropic publishes it:
// https://platform.claude.com/docs/en/api/ip-addresses
var claudeRanges = []string{"160.79.104.0/21", "153.61.216.0/21"}

// Signatures of a public key only. With a shared secret, or none, anyone who
// knows the public key could make a token.
var signatures = []string{oidc.RS256, oidc.RS384, oidc.RS512, oidc.ES256, oidc.ES384, oidc.ES512, oidc.PS256, oidc.PS384, oidc.PS512, oidc.EdDSA}

// many is a flag that can be given more than once.
type many []string

func (l *many) String() string { return strings.Join(*l, ",") }

func (l *many) Set(v string) error { *l = append(*l, v); return nil }

// lock decides who gets in.
type lock struct {
	allow    []string
	from     []netip.Prefix // none means from anywhere
	access   bool           // Cloudflare Access stands in front, and signs people in
	url      string         // the public address, when it does not
	issuer   string
	verifier *oidc.IDTokenVerifier
	watch    *watch
}

func connector(ctx context.Context, args []string, file string) error {
	fl := flag.NewFlagSet("connector", flag.ContinueOnError)
	fl.Usage = func() { fmt.Fprint(os.Stderr, connectorUsage) }
	var c store.Scope
	var allow, from many
	fl.Var((*many)(&c.Share), "share", "")
	fl.Var((*many)(&c.Hide), "hide", "")
	fl.Var(&allow, "allow", "")
	fl.Var(&from, "from", "")
	fl.BoolVar(&c.All, "all", false, "")
	limit := fl.Int("limit", 400, "")
	alert := fl.String("alert", "", "")
	only := fl.Bool("list", false, "")
	access := fl.String("cf-team", "", "")
	aud := fl.String("aud", "", "")
	issuer := fl.String("issuer", "", "")
	public := fl.String("url", "", "")
	port := fl.Int("port", 7237, "")
	fl.StringVar(&file, "db", file, "")
	if err := fl.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fl.NArg() > 0 {
		return fmt.Errorf("unexpected %q; see saerok connector --help", fl.Arg(0))
	}
	if len(c.Share) == 0 && !c.All {
		return errors.New("say what may be read, with --share or --all; see saerok connector --help")
	}
	if *limit < 1 {
		return errors.New("--limit is how many KB may be read in an hour")
	}
	w := &watch{hourly: *limit << 10, now: time.Now}
	if *alert != "" {
		program, err := exec.LookPath(*alert)
		if err != nil {
			return fmt.Errorf("--alert: %w", err)
		}
		w.tell = func(text string) { handTo(program, text) }
	}
	s, err := store.OpenShared(ctx, file, c)
	if err != nil {
		return err
	}
	defer s.Close()
	n := 0
	if err := s.Each(ctx, func(p, _ string) error {
		if n++; *only {
			fmt.Println(p)
		}
		return nil
	}); err != nil || *only {
		return err
	}
	k, err := newLock(ctx, allow, from, *access, *aud, *issuer, *public)
	if err != nil {
		return err
	}
	k.watch = w
	// Never on another address: what makes it public is chosen elsewhere, and
	// the address a request came from is that program's word.
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(*port)))
	if err != nil {
		return err
	}
	fmt.Printf("Letting out %d documents, to read only, at http://%s/mcp\n", n, l.Addr())
	return listen(ctx, l, nil, alive(k.guard(outside(s, w))))
}

func newLock(ctx context.Context, allow, from []string, access, aud, issuer, public string) (*lock, error) {
	k := &lock{access: access != ""}
	if len(allow) == 0 {
		return nil, errors.New("say who may come in, with --allow you@example.com")
	}
	for _, a := range allow {
		if a = strings.ToLower(strings.TrimSpace(a)); a == "" {
			return nil, errors.New("--allow is empty")
		}
		k.allow = append(k.allow, a)
	}
	if len(from) == 0 {
		from = []string{"claude"}
	}
	for _, f := range from {
		switch f {
		case "any":
			if len(from) > 1 {
				return nil, errors.New("--from any says it all; leave out the others")
			}
		case "claude":
			for _, r := range claudeRanges {
				k.from = append(k.from, netip.MustParsePrefix(r))
			}
		default:
			p, err := netip.ParsePrefix(f)
			if err != nil {
				return nil, fmt.Errorf("--from: %w", err)
			}
			k.from = append(k.from, p.Masked())
		}
	}
	var keys string
	switch {
	case k.access == (issuer != ""):
		return nil, errors.New("say who signs people in: --cf-team with --aud, or --issuer with --url")
	case k.access:
		if aud == "" || public != "" {
			return nil, errors.New("--cf-team needs --aud, the application's AUD tag, and no --url")
		}
		u, err := secureURL("--cf-team", strings.TrimSuffix(access, "/"))
		if err != nil {
			return nil, err
		}
		if u.Path != "" {
			return nil, errors.New("--cf-team is only the team's address, as in https://team.cloudflareaccess.com")
		}
		k.issuer = u.String()
		keys = k.issuer + "/cdn-cgi/access/certs"
	default:
		if public == "" {
			return nil, errors.New("--issuer needs --url, the public address of this server")
		}
		u, err := secureURL("--url", public)
		if err != nil {
			return nil, err
		}
		if u.Path != "/mcp" {
			return nil, errors.New("--url must end in /mcp")
		}
		if _, err := secureURL("--issuer", issuer); err != nil {
			return nil, err
		}
		k.url, k.issuer = u.String(), issuer
		if aud == "" {
			aud = k.url // what a token for this server names (RFC 8707)
		}
		meta, err := auth.GetAuthServerMetadata(ctx, issuer, &http.Client{Timeout: 10 * time.Second})
		if err != nil {
			return nil, fmt.Errorf("asking %s how it signs: %w", issuer, err)
		}
		if meta == nil || meta.JWKSURI == "" {
			return nil, fmt.Errorf("%s does not say where its keys are, so its tokens cannot be checked", issuer)
		}
		keys = meta.JWKSURI
	}
	ctx = oidc.ClientContext(ctx, &http.Client{Timeout: 10 * time.Second})
	k.verifier = oidc.NewVerifier(k.issuer, oidc.NewRemoteKeySet(ctx, keys), &oidc.Config{ClientID: aud, SupportedSigningAlgs: signatures})
	return k, nil
}

func secureURL(name, s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	local := u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" // to try it out
	if u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil || (u.Scheme != "https" && !(u.Scheme == "http" && local)) {
		return nil, fmt.Errorf("%s must be an https:// address", name)
	}
	return u, nil
}

// who checks a token and names whose it is. An address nobody verified does not
// count.
func (k *lock) who(ctx context.Context, token string) (names []string, until time.Time, err error) {
	t, err := k.verifier.Verify(ctx, token)
	if err != nil {
		return nil, until, err
	}
	var c struct {
		Email    string `json:"email"`
		Verified *bool  `json:"email_verified"`
	}
	if err := t.Claims(&c); err != nil {
		return nil, until, err
	}
	if c.Verified == nil {
		c.Verified = &k.access // Access only lets in an address it checked itself
	}
	if c.Email != "" && *c.Verified {
		names = append(names, c.Email)
	}
	if t.Subject != "" {
		names = append(names, t.Subject)
	}
	return names, t.Expiry, nil
}

type visitorKey struct{}

// guard lets a request through to next when it comes from an expected place,
// carries a token for this server, and that belongs to someone who is allowed.
func (k *lock) guard(next http.Handler) http.Handler {
	admit := func(w http.ResponseWriter, r *http.Request, names []string) {
		i := slices.IndexFunc(names, func(n string) bool { return slices.Contains(k.allow, strings.ToLower(n)) })
		if i < 0 {
			log.Printf("refused %q: not one of --allow", names)
			k.watch.alert("stranger", fmt.Sprintf("refused %q: signed in, but not one of --allow", names))
			http.Error(w, "you are signed in, but not allowed here", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), visitorKey{}, names[i])))
	}
	mux := http.NewServeMux()
	if k.access {
		mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
			names, _, err := k.who(r.Context(), r.Header.Get("Cf-Access-Jwt-Assertion"))
			if err != nil {
				log.Print("refused, no valid Cloudflare Access assertion: ", err)
				k.watch.alert("unsigned", "refused a request that did not come through Cloudflare Access")
				http.Error(w, "this did not come through Cloudflare Access", http.StatusForbidden)
				return
			}
			admit(w, r, names)
		})
	} else {
		const wellKnown = "/.well-known/oauth-protected-resource"
		meta := auth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
			Resource: k.url, AuthorizationServers: []string{k.issuer}, ResourceName: "Saerok", BearerMethodsSupported: []string{"header"},
		})
		mux.Handle(wellKnown, meta)
		mux.Handle(wellKnown+"/mcp", meta)
		bearer := auth.RequireBearerToken(func(ctx context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
			names, until, err := k.who(ctx, token)
			if err != nil {
				log.Print("refused, no valid token: ", err)
				return nil, auth.ErrInvalidToken
			}
			return &auth.TokenInfo{Expiration: until, Extra: map[string]any{"names": names}}, nil
		}, &auth.RequireBearerTokenOptions{ResourceMetadataURL: strings.TrimSuffix(k.url, "/mcp") + wellKnown + "/mcp"})
		mux.Handle("/mcp", bearer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			names, _ := auth.TokenInfoFromContext(r.Context()).Extra["names"].([]string)
			admit(w, r, names)
		})))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a, ok := k.source(r); !ok {
			log.Printf("refused a request from %q: not one of --from", a)
			http.Error(w, "not from this address", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// source is where a request came from before the tunnel or proxy on this
// device, which adds that itself.
func (k *lock) source(r *http.Request) (string, bool) {
	if len(k.from) == 0 {
		return "", true
	}
	said := r.Header.Get("Cf-Connecting-Ip")
	if !k.access {
		all := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		said = strings.TrimSpace(all[len(all)-1])
	}
	a, err := netip.ParseAddr(said)
	return said, err == nil && slices.ContainsFunc(k.from, func(p netip.Prefix) bool { return p.Contains(a.Unmap()) })
}

// outside offers the tools to who the guard let through.
func outside(s *store.Store, watch *watch) http.Handler {
	return http.MaxBytesHandler(mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		who, _ := r.Context().Value(visitorKey{}).(string)
		return mcpserver.Outside(s, version, func(tool, what string, bytes int) error {
			log.Printf("%s %s %q %d bytes", who, tool, what, bytes)
			return watch.use(who, bytes)
		})
		// Behind a tunnel the public name in a request to this device is right,
		// and no request gets here without a token.
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, DisableLocalhostProtection: true}), 1<<20)
}
