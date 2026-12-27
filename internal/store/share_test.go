package store

import (
	"context"
	"errors"
	"image/color"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSharedStoreShowsOnlyItsScope(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "s.db")
	s, err := Open(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	open, err := s.AddImage(ctx, picture(t, 40, 30, color.White), "me")
	if err != nil {
		t.Fatal(err)
	}
	secret, err := s.AddImage(ctx, picture(t, 60, 30, color.Black), "me")
	if err != nil {
		t.Fatal(err)
	}
	put(t, s, "acme/web/areas/deploy.md", "# Deploy\nThe zebra ships on Monday. See [[salary]] and [[limits]].\n\n![a horn](image:"+open.ID+")")
	put(t, s, "acme/web/resources/limits.md", "# Limits\nTen zebra calls.")
	put(t, s, "acme/web/areas/private/salary.md", "# Salary\nThe zebra earns. [[deploy]]\n\n![a payslip](image:"+secret.ID+")")
	put(t, s, "acme/website/areas/other.md", "# Other\nA zebra of a repo whose name begins the same. [[limits]]")
	put(t, s, "o'neil/web/areas/quote.md", "# Quote\nAnother zebra.")
	put(t, s, "acme/web/resources/limits.md", "# Limits\nTwenty zebra calls.") // leaves an earlier version
	if _, err := s.Vote(ctx, []string{"acme/web/areas/private/salary.md"}, Useful, "what does the zebra earn", "me", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Move(ctx, "acme/website/areas/other.md", "acme/website/areas/moved.md"); err != nil {
		t.Fatal(err)
	}
	s.SetMember(ctx, "alice@example.com", Viewer, "me")

	r, err := OpenShared(ctx, file, Scope{Share: []string{"acme/web/", "o'neil"}, Hide: []string{"acme/web/areas/private"}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	want := []string{"acme/web/areas/deploy.md", "acme/web/resources/limits.md", "o'neil/web/areas/quote.md"}
	check := func(when string) {
		t.Helper()
		var all []string
		if err := r.Each(ctx, func(p, _ string) error { all = append(all, p); return nil }); err != nil || !slices.Equal(all, want) {
			t.Errorf("%s: %v %v", when, all, err)
		}
		for tier := 1; tier <= 3; tier++ {
			res, err := r.Search(ctx, Query{Text: "what does the zebra earn", Tier: tier})
			if err != nil || res.Candidates != len(want) {
				t.Errorf("%s, tier %d: %d candidates, %v", when, tier, res.Candidates, err)
			}
			for _, h := range res.Hits {
				if !slices.Contains(want, h.Path) {
					t.Errorf("%s, tier %d: found %s", when, tier, h.Path)
				}
			}
		}
	}
	check("at first")
	for _, p := range []string{"acme/web/areas/private/salary.md", "acme/website/areas/moved.md", "acme/website/areas/other.md"} {
		if _, err := r.Get(ctx, p); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v", p, err)
		}
	}
	d, err := r.Get(ctx, "acme/web/areas/deploy.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range slices.Concat(d.Outgoing, d.Backlinks) {
		if strings.Contains(l.Path, "salary") || strings.Contains(l.Path, "website") {
			t.Errorf("a link gives away %s", l.Path)
		}
	}
	if d, _ := r.Get(ctx, "acme/web/resources/limits.md"); len(d.Backlinks) != 1 || len(d.Revisions) != 1 || !strings.Contains(d.Body, "Twenty") {
		t.Errorf("%+v", d)
	}
	if _, err := r.ImageData(ctx, open.ID); err != nil {
		t.Error("a picture of a shared document:", err)
	}
	if _, err := r.ImageData(ctx, secret.ID); !errors.Is(err, ErrNotFound) {
		t.Error("a picture of a hidden document:", err)
	}
	if m, err := r.Members(ctx); err != nil || len(m) != 0 {
		t.Error(m, err)
	}
	if _, err := r.Put(ctx, "acme/web/areas/new.md", "# New", "me", ""); err == nil {
		t.Error("it can be written to")
	}

	// Every table of the database is behind a view. The search index is not: it
	// holds no path, and is read together with docs.
	bare, err := collect(ctx, r.db, scanString, `SELECT name FROM main.sqlite_master WHERE type = 'table' AND name NOT LIKE '%\_fts%' ESCAPE '\'
		AND name NOT IN (SELECT name FROM temp.sqlite_master WHERE type = 'view')`)
	if err != nil || len(bare) != 0 {
		t.Error("tables without a scope:", bare, err)
	}

	// What is written now is seen now, and a new connection has the scope too.
	put(t, s, "acme/web/areas/later.md", "# Later\nA late zebra.")
	want = append(want[:1:1], "acme/web/areas/later.md", want[1], want[2])
	r.db.SetMaxIdleConns(0)
	check("on a new connection")
}

func TestScopeMistakes(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "s.db")
	if _, err := OpenShared(ctx, file, Scope{Share: []string{"acme"}}); err == nil {
		t.Error("shared a database that is not there")
	}
	s, err := Open(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	put(t, s, "acme/web/areas/deploy.md", "# Deploy")
	for _, c := range []Scope{
		{}, {Hide: []string{"acme"}}, {Share: []string{""}}, {Share: []string{"/"}}, {Share: []string{"*"}}, {Share: []string{"acm"}},
		{Share: []string{"acme"}, Hide: []string{"acme/wbe"}},
	} {
		if r, err := OpenShared(ctx, file, c); err == nil {
			r.Close()
			t.Errorf("%+v was taken", c)
		}
	}
}
