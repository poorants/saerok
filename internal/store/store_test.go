package store

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func open(t *testing.T, file string) *Store {
	t.Helper()
	s, err := Open(context.Background(), file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func fresh(t *testing.T) *Store { return open(t, filepath.Join(t.TempDir(), "a b#c%20", "s.db")) }

func put(t *testing.T, s *Store, p, body string) WriteResult {
	t.Helper()
	r, err := s.Put(context.Background(), p, body, "tester", "test")
	if err != nil {
		t.Fatalf("put %s: %v", p, err)
	}
	return r
}

func TestWriteKeepsHistory(t *testing.T) {
	ctx, s := context.Background(), fresh(t)
	const p = "acme/web/resources/a.md"
	if r := put(t, s, p, "# One\nfirst"); r.Status != "created" {
		t.Fatal(r.Status)
	}
	if r := put(t, s, p, "# One\nfirst"); r.Status != "unchanged" {
		t.Fatal(r.Status)
	}
	if _, err := s.Put(ctx, p, "# Two\nsecond", "other", "why"); err != nil {
		t.Fatal(err)
	}
	revs, err := s.Revisions(ctx, p, 10)
	if err != nil || len(revs) != 2 || revs[0].Author != "other" || revs[1].Author != "tester" {
		t.Fatalf("%v %+v", err, revs)
	}
	if body, err := s.RevisionBody(ctx, p, revs[1].ID); err != nil || body != "# One\nfirst" {
		t.Fatalf("%v %q", err, body)
	}
	// The index follows the text: the old words are gone from it.
	if r, _ := s.Search(ctx, Query{Text: "first"}); len(r.Hits) != 0 {
		t.Errorf("stale hit: %+v", r.Hits)
	}
}

func TestPathRules(t *testing.T) {
	for _, bad := range []string{"", "a.md", "acme/web/x.md", "acme/web/notes/x.md", "acme/web/areas/../x.md",
		"/acme/web/areas/x.md", "acme/web/areas/x.txt", "acme/web/areas/1/2/3/4/x.md", `acme/web/areas/a\b.md`} {
		if _, err := parsePath(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	for _, ok := range []string{"acme/web/README.md", "acme/shared/areas/x.md", "acme/web/areas/1/2/3/x.md"} {
		if _, err := parsePath(ok); err != nil {
			t.Error(err)
		}
	}
}

func TestLinksWaitAndSurviveMoves(t *testing.T) {
	ctx, s := context.Background(), fresh(t)
	r := put(t, s, "acme/web/resources/a.md", "# A\nsee [[b]] and [[nowhere]]")
	if len(r.BrokenLinks) != 2 || r.Warning == "" {
		t.Fatalf("%+v", r)
	}
	put(t, s, "acme/api/resources/b.md", "# B\ntext")
	if _, err := s.Move(ctx, "acme/api/resources/b.md", "acme/api/archives/b-old.md"); err != nil {
		t.Fatal(err)
	}
	put(t, s, "acme/web/resources/c.md", "# C\n[[b]] [up](a.md)") // by its former name
	d, err := s.Get(ctx, "acme/api/resources/b.md")               // by its former path
	if err != nil || d.Path != "acme/api/archives/b-old.md" || len(d.Backlinks) != 2 {
		t.Fatalf("%v %+v", err, d)
	}
	if _, err := s.Put(ctx, "acme/api/resources/b.md", "# new", "x", "n"); !errors.Is(err, ErrConflict) {
		t.Errorf("writing to a former path: %v", err)
	}
	i, err := s.Integrity(ctx)
	if err != nil || len(i.BrokenLinks) != 1 || i.BrokenLinks[0].To != "nowhere" || len(i.Orphans) != 1 || len(i.WeakNodes) != 1 {
		t.Fatalf("%v %+v", err, i)
	}
	// and back again
	if _, err := s.Move(ctx, "acme/api/archives/b-old.md", "acme/api/resources/b.md"); err != nil {
		t.Fatal(err)
	}
	if d, err := s.Get(ctx, "acme/api/archives/b-old.md"); err != nil || d.Path != "acme/api/resources/b.md" {
		t.Fatalf("%v %s", err, d.Path)
	}
}

func TestSameNamePrefersOwnRepo(t *testing.T) {
	ctx, s := context.Background(), fresh(t)
	put(t, s, "acme/api/resources/logging.md", "# api")
	put(t, s, "acme/shared/resources/logging.md", "# shared")
	put(t, s, "acme/web/resources/logging.md", "# web")
	put(t, s, "acme/web/resources/x.md", "# x\n[[logging]]")
	put(t, s, "acme/other/resources/y.md", "# y\n[[logging]]")
	for from, want := range map[string]string{"acme/web/resources/x.md": "acme/web/resources/logging.md", "acme/other/resources/y.md": "acme/shared/resources/logging.md"} {
		if d, err := s.Get(ctx, from); err != nil || d.Outgoing[0].Path != want {
			t.Errorf("%v %+v", err, d.Outgoing)
		}
	}
}

func TestPatch(t *testing.T) {
	ctx, s := context.Background(), fresh(t)
	const p = "acme/web/areas/p.md"
	base := put(t, s, p, "# T\n\n## A\nold a\n\n## B\nword word one\n").SHA256
	yes, no := "## A\nold a", "something else"
	for name, edits := range map[string][]Edit{
		"ambiguous anchor": {{Anchor: "word", Body: "x"}},
		"overlap":          {{Section: "B", Body: "## B\n"}, {Anchor: "one", Body: "x"}},
		"expectation":      {{Section: "A", Expect: &no, Body: "x"}},
		"missing heading":  {{Section: "Z", Body: "x"}},
	} {
		if _, err := s.Patch(ctx, p, base, edits, "a", "n"); !errors.Is(err, ErrConflict) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := s.Patch(ctx, p, base, []Edit{{Section: "A", Expect: &yes, Body: "## A\nnew a"}, {Anchor: "one", Body: "1"}}, "a", "n"); err != nil {
		t.Fatal(err)
	}
	if d, _ := s.Get(ctx, p); d.Body != "# T\n\n## A\nnew a\n\n## B\nword word 1\n" {
		t.Errorf("body = %q", d.Body)
	}
	if _, err := s.Patch(ctx, p, base, []Edit{{Anchor: "1", Body: "2"}}, "a", "n"); !errors.Is(err, ErrConflict) {
		t.Errorf("stale base: %v", err)
	}
}

func TestSearchArchivesAndRepo(t *testing.T) {
	ctx, s := context.Background(), fresh(t)
	put(t, s, "acme/web/archives/old.md", "# Old\n배포 절차는 이렇게 한다")
	if r, err := s.Search(ctx, Query{Text: "배포 절차"}); err != nil || len(r.Hits) != 0 || r.Next == "" {
		t.Fatalf("%v %+v", err, r)
	}
	if r, _ := s.Search(ctx, Query{Text: "배포 절차가 뭐였지?", Tier: 3}); len(r.Hits) != 1 {
		t.Fatalf("%+v", r)
	}
	for _, repo := range []string{"a", "b"} {
		put(t, s, "acme/"+repo+"/resources/deploy.md", "# Deploy\nhow to deploy "+repo)
	}
	if r, _ := s.Search(ctx, Query{Text: "deploy", Repo: "b"}); r.Hits[0].Path != "acme/b/resources/deploy.md" {
		t.Errorf("%+v", r.Hits)
	}
	if r, _ := s.Search(ctx, Query{Text: "deploy", OnlyRepos: []string{"a"}}); len(r.Hits) != 1 {
		t.Errorf("%+v", r.Hits)
	}
	if _, err := s.Search(ctx, Query{Text: `"*:^(`}); err == nil {
		t.Error("a query without words was accepted")
	}
}

// Several agent sessions are several processes on one file.
func TestSharedFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "s.db")
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			s, err := Open(context.Background(), file)
			if err != nil {
				t.Error(err)
				return
			}
			defer s.Close()
			for j := range 10 {
				if _, err := s.Put(context.Background(), "acme/web/areas/"+string(rune('a'+i))+string(rune('a'+j))+".md", "# x\nbody", "a", "n"); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	if i, err := open(t, file).Integrity(context.Background()); err != nil || i.Documents != 40 {
		t.Fatalf("%v %+v", err, i)
	}
}

// Sessions that start together on a new database must all get in.
func TestOpenTogether(t *testing.T) {
	for range 10 {
		file := filepath.Join(t.TempDir(), "s.db")
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				s, err := Open(context.Background(), file)
				if err != nil {
					t.Error(err)
					return
				}
				s.Close()
			})
		}
		wg.Wait()
	}
}

// The ranking is guarded by a fixed set of questions with known answers.
func TestSearchQuality(t *testing.T) {
	ctx, s := context.Background(), fresh(t)
	root := os.DirFS("testdata/corpus")
	if err := fs.WalkDir(root, ".", func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		b, err := fs.ReadFile(root, p)
		if err == nil && strings.Count(p, "/") > 0 {
			put(t, s, "acme/shared/"+p, string(b))
		} else if err == nil {
			put(t, s, "acme/shared/README.md", string(b))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open("testdata/questions.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	type question struct {
		Q    string
		Gold []string
	}
	var questions []question
	for sc := bufio.NewScanner(f); sc.Scan(); {
		var q question
		if err := json.Unmarshal(sc.Bytes(), &q); err != nil {
			t.Fatal(err)
		}
		for i := range q.Gold {
			q.Gold[i] = "acme/shared/" + q.Gold[i]
		}
		questions = append(questions, q)
	}
	measure := func(tier int) (first, page int) {
		for _, q := range questions {
			r, err := s.Search(ctx, Query{Text: q.Q, Tier: tier})
			if err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(r.Hits, func(h Hit) bool { return slices.Contains(q.Gold, h.Path) })
			if i == 0 {
				first++
			}
			if i >= 0 {
				page++
			}
		}
		return first, page
	}
	total := len(questions)
	for tier := 1; tier <= 3; tier++ {
		first, page := measure(tier)
		t.Logf("tier %d: first %d/%d, on the page %d/%d", tier, first, total, page, total)
		if page*10 < total*9 {
			t.Errorf("tier %d answers only %d of %d questions", tier, page, total)
		}
	}
	// Votes on half of the questions must not cost the other half an answer.
	first, page := measure(1)
	for i, q := range questions {
		if i%2 == 0 {
			if _, err := s.Vote(ctx, q.Gold[:1], Useful, q.Q, "me", ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	votedFirst, votedPage := measure(1)
	t.Logf("tier 1 after votes on every second question: first %d/%d, on the page %d/%d", votedFirst, total, votedPage, total)
	if votedPage < page || votedFirst < first+5 {
		t.Errorf("votes: first %d to %d, on the page %d to %d", first, votedFirst, page, votedPage)
	}
}
