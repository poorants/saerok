package main

import (
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/poorants/saerok/internal/store"
)

// signIn stands in for the server that signs people in.
type signIn struct {
	*httptest.Server
	key *rsa.PrivateKey
}

func newSignIn(t *testing.T) *signIn {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	s := &signIn{key: key}
	mux := http.NewServeMux()
	keys := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]string{"kty": "RSA", "kid": "1", "use": "sig",
			"n": b64(key.N.Bytes()), "e": b64(big.NewInt(int64(key.E)).Bytes())}}})
	}
	mux.HandleFunc("/keys", keys)
	mux.HandleFunc("/cdn-cgi/access/certs", keys)
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"issuer": s.URL, "authorization_endpoint": s.URL + "/authorize", "token_endpoint": s.URL + "/token",
			"jwks_uri": s.URL + "/keys", "response_types_supported": []string{"code"}, "code_challenge_methods_supported": []string{"S256"}})
	})
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (s *signIn) token(alg string, change map[string]any) string {
	c := map[string]any{"iss": s.URL, "aud": []string{"right"}, "sub": "user-1", "email": "Me@example.com", "exp": time.Now().Add(time.Minute).Unix()}
	for k, v := range change {
		if c[k] = v; v == nil {
			delete(c, k)
		}
	}
	head, _ := json.Marshal(map[string]string{"alg": alg, "kid": "1", "typ": "JWT"})
	body, _ := json.Marshal(c)
	text := b64(head) + "." + b64(body)
	switch alg {
	case "none":
		return text + "."
	case "HS256":
		m := hmac.New(sha256.New, s.key.N.Bytes())
		m.Write([]byte(text))
		return text + "." + b64(m.Sum(nil))
	}
	sum := sha256.Sum256([]byte(text))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, sum[:])
	return text + "." + b64(sig)
}

