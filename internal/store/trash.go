package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/poorants/saerok/internal/text"
)

// schemaV5 keeps what was deleted, whole and outside every search. doc is a
// Past as JSON.
const schemaV5 = `
CREATE TABLE trash (
  id INTEGER PRIMARY KEY,
  path TEXT NOT NULL, title TEXT NOT NULL, doc TEXT NOT NULL,
  author TEXT NOT NULL, note TEXT NOT NULL, at TEXT NOT NULL
);
`

// TrashDays is how long a deleted document can be brought back.
const TrashDays = 90

// Trashed is one deleted document. Author and Note say who deleted it and why.
type Trashed struct {
	ID                            int64
	Path, Title, Author, Note, At string
}

// Delete takes a document out of everything, and keeps it in the trash with
// its history. The answer names the documents whose links now lead nowhere.
func (s *Store) Delete(ctx context.Context, p, author, note string) (WriteResult, error) {
	if strings.TrimSpace(note) == "" {
		return WriteResult{}, errors.New("a note is required: one line on why the document goes")
	}
	var out WriteResult
	err := s.tx(ctx, func(tx *sql.Tx) error {
		doc, err := find(ctx, tx, p)
		if err != nil {
			return err
		}
		out = WriteResult{Path: doc.path, Status: "deleted"}
		if out.BrokenLinks, err = collect(ctx, tx, func(r *sql.Rows) (BrokenLink, error) {
			var b BrokenLink
			return b, r.Scan(&b.From, &b.To, &b.Kind)
		}, "SELECT d.path, l.name, l.kind FROM links l JOIN docs d ON d.id = l.src WHERE l.dst = ? AND l.src <> l.dst ORDER BY d.path, l.name", doc.id); err != nil {
			return err
		}
		if len(out.BrokenLinks) > 0 {
			out.Warning = "These documents linked to it. Change or remove their links."
		}
		past, err := pastOf(ctx, tx, doc)
		if err != nil {
			return err
		}
		b, err := json.Marshal(past)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO trash (path, title, doc, author, note, at) VALUES (?,?,?,?,?,?)", doc.path, doc.title, string(b), author, note, s.stamp()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM trash WHERE at < ?", s.now().UTC().AddDate(0, 0, -TrashDays).Format(time.RFC3339)); err != nil {
			return err
		}
		return drop(ctx, tx, doc.id)
	})
	return out, err
}

// pastOf gathers a document with all that belongs to it.
func pastOf(ctx context.Context, tx *sql.Tx, doc row) (Past, error) {
	p := Past{Path: doc.path}
	var err error
	if p.Versions, err = collect(ctx, tx, func(r *sql.Rows) (PastVersion, error) {
		var v PastVersion
		return v, r.Scan(&v.Path, &v.Body, &v.Author, &v.Note, &v.At)
	}, "SELECT path, body, author, note, created_at FROM revisions WHERE doc_id = ? ORDER BY id", doc.id); err != nil {
		return p, err
	}
	p.Versions = append(p.Versions, PastVersion{doc.path, doc.body, doc.author, doc.note, doc.updated})
	if p.Aliases, err = collect(ctx, tx, scanString, "SELECT path FROM aliases WHERE doc_id = ? ORDER BY path", doc.id); err != nil {
		return p, err
	}
	p.Votes, err = collect(ctx, tx, func(r *sql.Rows) (PastVote, error) {
		var v PastVote
		return v, r.Scan(&v.Kind, &v.Question, &v.Author, &v.Note, &v.At)
	}, "SELECT kind, question, author, note, at FROM votes WHERE doc_id = ? ORDER BY id", doc.id)
	return p, err
}

