package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Change is one version of one document, as an entry in the feed.
type Change struct {
	Path, Title, Author, Note, At string
	Revision                      int64 // 0 is the current version
	First                         bool  // the version that created the document
}

// Changes lists the latest versions of all documents, newest first.
func (s *Store) Changes(ctx context.Context, limit, skip int) ([]Change, error) {
	return collect(ctx, s.db, func(r *sql.Rows) (Change, error) {
		var c Change
		return c, r.Scan(&c.Path, &c.Title, &c.Author, &c.Note, &c.At, &c.Revision, &c.First)
	}, `SELECT path, title, author, note, at, rev, first FROM (
		SELECT d.path, d.title, d.author, d.note, d.updated_at AS at, 0 AS rev,
			NOT EXISTS (SELECT 1 FROM revisions o WHERE o.doc_id = d.id) AS first, 9e18 AS ord FROM docs d
		UNION ALL SELECT d.path, d.title, r.author, r.note, r.created_at, r.id,
			NOT EXISTS (SELECT 1 FROM revisions o WHERE o.doc_id = r.doc_id AND o.id < r.id), r.id
			FROM revisions r JOIN docs d ON d.id = r.doc_id)
		ORDER BY at DESC, ord DESC, path LIMIT ? OFFSET ?`, limit, skip)
}

// Repo is one owner/repo pair that has documents.
type Repo struct {
	Owner, Repo, UpdatedAt string
	Documents              int
}

// Repos lists the repositories, the most recently written first.
func (s *Store) Repos(ctx context.Context) ([]Repo, error) {
	return collect(ctx, s.db, func(r *sql.Rows) (Repo, error) {
		var v Repo
		return v, r.Scan(&v.Owner, &v.Repo, &v.Documents, &v.UpdatedAt)
	}, "SELECT owner, repo, count(*), max(updated_at) FROM docs GROUP BY owner, repo ORDER BY 4 DESC, 1, 2")
}

// Entry is one document in a list.
type Entry struct{ Path, Title, Area, UpdatedAt string }

// List returns a repository's documents in path order.
func (s *Store) List(ctx context.Context, owner, repo string) ([]Entry, error) {
	return collect(ctx, s.db, func(r *sql.Rows) (Entry, error) {
		var e Entry
		return e, r.Scan(&e.Path, &e.Title, &e.Area, &e.UpdatedAt)
	}, "SELECT path, title, area, updated_at FROM docs WHERE owner = ? AND repo = ? ORDER BY path", owner, repo)
}

// Replace is Put for a person who has been looking at one version: base is the
// sha256 of that version, or empty for a document that must not exist yet.
func (s *Store) Replace(ctx context.Context, p, base, body, author, note string) (WriteResult, error) {
	var out WriteResult
	err := s.tx(ctx, func(tx *sql.Tx) error {
		doc, err := find(ctx, tx, p)
		switch {
		case errors.Is(err, ErrNotFound):
			if base != "" {
				return err
			}
		case err != nil:
			return err
		case base == "":
			return fmt.Errorf("%w: %s already exists", ErrConflict, doc.path)
		case doc.sha != base:
			return fmt.Errorf("%w: %s changed since you opened it", ErrConflict, doc.path)
		default:
			p = doc.path
		}
		out, err = s.write(ctx, tx, p, body, author, note)
		return err
	})
	return out, err
}

// Erase removes a document with its whole history, for good. Agents have no
// tool for it; it exists for a person who has to take something out, such as a
// password that was saved by mistake.
func (s *Store) Erase(ctx context.Context, p string) error {
	return s.forGood(ctx, func(tx *sql.Tx) error {
		doc, err := find(ctx, tx, p)
		if err != nil {
			return err
		}
		if err := eraseImages(ctx, tx, doc.id); err != nil {
			return err
		}
		if err := drop(ctx, tx, doc.id); err != nil {
			return err
		}
		// The search index keeps the words of a deleted row until it merges.
		for _, t := range []string{"chunk_fts", "doc_fts"} {
			if _, err := tx.ExecContext(ctx, "INSERT INTO "+t+"("+t+") VALUES ('optimize')"); err != nil {
				return err
			}
		}
		return nil
	})
}

