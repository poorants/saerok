package connector

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/poorants/saerok/internal/store"
)

const (
	claude   = "160.79.106.7"
	verifier = "a-verifier-that-is-long-enough-for-the-standard"
	list     = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
)

type world struct {
	*testing.T
	s    *State
	docs *store.Store
	srv  *httptest.Server
	at   time.Time
	told []string
}

func start(t *testing.T) *world { return startWith(t, false) }

func startWith(t *testing.T, write bool) *world {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "s.db")
	docs, err := store.Open(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { docs.Close() })
	for p, body := range map[string]string{
		"acme/web/areas/deploy.md":  "# Deploy\nThe zebra ships on Monday. password: Tr0ub4dor",
		"acme/hr/areas/salary.md":   "# Salary\nThe zebra earns ten.",
		"acme/web/areas/private.md": "# Private\nA zebra to keep in.",
	} {
		if _, err := docs.Put(ctx, p, body, "me@example.com", "a note"); err != nil {
			t.Fatal(err)
		}
	}
	s, err := Open(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	w := &world{T: t, s: s, docs: docs, at: time.Now()}
	s.now = func() time.Time { return w.at }
	if err := s.Save(ctx, Settings{On: true, URL: "KB.example.com", Share: []string{"acme/web"}, Hide: []string{"acme/web/areas/private.md"}, Limit: 1, Write: write, Home: "https://home.tail1.ts.net:7236"}); err != nil {
		t.Fatal(err)
	}
	c := w.settings()
	out, err := s.Documents(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { out.Close() })
	door, err := s.Door(ctx, c, out)
	if err != nil {
		t.Fatal(err)
	}
	if door != nil {
		t.Cleanup(func() { door.Close() })
	}
	watch := &Watch{hourly: 1 << 10, now: s.now, tell: func(x string) { w.told = append(w.told, x) }}
	w.srv = httptest.NewServer(Handler(s, c, out, door, "test", watch))
	t.Cleanup(w.srv.Close)
	return w
}

func (w *world) settings() Settings {
	c, _, err := w.s.Settings(context.Background())
	if err != nil {
		w.Fatal(err)
	}
	return c
}

func (w *world) send(method, path, from, bearer, body string) (int, string, http.Header) {
	w.Helper()
	r, _ := http.NewRequest(method, w.srv.URL+path, strings.NewReader(body))
	r.Host = "kb.example.com"
	r.Header.Set("Content-Type", "application/json")
	if path == "/token" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	r.Header.Set("Accept", "application/json, text/event-stream")
	if from != "" {
		r.Header.Set("X-Forwarded-For", from)
	}
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	}
	c := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(r)
	if err != nil {
		w.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b), res.Header
}

func asked(change ...string) url.Values {
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{"client_id": {Client}, "redirect_uri": {Callback}, "response_type": {"code"}, "code_challenge_method": {"S256"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "resource": {"https://kb.example.com/mcp"}, "state": {"s&1"}}
	for i := 0; i < len(change); i += 2 {
		q.Set(change[i], change[i+1])
	}
	return q
}

// code is what a yes gives.
func (w *world) code() string {
	w.Helper()
	c := w.settings()
	r, err := c.Asked(asked())
	if err != nil {
		w.Fatal(err)
	}
	to, err := w.s.Allow(context.Background(), c, r, "me@example.com")
	if err != nil {
		w.Fatal(err)
	}
	u, _ := url.Parse(to)
	q := u.Query()
	if !strings.HasPrefix(to, Callback+"?") || q.Get("state") != "s&1" || q.Get("iss") != "https://kb.example.com" {
		w.Error("sent to", to)
	}
	return q.Get("code")
}

func (w *world) token(from string, kv ...string) (int, Tokens, string) {
	w.Helper()
	f := url.Values{"client_id": {Client}, "redirect_uri": {Callback}, "code_verifier": {verifier}, "resource": {"https://kb.example.com/mcp"}}
	for i := 0; i < len(kv); i += 2 {
		f.Set(kv[i], kv[i+1])
	}
	code, body, _ := w.send("POST", "/token", from, "", f.Encode())
	var t struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
	}
	json.Unmarshal([]byte(body), &t)
	return code, Tokens(t), body
}

func (w *world) connect() Tokens {
	w.Helper()
	code, t, body := w.token(claude, "grant_type", "authorization_code", "code", w.code())
	if code != 200 || t.Access == "" || t.Refresh == "" {
		w.Fatal(code, body)
	}
	return t
}

