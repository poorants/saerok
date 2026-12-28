package web

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/poorants/saerok/internal/store"
)

func newStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

type browser struct {
	t    *testing.T
	base string
	c    *http.Client
}

func (b browser) do(r *http.Response, err error) (int, string, string) {
	b.t.Helper()
	if err != nil {
		b.t.Fatal(err)
	}
	defer r.Body.Close()
	body, _ := io.ReadAll(r.Body)
	return r.StatusCode, string(body), r.Request.URL.Path
}
func (b browser) get(p string) (int, string, string) { b.t.Helper(); return b.do(b.c.Get(b.base + p)) }
func (b browser) post(p string, kv ...string) (int, string, string) {
	b.t.Helper()
	f := url.Values{}
	for i := 0; i < len(kv); i += 2 {
		f.Set(kv[i], kv[i+1])
	}
	return b.do(b.c.PostForm(b.base+p, f))
}

func start(t *testing.T, s *store.Store, role string) browser {
	srv := httptest.NewServer(New(Config{Store: s, Version: "test", Address: "http://home:1/mcp", Owner: "me@example.com",
		User: func(*http.Request) User { return User{"me@example.com", role} }, Refusals: func() []Refusal { return nil }}))
	t.Cleanup(srv.Close)
	return browser{t, srv.URL, srv.Client()}
}

func TestWriteAndManage(t *testing.T) {
	ctx, s := context.Background(), newStore(t)
	b := start(t, s, store.Admin)
	want := func(code int, body, where string, wantCode int, parts ...string) {
		t.Helper()
		if code != wantCode {
			t.Fatalf("%s: %d\n%s", where, code, body)
		}
		for _, p := range parts {
			if !strings.Contains(body, p) {
				t.Errorf("%s: no %q in\n%s", where, p, body)
			}
		}
	}
	code, body, at := b.get("/")
	want(code, body, at, 200, "Nothing here yet")

	code, body, at = b.post("/save", "repo", "acme/web", "area", "resources", "name", "결제 한도?", "body", "# 결제 한도\r\n\r\n초당 10건. [[missing-one]]\r\n<script>alert(1)</script>")
	want(code, body, at, 200, "<h1", "초당 10건", `class="wiki missing"`, "written on the web page")
	if strings.Contains(body, "alert(1)</script>") {
		t.Error("a document's script reached the page")
	}
	const p = "acme/web/resources/결제-한도?.md"
	d, err := s.Get(ctx, p)
	if err != nil || strings.Contains(d.Body, "\r") {
		t.Fatal(d, err)
	}
	code, body, at = b.post("/save", "repo", "acme/web", "area", "resources", "name", "결제 한도?", "body", "# other")
	want(code, body, at, 409, "already exists", "# other")

	code, body, at = b.post("/save", "path", p, "base", d.SHA256, "body", "# 결제 한도\n\n초당 20건.", "note", "raised")
	want(code, body, at, 200, "초당 20건", "raised")
	code, body, at = b.post("/save", "path", p, "base", d.SHA256, "body", "# 결제 한도\n\n초당 30건.")
	want(code, body, at, 409, "Someone changed this", "초당 30건", "초당 20건")

	code, body, at = b.get("/search?q=" + url.QueryEscape("한도 초당"))
	want(code, body, at, 200, "<mark>초당</mark>", "%3F.md")
	code, body, at = b.get("/search?q=%3F")
	want(code, body, at, 200, "0 documents")

	revs, _ := s.Revisions(ctx, p, 10)
	code, body, at = b.get("/version/0/" + escapePath(p))
	want(code, body, at, 200, "What changed", "초당 10건", "Version 2 of 2")
	d, _ = s.Get(ctx, p)
	code, body, at = b.post("/restore", "path", p, "base", d.SHA256, "version", "1", "number", "1")
	want(code, body, at, 200, "restored version 1", "초당 10건")
	_ = revs

	code, body, at = b.post("/move", "path", p, "to", "acme/web/archives/limits.md")
	want(code, body, at, 200, "This document is archived")
	code, _, at = b.get(docURL(p))
	if code != 200 || at != "/doc/acme/web/archives/limits.md" {
		t.Error("the old address does not lead on:", code, at)
	}
	code, body, at = b.post("/move", "path", p, "to", "nowhere")
	want(code, body, at, 400, "invalid path")
	code, body, at = b.post("/delete", "path", "acme/web/archives/limits.md")
	if code != 200 {
		t.Error("delete:", code, body)
	}
	if code, body, _ = b.get("/trash"); code != 200 || !strings.Contains(body, "acme/web/archives/limits.md") {
		t.Error("trash:", code, body)
	}
	if code, body, at = b.post("/trash/restore", "id", "1"); code != 200 || at != "/doc/acme/web/archives/limits.md" {
		t.Error("restore:", code, at, body)
	}
	code, body, at = b.post("/erase", "path", "acme/web/archives/limits.md", "confirm", "wrong")
	want(code, body, at, 400, "nothing was erased")
	code, body, at = b.post("/erase", "path", "acme/web/archives/limits.md", "confirm", "limits")
	want(code, body, at, 200, "Nothing here yet")

	code, body, at = b.post("/people", "id", "alice@example.com", "role", "viewer")
	want(code, body, at, 200, "alice@example.com")
	code, body, at = b.post("/people", "id", "nobody", "role", "viewer")
	want(code, body, at, 400, "not a Tailscale account")
	code, body, at = b.post("/people/owners", "owners", "Acme, me")
	want(code, body, at, 200, `value="acme, me"`)
	code, body, at = b.post("/people/owners", "owners", "a/b")
	want(code, body, at, 400, "cannot be the owner")
	code, body, at = b.post("/people/owners", "owners", " ")
	want(code, body, at, 200, `value=""`)
	for _, p := range []string{"/changes", "/check", "/connect", "/new"} {
		code, body, at = b.get(p)
		want(code, body, at, 200)
	}
}

