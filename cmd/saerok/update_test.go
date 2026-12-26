package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/poorants/saerok/internal/store"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"v0.10.0", "v0.9.9", true}, {"v1.0.0", "v0.9.9", true}, {"v0.5.1", "v0.5.0", true}, {"v0.5.0", "v0.5.0", false},
		{"v0.4.9", "v0.5.0", false}, {"v0.6.0-rc1", "v0.5.0", false}, {"", "v0.5.0", false}, {"v0.6.0", "dev", false}} {
		if newer(c.a, c.b) != c.want {
			t.Error(c.a, "after", c.b, !c.want)
		}
	}
}

// What install wrote, and what a person may have written, has to be read back.
func TestWhatAServiceRuns(t *testing.T) {
	s := server{program: "/opt/my apps/100%/a&b", db: "/home/a&b/50% off/s.db", log: "/l", port: 7300}
	for name, d := range map[string]string{"unit": unit(s, false), "plist": plist(s, "/l"), "task": task(s, "x")} {
		if got := databaseIn(d); got != s.db {
			t.Errorf("%s: database %q", name, got)
		}
		if !runs(d, "", s.program) || runs(d, "/other/saerok") {
			t.Errorf("%s: the program is not recognized", name)
		}
	}
	hand := "[Service]\nEnvironment=SAEROK_DB=/srv/s.db HOME=/srv\nExecStart=/opt/bin/saerok serve\n"
	if databaseIn(hand) != "/srv/s.db" || !runs(hand, "/opt/bin/saerok") {
		t.Error("one written by hand is not understood")
	}
	if managed("/opt/homebrew/Cellar/saerok/0.5.0/bin/saerok") == "" || managed(`/home/me/.local/bin/saerok`) != "" {
		t.Error("package managers")
	}
}

type published struct {
	mu     sync.Mutex
	latest string
	files  map[string][]byte
}

// put publishes a file, or takes it away with nil.
func (p *published) put(name string, b []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.files[name] = b
}

func (p *published) add(t *testing.T, key ed25519.PrivateKey, v string, program []byte) {
	t.Helper()
	var b bytes.Buffer
	name := fmt.Sprintf("saerok_%s_%s_%s.tar.gz", v, runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		name = strings.TrimSuffix(name, ".tar.gz") + ".zip"
		z := zip.NewWriter(&b)
		w, _ := z.Create("saerok.exe")
		w.Write(program)
		z.Close()
	} else {
		g := gzip.NewWriter(&b)
		w := tar.NewWriter(g)
		w.WriteHeader(&tar.Header{Name: "saerok", Mode: 0o755, Size: int64(len(program))})
		w.Write(program)
		w.Close()
		g.Close()
	}
	sums := []byte(fmt.Sprintf("%x  %s\n", sha256.Sum256(b.Bytes()), name))
	at := "/download/" + v + "/"
	p.put(at+name, b.Bytes())
	p.put(at+"SHA256SUMS", sums)
	p.put(at+"SHA256SUMS.sig", ed25519.Sign(key, sums))
	p.mu.Lock()
	defer p.mu.Unlock()
	p.latest = v
}

func (p *published) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if r.URL.Path == "/latest" {
		http.Redirect(w, r, "/tag/"+p.latest, http.StatusFound)
		return
	}
	if b := p.files[r.URL.Path]; b != nil {
		w.Write(b)
	} else if !strings.HasPrefix(r.URL.Path, "/tag/") {
		http.NotFound(w, r)
	}
}

