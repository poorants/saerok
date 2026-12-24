package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/poorants/saerok/internal/text"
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
			addr, err := parsePath(d.Path)
			if err != nil {
				return err
			}
			if len(d.Versions) == 0 {
				return fmt.Errorf("%s has no text", d.Path)
			}
			first, now := d.Versions[0], d.Versions[len(d.Versions)-1]
			title := text.Title(now.Body)
			if title == "" {
				title = strings.TrimSuffix(path.Base(d.Path), ".md")
			}
			res, err := tx.ExecContext(ctx, `INSERT INTO docs (path, owner, repo, area, title, body, sha256, created_at, updated_at, author, note)
				VALUES (?,?,?,?,?,?,?,?,?,?,?)`, d.Path, addr.owner, addr.repo, addr.area, title, now.Body, hash(now.Body), first.At, now.At, now.Author, now.Note)
			if err != nil {
				return fmt.Errorf("%s: %w", d.Path, err)
			}
			if ids[i], err = res.LastInsertId(); err != nil {
				return err
			}
			c.Documents++
			for _, v := range d.Versions[:len(d.Versions)-1] {
				if err := keep(ctx, tx, row{id: ids[i], path: v.Path, body: v.Body, sha: hash(v.Body), author: v.Author, note: v.Note, updated: v.At}); err != nil {
					return err
				}
				c.Revisions++
			}
			for _, a := range d.Aliases {
				if _, err := tx.ExecContext(ctx, "INSERT INTO aliases (path, doc_id) VALUES (?,?)", a, ids[i]); err != nil {
					return fmt.Errorf("%s, once %s: %w", d.Path, a, err)
				}
				c.Aliases++
			}
			for _, v := range d.Votes {
				if v.Kind != Useful && v.Kind != Noise && v.Kind != Opened {
					return fmt.Errorf("%s has a vote of the unknown kind %q", d.Path, v.Kind)
				}
				res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO votes (doc_id, kind, question, words, author, note, at) VALUES (?,?,?,?,?,?,?)`,
					ids[i], v.Kind, v.Question, strings.Join(text.QueryLexemes(v.Question), " "), v.Author, v.Note, v.At)
				if err != nil {
					return err
				}
				n, err := res.RowsAffected()
				if err != nil {
					return err
				}
				c.Votes += int(n)
			}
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