func sharedFile(t *testing.T) *store.Store {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "s.db")
	s, err := store.Open(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	for p, body := range map[string]string{
		"acme/web/areas/deploy.md":  "# Deploy\nThe zebra ships on Monday. [[salary]]",
		"acme/hr/areas/salary.md":   "# Salary\nThe zebra earns ten.",
		"acme/web/areas/private.md": "# Private\nA zebra to keep in.",
	} {
		if _, err := s.Put(ctx, p, body, "me@example.com", "a note"); err != nil {
			t.Fatal(err)
		}
	}
	out, err := store.OpenShared(ctx, file, store.Scope{Share: []string{"acme/web"}, Hide: []string{"acme/web/areas/private.md"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { out.Close() })
	return out
}

const (
	claude    = "160.79.106.7"
	listTools = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
)

func callTool(name, args string) string {
	return `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}`
}

func send(t *testing.T, base, method, path, body string, header map[string]string) (int, string, http.Header) {
	t.Helper()
	r, err := http.NewRequest(method, base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Host = "kb.example.com" // what a tunnel passes on
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range header {
		if v != "" {
			r.Header.Set(k, v)
		}
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b), res.Header
}

func TestConnectorBehindAccess(t *testing.T) {
	as := newSignIn(t)
	k, err := newLock(context.Background(), []string{"me@EXAMPLE.com"}, nil, as.URL+"/", "right", "", "")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(k.guard(outside(sharedFile(t), &watch{hourly: 1 << 20, now: time.Now})))
	defer srv.Close()
	ask := func(from, token, body string) (int, string) {
		code, text, _ := send(t, srv.URL, "POST", "/mcp", body, map[string]string{"Cf-Connecting-Ip": from, "Cf-Access-Jwt-Assertion": token})
		return code, text
	}
	good := as.token("RS256", nil)
	other := newSignIn(t)
	for name, c := range map[string]struct {
		from, token string
		want        int
	}{
		"good":                 {claude, good, 200},
		"the other range":      {"153.61.217.1", good, 200},
		"from elsewhere":       {"192.0.2.1", good, 403},
		"no address":           {"", good, 403},
		"no token":             {claude, "", 403},
		"for another app":      {claude, as.token("RS256", map[string]any{"aud": []string{"wrong"}}), 403},
		"of another issuer":    {claude, as.token("RS256", map[string]any{"iss": "https://x.cloudflareaccess.com"}), 403},
		"too old":              {claude, as.token("RS256", map[string]any{"exp": time.Now().Add(-time.Hour).Unix()}), 403},
		"without an end":       {claude, as.token("RS256", map[string]any{"exp": nil}), 403},
		"signed by another":    {claude, other.token("RS256", map[string]any{"iss": as.URL}), 403},
		"signed with nothing":  {claude, as.token("none", nil), 403},
		"signed with a secret": {claude, as.token("HS256", nil), 403},
		"someone else":         {claude, as.token("RS256", map[string]any{"email": "you@example.com", "sub": "user-2"}), 403},
		"a claimed address":    {claude, as.token("RS256", map[string]any{"email_verified": false}), 403},
		"a service":            {claude, as.token("RS256", map[string]any{"email": nil, "sub": ""}), 403},
	} {
		if code, body := ask(c.from, c.token, listTools); code != c.want {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	_, body := ask(claude, good, listTools)
	if strings.Count(body, `"inputSchema"`) != 3 || !strings.Contains(body, "brain_search") || !strings.Contains(body, "brain_get") || !strings.Contains(body, "brain_image") {
		t.Error("the tools:", body)
	}
	if _, body := ask(claude, good, callTool("brain_search", `{"query":"zebra","tier":3}`)); !strings.Contains(body, "deploy.md") || strings.Contains(body, "acme/hr") || strings.Contains(body, "private") {
		t.Error("search:", body)
	}
	if _, body := ask(claude, good, callTool("brain_get", `{"path":"acme/web/areas/deploy.md"}`)); !strings.Contains(body, "Monday") || strings.Contains(body, "acme/hr") || strings.Contains(body, "me@example.com") {
		t.Error("get:", body)
	}
	if _, body := ask(claude, good, callTool("brain_get", `{"path":"acme/hr/areas/salary.md"}`)); !strings.Contains(body, "no such document") {
		t.Error("a document that is not shared:", body)
	}
	if _, body := ask(claude, good, callTool("brain_put", `{"path":"acme/web/areas/x.md","body":"# X","note":"n"}`)); !strings.Contains(body, "unknown tool") {
		t.Error("write:", body)
	}
	if code, _, _ := send(t, srv.URL, "GET", "/", "", map[string]string{"Cf-Connecting-Ip": claude, "Cf-Access-Jwt-Assertion": good}); code != 404 {
		t.Error("there is a page:", code)
	}
}

func TestConnectorWithAnOAuthServer(t *testing.T) {
	as := newSignIn(t)
	k, err := newLock(context.Background(), []string{"user-1", "me@example.com"}, []string{"claude", "192.0.2.0/24"}, "", "", as.URL, "https://kb.example.com/mcp")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(k.guard(outside(sharedFile(t), &watch{hourly: 1 << 20, now: time.Now})))
	defer srv.Close()
	from := map[string]string{"X-Forwarded-For": "203.0.113.9, " + claude}

	code, _, head := send(t, srv.URL, "POST", "/mcp", listTools, from)
	const at = "/.well-known/oauth-protected-resource/mcp"
	if w := head.Get("WWW-Authenticate"); code != 401 || !strings.HasPrefix(w, "Bearer ") || !strings.Contains(w, `resource_metadata="https://kb.example.com`+at+`"`) {
		t.Errorf("no token: %d %q", code, w)
	}
	for _, p := range []string{at, "/.well-known/oauth-protected-resource"} {
		var meta struct {
			Resource string
			Servers  []string `json:"authorization_servers"`
		}
		_, body, _ := send(t, srv.URL, "GET", p, "", from)
		if json.Unmarshal([]byte(body), &meta); meta.Resource != "https://kb.example.com/mcp" || len(meta.Servers) != 1 || meta.Servers[0] != as.URL {
			t.Error(p, body)
		}
	}
	for name, c := range map[string]struct {
		from string
		aud  any
		sub  string
		want int
	}{
		"good":                       {claude, "https://kb.example.com/mcp", "user-1", 200},
		"a range of our own":         {"192.0.2.8", "https://kb.example.com/mcp", "user-1", 200},
		"for another server":         {claude, "https://other.example.com/mcp", "user-1", 401},
		"someone else":               {claude, "https://kb.example.com/mcp", "user-2", 403},
		"claims to come from Claude": {claude + ", 203.0.113.9", "https://kb.example.com/mcp", "user-1", 403},
		"an address not verified":    {claude, "https://kb.example.com/mcp", "user-3", 403},
	} {
		code, body, _ := send(t, srv.URL, "POST", "/mcp", listTools, map[string]string{"X-Forwarded-For": c.from,
			"Authorization": "Bearer " + as.token("RS256", map[string]any{"aud": c.aud, "sub": c.sub})})
		if code != c.want {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
}

func TestConnectorSettings(t *testing.T) {
	as := newSignIn(t)
	for _, c := range []struct {
		allow, from                      []string
		access, aud, issuer, url, reason string
	}{
		{nil, nil, as.URL, "right", "", "", "no one is allowed"},
		{[]string{" "}, nil, as.URL, "right", "", "", "an empty name"},
		{[]string{"me"}, nil, "", "", "", "", "no one signs in"},
		{[]string{"me"}, nil, as.URL, "right", as.URL, "https://kb.example.com/mcp", "two who do"},
		{[]string{"me"}, nil, as.URL, "", "", "", "no AUD tag"},
		{[]string{"me"}, nil, "http://team.cloudflareaccess.com", "right", "", "", "not https"},
		{[]string{"me"}, nil, "", "", as.URL, "", "no public address"},
		{[]string{"me"}, nil, "", "", as.URL, "https://kb.example.com", "not the MCP address"},
		{[]string{"me"}, []string{"any", "claude"}, as.URL, "right", "", "", "any and more"},
		{[]string{"me"}, []string{"home"}, as.URL, "right", "", "", "not a range"},
	} {
		if _, err := newLock(context.Background(), c.allow, c.from, c.access, c.aud, c.issuer, c.url); err == nil {
			t.Error("taken:", c.reason)
		}
	}
}
