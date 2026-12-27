package web

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/poorants/saerok/internal/connector"
	"github.com/poorants/saerok/internal/store"
)

func TestClaudeApps(t *testing.T) {
	ctx, file := context.Background(), filepath.Join(t.TempDir(), "s.db")
	docs, err := store.Open(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	defer docs.Close()
	docs.Put(ctx, "acme/web/areas/a.md", "# A", "me", "note")
	docs.Put(ctx, "acme/hr/areas/b.md", "# B", "me", "note")
	out, err := connector.Open(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	role, told := store.Admin, ""
	srv := httptest.NewServer(New(Config{Store: docs, Version: "test", Address: "http://home:1/mcp", Owner: "owner@example.com", Refusals: func() []Refusal { return nil },
		User: func(*http.Request) User { return User{"me@example.com", role} }, Outside: out, Home: "https://home.tail1.ts.net", Runs: func(context.Context) bool { return false },
		Alert: func(s string) { told = s }}))
	defer srv.Close()
	c := srv.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	b := browser{t, srv.URL, c}

	sum := sha256.Sum256([]byte("v"))
	ask := url.Values{"client_id": {connector.Client}, "redirect_uri": {connector.Callback}, "response_type": {"code"}, "code_challenge_method": {"S256"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "state": {"s1"}}

	if code, body, _ := b.get("/outside"); code != 200 || !strings.Contains(body, "Off.") {
		t.Error("off:", code, body)
	}
	if code, body, _ := b.get("/outside/allow?" + ask.Encode()); code != 400 || !strings.Contains(body, "connector is off") {
		t.Error("asked while off:", code, body)
	}
	if code, body, _ := b.post("/outside", "url", "kb.example.com:8443", "what", "all", "limit", "400"); code != 400 || !strings.Contains(body, "port 443") || !strings.Contains(body, "kb.example.com:8443") {
		t.Error("wrong port:", code, body)
	}
	if code, body, _ := b.post("/outside", "url", "kb.example.com", "what", "some", "share", "acme/webb", "limit", "400"); code != 400 || !strings.Contains(body, "acme/webb") {
		t.Error("misspelt:", code, body)
	}
	if code, body, _ := b.post("/outside", "url", "kb.example.com", "what", "some", "share", "acme/web\r\n\r\n", "limit", "400"); code != 303 {
		t.Fatal("on:", code, body)
	}
	if set, _, _ := out.Settings(ctx); !set.On || set.All || len(set.Share) != 1 || set.Home != "https://home.tail1.ts.net" {
		t.Error(set)
	}
	if code, body, _ := b.get("/outside"); code != 200 || !strings.Contains(body, "It is starting") || !strings.Contains(body, "https://kb.example.com/mcp") {
		t.Error("on:", code, body)
	}

	r, err := c.Get(srv.URL + "/outside/allow?" + ask.Encode())
	if err != nil {
		t.Fatal(err)
	}
	if p := r.Header.Get("Content-Security-Policy"); r.StatusCode != 200 || !strings.Contains(p, "form-action 'self' https://claude.ai;") && !strings.HasSuffix(p, "form-action 'self' https://claude.ai") || !strings.Contains(p, "frame-ancestors 'none'") {
		t.Error("policy:", r.StatusCode, p)
	}
	if code, body, _ := b.get("/outside/allow?" + ask.Encode()); code != 200 || !strings.Contains(body, "read 1 documents") || len(told) > 0 {
		t.Error("ask:", code, body, told)
	}
	answer := func(how, request string) *http.Response {
		r, err := c.PostForm(srv.URL+"/outside/allow", url.Values{"answer": {how}, "request": {request}})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if to := answer("deny", ask.Encode()).Header.Get("Location"); !strings.HasPrefix(to, connector.Callback+"?error=access_denied") {
		t.Error("deny:", to)
	}
	evil := url.Values{}
	for k, v := range ask {
		evil[k] = v
	}
	evil.Set("redirect_uri", "https://evil.example.com/")
	if r := answer("allow", evil.Encode()); r.StatusCode != 400 || r.Header.Get("Location") != "" {
		t.Error("sent elsewhere:", r.StatusCode, r.Header)
	}
	if to := answer("allow", ask.Encode()).Header.Get("Location"); !strings.HasPrefix(to, connector.Callback+"?code=") || !strings.Contains(told, "me@example.com") {
		t.Error("allow:", to, told)
	}
	for _, less := range []string{store.Viewer, store.Editor} {
		role = less
		for _, p := range []string{"/outside", "/outside/allow?" + ask.Encode()} {
			if code, _, _ := b.get(p); code != 403 {
				t.Error(less, p, code)
			}
		}
		if r := answer("allow", ask.Encode()); r.StatusCode != 403 {
			t.Error(less, "allowed Claude:", r.StatusCode)
		}
		if code, _, _ := b.post("/outside", "turn", "off"); code != 403 {
			t.Error(less, "turned it off:", code)
		}
	}
}

func TestConnectionsEndWithTheRole(t *testing.T) {
	ctx, file := context.Background(), filepath.Join(t.TempDir(), "s.db")
	docs, err := store.Open(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	defer docs.Close()
	docs.Put(ctx, "acme/web/areas/a.md", "# A", "me", "note")
	out, err := connector.Open(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if err := out.Save(ctx, connector.Settings{On: true, URL: "kb.example.com", All: true, Limit: 1}); err != nil {
		t.Fatal(err)
	}
	set, _, _ := out.Settings(ctx)
	srv := httptest.NewServer(New(Config{Store: docs, Version: "test", Address: "http://home:1/mcp", Owner: "me@example.com", Refusals: func() []Refusal { return nil },
		User: func(*http.Request) User { return User{"me@example.com", store.Admin} }, Outside: out, Runs: func(context.Context) bool { return true }}))
	defer srv.Close()
	b := browser{t, srv.URL, srv.Client()}
	connect := func(who string) {
		verifier := strings.Repeat("v", 43)
		sum := sha256.Sum256([]byte(verifier))
		to, err := out.Allow(ctx, set, connector.Request{Challenge: base64.RawURLEncoding.EncodeToString(sum[:])}, who)
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(to)
		if _, err := out.Redeem(ctx, u.Query().Get("code"), verifier); err != nil {
			t.Fatal(err)
		}
	}
	left := func(want int) {
		t.Helper()
		if l, err := out.Connections(ctx); err != nil || len(l) != want {
			t.Error(l, err)
		}
	}
	docs.SetMember(ctx, "alice@example.com", store.Admin, "me")
	docs.SetMember(ctx, "bob@example.com", store.Admin, "me")
	connect("me@example.com")
	connect("alice@example.com")
	connect("bob@example.com")
	left(3)
	if code, body, _ := b.post("/people", "id", " Alice@Example.com", "role", store.Admin); code != 200 {
		t.Fatal(code, body)
	}
	left(3)
	b.post("/people", "id", " Alice@Example.com", "role", store.Editor)
	left(2)
	b.post("/people/remove", "id", "bob@example.com")
	left(1)
	b.post("/outside/end", "id", "0")
	left(1)
	b.post("/outside/end", "id", "1")
	left(0)
	connect("me@example.com")
	connect("old@example.com")
	connect("tag:ci (runner)")
	left(3)
	out.End(ctx, 0, "tag:c")
	left(3)
	out.KeepOnly(ctx, []string{"me@example.com", "tag:ci"})
	left(2)
	b.post("/people/remove", "id", "tag:ci")
	left(1)
}
