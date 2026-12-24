package tailnet

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func fake(_ context.Context, args ...string) ([]byte, error) {
	if args[0] == "status" {
		return []byte(`{"BackendState":"Running","Self":{"DNSName":"home.tail1.ts.net.","TailscaleIPs":["100.64.0.1","fd7a::1"]}}`), nil
	}
	who := map[string][3]string{
		"100.64.0.1": {"self", "Me@example.com", "null"},
		"100.64.0.2": {"laptop", "me@example.com", "null"},
		"100.64.0.3": {"other", "you@example.com", "null"},
		"100.64.0.4": {"ci", "me@example.com", `["tag:ci"]`},
	}
	w, ok := who[args[2]]
	if !ok {
		return nil, errors.New("peer not found")
	}
	return fmt.Appendf(nil, `{"Node":{"StableID":%q,"Name":"%s.tail1.ts.net.","Tags":%s},"UserProfile":{"LoginName":%q}}`, w[0], w[0], w[2], w[1]), nil
}

func TestGuard(t *testing.T) {
	n, err := self(context.Background(), fake)
	if err != nil {
		t.Fatal(err)
	}
	if n.Owner != "me@example.com" || n.Name != "home.tail1.ts.net" {
		t.Fatalf("%+v", n)
	}
	h := n.Guard(func(w http.ResponseWriter, r *http.Request, c Caller) { fmt.Fprint(w, c.Device, c.Names()) })
	for _, c := range []struct {
		name, from, host, origin string
		want                     string // empty for a refusal
	}{
		{"own laptop", "100.64.0.2:5", "home:7236", "", "laptop[me@example.com]"},
		{"own laptop, address", "100.64.0.2:5", "100.64.0.1:7236", "", "laptop[me@example.com]"},
		{"own laptop, mapped address", "[::ffff:100.64.0.2]:5", "HOME.tail1.ts.net:7236", "", "laptop[me@example.com]"},
		{"another account", "100.64.0.3:5", "home:7236", "", "other[you@example.com]"},
		{"tagged device", "100.64.0.4:5", "home:7236", "", "ci[tag:ci]"},
		{"the server itself", "100.64.0.1:5", "home:7236", "", ""},
		{"unknown device", "192.0.2.1:5", "home:7236", "", ""},
		{"web page", "100.64.0.2:5", "home:7236", "https://evil.example", ""},
		{"rebound name", "100.64.0.2:5", "evil.example:7236", "", ""},
	} {
		r := httptest.NewRequest("POST", "http://"+c.host+"/mcp", nil)
		r.RemoteAddr = c.from
		// A header cannot claim an identity.
		r.Header.Set("Tailscale-User-Login", "me@example.com")
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if (w.Code == 200) != (c.want != "") || (c.want != "" && w.Body.String() != c.want) {
			t.Errorf("%s: %d %s", c.name, w.Code, w.Body)
		}
	}
}
