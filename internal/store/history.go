package store

import (
	"context"
	"database/sql"
	"errors"
)

// Past is a document from another knowledge base, with all that happened to it.
type Past struct {
	Path     string
	Versions []PastVersion // oldest first; the last one is current
	Aliases  []string      // paths it had before
	Votes    []PastVote
}

// PastVersion is one body, with who wrote it, when and why.
type PastVersion struct{ Path, Body, Author, Note, At string }

// PastVote is one vote; Question may be unknown.
type PastVote struct{ Kind, Question, Author, Note, At string }

// Counts says how much a move brought over.
type Counts struct{ Documents, Revisions, Aliases, Votes int }

// Adopt fills an empty database with documents and their history. All of it
// arrives or nothing does.
func (s *Store) Adopt(ctx context.Context, docs []Past) (Counts, error) {
	var c Counts
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM docs").Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return errors.New("the database already has documents; history can only be moved into an empty one")
		}
		ids := make([]int64, len(docs))
		for i, d := range docs {
			id, n, err := adopt(ctx, tx, d)
			if err != nil {
				return err
			}
			ids[i] = id
			c.Documents, c.Revisions, c.Aliases, c.Votes = c.Documents+n.Documents, c.Revisions+n.Revisions, c.Aliases+n.Aliases, c.Votes+n.Votes
		}
		// Links last, when everything they can lead to is there.
		for i, d := range docs {
			if err := derive(ctx, tx, ids[i], d.Path, d.Versions[len(d.Versions)-1].Body); err != nil {
				return err
			}
		}
		return nil
	})
	return c, err
}