// drop removes a document and all that belongs to it. Links that led to it
// wait for another document.
func drop(ctx context.Context, tx *sql.Tx, id int64) error {
	for _, q := range []string{
		"DELETE FROM chunk_fts WHERE rowid IN (SELECT id FROM chunks WHERE doc_id = ?)",
		"DELETE FROM chunks WHERE doc_id = ?",
		"DELETE FROM doc_fts WHERE rowid = ?",
		"DELETE FROM links WHERE src = ?",
		"UPDATE links SET dst = NULL WHERE dst = ?",
		"DELETE FROM revisions WHERE doc_id = ?",
		"DELETE FROM aliases WHERE doc_id = ?",
		"DELETE FROM votes WHERE doc_id = ?",
		"DELETE FROM docs WHERE id = ?",
	} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return err
		}
	}
	return resolveLinks(ctx, tx)
}

// forGood overwrites what f frees, instead of only marking it free.
func (s *Store) forGood(ctx context.Context, f func(*sql.Tx) error) error {
	if _, err := s.db.ExecContext(ctx, "PRAGMA secure_delete = ON"); err != nil {
		return err
	}
	defer s.db.ExecContext(context.WithoutCancel(ctx), "PRAGMA secure_delete = OFF")
	if err := s.tx(ctx, f); err != nil {
		return err
	}
	// Until a checkpoint the old pages are still in the write-ahead log.
	_, err := s.db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
	return err
}

// The roles of a shared server, each including the one before it.
const (
	Viewer = "viewer" // search and read
	Editor = "editor" // and write
	Admin  = "admin"  // and erase, and manage members
)

// Member is an account, or a Tailscale tag, that may use a shared server.
type Member struct{ ID, Role, AddedBy, AddedAt string }

// Members lists everyone who was let in. The owner is not in the list.
func (s *Store) Members(ctx context.Context) ([]Member, error) {
	return collect(ctx, s.db, func(r *sql.Rows) (Member, error) {
		var m Member
		return m, r.Scan(&m.ID, &m.Role, &m.AddedBy, &m.AddedAt)
	}, "SELECT id, role, added_by, added_at FROM members ORDER BY id")
}

// SetMember lets someone in, or changes what they may do.
func (s *Store) SetMember(ctx context.Context, id, role, by string) error {
	id = strings.ToLower(strings.TrimSpace(id))
	if name, tag := strings.CutPrefix(id, "tag:"); (tag && name == "") || (!tag && !strings.Contains(id, "@")) || strings.ContainsAny(id, " \t\r\n,") {
		return fmt.Errorf("%q is not a Tailscale account or tag; they look like alice@example.com and tag:ci", id)
	}
	if role != Viewer && role != Editor && role != Admin {
		return fmt.Errorf("unknown role %q", role)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO members (id, role, added_by, added_at) VALUES (?,?,?,?)
		ON CONFLICT (id) DO UPDATE SET role = excluded.role`, id, role, by, s.stamp())
	return err
}

// RemoveMember shuts someone out.
func (s *Store) RemoveMember(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM members WHERE id = ?", id)
	return err
}

// Device is a machine that has used a shared server.
type Device struct{ ID, Name, Login, FirstSeen, LastSeen string }

// SeeDevice notes that a device was here.
func (s *Store) SeeDevice(ctx context.Context, id, name, login string) error {
	now := s.stamp()
	_, err := s.db.ExecContext(ctx, `INSERT INTO devices (id, name, login, first_seen, last_seen) VALUES (?,?,?,?,?)
		ON CONFLICT (id) DO UPDATE SET name = excluded.name, login = excluded.login, last_seen = excluded.last_seen`, id, name, login, now, now)
	return err
}

// Devices lists the machines that have used the server, the latest first.
func (s *Store) Devices(ctx context.Context) ([]Device, error) {
	return collect(ctx, s.db, func(r *sql.Rows) (Device, error) {
		var d Device
		return d, r.Scan(&d.ID, &d.Name, &d.Login, &d.FirstSeen, &d.LastSeen)
	}, "SELECT id, name, login, first_seen, last_seen FROM devices ORDER BY last_seen DESC, name")
}
