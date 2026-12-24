package store

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"

	"github.com/poorants/saerok/internal/text"
)

// Two rankings are fused by rank (Reciprocal Rank Fusion), because their scores
// are not on one scale: passages by their text, and documents by title and path.
const (
	rrfK        = 60
	titleWeight = 1.6
	headWeight  = "2.5"            // a heading match against a body match
	repoBonus   = 1.0 / (rrfK + 8) // reorders, never adds a document
	snippetLen  = 240
)

// tier is how much a search may cost its reader.
type tier struct {
	limit, pool     int
	archives, repo  bool
	full, onePerDoc bool
	cutoff          float64 // drop hits below this share of the best score
}

var tiers = map[int]tier{
	1: {limit: 4, pool: 40, repo: true, onePerDoc: true, cutoff: 0.35},
	2: {limit: 6, pool: 40, repo: true, full: true},
	3: {limit: 12, pool: 100, archives: true, onePerDoc: true},
}

// Query is one search. Tier 0 means 1.
type Query struct {
	Text      string
	Tier      int
	Repo      string // documents of this repo rank a little higher
	OnlyRepos []string
}

// Hit is one passage.
type Hit struct {
	Path        string  `json:"path"`
	Title       string  `json:"title"`
	HeadingPath string  `json:"heading_path,omitempty"`
	Text        string  `json:"text"`
	Score       float64 `json:"score"`
}

// Result is one page of hits and what to do when the answer is not on it.
type Result struct {
	Tier       int    `json:"tier"`
	Hits       []Hit  `json:"hits"`
	Candidates int    `json:"candidates"`
	Next       string `json:"next,omitempty"`
}

// ErrNoWords is returned for a question without a single word or number.
var ErrNoWords = errors.New("the query has no searchable words")

// Search ranks passages for a question.
func (s *Store) Search(ctx context.Context, q Query) (Result, error) {
	if q.Tier == 0 {
		q.Tier = 1
	}
	t, ok := tiers[q.Tier]
	if !ok {
		return Result{}, errors.New("tier must be 1, 2 or 3")
	}
	terms := text.QueryLexemes(q.Text)
	if len(terms) == 0 {
		return Result{}, ErrNoWords
	}
	match := `"` + strings.Join(terms, `" OR "`) + `"`

	filter, args := "", []any{match}
	if !t.archives {
		filter += " AND d.area <> 'archives'"
	}
	if len(q.OnlyRepos) > 0 {
		filter += " AND d.repo IN (?" + strings.Repeat(",?", len(q.OnlyRepos)-1) + ")"
		for _, r := range q.OnlyRepos {
			args = append(args, r)
		}
	}
	// Scoring the matches is nearly all of the work, so it happens once: the
	// same list gives the best passages and the best passage of each document.
	type passage struct{ id, doc int64 }
	passages, err := collect(ctx, s.db, func(r *sql.Rows) (passage, error) {
		var p passage
		return p, r.Scan(&p.id, &p.doc)
	}, `SELECT c.id, c.doc_id FROM chunk_fts
		CROSS JOIN chunks c ON c.id = chunk_fts.rowid CROSS JOIN docs d ON d.id = c.doc_id
		WHERE chunk_fts MATCH ?`+filter+` ORDER BY bm25(chunk_fts, `+headWeight+`, 1.0), c.id`, args...)
	if err != nil {
		return Result{}, err
	}
	named, err := collect(ctx, s.db, func(r *sql.Rows) (int64, error) {
		var id int64
		return id, r.Scan(&id)
	}, `SELECT d.id FROM doc_fts CROSS JOIN docs d ON d.id = doc_fts.rowid
		WHERE doc_fts MATCH ?`+filter+` ORDER BY bm25(doc_fts), d.id LIMIT ?`, append(args, t.pool)...)
	if err != nil {
		return Result{}, err
	}
	scores := map[int64]float64{}
	best := map[int64]int64{} // document to its best passage
	for i, p := range passages {
		if i < t.pool {
			scores[p.id] += 1 / float64(rrfK+i+1)
		}
		if _, ok := best[p.doc]; !ok {
			best[p.doc] = p.id
		}
	}
	for i, doc := range named {
		// A document found by name is shown through its best passage.
		id, ok := best[doc]
		if !ok {
			err := s.db.QueryRowContext(ctx, "SELECT id FROM chunks WHERE doc_id = ? ORDER BY ord LIMIT 1", doc).Scan(&id)
			if err != nil {
				return Result{}, err
			}
		}
		scores[id] += titleWeight / float64(rrfK+i+1)
	}

	type ranked struct {
		id, doc int64
		repo    string
		hit     Hit
	}
	all := make([]ranked, 0, len(scores))
	for id, score := range scores {
		r := ranked{id: id}
		var body string
		if err := s.db.QueryRowContext(ctx, `SELECT d.id, d.repo, d.path, d.title, c.heading_path, c.body
			FROM chunks c JOIN docs d ON d.id = c.doc_id WHERE c.id = ?`, id).Scan(&r.doc, &r.repo, &r.hit.Path, &r.hit.Title, &r.hit.HeadingPath, &body); err != nil {
			return Result{}, err
		}
		if t.repo && q.Repo != "" && r.repo == q.Repo {
			score += repoBonus
		}
		r.hit.Score, r.hit.Text = score, body
		all = append(all, r)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].hit.Score != all[j].hit.Score {
			return all[i].hit.Score > all[j].hit.Score
		}
		return all[i].id < all[j].id
	})
	res := Result{Tier: q.Tier, Hits: []Hit{}}
	seen := map[int64]bool{}
	for _, r := range all {
		if t.onePerDoc && seen[r.doc] {
			continue
		}
		seen[r.doc] = true
		res.Candidates++
		if len(res.Hits) == t.limit || (len(res.Hits) > 0 && r.hit.Score < res.Hits[0].Score*t.cutoff) {
			continue
		}
		if !t.full {
			r.hit.Text = text.Snippet(r.hit.Text, q.Text, snippetLen)
		}
		res.Hits = append(res.Hits, r.hit)
	}
	switch {
	case q.Tier == 3:
	case res.Candidates == 0:
		res.Next = "Nothing matched. Tier 3 also searches archives."
	case q.Tier == 1:
		res.Next = "Not there? Ask the same question with tier 2 for full passages, or tier 3 to widen and include archives."
	default:
		res.Next = "Not there? Ask the same question with tier 3 to widen and include archives."
	}
	return res, nil
}
