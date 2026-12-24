package mcpserver

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/poorants/saerok/internal/store"
)

func TestTools(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a, b := mcp.NewInMemoryTransports()
	if _, err := New(s, "test").For("me", true).Connect(ctx, a, nil); err != nil {
		t.Fatal(err)
	}
	c, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0"}, nil).Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	call := func(name string, args map[string]any) (string, bool) {
		t.Helper()
		r, err := c.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatal(name, err)
		}
		return r.Content[0].(*mcp.TextContent).Text, r.IsError
	}
	const p = "acme/web/resources/pool.md"
	steps := []struct {
		tool, want string
		args       map[string]any
		fails      bool
	}{
		{"brain_put", "invalid path", map[string]any{"path": "x.md", "body": "# x", "note": "n"}, true},
		{"brain_put", "created", map[string]any{"path": p, "body": "# Pool\nKeep 10 connections.", "note": "n"}, false},
		{"brain_search", p, map[string]any{"query": "how many connections do we keep"}, false},
		{"brain_patch", "updated", map[string]any{"path": p, "note": "n", "edits": []any{map[string]any{"anchor": "10", "expect": "10", "body": "20"}}}, false},
		{"brain_get", "Keep 20", map[string]any{"path": p}, false},
		{"brain_get", "Keep 10", map[string]any{"path": p, "revision": 1}, false},
		{"brain_feedback", "recorded", map[string]any{"paths": []any{p}}, false},
		{"brain_feedback", "already", map[string]any{"paths": []any{p}, "question": "how many connections do we keep"}, false},
		{"brain_feedback", "useful or noise", map[string]any{"paths": []any{p}, "kind": "opened"}, true},
		{"brain_move", "moved", map[string]any{"path": p, "to": "acme/web/archives/pool.md"}, false},
		{"brain_revisions", `"author": "me"`, map[string]any{"path": p}, false},
		{"brain_integrity", `"documents": 1`, map[string]any{"limit": 1}, false},
	}
	for _, st := range steps {
		if got, failed := call(st.tool, st.args); failed != st.fails || !strings.Contains(got, st.want) {
			t.Errorf("%s: failed=%v, got %s", st.tool, failed, got)
		}
	}
}

func TestShorten(t *testing.T) {
	links := []store.BrokenLink{{From: "a"}, {From: "b"}, {From: "c"}}
	b, _ := json.Marshal(shorten(store.Integrity{BrokenLinks: links, Orphans: []string{"x", "y", "z"}}, 2))
	var got struct {
		Broken  []any    `json:"broken_links"`
		Orphans []string `json:"orphans"`
		Count   int      `json:"orphan_count"`
	}
	if err := json.Unmarshal(b, &got); err != nil || len(got.Broken) != 3 || len(got.Orphans) != 2 || got.Count != 3 {
		t.Errorf("%v: %s", err, b)
	}
}