func TestRoles(t *testing.T) {
	s := newStore(t)
	if _, err := s.Put(context.Background(), "a/b/areas/c.md", "# C", "me", "n"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		role                        string
		read, write, erase, members int
	}{
		{store.Viewer, 200, 403, 403, 403},
		{store.Editor, 200, 200, 403, 403},
		{store.Admin, 200, 200, 400, 200},
		{"", 403, 403, 403, 403},
	} {
		b := start(t, s, c.role)
		read, page, _ := b.get("/doc/a/b/areas/c.md")
		write, _, _ := b.post("/preview", "body", "x")
		erase, _, _ := b.post("/erase", "path", "a/b/areas/c.md")
		members, _, _ := b.get("/people")
		if read != c.read || write != c.write || erase != c.erase || members != c.members {
			t.Errorf("%q: read %d write %d erase %d members %d", c.role, read, write, erase, members)
		}
		if strings.Contains(page, "Erase") != (c.role == store.Admin) {
			t.Errorf("%q: the page offers the wrong actions", c.role)
		}
	}
}

func TestLocal(t *testing.T) {
	h, token := Local(New(Config{Store: newStore(t), User: func(*http.Request) User { return User{"me", store.Admin} }}))
	srv := httptest.NewServer(h)
	defer srv.Close()
	visit := func(jar http.CookieJar) browser { return browser{t, srv.URL, &http.Client{Jar: jar}} }
	jar, _ := cookiejar.New(nil)
	mine := visit(jar)
	if code, _, _ := mine.get("/"); code != 403 {
		t.Error("open without the link:", code)
	}
	if code, _, _ := mine.get("/open?token=wrong"); code != 403 {
		t.Error("open with a wrong token:", code)
	}
	if code, body, _ := mine.get("/open?token=" + token); code != 200 || !strings.Contains(body, "refresh") {
		t.Error(code, body)
	}
	if code, body, _ := mine.get("/"); code != 200 || !strings.Contains(body, "Only on this computer") {
		t.Error("the cookie does not work:", code)
	}
	if code, _, _ := visit(nil).get("/open?token=" + token); code != 403 {
		t.Error("the link worked twice:", code)
	}
	for name, change := range map[string]func(*http.Request){
		"another site":   func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") },
		"a rebound name": func(r *http.Request) { r.Host = "evil.example" },
	} {
		r, _ := http.NewRequest("POST", srv.URL+"/erase", nil)
		change(r)
		if code, _, _ := mine.do(mine.c.Do(r)); code != 403 {
			t.Errorf("%s got %d", name, code)
		}
	}
}