// adopt puts a document with its history back in, all but what is derived.
func adopt(ctx context.Context, tx *sql.Tx, d Past) (id int64, c Counts, err error) {
	addr, err := parsePath(d.Path)
	if err != nil {
		return 0, c, err
	}
	if len(d.Versions) == 0 {
		return 0, c, fmt.Errorf("%s has no text", d.Path)
	}
	first, now := d.Versions[0], d.Versions[len(d.Versions)-1]
	title := text.Title(now.Body)
	if title == "" {
		title = strings.TrimSuffix(path.Base(d.Path), ".md")
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO docs (path, owner, repo, area, title, body, sha256, created_at, updated_at, author, note)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`, d.Path, addr.owner, addr.repo, addr.area, title, now.Body, hash(now.Body), first.At, now.At, now.Author, now.Note)
	if err != nil {
		return 0, c, fmt.Errorf("%s: %w", d.Path, err)
	}
	if id, err = res.LastInsertId(); err != nil {
		return 0, c, err
	}
	c.Documents++
	for _, v := range d.Versions[:len(d.Versions)-1] {
		if err := keep(ctx, tx, row{id: id, path: v.Path, body: v.Body, sha: hash(v.Body), author: v.Author, note: v.Note, updated: v.At}); err != nil {
			return 0, c, err
		}
		c.Revisions++
	}
	for _, a := range d.Aliases {
		if _, err := tx.ExecContext(ctx, "INSERT INTO aliases (path, doc_id) VALUES (?,?)", a, id); err != nil {
			return 0, c, fmt.Errorf("%s, once %s: %w", d.Path, a, err)
		}
		c.Aliases++
	}
	for _, v := range d.Votes {
		if v.Kind != Useful && v.Kind != Noise && v.Kind != Opened {
			return 0, c, fmt.Errorf("%s has a vote of the unknown kind %q", d.Path, v.Kind)
		}
		res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO votes (doc_id, kind, question, words, author, note, at) VALUES (?,?,?,?,?,?,?)`,
			id, v.Kind, v.Question, strings.Join(text.QueryLexemes(v.Question), " "), v.Author, v.Note, v.At)
		if err != nil {
			return 0, c, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, c, err
		}
		c.Votes += int(n)
	}
	return id, c, nil
}

// Trash lists what was deleted, the latest first.
func (s *Store) Trash(ctx context.Context) ([]Trashed, error) {
	return collect(ctx, s.db, func(r *sql.Rows) (Trashed, error) {
		var t Trashed
		return t, r.Scan(&t.ID, &t.Path, &t.Title, &t.Author, &t.Note, &t.At)
	}, "SELECT id, path, title, author, note, at FROM trash ORDER BY id DESC")
}

// Undelete brings a document back to where it was, with its history.
func (s *Store) Undelete(ctx context.Context, id int64) (string, error) {
	var d Past
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var b string
		if err := tx.QueryRowContext(ctx, "SELECT doc FROM trash WHERE id = ?", id).Scan(&b); errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w in the trash", ErrNotFound)
		} else if err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(b), &d); err != nil {
			return err
		}
		if other, err := find(ctx, tx, d.Path); err == nil {
			return fmt.Errorf("%w: %s is taken by %s now; move that one first", ErrConflict, d.Path, other.path)
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		var free []string // a former path may lead to another document by now
		for _, a := range d.Aliases {
			if _, err := find(ctx, tx, a); errors.Is(err, ErrNotFound) {
				free = append(free, a)
			} else if err != nil {
				return err
			}
		}
		d.Aliases = free
		doc, _, err := adopt(ctx, tx, d)
		if err != nil {
			return err
		}
		if err := derive(ctx, tx, doc, d.Path, d.Versions[len(d.Versions)-1].Body); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM trash WHERE id = ?", id)
		return err
	})
	return d.Path, err
}

// EraseTrash removes a deleted document for good.
func (s *Store) EraseTrash(ctx context.Context, id int64) error {
	return s.forGood(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "DELETE FROM trash WHERE id = ?", id)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return errors.Join(err, fmt.Errorf("%w in the trash", ErrNotFound))
		}
		return nil
	})
}
