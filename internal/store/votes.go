package store

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"slices"
	"sort"
	"strings"

	"github.com/poorants/saerok/internal/text"
)

// schemaV3 adds what a search cannot learn from text: which documents answered.
// words are the ranking terms of the question, so that a vote counts for
// questions like it. owners limits whose repositories may be written about;
// an empty table admits everyone.
const schemaV3 = `
CREATE TABLE votes (
  id INTEGER PRIMARY KEY,
  doc_id INTEGER NOT NULL REFERENCES docs(id),
  kind TEXT NOT NULL, question TEXT NOT NULL, words TEXT NOT NULL,
  author TEXT NOT NULL, note TEXT NOT NULL, at TEXT NOT NULL
);
CREATE UNIQUE INDEX votes_once ON votes(doc_id, author, kind, words, substr(at, 1, 10));
CREATE TABLE owners (name TEXT PRIMARY KEY);
`

// The kinds of vote. Opened is given by the program, when a document is read
// right after a search showed it: weak, because the wrong one gets opened too.
const (
	Useful = "useful"
	Noise  = "noise"
	Opened = "opened"
)

const (
	halfLifeDays   = "90" // a vote loses half its weight in this time
	fullVotes      = 10   // more net votes than this change nothing
	usefulBonus    = 1.0/(rrfK+1) - 1.0/(rrfK+4)
	answeredWeight = 2.0 // above both text rankings together at the top
	answeredShare  = 0.5 // how much of the question a past one must share
)

// VoteResult says what became of a vote on one document.
type VoteResult struct {
	Path   string `json:"path"`
	Status string `json:"status"` // recorded | already | no such document
}

// Vote records that documents answered a question, or got in its way. One vote
// of a kind counts per person, document, question and day.
func (s *Store) Vote(ctx context.Context, paths []string, kind, question, author, note string) ([]VoteResult, error) {
	if kind != Useful && kind != Noise && kind != Opened {
		return nil, errors.New("kind must be useful or noise")
	}
	if len(paths) == 0 {
		return nil, errors.New("paths is empty: say which documents the vote is about")
	}
	words := strings.Join(text.QueryLexemes(question), " ")
	out := []VoteResult{}
	err := s.tx(ctx, func(tx *sql.Tx) error {
		for _, p := range paths {
			doc, err := find(ctx, tx, p)
			if errors.Is(err, ErrNotFound) {
				out = append(out, VoteResult{p, "no such document"})
				continue
			}
			if err != nil {
				return err
			}
			res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO votes (doc_id, kind, question, words, author, note, at) VALUES (?,?,?,?,?,?,?)`,
				doc.id, kind, question, words, author, note, s.stamp())
			if err != nil {
				return err
			}
			status := "recorded"
			if n, err := res.RowsAffected(); err != nil {
				return err
			} else if n == 0 {
				status = "already"
			}
			out = append(out, VoteResult{doc.path, status})
		}
		return nil
	})
	return out, err
}

// usefulness is a bonus per document from its votes, between -usefulBonus and
// usefulBonus. It orders near ties and never adds a document.
func (s *Store) usefulness(ctx context.Context) (map[int64]float64, error) {
	type sum struct {
		doc int64
		n   float64
	}
	sums, err := collect(ctx, s.db, func(r *sql.Rows) (sum, error) {
		var v sum
		return v, r.Scan(&v.doc, &v.n)
	}, `SELECT doc_id, sum(CASE kind WHEN 'useful' THEN 1.0 WHEN 'noise' THEN -1.0 ELSE 0.3 END
		* pow(0.5, max(0, julianday(?) - julianday(at)) / `+halfLifeDays+`)) FROM votes GROUP BY doc_id`, s.stamp())
	out := make(map[int64]float64, len(sums))
	for _, v := range sums {
		out[v.doc] = math.Copysign(min(1, math.Log1p(math.Abs(v.n))/math.Log1p(fullVotes)), v.n) * usefulBonus
	}
	return out, err
}

// answered ranks the documents that answered questions like this one. It can
// bring up a document the text alone would miss, but only for a similar
// question, so a popular document does not spread to unrelated ones.
func (s *Store) answered(ctx context.Context, terms []string, filter string, args []any) ([]int64, error) {
	type vote struct {
		doc   int64
		words string
	}
	votes, err := collect(ctx, s.db, func(r *sql.Rows) (vote, error) {
		var v vote
		return v, r.Scan(&v.doc, &v.words)
	}, "SELECT d.id, v.words FROM votes v JOIN docs d ON d.id = v.doc_id WHERE v.kind = 'useful' AND v.words <> ''"+filter, args...)
	if err != nil {
		return nil, err
	}
	type found struct{ shared, votes int }
	need := max(1, int(math.Ceil(float64(len(terms))*answeredShare)))
	docs := map[int64]found{}
	for _, v := range votes {
		shared := 0
		past := strings.Fields(v.words)
		for _, t := range terms {
			if slices.Contains(past, t) {
				shared++
			}
		}
		if shared >= need {
			f := docs[v.doc]
			docs[v.doc] = found{max(f.shared, shared), f.votes + 1}
		}
	}
	out := make([]int64, 0, len(docs))
	for id := range docs {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := docs[out[i]], docs[out[j]]
		if a.shared != b.shared {
			return a.shared > b.shared
		}
		if a.votes != b.votes {
			return a.votes > b.votes
		}
		return out[i] < out[j]
	})
	return out, nil
}

// Owners lists whose repositories may be written about; none means anyone's.
func (s *Store) Owners(ctx context.Context) ([]string, error) {
	return collect(ctx, s.db, scanString, "SELECT name FROM owners ORDER BY name")
}

// SetOwners replaces that list. Documents that are already there stay.
func (s *Store) SetOwners(ctx context.Context, names []string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM owners"); err != nil {
			return err
		}
		for _, n := range names {
			if _, err := parsePath(n + "/shared/README.md"); err != nil {
				return errors.New(n + " cannot be the owner of a repository")
			}
			if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO owners (name) VALUES (?)", strings.ToLower(n)); err != nil {
				return err
			}
		}
		return nil
	})
}

// admit refuses an owner who is not on the list, so that knowledge from
// another place cannot get in by accident.
func admit(ctx context.Context, q querier, owner string) error {
	names, err := collect(ctx, q, scanString, "SELECT name FROM owners ORDER BY name")
	if err != nil || len(names) == 0 || slices.Contains(names, strings.ToLower(owner)) {
		return err
	}
	return errors.New("this knowledge base only takes documents of " + strings.Join(names, ", ") + ", not of " + owner + "; do not file it under another owner")
}