func TestRender(t *testing.T) {
	links := []store.Link{{Name: "pool", Path: "a/b/areas/pool.md"}}
	h, toc, err := render("a/b/projects/x.md", "# 제목\n\n## 배포 방법\n\n[[pool|the pool]] [[pool#Size]] `[[code]]` [rel](../areas/pool.md#size) [js](javascript:alert(1)) [web](https://example.com/a.md)\n\n## 배포 방법\n\n| a | b |\n|--|--:|\n| 1 | 2 |\n\n<img src=x onerror=alert(1)>", links)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`href="/doc/a/b/areas/pool.md" class="wiki">the pool</a>`, `/doc/a/b/areas/pool.md#size`, "<code>[[code]]</code>", `id="배포-방법"`, `id="배포-방법-2"`, `href="https://example.com/a.md"`, `align="right"`} {
		if !strings.Contains(string(h), want) {
			t.Errorf("no %s in\n%s", want, h)
		}
	}
	if regexp.MustCompile(`javascript:|onerror|style=`).MatchString(string(h)) {
		t.Errorf("unsafe:\n%s", h)
	}
	if len(toc) != 3 {
		t.Errorf("%+v", toc)
	}
}

func TestDiff(t *testing.T) {
	var got strings.Builder
	for _, l := range diff("a\nb\nc\nd\ne\nf\ng\nh", "a\nb\nc\nd\ne\nF\ng\nh\ni") {
		got.WriteString(l.Op + l.Text + "|")
	}
	if got.String() != "…| c| d| e|-f|+F| g| h|+i|" {
		t.Error(got.String())
	}
}

func TestPictures(t *testing.T) {
	s := newStore(t)
	var b bytes.Buffer
	png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 90, 60)))
	send := func(role string, body io.Reader) (int, string) {
		srv := start(t, s, role)
		code, text, _ := srv.do(srv.c.Post(srv.base+"/image", "application/octet-stream", body))
		return code, text
	}
	if code, _ := send(store.Viewer, bytes.NewReader(b.Bytes())); code != 403 {
		t.Error("a viewer added a picture:", code)
	}
	if code, text := send(store.Editor, strings.NewReader("no")); code != 422 || !strings.Contains(text, "PNG") {
		t.Error(code, text)
	}
	code, line := send(store.Editor, bytes.NewReader(b.Bytes()))
	id := regexp.MustCompile(`image:([0-9a-f]{12})`).FindStringSubmatch(line)
	if code != 200 || id == nil {
		t.Fatal(code, line)
	}
	if _, err := s.Put(context.Background(), "a/b/areas/c.md", "# C\n"+strings.Replace(line, store.ImageHint, "A quiet page", 1), "me", "n"); err != nil {
		t.Fatal(err)
	}
	me := start(t, s, store.Viewer)
	if _, body, _ := me.get("/doc/a/b/areas/c.md"); !strings.Contains(body, `<img src="/image/`+id[1]+`" alt="A quiet page"`) {
		t.Error(body)
	}
	if code, body, _ := me.get("/image/" + id[1]); code != 200 || !strings.HasPrefix(body, "\xff\xd8") {
		t.Error(code)
	}
	if code, _, _ := me.get("/image/000000000000"); code != 404 {
		t.Error(code)
	}
	if _, body, _ := me.get("/check"); !strings.Contains(body, "Pictures <small>1") {
		t.Error("the picture is not counted")
	}
}

func TestNewerRelease(t *testing.T) {
	s, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for role, want := range map[string]bool{store.Admin: true, store.Viewer: false} {
		for command, text := range map[string]string{"saerok update": "<code>saerok update</code>", "": "It did not work on this server"} {
			h := New(Config{Store: s, Version: "v1.0.0", Address: "x", User: func(*http.Request) User { return User{Name: "a", Role: role} },
				Update: func() (string, string) { return "v1.1.0", command }})
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
			if strings.Contains(w.Body.String(), text) != want {
				t.Errorf("%s, %q: %s", role, command, w.Body)
			}
		}
	}
}
