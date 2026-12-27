package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/poorants/saerok/internal/store"
	"github.com/poorants/saerok/internal/tailnet"
)

func TestAlive(t *testing.T) {
	h := alive(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusForbidden) }))
	for path, want := range map[string]int{"/healthz": 200, "/": 403, "/healthz/x": 403} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != want {
			t.Error(path, w.Code)
		}
	}
}

func TestWhoMayUseASharedServer(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h := shared(s, nil, "me@example.com", "http://home:7236", &notice{})
	ask := func(c tailnet.Caller, method, path, body string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		w := httptest.NewRecorder()
		h(w, r, c)
		return w.Code, w.Body.String()
	}
	const tools = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	me := tailnet.Caller{ID: "1", Device: "laptop", Login: "me@example.com"}
	alice := tailnet.Caller{ID: "2", Device: "phone", Login: "alice@example.com"}
	ci := tailnet.Caller{ID: "3", Device: "runner", Tags: []string{"tag:other", "tag:ci"}}

	for _, c := range []tailnet.Caller{alice, ci} {
		for _, p := range []string{"/", "/mcp"} {
			if code, _ := ask(c, "POST", p, tools); code != http.StatusForbidden {
				t.Errorf("%s reached %s: %d", c.Device, p, code)
			}
		}
	}
	if code, body := ask(me, "GET", "/people", ""); code != 200 || !strings.Contains(body, "alice@example.com") || !strings.Contains(body, "laptop") {
		t.Errorf("the owner does not see who was refused, or their own device: %d %s", code, body)
	}
	s.SetMember(ctx, "alice@example.com", store.Viewer, "me")
	s.SetMember(ctx, "tag:ci", store.Editor, "me")
	if code, body := ask(alice, "POST", "/mcp", tools); code != 200 || !strings.Contains(body, "brain_search") || strings.Contains(body, "brain_put") {
		t.Errorf("a viewer's tools: %d %s", code, body)
	}
	if code, body := ask(ci, "POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"brain_put","arguments":{"path":"a/b/areas/c.md","body":"# C","note":"n"}}}`); code != 200 || !strings.Contains(body, "created") {
		t.Errorf("an editor's write: %d %s", code, body)
	}
	if d, err := s.Get(ctx, "a/b/areas/c.md"); err != nil || d.Author != "tag:ci (runner)" {
		t.Errorf("%q %v", d.Author, err)
	}
	s.RemoveMember(ctx, "alice@example.com")
	if code, _ := ask(alice, "GET", "/", ""); code != http.StatusForbidden {
		t.Error("removed, but still let in:", code)
	}
}
