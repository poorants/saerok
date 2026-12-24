package main

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/poorants/saerok/internal/store"
)

func TestImport(t *testing.T) {
	sha := func(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
	one, two, three := "# A\n\none\\two\tthree \\n", "# A\n\nsecond", "# A\n\nthird [[old-b]]"
	esc := strings.NewReplacer("\\", `\\`, "\n", `\n`, "\t", `\t`).Replace
	const at = "2026-03-0%d 09:00:00.5+00"
	day := func(n int) string { return fmt.Sprintf(at, n) }
	rows := func(r ...[]string) string {
		var b strings.Builder
		for _, f := range r {
			b.WriteString(strings.Join(f, "\t") + "\n")
		}
		return b.String() + "\\.\n\n"
	}
	dump := "SET x = 1;\nCOPY public.aliases (path, doc_id, created_at) FROM stdin;\n" + rows([]string{"me/web/areas/old-b.md", "2", day(1)}) +
		"COPY public.calls (id, ref) FROM stdin;\n" + rows([]string{"1", "not read"}) +
		"COPY public.docs (id, path, body, sha256, created_at, updated_at, deleted_at) FROM stdin;\n" + rows(
		[]string{"1", "me/web/areas/a.md", esc(three), sha(three), day(1), day(4), `\N`},
		[]string{"2", "me/web/areas/b.md", "# B", sha("# B"), day(1), day(1), `\N`},
		[]string{"3", "me/web/areas/gone.md", "# C", sha("# C"), day(1), day(1), day(2)}) +
		"COPY public.feedback (id, doc_id, search_id, kind, author, note, created_at) FROM stdin;\n" + rows(
		[]string{"1", "2", "7", "useful", "me", "", day(2)}, []string{"2", "2", "8", "useful", "me", "", day(2)}, []string{"3", "2", `\N`, "opened", "me", "", day(2)}) +
		"COPY public.revisions (id, doc_id, path, body, sha256, author, note, created_at) FROM stdin;\n" + rows(
		[]string{"10", "1", "me/web/areas/a.md", esc(two), sha(two), "bob", "why three", day(4)},
		[]string{"9", "1", "me/web/projects/a.md", esc(one), sha(one), "ann", "why two", day(3)}) +
		"COPY public.searches (id, q, hits) FROM stdin;\n" + rows([]string{"7", "where is bravo", "[]"}, []string{"8", "where is bravo", "[]"})
	dir := t.TempDir()
	from, to := filepath.Join(dir, "e.sql.gz"), filepath.Join(dir, "s.db")
	write := func(s string) {
		f, _ := os.Create(from)
		z := gzip.NewWriter(f)
		z.Write([]byte(s))
		z.Close()
		f.Close()
	}
	write(dump)
	if err := run(from, to); err != nil {
		t.Fatal(err)
	}
	if run(from, to) == nil {
		t.Error("wrote into a database that was there")
	}
	ctx := context.Background()
	s, err := store.Open(ctx, to)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	d, err := s.Get(ctx, "me/web/areas/a.md")
	if err != nil || d.Body != three || d.Author != "bob" {
		t.Errorf("%+v %v", d, err)
	}
	if len(d.Outgoing) != 1 || d.Outgoing[0].Path != "me/web/areas/b.md" {
		t.Error("the link to a former path:", d.Outgoing)
	}
	v, err := s.Revisions(ctx, "me/web/areas/a.md", 10)
	if err != nil || len(v) != 3 || v[0].Note != "why three" || v[1].Author != "ann" || v[1].Note != "why two" || v[2].Author != "unknown" || v[2].At != "2026-03-01T09:00:00Z" {
		t.Fatalf("%+v %v", v, err)
	}
	if b, _ := s.RevisionBody(ctx, "me/web/areas/a.md", v[2].ID); b != one {
		t.Errorf("%q", b)
	}
	if _, err := s.Get(ctx, "me/web/areas/gone.md"); err == nil {
		t.Error("a deleted document came along")
	}
	if r, err := s.Search(ctx, store.Query{Text: "where is bravo"}); err != nil || len(r.Hits) == 0 || r.Hits[0].Path != "me/web/areas/b.md" {
		t.Errorf("the vote does not count: %+v %v", r, err)
	}
	for what, bad := range map[string]string{
		"changed": strings.Replace(dump, "second", "sekond", 1),
		"other":   "SELECT 1;\n",
	} {
		write(bad)
		if run(from, filepath.Join(dir, what)) == nil {
			t.Error("accepted:", what)
		}
	}
}
