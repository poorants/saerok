package store

import (
	"context"
	"errors"
	"image/color"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDeleteAndUndelete(t *testing.T) {
	ctx, s := context.Background(), fresh(t)
	pic, err := s.AddImage(ctx, picture(t, 40, 30, color.White), "me")
	if err != nil {
		t.Fatal(err)
	}
	const p = "acme/web/areas/zebra.md"
	put(t, s, p, "# Zebra\nold stripes\n\n![stripes](image:"+pic.ID+")")
	put(t, s, p, "# Zebra\nnew stripes")
	put(t, s, "acme/web/areas/a.md", "# A\nSee [[zebra]].")
	put(t, s, "acme/web/areas/b.md", "# B\nShows it too.\n\n![stripes](image:"+pic.ID+")")
	if _, err := s.Move(ctx, p, "acme/web/resources/zebra.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Vote(ctx, []string{p}, Useful, "which stripes", "me", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Delete(ctx, p, "me", " "); err == nil {
		t.Error("deleted without a reason")
	}
	r, err := s.Delete(ctx, p, "me", "doubled") // by its former path
	if err != nil || r.Status != "deleted" || r.Path != "acme/web/resources/zebra.md" || len(r.BrokenLinks) != 1 || r.BrokenLinks[0].From != "acme/web/areas/a.md" {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := s.Get(ctx, p); !errors.Is(err, ErrNotFound) {
		t.Error("still there:", err)
	}
	if res, err := s.Search(ctx, Query{Text: "stripes", Tier: 3}); err != nil || strings.Contains(strings.Join(paths(res), " "), "zebra") {
		t.Error("still found:", paths(res), err)
	}
	if i, err := s.Integrity(ctx); err != nil || len(i.BrokenLinks) != 1 {
		t.Error(i, err)
	}
	if err := s.Erase(ctx, "acme/web/areas/b.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ImageData(ctx, pic.ID); err != nil {
		t.Error("the picture of a document in the trash is gone:", err)
	}
	bin, err := s.Trash(ctx)
	if err != nil || len(bin) != 1 || bin[0].Note != "doubled" || bin[0].Title != "Zebra" {
		t.Fatal(bin, err)
	}

	put(t, s, "acme/web/resources/zebra.md", "# Another")
	if _, err := s.Undelete(ctx, bin[0].ID); !errors.Is(err, ErrConflict) {
		t.Error("came back over another document:", err)
	}
	if _, err := s.Move(ctx, "acme/web/resources/zebra.md", "acme/web/resources/other.md"); err != nil {
		t.Fatal(err)
	}
	if err := s.Erase(ctx, "acme/web/resources/other.md"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Undelete(ctx, bin[0].ID); err != nil || got != "acme/web/resources/zebra.md" {
		t.Fatal(got, err)
	}
	d, err := s.Get(ctx, p)
	if err != nil || !strings.Contains(d.Body, "new stripes") || len(d.Revisions) != 2 || len(d.Backlinks) != 1 {
		t.Errorf("%+v %v", d, err)
	}
	if v, err := s.Vote(ctx, []string{p}, Useful, "which stripes", "me", ""); err != nil || v[0].Status != "already" {
		t.Error("its votes are gone:", v, err)
	}
	if _, err := s.Undelete(ctx, bin[0].ID); !errors.Is(err, ErrNotFound) {
		t.Error("twice:", err)
	}

	s.Delete(ctx, p, "me", "again")
	s.now = func() time.Time { return time.Now().AddDate(0, 0, TrashDays+1) }
	s.Delete(ctx, "acme/web/areas/a.md", "me", "later")
	if bin, _ := s.Trash(ctx); len(bin) != 1 || bin[0].Title != "A" {
		t.Error("kept too long:", bin)
	}
	bin, _ = s.Trash(ctx)
	if err := s.EraseTrash(ctx, bin[0].ID); err != nil {
		t.Error(err)
	}
	if err := s.EraseTrash(ctx, bin[0].ID); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
}

func paths(r Result) []string {
	var out []string
	for _, h := range r.Hits {
		out = append(out, h.Path)
	}
	return out
}

func TestDoor(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "s.db")
	s, err := Open(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const open, hidden = "acme/web/areas/open.md", "acme/web/areas/private/salary.md"
	put(t, s, open, "# Open\nMonday\n\n## Login\npassword: Tr0ub4dor\n\n## End\nlast")
	put(t, s, hidden, "# Salary\nten. [[open]]")
	put(t, s, "acme/hr/areas/x.md", "# X")
	if _, err := s.Move(ctx, "acme/hr/areas/x.md", "acme/hr/areas/y.md"); err != nil {
		t.Fatal(err)
	}
	put(t, s, "acme/web/areas/was.md", "# Was")
	if _, err := s.Move(ctx, "acme/web/areas/was.md", "acme/hr/areas/was.md"); err != nil {
		t.Fatal(err)
	}
	c := Scope{Share: []string{"acme/web"}, Hide: []string{"acme/web/areas/private"}}
	seen, err := OpenShared(ctx, file, c)
	if err != nil {
		t.Fatal(err)
	}
	defer seen.Close()
	d, err := OpenDoor(ctx, file, c, seen)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	no := func(name string, _ any, err error) {
		t.Helper()
		if err == nil {
			t.Error("went through:", name)
		} else if strings.Contains(err.Error(), "Tr0ub") || strings.Contains(err.Error(), "acme/hr") {
			t.Error(name, "tells what is hidden:", err)
		}
	}
	text := func(x string) *string { return &x }
	try := func(name string, e ...Edit) {
		t.Helper()
		r, err := d.Patch(ctx, open, "", e, "me", "n")
		no(name, r, err)
	}
	try("a section with a secret", Edit{Section: "Login", Body: "## Login\nnothing"})
	try("the marker for the secret", Edit{Section: "Login", Body: "## Login\npassword: " + Masked})
	try("a guess at the secret", Edit{Anchor: "Tr0ub4dor", Body: "x"})
	try("a guess at its start", Edit{Anchor: "password: T", Body: "x"})
	try("another expectation", Edit{Section: "Login", Expect: text("x"), Body: "x"})
	try("the marker elsewhere", Edit{Anchor: "Monday", Body: Masked})
	for _, p := range []string{hidden, "acme/web/areas/private/new.md", "acme/hr/areas/new.md", "acme/hr/areas/y.md", "acme/hr/areas/x.md", "acme/web/areas/was.md", "acme/website/areas/a.md"} {
		r, err := d.Put(ctx, p, "# P", "me", "n")
		no("put "+p, r, err)
		r, err = d.Move(ctx, open, p)
		no("move to "+p, r, err)
		r, err = d.Move(ctx, p, "acme/web/areas/mine.md")
		no("move from "+p, r, err)
		r, err = d.Delete(ctx, p, "me", "n")
		no("delete "+p, r, err)
		_, err = d.Revisions(ctx, p, 9)
		no("versions of "+p, nil, err)
		if v, err := d.Vote(ctx, []string{p}, Useful, "q", "me", ""); err != nil || v[0].Status != "no such document" {
			t.Error("vote on", p, v, err)
		}
	}
	r, err := d.Put(ctx, open, "# Open\nall new", "me", "n")
	no("the whole text over a secret", r, err)

	if r, err := d.Patch(ctx, open, "", []Edit{{Anchor: "Monday", Expect: text("Monday"), Body: "Tuesday"}, {Section: "End", Body: "## End\nfirst"}}, "me", "n"); err != nil || r.SHA256 != "" {
		t.Error(r, err)
	}
	if now, _ := s.Get(ctx, open); now.Body != "# Open\nTuesday\n\n## Login\npassword: Tr0ub4dor\n\n## End\nfirst" {
		t.Errorf("%q", now.Body)
	}
	list, err := d.Revisions(ctx, open, 9)
	if err != nil || len(list) != 2 || list[0].Author != "" {
		t.Error(list, err)
	}
	if b, err := d.RevisionBody(ctx, open, list[1].ID); err != nil || !strings.Contains(b, "Monday") || strings.Contains(b, "Tr0ub") {
		t.Error(b, err)
	}
	if r, err := d.Put(ctx, "acme/web/areas/new.md", "# New", "me", "n"); err != nil || r.Status != "created" {
		t.Error(r, err)
	}
	if r, err := d.Move(ctx, "acme/web/areas/new.md", "acme/web/archives/new.md"); err != nil || r.Status != "moved" {
		t.Error(r, err)
	}
	if r, err := d.Delete(ctx, open, "me", "n"); err != nil || r.Status != "deleted" || len(r.BrokenLinks) != 0 || r.Warning != "" {
		t.Error("the hidden link was told:", r, err)
	}
}