// The real program updates itself from a made-up release page: to one that
// works, and back again from one that does not.
func TestUpdate(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the program")
	}
	pub, key, _ := ed25519.GenerateKey(nil)
	p := &published{files: map[string][]byte{}}
	srv := httptest.NewServer(p)
	defer srv.Close()
	dir := t.TempDir()
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	build := func(v, from string) []byte {
		t.Helper()
		out := filepath.Join(dir, "build"+exe)
		flags := fmt.Sprintf("-X main.version=%s -X main.releases=%s -X main.signer=%s", v, srv.URL, base64.StdEncoding.EncodeToString(pub))
		if b, err := exec.Command("go", "build", "-ldflags", flags, "-o", out, from).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, b)
		}
		b, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	program := filepath.Join(dir, "in stall", "saerok"+exe)
	db := filepath.Join(dir, "data", "saerok.db")
	os.MkdirAll(filepath.Dir(program), 0o755)
	if err := os.WriteFile(program, build("v1.0.0", "."), 0o755); err != nil {
		t.Fatal(err)
	}
	say := func(args ...string) (string, error) {
		c := exec.Command(program, args...)
		// A home of its own, so that no service of this computer is found.
		c.Env = append(os.Environ(), "SAEROK_DB="+db, "HOME="+dir, "XDG_CONFIG_HOME="+dir, "XDG_DATA_HOME="+dir)
		b, err := c.CombinedOutput()
		return string(b), err
	}
	is := func(v string) {
		t.Helper()
		if out, _ := say("version"); strings.TrimSpace(out) != "saerok "+v {
			t.Fatalf("this is %s, not %s", out, v)
		}
		left, _ := filepath.Glob(filepath.Join(filepath.Dir(program), "saerok-new-*"))
		if len(left) > 0 {
			t.Error("left behind:", left)
		}
	}
	s, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put(context.Background(), "acme/shop/areas/deploy.md", "# Deploy\n\nOn Tuesdays.", "me", "new"); err != nil {
		t.Fatal(err)
	}
	s.Close()

	good := build("v1.1.0", ".")
	p.add(t, key, "v1.1.0", good)
	if out, err := say("update", "--check"); err != nil || !strings.Contains(out, "v1.1.0 is out") {
		t.Fatal(out, err)
	}
	refused := func(why string) {
		t.Helper()
		if out, err := say("update"); err == nil || !strings.Contains(out, why) {
			t.Fatalf("want %q: %s", why, out)
		}
		is("v1.0.0")
	}
	sig := p.files["/download/v1.1.0/SHA256SUMS.sig"]
	p.put("/download/v1.1.0/SHA256SUMS.sig", nil)
	refused("not signed yet")
	_, other, _ := ed25519.GenerateKey(nil)
	p.put("/download/v1.1.0/SHA256SUMS.sig", ed25519.Sign(other, p.files["/download/v1.1.0/SHA256SUMS"]))
	refused("signature of release v1.1.0 is wrong")
	p.put("/download/v1.1.0/SHA256SUMS.sig", sig)
	for name, b := range p.files {
		if strings.Contains(name, "saerok_") {
			p.put(name, append([]byte{'x'}, b...))
			refused("checksum")
			p.put(name, b)
		}
	}
	if out, err := say("update"); err != nil || !strings.Contains(out, "Updated saerok v1.0.0 to v1.1.0") {
		t.Fatal(out, err)
	}
	is("v1.1.0")
	if out, err := say("update"); err != nil || !strings.Contains(out, "newest") {
		t.Fatal(out, err)
	}

	bad := filepath.Join(dir, "bad", "main.go")
	os.MkdirAll(filepath.Dir(bad), 0o755)
	os.WriteFile(bad, []byte(`package main
import ("fmt"; "os")
var version, releases, signer string
func main() {
	if os.Args[1] == "version" { fmt.Println("saerok", version); return }
	fmt.Println("the database is not to my taste"); os.Exit(1)
}`), 0o600)
	p.add(t, key, "v1.2.0", build("v1.2.0", bad))
	if out, err := say("update"); err == nil || !strings.Contains(out, "v1.1.0 is back in place") || !strings.Contains(out, "not to my taste") {
		t.Fatal(out, err)
	}
	is("v1.1.0")
	if out, err := say("update", "--nightly"); err != nil || !strings.Contains(out, "did not work here before") {
		t.Fatal(out, err)
	}
	if out, err := say("search", "when do we deploy"); err != nil || !strings.Contains(out, "Tuesdays") {
		t.Fatal(out, err)
	}
	p.add(t, key, "v1.3.0", build("v1.3.0", "."))
	if out, err := say("update", "--nightly"); err != nil {
		t.Fatal(out, err)
	}
	is("v1.3.0")
	if triedInVain(db) != "" {
		t.Error("the failure is still remembered")
	}
}
