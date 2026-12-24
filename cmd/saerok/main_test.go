package main

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/poorants/saerok/internal/store"
)

// Moving to another device is an export and an import: pictures come along.
func TestPicturesTravel(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	open := func(name string) *store.Store {
		s, err := store.Open(ctx, filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	var b bytes.Buffer
	png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 900, 600)))
	const p = "acme/web/resources/look.md"
	os.MkdirAll(filepath.Join(dir, "in", filepath.Dir(p)), 0o700)
	os.WriteFile(filepath.Join(dir, "in", filepath.Dir(p), "my shot.png"), b.Bytes(), 0o600)
	os.WriteFile(filepath.Join(dir, "in", p), []byte("# Look\n![Quiet page](my%20shot.png)\n![](my%20shot.png)\n![Not here](x.png)\n"), 0o600)
	kept := regexp.MustCompile(`!\[Quiet page\]\(image:[0-9a-f]{12}\)\n!\[\]\(my%20shot.png\)\n!\[Not here\]\(x.png\)`)
	from := filepath.Join(dir, "in")
	for i, name := range []string{"one.db", "two.db"} {
		s := open(name)
		if err := importTree(ctx, s, from, ""); err != nil {
			t.Fatal(err)
		}
		d, err := s.Get(ctx, p)
		if err != nil || !kept.MatchString(d.Body) {
			t.Fatalf("%s: %q %v", name, d.Body, err)
		}
		if i == 0 {
			from = filepath.Join(dir, "out")
			if err := exportTree(ctx, s, from); err != nil {
				t.Fatal(err)
			}
			out, _ := os.ReadFile(filepath.Join(from, p))
			if !strings.Contains(string(out), "](../../../images/") {
				t.Errorf("%s", out)
			}
		}
	}
}
