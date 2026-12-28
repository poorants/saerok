package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/poorants/saerok/internal/store"
	"github.com/poorants/saerok/internal/tailnet"
)

func TestServerAddress(t *testing.T) {
	for in, want := range map[string]string{
		"":                              "",
		"  ":                            "",
		"${user_config.server}":         "",
		" Local ":                       "",
		"local.tail1234.ts.net":         "http://local.tail1234.ts.net:7236/mcp",
		"home.tail1234.ts.net":          "http://home.tail1234.ts.net:7236/mcp",
		" home:8000/ ":                  "http://home:8000/mcp",
		"http://home:7236/mcp":          "http://home:7236/mcp",
		"https://home.tail1234.ts.net/": "https://home.tail1234.ts.net/mcp",
	} {
		if got, err := serverAddress(in); got != want || err != nil {
			t.Errorf("%q: %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"ftp://home", "http://", "my server"} {
		if got, err := serverAddress(in); err == nil {
			t.Errorf("%q was taken as %q", in, got)
		}
	}
}

// Two apps that can only start a program share the documents of one server.
func TestRemoteSharesOneServer(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h := shared(s, nil, "me@example.com", "http://home:7236", &notice{})
	who := "me@example.com"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h(w, r, tailnet.Caller{ID: "1", Device: "laptop", Login: who})
	}))
	defer srv.Close()

	connect := func() (*mcp.ClientSession, error) {
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		go func() {
			remote(ctx, srv.URL+"/mcp", inR, outW)
			outW.Close()
		}()
		c, err := mcp.NewClient(&mcp.Implementation{Name: "app", Version: "1"}, nil).Connect(ctx, &mcp.IOTransport{Reader: outR, Writer: inW}, nil)
		if err == nil {
			t.Cleanup(func() { c.Close() })
		}
		return c, err
	}
	call := func(c *mcp.ClientSession, tool string, args map[string]any) string {
		t.Helper()
		r, err := c.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return r.Content[0].(*mcp.TextContent).Text
	}
	one, err := connect()
	if err != nil {
		t.Fatal(err)
	}
	two, err := connect()
	if err != nil {
		t.Fatal(err)
	}
	if one.InitializeResult().Instructions == "" {
		t.Error("the server's instructions did not come through")
	}
	call(one, "brain_put", map[string]any{"path": "acme/shared/resources/deploy.md", "body": "# 배포일\n\nWe deploy on Tuesdays.", "note": "decided"})
	if got := call(two, "brain_search", map[string]any{"query": "when do we deploy?"}); !strings.Contains(got, "Tuesdays") {
		t.Errorf("the other app does not find it: %s", got)
	}

	who = "stranger@example.com"
	if _, err := connect(); err == nil || !strings.Contains(err.Error(), "This Saerok belongs to me@example.com") {
		t.Errorf("a stranger is not told why: %v", err)
	}
	srv.Close()
	if _, err := two.CallTool(ctx, &mcp.CallToolParams{Name: "brain_search", Arguments: map[string]any{"query": "x"}}); err == nil || !strings.Contains(err.Error(), "is Tailscale connected") {
		t.Errorf("a server that is gone: %v", err)
	}
}