func (w *world) opens(access string, want int) {
	w.Helper()
	if code, body, _ := w.send("POST", "/mcp", claude, access, list); code != want {
		w.Errorf("got %d, not %d: %s", code, want, body)
	}
}

func TestConnect(t *testing.T) {
	w := start(t)
	code, _, h := w.send("POST", "/mcp", claude, "", list)
	if a := h.Get("WWW-Authenticate"); code != 401 || !strings.Contains(a, `resource_metadata="https://kb.example.com/.well-known/oauth-protected-resource/mcp"`) {
		t.Error("no token:", code, a)
	}
	_, body, _ := w.send("GET", "/.well-known/oauth-protected-resource/mcp", "", "", "")
	if !strings.Contains(body, `"resource":"https://kb.example.com/mcp"`) || !strings.Contains(body, `"authorization_servers":["https://kb.example.com"]`) {
		t.Error("resource:", body)
	}
	_, body, _ = w.send("GET", "/.well-known/oauth-authorization-server", "", "", "")
	for _, x := range []string{`"issuer":"https://kb.example.com"`, `"code_challenge_methods_supported":["S256"]`, `"client_id_metadata_document_supported":true`, `["none"]`} {
		if !strings.Contains(body, x) {
			t.Error("server:", x, body)
		}
	}
	if strings.Contains(body, "registration") {
		t.Error("nobody registers here:", body)
	}
	code, _, h = w.send("GET", "/authorize?"+asked().Encode(), "192.0.2.1", "", "")
	if to := h.Get("Location"); code != 302 || !strings.HasPrefix(to, "https://home.tail1.ts.net:7236/outside/allow?") || !strings.Contains(to, "state=s%261") {
		t.Error("authorize:", code, to)
	}

	a := w.connect()
	call := func(name, args string) string {
		_, body, _ := w.send("POST", "/mcp", claude, a.Access, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+name+`","arguments":`+args+`}}`)
		return body
	}
	if _, body, _ := w.send("POST", "/mcp", claude, a.Access, list); strings.Count(body, `"inputSchema"`) != 3 {
		t.Error("tools:", body)
	}
	if b := call("brain_search", `{"query":"zebra","tier":3}`); !strings.Contains(b, "deploy.md") || strings.Contains(b, "acme/hr") || strings.Contains(b, "private") || strings.Contains(b, "Tr0ub") {
		t.Error("search:", b)
	}
	if b := call("brain_get", `{"path":"acme/web/areas/deploy.md"}`); !strings.Contains(b, "Monday") || strings.Contains(b, "me@example.com") || strings.Contains(b, "Tr0ub") {
		t.Error("get:", b)
	}
	if b := call("brain_get", `{"path":"acme/hr/areas/salary.md"}`); !strings.Contains(b, "no such document") {
		t.Error("not shared:", b)
	}
	if b := call("brain_put", `{"path":"acme/web/areas/x.md","body":"# X","note":"n"}`); !strings.Contains(b, "unknown tool") {
		t.Error("write:", b)
	}
	uses, err := w.s.Uses(context.Background(), 9)
	if err != nil || len(uses) != 3 || uses[2].What != "zebra" || uses[0].Who != "me@example.com" {
		t.Error("uses:", uses, err)
	}
	for range 20 {
		body = call("brain_get", `{"path":"acme/web/areas/deploy.md"}`)
	}
	if !strings.Contains(body, "too much was read") || len(w.told) != 2 {
		t.Error("no limit:", body, w.told)
	}
}

