package store

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestVotesTeachTheRanking(t *testing.T) {
	ctx, s := context.Background(), fresh(t)
	put(t, s, "acme/web/resources/limits.md", "# Payment limits\nThe payment API allows ten calls a second.")
	put(t, s, "acme/web/resources/contract.md", "# Contract\nThe provider blocks a key that calls too much.")
	put(t, s, "acme/web/resources/quota.md", "# Quota\nTen, then a pause.")
	put(t, s, "acme/web/resources/lunch.md", "# Lunch\nThe canteen opens at noon.")
	const q = "how many payment calls are allowed"
	paths := func(q string) []string {
		r, err := s.Search(ctx, Query{Text: q})
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, h := range r.Hits {
			out = append(out, h.Path)
		}
		return out
	}
	if p := paths(q); !slices.Equal(p, []string{"acme/web/resources/limits.md", "acme/web/resources/contract.md"}) {
		t.Fatal("before:", p)
	}
	lunch := paths("when does the canteen open")
	for i, want := range []string{"recorded", "already"} {
		r, err := s.Vote(ctx, []string{"acme/web/resources/contract.md", "acme/web/areas/none.md"}, Useful, q, "me", "")
		if err != nil || r[0].Status != want || r[1].Status != "no such document" {
			t.Fatal(i, r, err)
		}
	}
	// It is first for this question and one like it, and the text's own answer
	// stays on the page. An unrelated question does not change.
	for _, again := range []string{q, "how many payment calls are allowed now?"} {
		if p := paths(again); p[0] != "acme/web/resources/contract.md" || p[1] != "acme/web/resources/limits.md" {
			t.Errorf("%s: %v", again, p)
		}
	}
	if p := paths("when does the canteen open"); !slices.Equal(p, lunch) {
		t.Errorf("an unrelated question changed: %v, was %v", p, lunch)
	}
	// A document without a word of the question comes onto the page.
	if _, err := s.Vote(ctx, []string{"acme/web/resources/quota.md"}, Useful, q, "me", ""); err != nil {
		t.Fatal(err)
	}
	if p := paths(q); !slices.Contains(p, "acme/web/resources/quota.md") {
		t.Error("the answer is not on the page:", p)
	}
	// Archived, it leaves the first page.
	if _, err := s.Move(ctx, "acme/web/resources/contract.md", "acme/web/archives/contract.md"); err != nil {
		t.Fatal(err)
	}
	if p := paths(q); slices.Contains(p, "acme/web/archives/contract.md") {
		t.Error("an archived document came back through its vote:", p)
	}
	if _, err := s.Vote(ctx, []string{"acme/web/resources/limits.md"}, "great", q, "me", ""); err == nil {
		t.Error("an unknown kind was accepted")
	}
	if err := s.Erase(ctx, "acme/web/archives/contract.md"); err != nil {
		t.Error("erasing a document with votes:", err)
	}
}

func TestVotesBreakTiesAndFade(t *testing.T) {
	ctx, s := context.Background(), fresh(t)
	for _, n := range []string{"a", "b"} {
		put(t, s, "acme/web/resources/"+n+".md", "# Deploy\nWe deploy on Tuesday.")
	}
	first := func() string {
		r, err := s.Search(ctx, Query{Text: "deploy"})
		if err != nil {
			t.Fatal(err)
		}
		return r.Hits[0].Path
	}
	if first() != "acme/web/resources/a.md" {
		t.Fatal(first())
	}
	vote := func(kind string) {
		if _, err := s.Vote(ctx, []string{"acme/web/resources/b.md"}, kind, "", "me", ""); err != nil {
			t.Fatal(err)
		}
	}
	vote(Opened)
	b, _ := s.usefulness(ctx)
	vote(Useful)
	if now, _ := s.usefulness(ctx); now[2] <= b[2] || b[2] <= 0 {
		t.Error(b, now)
	}
	s.now = func() time.Time { return time.Now().AddDate(1, 0, 0) }
	if later, _ := s.usefulness(ctx); later[2] >= b[2] {
		t.Error("a year later the votes still count in full:", later)
	}
	if first() != "acme/web/resources/a.md" {
		t.Error("a faded vote moved a document")
	}
	for _, who := range []string{"x", "y", "z", "u", "v", "w", "q", "r", "s", "t"} {
		if _, err := s.Vote(ctx, []string{"acme/web/resources/b.md"}, Useful, "", who, ""); err != nil {
			t.Fatal(err)
		}
	}
	if first() != "acme/web/resources/b.md" {
		t.Error("ten votes do not break a tie")
	}
	for _, who := range []string{"x", "y", "z", "u", "v", "w", "q", "r", "s", "t"} {
		if _, err := s.Vote(ctx, []string{"acme/web/resources/b.md"}, Noise, "", who, ""); err != nil {
			t.Fatal(err)
		}
	}
	if first() != "acme/web/resources/a.md" {
		t.Error("ten people said it got in the way, and it is still first")
	}
}

func TestOnlyAdmittedOwners(t *testing.T) {
	ctx, s := context.Background(), fresh(t)
	put(t, s, "acme/web/areas/a.md", "# A")
	put(t, s, "other/web/areas/b.md", "# B")
	if err := s.SetOwners(ctx, []string{"Acme", "bob"}); err != nil {
		t.Fatal(err)
	}
	if o, _ := s.Owners(ctx); !slices.Equal(o, []string{"acme", "bob"}) {
		t.Error(o)
	}
	put(t, s, "ACME/web/areas/c.md", "# C")
	_, err := s.Put(ctx, "other/web/areas/d.md", "# D", "me", "n")
	if err == nil || !strings.Contains(err.Error(), "acme, bob") {
		t.Error("another owner's document got in:", err)
	}
	if _, err := s.Move(ctx, "acme/web/areas/a.md", "other/web/areas/a.md"); err == nil {
		t.Error("a move got around the list")
	}
	if _, err := s.Get(ctx, "other/web/areas/b.md"); err != nil {
		t.Error("a document from before the list is gone:", err)
	}
	if _, err := s.Move(ctx, "other/web/areas/b.md", "bob/web/areas/b.md"); err != nil {
		t.Error("it cannot be brought under an admitted owner:", err)
	}
	if s.SetOwners(ctx, []string{"a/b"}) == nil {
		t.Error("a/b was accepted as an owner")
	}
	if err := s.SetOwners(ctx, nil); err != nil {
		t.Fatal(err)
	}
	put(t, s, "other/web/areas/d.md", "# D")
}
