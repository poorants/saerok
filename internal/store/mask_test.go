package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// The samples are put together here, so that no scanner takes them for real.
func TestMask(t *testing.T) {
	long := strings.Repeat("aB3", 14)
	for name, c := range map[string]struct{ text, secret string }{
		"github":            {"use " + "ghp_" + long + " here", "ghp_" + long},
		"cut short":         {"use " + "ghp_" + long[:10], long[:10]},
		"anthropic":         {"key: `" + "sk-ant-" + long + "`", long},
		"google":            {"AIza" + long, long},
		"jwt":               {"eyJ" + long + ".eyJ" + long + "." + long, long},
		"telegram":          {"bot 123456789:" + long, long},
		"stripe":            {"sk_live_" + long, long},
		"private key":       {"-----BEGIN OPENSSH PRIVATE KEY-----\nabc" + long + "\nxyz\n-----END OPENSSH PRIVATE KEY-----", "xyz"},
		"an open one":       {"-----BEGIN PRIVATE KEY-----\nabc" + long + "\nxyz", "xyz"},
		"inside one":        {"text\n" + strings.Repeat("aB3d", 16) + "\nmore", "aB3daB3d"},
		"in an address":     {"postgres://me:hunter2@db/x", "hunter2"},
		"in a query":        {"https://x.example/a?key=abcdef&b=1", "abcdef"},
		"named":             {"password: Tr0ub4dor", "Tr0ub4dor"},
		"named in a config": {`"DB_PASSWORD": "Tr0ub4dor&3"`, "Tr0ub4dor"},
		"named in Korean":   {"비밀번호는 `Tr0ub4dor` 이다", "Tr0ub4dor"},
		"in a table":        {"| 토큰 | Tr0ub4dor99 |", "Tr0ub4dor99"},
		"a header":          {"token: Bearer Tr0ub4dor99", "Tr0ub4dor99"},
	} {
		if got := mask(c.text); strings.Contains(got, c.secret) || !strings.Contains(got, Masked) {
			t.Errorf("%s: %q", name, got)
		}
	}
	for _, s := range []string{
		"The password is in the vault, item `web 2`.",
		"token: see docs/tokens-2026.md", "passwords stay out", "password: /etc/app/key1", "token lifetime: 15 minutes",
		"비밀번호는 볼트워든 항목에 있다", "secret: 2026-12-27", "a hash 748c5b16dfe18c9dc56be84ffc6fa021711172f2e9bf790ff95a2b4c97ab83a6 here",
		"https://example.com/a?page=2", "ssh://git@github.com/a/b",
		"it was not re-measured or re-uploading; npm_config_registry; re.finditer(x)",
	} {
		if got := mask(s); got != s {
			t.Errorf("changed %q to %q", s, got)
		}
	}
}

func TestSharedStoreHidesSecrets(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "s.db")
	s, err := Open(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	secret := "ghp_" + strings.Repeat("aB3", 12)
	body := "# Zebra " + secret + "\nzebra\n\n## Zebra " + secret + "\nThe zebra is fed with " + secret + " each day.\n"
	if _, err := s.Put(ctx, "acme/web/areas/a.md", body, "me", "n"); err != nil {
		t.Fatal(err)
	}
	out, err := OpenShared(ctx, file, Scope{All: true})
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	d, err := out.Get(ctx, "acme/web/areas/a.md")
	if err != nil || strings.Contains(d.Title+d.Body, "aB3") || !strings.Contains(d.Body, "each day") {
		t.Error("get:", d.Title, d.Body, err)
	}
	for tier := 1; tier <= 3; tier++ {
		res, err := out.Search(ctx, Query{Text: "zebra fed", Tier: tier})
		if err != nil || len(res.Hits) == 0 {
			t.Fatal(res, err)
		}
		for _, h := range res.Hits {
			if strings.Contains(h.Title+h.HeadingPath+h.Text, "aB3") {
				t.Error("tier", tier, h)
			}
		}
	}
	if d, _ := s.Get(ctx, "acme/web/areas/a.md"); !strings.Contains(d.Body, secret) {
		t.Error("the server itself must not hide anything")
	}
}