func TestWriting(t *testing.T) {
	w := startWith(t, true)
	a := w.connect()
	call := func(name, args string) string {
		_, body, _ := w.send("POST", "/mcp", claude, a.Access, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+name+`","arguments":`+args+`}}`)
		return body
	}
	if _, body, _ := w.send("POST", "/mcp", claude, a.Access, list); strings.Count(body, `"inputSchema"`) != 10 {
		t.Error("tools:", body)
	}
	const p = "acme/web/areas/x.md"
	for _, st := range []struct{ tool, args, want string }{
		{"brain_put", `{"path":"` + p + `","body":"# X\nTen.","note":"n"}`, "created"},
		{"brain_put", `{"path":"acme/hr/areas/x.md","body":"# X","note":"n"}`, "not open to you"},
		{"brain_patch", `{"path":"` + p + `","note":"n","edits":[{"anchor":"Ten","body":"Twenty"}]}`, "updated"},
		{"brain_patch", `{"path":"acme/web/areas/deploy.md","note":"n","edits":[{"anchor":"Monday","body":"Friday"}]}`, "updated"},
		{"brain_revisions", `{"path":"` + p + `"}`, "note"},
		{"brain_feedback", `{"paths":["` + p + `"],"question":"how many"}`, "recorded"},
		{"brain_integrity", `{}`, "documents"},
		{"brain_move", `{"path":"` + p + `","to":"acme/web/archives/x.md"}`, "moved"},
		{"brain_delete", `{"path":"` + p + `","note":"n"}`, "deleted"},
	} {
		if b := call(st.tool, st.args); !strings.Contains(b, st.want) || strings.Contains(b, "Tr0ub") {
			t.Error(st.tool, st.args, b)
		}
	}
	d, err := w.docs.Get(context.Background(), "acme/web/areas/deploy.md")
	if err != nil || !strings.Contains(d.Body, "Friday. password: Tr0ub4dor") || d.Author != "me@example.com (Claude app)" {
		t.Errorf("%+v %v", d, err)
	}
	if u, err := w.s.Uses(context.Background(), 1); err != nil || u[0].Tool != "brain_delete" || u[0].What != p {
		t.Error(u, err)
	}
}

