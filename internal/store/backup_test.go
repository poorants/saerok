package store

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestBackup(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	file, to := filepath.Join(dir, "s.db"), filepath.Join(dir, "copies here")
	s, other := open(t, file), open(t, file) // as two programs would
	at := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return at }
	put := func(s *Store, body string) {
		t.Helper()
		if _, err := s.Put(ctx, "acme/web/areas/a.md", body, "me", "n"); err != nil {
			t.Fatal(err)
		}
	}
	put(s, "# A\n\nfirst words")
	put(other, "# A\n\nsecond words")
	s.SetMember(ctx, "alice@example.com", Viewer, "me")
	s.Vote(ctx, []string{"acme/web/areas/a.md"}, Useful, "which words", "me", "")

	first, c, err := s.Backup(ctx, to, 0)
	if err != nil || c != (Contents{1, 1}) || filepath.Base(first) != "saerok-20260301T090000Z.db" {
		t.Fatal(first, c, err)
	}
	if i, _ := os.Stat(first); runtime.GOOS != "windows" && i.Mode().Perm() != 0o600 {
		t.Error("others can read the backup:", i.Mode())
	}

	put(other, "# A\n\nthird words")
	other.Move(ctx, "acme/web/areas/a.md", "acme/web/archives/a.md")
	s.RemoveMember(ctx, "alice@example.com")
	if c, err := s.Restore(ctx, first); err != nil || c != (Contents{1, 1}) {
		t.Fatal(c, err)
	}
	// The other program had the database open all along.
	d, err := other.Get(ctx, "acme/web/areas/a.md")
	if err != nil || d.Body != "# A\n\nsecond words" {
		t.Fatal(d.Body, err)
	}
	if m, _ := other.Members(ctx); len(m) != 1 {
		t.Error("the members did not come back:", m)
	}
	if u, _ := other.usefulness(ctx); len(u) != 1 {
		t.Error("the votes did not come back")
	}
	if r, err := other.Search(ctx, Query{Text: "second words"}); err != nil || len(r.Hits) != 1 {
		t.Error("the index did not come back:", err)
	}
	put(other, "# A\n\nfourth words")

	stranger := filepath.Join(to, "saerok-notes.db")
	os.WriteFile(stranger, nil, 0o600)
	var last string
	for _, later := range []time.Duration{0, time.Hour, time.Hour, -9 * time.Hour} {
		at = at.Add(later)
		if last, _, err = s.Backup(ctx, to, 2); err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := os.ReadDir(to)
	if len(entries) != 3 || filepath.Join(to, entries[0].Name()) != last || entries[1].Name() != "saerok-20260301T110000Z.db" {
		t.Error("kept:", entries)
	}
	if _, err := os.Stat(stranger); err != nil {
		t.Error("removed a file that is not a backup")
	}
	if _, _, err := open(t, filepath.Join(dir, "empty.db")).Backup(ctx, to, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(last); err != nil {
		t.Error("an empty database pushed out a good backup")
	}

	b, _ := os.ReadFile(last)
	bad := filepath.Join(dir, "bad.db")
	for what, body := range map[string][]byte{
		"changed text":  bytes.ReplaceAll(b, []byte("fourth words"), []byte("fifth  words")),
		"half a file":   b[:len(b)/2],
		"another file":  []byte("# A\n"),
		"an empty file": nil,
	} {
		os.WriteFile(bad, body, 0o600)
		if _, err := s.Restore(ctx, bad); err == nil {
			t.Error("restored:", what)
		}
	}
	if d, err := s.Get(ctx, "acme/web/areas/a.md"); err != nil || d.Body != "# A\n\nfourth words" {
		t.Error("a refused backup changed the database:", err)
	}
}

func TestRestoreFromAnOlderVersion(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	all := migrations
	migrations = all[:2]
	old := open(t, filepath.Join(dir, "old.db"))
	_, err := old.db.ExecContext(ctx, `INSERT INTO docs VALUES (1, 'a/b/areas/c.md', 'a', 'b', 'areas', 'C', '# C', ?, '', '', 'me', 'n')`, hash("# C"))
	file, _, berr := old.Backup(ctx, dir, 0)
	migrations = all
	if err != nil || berr != nil {
		t.Fatal(err, berr)
	}
	s := open(t, filepath.Join(dir, "new.db"))
	if _, err := s.Restore(ctx, file); err != nil {
		t.Fatal(err)
	}
	if v, err := s.Vote(ctx, []string{"a/b/areas/c.md"}, Useful, "q", "me", ""); err != nil || v[0].Status != "recorded" {
		t.Error(v, err)
	}
}

func TestUndoAMigration(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	file := filepath.Join(dir, "s.db")
	s, err := Open(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	put := func(body string) {
		t.Helper()
		if _, err := s.Put(ctx, "acme/shop/areas/deploy.md", body, "me", "n"); err != nil {
			t.Fatal(err)
		}
	}
	put("# Deploy\n\nbefore")
	backup, _, err := s.Backup(ctx, filepath.Join(dir, "b"), 0)
	if err != nil {
		t.Fatal(err)
	}
	put("# Deploy\n\nafter")
	if err := Undo(ctx, file, backup); err != nil {
		t.Fatal(err)
	}
	if d, err := s.Get(ctx, "acme/shop/areas/deploy.md"); err != nil || !strings.Contains(d.Body, "after") {
		t.Fatal("undid what was no migration", err)
	}
	if _, err := s.db.Exec("CREATE TABLE later (x); PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := Open(ctx, file); err == nil {
		t.Fatal("opened a newer database")
	}
	if err := Undo(ctx, file, backup); err != nil {
		t.Fatal(err)
	}
	if s, err = Open(ctx, file); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if d, err := s.Get(ctx, "acme/shop/areas/deploy.md"); err != nil || !strings.Contains(d.Body, "before") {
		t.Fatal("not as it was", err)
	}
}
