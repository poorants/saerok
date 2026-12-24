package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestErase(t *testing.T) {
	ctx, file := context.Background(), filepath.Join(t.TempDir(), "s.db")
	s := open(t, file)
	const p = "acme/web/areas/keys.md"
	for _, b := range []string{"# Keys\n\nhunter2secretone", "# Keys\n\nhunter2secrettwo"} {
		if _, err := s.Put(ctx, p, b, "me", "n"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Put(ctx, "acme/web/areas/other.md", "# Other\n\nSee [[keys]].", "me", "n"); err != nil {
		t.Fatal(err)
	}
	if err := s.Erase(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, p); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if i, err := s.Integrity(ctx); err != nil || i.Documents != 1 || len(i.BrokenLinks) != 1 {
		t.Fatalf("%+v %v", i, err)
	}
	if r, err := s.Search(ctx, Query{Text: "hunter2secretone", Tier: 3}); err != nil || len(r.Hits) != 0 {
		t.Fatalf("%+v %v", r, err)
	}
	s.Close()
	for _, f := range []string{file, file + "-wal"} {
		if b, _ := os.ReadFile(f); bytes.Contains(b, []byte("hunter2secret")) {
			t.Errorf("%s still holds the erased text", filepath.Base(f))
		}
	}
}

func TestReplace(t *testing.T) {
	ctx, s := context.Background(), fresh(t)
	const p = "acme/web/areas/a.md"
	r, err := s.Replace(ctx, p, "", "# A\none", "me", "n")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Replace(ctx, p, "", "# A\ntwo", "me", "n"); !errors.Is(err, ErrConflict) {
		t.Error("a new document replaced one that exists:", err)
	}
	if _, err := s.Replace(ctx, p, r.SHA256, "# A\ntwo", "me", "n"); err != nil {
		t.Error(err)
	}
	if _, err := s.Replace(ctx, p, r.SHA256, "# A\nthree", "me", "n"); !errors.Is(err, ErrConflict) {
		t.Error("an outdated edit was accepted:", err)
	}
	c, err := s.Changes(ctx, 10, 0)
	if err != nil || len(c) != 2 || c[0].Revision != 0 || c[0].First || !c[1].First {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestMembers(t *testing.T) {
	ctx, s := context.Background(), fresh(t)
	for _, bad := range []string{"", "alice", "tag:", "a@b, c@d"} {
		if s.SetMember(ctx, bad, Viewer, "me") == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	if s.SetMember(ctx, "a@b.c", "owner", "me") == nil {
		t.Error("an unknown role was accepted")
	}
	s.SetMember(ctx, "Alice@Example.com", Viewer, "me")
	s.SetMember(ctx, "alice@example.com", Editor, "me")
	if m, err := s.Members(ctx); err != nil || len(m) != 1 || m[0].Role != Editor {
		t.Fatalf("%+v %v", m, err)
	}
}

// A database from the first version opens, with its documents.
func TestUpgrade(t *testing.T) {
	ctx, file := context.Background(), filepath.Join(t.TempDir(), "s.db")
	db, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schemaV1 + `INSERT INTO docs VALUES (1,'a/b/areas/c.md','a','b','areas','C','# C','x','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z','me','n'); PRAGMA user_version = 1;`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s := open(t, file)
	if d, err := s.Get(ctx, "a/b/areas/c.md"); err != nil || d.Title != "C" {
		t.Fatal(d, err)
	}
	if err := s.SetMember(ctx, "a@b.c", Viewer, "me"); err != nil {
		t.Fatal(err)
	}
}