func TestNobodyElseGetsIn(t *testing.T) {
	w := start(t)
	good := w.connect()
	for name, c := range map[string]struct {
		from, bearer string
		want         int
	}{
		"Claude":                     {claude, good.Access, 200},
		"the other range":            {"153.61.217.1", good.Access, 200},
		"from elsewhere":             {"192.0.2.1", good.Access, 403},
		"no address":                 {"", good.Access, 403},
		"claims to come from Claude": {claude + ", 192.0.2.1", good.Access, 403},
		"no token":                   {claude, "", 401},
		"a made-up token":            {claude, secret(), 401},
		"a token of another service": {claude, "eyJhbGciOiJub25lIn0.eyJzdWIiOiJtZSJ9.", 401},
		"the refresh token":          {claude, good.Refresh, 401},
		"what the file holds":        {claude, hash(good.Access), 401},
	} {
		if code, body, _ := w.send("POST", "/mcp", c.from, c.bearer, list); code != c.want {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	for name, kv := range map[string][]string{
		"no proof":             {"code_verifier", ""},
		"another proof":        {"code_verifier", strings.Repeat("x", 50)},
		"another program":      {"client_id", "https://evil.example.com/client"},
		"another way back":     {"redirect_uri", "https://evil.example.com/"},
		"for another server":   {"resource", "https://other.example.com/mcp"},
		"a password":           {"grant_type", "password"},
		"a made-up code":       {"code", secret()},
		"an access token once": {"grant_type", "refresh_token", "refresh_token", good.Access},
	} {
		if code, got, body := w.token(claude, append([]string{"grant_type", "authorization_code", "code", w.code()}, kv...)...); code != 400 || got != (Tokens{}) {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if code, _, body := w.token("192.0.2.1", "grant_type", "authorization_code", "code", w.code()); code != 403 {
		t.Error("a code from elsewhere:", code, body)
	}
	for name, kv := range map[string][]string{
		"another program":  {"client_id", "https://evil.example.com/client"},
		"another way back": {"redirect_uri", Callback + "/../x"},
		"a token at once":  {"response_type", "token"},
		"plain":            {"code_challenge_method", "plain"},
		"no challenge":     {"code_challenge", ""},
		"another server":   {"resource", "https://kb.example.com"},
		"an endless state": {"state", strings.Repeat("x", 5000)},
	} {
		if _, err := w.settings().Asked(asked(kv...)); err == nil {
			t.Error("asked and taken:", name)
		}
	}
	two := asked()
	two.Add("redirect_uri", "https://evil.example.com/")
	if _, err := w.settings().Asked(two); err == nil {
		t.Error("two ways back were taken")
	}
	for _, p := range []string{"/", "/people", "/outside", "/outside/allow", "/register", "/doc/acme/web/areas/deploy.md"} {
		if code, _, _ := w.send("GET", p, claude, good.Access, ""); code != 404 {
			t.Error(p, code)
		}
	}
}

func TestTokensEnd(t *testing.T) {
	ctx := context.Background()
	w := start(t)
	renew := func(refresh string) (int, Tokens) {
		code, got, _ := w.token(claude, "grant_type", "refresh_token", "refresh_token", refresh)
		return code, got
	}

	code := w.code()
	if c, a, _ := w.token(claude, "grant_type", "authorization_code", "code", code); c != 200 {
		t.Fatal(c)
	} else if c, _, _ := w.token(claude, "grant_type", "authorization_code", "code", code); c != 400 {
		t.Error("a code twice:", c)
	} else {
		w.opens(a.Access, 401)
	}

	late := w.code()
	w.at = w.at.Add(2 * codeLife)
	if c, _, _ := w.token(claude, "grant_type", "authorization_code", "code", late); c != 400 {
		t.Error("a late code:", c)
	}

	a := w.connect()
	w.at = w.at.Add(accessLife)
	w.opens(a.Access, 401)
	c, b := renew(a.Refresh)
	if c != 200 {
		t.Fatal("renew:", c)
	}
	w.opens(b.Access, 200)
	if c, again := renew(a.Refresh); c != 200 { // two requests at the same time
		t.Error("renew at once:", c)
	} else {
		w.opens(again.Access, 200)
	}
	w.at = w.at.Add(2 * grace)
	if c, _ := renew(a.Refresh); c != 400 {
		t.Error("a stolen refresh token:", c)
	}
	w.opens(b.Access, 401)
	if c, _ := renew(b.Refresh); c != 400 {
		t.Error("the connection went on:", c)
	}

	a = w.connect()
	w.at = w.at.Add(refreshLife)
	if c, _ := renew(a.Refresh); c != 400 {
		t.Error("an old refresh token:", c)
	}

	a = w.connect()
	for range 7 {
		w.at = w.at.Add(refreshLife - time.Hour)
		if c, n := renew(a.Refresh); c == 200 {
			a = n
		} else {
			a = Tokens{}
			break
		}
	}
	if a != (Tokens{}) {
		t.Error("a connection lasts for ever")
	}

	a = w.connect()
	list, err := w.s.Connections(ctx)
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	if err := w.s.End(ctx, list[0].ID, ""); err != nil {
		t.Fatal(err)
	}
	w.opens(a.Access, 401)

	a, pending := w.connect(), w.code()
	if err := w.s.End(ctx, 0, "me@example.com"); err != nil {
		t.Fatal(err)
	}
	w.opens(a.Access, 401)
	if c, _, _ := w.token(claude, "grant_type", "authorization_code", "code", pending); c != 400 {
		t.Error("a code outlived its person:", c)
	}

	a = w.connect()
	set := w.settings()
	set.On = false
	if err := w.s.Save(ctx, set); err != nil {
		t.Fatal(err)
	}
	w.opens(a.Access, 401)
	if c, _ := renew(a.Refresh); c != 400 {
		t.Error("renewed while off:", c)
	}
	set.On, set.URL = true, "other.example.com"
	if err := w.s.Save(ctx, set); err != nil {
		t.Fatal(err)
	}
	w.opens(a.Access, 401)
}

func TestSettings(t *testing.T) {
	w := start(t)
	ok := w.settings()
	for name, change := range map[string]func(*Settings){
		"no address":     func(c *Settings) { c.URL = "" },
		"http":           func(c *Settings) { c.URL = "http://kb.example.com/mcp" },
		"another port":   func(c *Settings) { c.URL = "https://kb.example.com:8443/mcp" },
		"another path":   func(c *Settings) { c.URL = "https://kb.example.com/kb" },
		"a number":       func(c *Settings) { c.URL = "192.0.2.1" },
		"this device":    func(c *Settings) { c.URL = "localhost" },
		"nothing shared": func(c *Settings) { c.Share = nil },
		"both":           func(c *Settings) { c.All = true },
		"misspelt":       func(c *Settings) { c.Hide = []string{"acme/webb"} },
		"no limit":       func(c *Settings) { c.Limit = 0 },
	} {
		c := ok
		change(&c)
		if err := w.s.Save(context.Background(), c); err == nil {
			t.Error("taken:", name)
		}
	}
	if n, err := w.s.Count(context.Background(), ok); n != 1 || err != nil {
		t.Error(n, err)
	}
	if err := errors.Join(w.s.Save(context.Background(), ok)); err != nil {
		t.Error(err)
	}
}
