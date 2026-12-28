// Package store keeps the documents in one SQLite file: bodies, their history,
// the link graph and the search index.
package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/poorants/saerok/internal/text"
)

// ErrNotFound is returned when a path names no document, not even a former one.
var ErrNotFound = errors.New("no such document")

// ErrConflict is returned when a write disagrees with what is stored.
var ErrConflict = errors.New("conflict")

// docs and revisions are the original. chunks, links and the two fts tables are
// derived from the bodies and can be rebuilt at any time.
const schemaV1 = `
CREATE TABLE docs (
  id INTEGER PRIMARY KEY,
  path TEXT NOT NULL UNIQUE,
  owner TEXT NOT NULL, repo TEXT NOT NULL, area TEXT NOT NULL,
  title TEXT NOT NULL, body TEXT NOT NULL, sha256 TEXT NOT NULL,
  created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
  author TEXT NOT NULL, note TEXT NOT NULL
);
CREATE TABLE revisions (
  id INTEGER PRIMARY KEY,
  doc_id INTEGER NOT NULL REFERENCES docs(id),
  path TEXT NOT NULL, body TEXT NOT NULL, sha256 TEXT NOT NULL,
  author TEXT NOT NULL, note TEXT NOT NULL, created_at TEXT NOT NULL
);
CREATE INDEX revisions_doc ON revisions(doc_id, id);
CREATE TABLE aliases (path TEXT PRIMARY KEY, doc_id INTEGER NOT NULL REFERENCES docs(id));
CREATE TABLE chunks (
  id INTEGER PRIMARY KEY,
  doc_id INTEGER NOT NULL REFERENCES docs(id),
  ord INTEGER NOT NULL, heading_path TEXT NOT NULL, body TEXT NOT NULL
);
CREATE INDEX chunks_doc ON chunks(doc_id, ord);
CREATE TABLE links (
  src INTEGER NOT NULL REFERENCES docs(id),
  name TEXT NOT NULL, kind TEXT NOT NULL,
  dst INTEGER REFERENCES docs(id),
  PRIMARY KEY (src, name, kind)
);
CREATE INDEX links_dst ON links(dst);
CREATE VIRTUAL TABLE chunk_fts USING fts5(head, body, tokenize="unicode61 remove_diacritics 0 tokenchars '_.-'");
CREATE VIRTUAL TABLE doc_fts USING fts5(name, tokenize="unicode61 remove_diacritics 0 tokenchars '_.-'");
`

// schemaV2 is for a server that several devices share.
const schemaV2 = `
CREATE TABLE members (id TEXT PRIMARY KEY, role TEXT NOT NULL, added_by TEXT NOT NULL, added_at TEXT NOT NULL);
CREATE TABLE devices (id TEXT PRIMARY KEY, name TEXT NOT NULL, login TEXT NOT NULL, first_seen TEXT NOT NULL, last_seen TEXT NOT NULL);
`

// migrations bring a database from version i to i+1. Never change one that was
// released; add another.
var migrations = []string{schemaV1, schemaV2, schemaV3, schemaV4, schemaV5}

// Store is one open database file. Several processes may share the file.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

// Open opens the database at file, creating it and its folder when missing.
func Open(ctx context.Context, file string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return nil, err
	}
	// Create the file ourselves so that it is private from its first byte.
	f, err := os.OpenFile(file, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	db, err := sql.Open("sqlite", uri(file, "_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_txlock=immediate"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, now: time.Now}
	// SQLite does not wait its turn to switch a new file to WAL, busy_timeout or
	// not, so two sessions that start together on a new database can collide.
	err = s.migrate(ctx)
	for end := time.Now().Add(10 * time.Second); busy(err) && time.Now().Before(end) && ctx.Err() == nil; {
		time.Sleep(20 * time.Millisecond)
		err = s.migrate(ctx)
	}
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("open %s: %w", file, err)
	}
	return s, nil
}

func uri(file, options string) string {
	u := url.URL{Scheme: "file", Opaque: (&url.URL{Path: filepath.ToSlash(file)}).EscapedPath(), RawQuery: options}
	return u.String()
}

func errNewer(schema int) error {
	return fmt.Errorf("the database was written by a newer saerok (schema %d, this one knows %d); upgrade saerok", schema, len(migrations))
}

func busy(err error) bool {
	var e *sqlite.Error
	return errors.As(err, &e) && e.Code()&0xff == sqlite3.SQLITE_BUSY
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate(ctx context.Context) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var v int
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
			return err
		}
		if v > len(migrations) {
			return errNewer(v)
		}
		if v == len(migrations) {
			return nil
		}
		for _, m := range migrations[v:] {
			if _, err := tx.ExecContext(ctx, m); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", len(migrations)))
		return err
	})
}

func (s *Store) tx(ctx context.Context, f func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// collect reads every row before returning: the store has one connection, so
// an open cursor would block the next query.
func collect[T any](ctx context.Context, q querier, scan func(*sql.Rows) (T, error), query string, args ...any) ([]T, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func scanString(r *sql.Rows) (string, error) {
	var s string
	err := r.Scan(&s)
	return s, err
}

func hash(body string) string {
	h := sha256.Sum256([]byte(body))
	return hex.EncodeToString(h[:])
}

func (s *Store) stamp() string { return s.now().UTC().Format(time.RFC3339) }

type row struct {
	id                               int64
	path, body, sha, updated         string
	title, author, note, owner, repo string
}

// find resolves a path, following the alias a move left behind.
func find(ctx context.Context, q querier, p string) (row, error) {
	const cols = "SELECT d.id, d.path, d.body, d.sha256, d.updated_at, d.title, d.author, d.note, d.owner, d.repo FROM docs d "
	var r row
	scan := func(sr *sql.Row) error {
		return sr.Scan(&r.id, &r.path, &r.body, &r.sha, &r.updated, &r.title, &r.author, &r.note, &r.owner, &r.repo)
	}
	err := scan(q.QueryRowContext(ctx, cols+"WHERE d.path = ?", p))
	if errors.Is(err, sql.ErrNoRows) {
		err = scan(q.QueryRowContext(ctx, cols+"JOIN aliases a ON a.doc_id = d.id WHERE a.path = ?", p))
	}
	if errors.Is(err, sql.ErrNoRows) {
		err = fmt.Errorf("%w: %s", ErrNotFound, p)
	}
	return r, err
}

// BrokenLink is a link that resolves to no document.
type BrokenLink struct {
	From string `json:"from,omitempty"`
	To   string `json:"to"`
	Kind string `json:"kind"`
}

// WriteResult says what a write did.
type WriteResult struct {
	Path        string       `json:"path"`
	Status      string       `json:"status"` // created | updated | unchanged | moved | deleted
	SHA256      string       `json:"sha256,omitempty"`
	BrokenLinks []BrokenLink `json:"broken_links,omitempty"`
	Warning     string       `json:"warning,omitempty"`
}

// Put saves a whole document, creating or replacing it. The replaced body goes
// to the history.
func (s *Store) Put(ctx context.Context, p, body, author, note string) (WriteResult, error) {
	var out WriteResult
	err := s.tx(ctx, func(tx *sql.Tx) (err error) {
		out, err = s.write(ctx, tx, p, body, author, note)
		return err
	})
	return out, err
}

func (s *Store) write(ctx context.Context, tx *sql.Tx, p, body, author, note string) (WriteResult, error) {
	addr, err := parsePath(p)
	if err != nil {
		return WriteResult{}, err
	}
	if strings.TrimSpace(body) == "" {
		return WriteResult{}, errors.New("the body is empty")
	}
	if strings.TrimSpace(note) == "" {
		return WriteResult{}, errors.New("a note is required: one line on why this change exists")
	}
	for _, i := range text.Images(body) {
		if i.Alt == "" || i.Alt == ImageHint {
			return WriteResult{}, fmt.Errorf("say between the brackets what image:%s shows: a search finds a picture only by those words", i.ID)
		}
	}
	if err := admit(ctx, tx, addr.owner); err != nil {
		return WriteResult{}, err
	}
	sha, now := hash(body), s.stamp()
	title := text.Title(body)
	if title == "" {
		title = strings.TrimSuffix(path.Base(p), ".md")
	}
	old, err := find(ctx, tx, p)
	switch {
	case errors.Is(err, ErrNotFound):
		res, err := tx.ExecContext(ctx, `INSERT INTO docs (path, owner, repo, area, title, body, sha256, created_at, updated_at, author, note)
			VALUES (?,?,?,?,?,?,?,?,?,?,?)`, p, addr.owner, addr.repo, addr.area, title, body, sha, now, now, author, note)
		if err != nil {
			return WriteResult{}, err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return WriteResult{}, err
		}
		out := WriteResult{Path: p, Status: "created", SHA256: sha}
		return s.finish(ctx, tx, id, p, body, out)
	case err != nil:
		return WriteResult{}, err
	case old.path != p:
		return WriteResult{}, fmt.Errorf("%w: %s moved to %s; write there", ErrConflict, p, old.path)
	case old.sha == sha:
		return WriteResult{Path: p, Status: "unchanged", SHA256: sha}, nil
	}
	if err := keep(ctx, tx, old); err != nil {
		return WriteResult{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE docs SET title=?, body=?, sha256=?, updated_at=?, author=?, note=? WHERE id=?`,
		title, body, sha, now, author, note, old.id); err != nil {
		return WriteResult{}, err
	}
	return s.finish(ctx, tx, old.id, p, body, WriteResult{Path: p, Status: "updated", SHA256: sha})
}

// keep files the current version under the author and note it was written with.
func keep(ctx context.Context, tx *sql.Tx, r row) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO revisions (doc_id, path, body, sha256, author, note, created_at) VALUES (?,?,?,?,?,?,?)`,
		r.id, r.path, r.body, r.sha, r.author, r.note, r.updated)
	return err
}

func (s *Store) finish(ctx context.Context, tx *sql.Tx, id int64, p, body string, out WriteResult) (WriteResult, error) {
	if err := derive(ctx, tx, id, p, body); err != nil {
		return out, err
	}
	broken, err := collect(ctx, tx, func(r *sql.Rows) (BrokenLink, error) {
		var b BrokenLink
		return b, r.Scan(&b.To, &b.Kind)
	}, "SELECT name, kind FROM links WHERE src = ? AND dst IS NULL ORDER BY name", id)
	if err != nil {
		return out, err
	}
	missing, err := missingImages(ctx, tx, body)
	if err != nil {
		return out, err
	}
	if broken = append(broken, missing...); len(broken) > 0 {
		out.BrokenLinks = broken
		out.Warning = "These links resolve to no document. Point each at an existing document, or make it plain text."
	}
	return out, nil
}

// derive rebuilds what is computed from one body: chunks, index rows, links.
func derive(ctx context.Context, tx *sql.Tx, id int64, p, body string) error {
	for _, q := range []string{
		"DELETE FROM chunk_fts WHERE rowid IN (SELECT id FROM chunks WHERE doc_id = ?)",
		"DELETE FROM chunks WHERE doc_id = ?",
		"DELETE FROM doc_fts WHERE rowid = ?",
		"DELETE FROM links WHERE src = ?",
	} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return err
		}
	}
	title := text.Title(body)
	terms := func(s string) string { return strings.Join(text.Lexemes(s), " ") }
	words := strings.NewReplacer("/", " ", "-", " ", "_", " ").Replace(strings.TrimSuffix(p, ".md"))
	if _, err := tx.ExecContext(ctx, "INSERT INTO doc_fts (rowid, name) VALUES (?,?)", id, terms(title+" "+words)); err != nil {
		return err
	}
	chunks := text.Chunks(body)
	if len(chunks) == 0 { // a document of headings alone must still be findable
		chunks = []text.Chunk{{HeadingPath: title, Body: strings.TrimSpace(body)}}
	}
	for i, c := range chunks {
		res, err := tx.ExecContext(ctx, "INSERT INTO chunks (doc_id, ord, heading_path, body) VALUES (?,?,?,?)", id, i, c.HeadingPath, c.Body)
		if err != nil {
			return err
		}
		cid, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO chunk_fts (rowid, head, body) VALUES (?,?,?)", cid, terms(title+" "+c.HeadingPath), terms(c.Body)); err != nil {
			return err
		}
	}
	wiki, rel := text.Links(body)
	for _, n := range wiki {
		if _, err := tx.ExecContext(ctx, "INSERT INTO links (src, name, kind) VALUES (?,?,'wiki')", id, n); err != nil {
			return err
		}
	}
	for _, n := range rel {
		if un, err := url.PathUnescape(n); err == nil {
			n = un
		}
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO links (src, name, kind) VALUES (?,?,'md')", id, path.Join(path.Dir(p), n)); err != nil {
			return err
		}
	}
	return resolveLinks(ctx, tx)
}

// resolveLinks connects every link that has no target yet, including older ones
// that were waiting for the document just written. A link that already
// resolved is never moved to another document.
func resolveLinks(ctx context.Context, tx *sql.Tx) error {
	type pending struct {
		src              int64
		name, kind, repo string
	}
	open, err := collect(ctx, tx, func(r *sql.Rows) (pending, error) {
		var p pending
		return p, r.Scan(&p.src, &p.name, &p.kind, &p.repo)
	}, "SELECT l.src, l.name, l.kind, d.repo FROM links l JOIN docs d ON d.id = l.src WHERE l.dst IS NULL")
	if err != nil || len(open) == 0 {
		return err
	}
	type target struct {
		id   int64
		repo string
		live bool
	}
	byPath, byStem := map[string]target{}, map[string][]target{}
	type named struct {
		target
		path string
	}
	all, err := collect(ctx, tx, func(r *sql.Rows) (named, error) {
		var n named
		return n, r.Scan(&n.id, &n.repo, &n.path, &n.live)
	}, `SELECT id, repo, path, 1 AS live FROM docs
		UNION ALL SELECT d.id, d.repo, a.path, 0 FROM aliases a JOIN docs d ON d.id = a.doc_id
		ORDER BY live DESC, path`)
	if err != nil {
		return err
	}
	for _, n := range all {
		if _, taken := byPath[n.path]; !taken {
			byPath[n.path] = n.target
		}
		stem := strings.TrimSuffix(path.Base(n.path), ".md")
		byStem[stem] = append(byStem[stem], n.target)
	}
	for _, l := range open {
		t, ok := byPath[l.name]
		if !ok && l.kind == "wiki" {
			if t, ok = byPath[l.name+".md"]; !ok && !strings.Contains(l.name, "/") {
				// The same name in several repos: the linking repo wins, then
				// shared, then the first path. Current names beat former ones.
				best := -1
				for _, c := range byStem[strings.TrimSuffix(l.name, ".md")] {
					score := 0
					if c.live {
						score += 4
					}
					if c.repo == l.repo {
						score += 2
					} else if c.repo == "shared" {
						score++
					}
					if score > best {
						best, t, ok = score, c, true
					}
				}
			}
		}
		if ok {
			if _, err := tx.ExecContext(ctx, "UPDATE links SET dst = ? WHERE src = ? AND name = ? AND kind = ?", t.id, l.src, l.name, l.kind); err != nil {
				return err
			}
		}
	}
	return nil
}

// Move renames, reclassifies or archives a document. The old path keeps
// leading to it.
func (s *Store) Move(ctx context.Context, from, to string) (WriteResult, error) {
	addr, err := parsePath(to)
	if err != nil {
		return WriteResult{}, err
	}
	out := WriteResult{Path: to, Status: "moved"}
	err = s.tx(ctx, func(tx *sql.Tx) error {
		doc, err := find(ctx, tx, from)
		if err != nil {
			return err
		}
		if err := admit(ctx, tx, addr.owner); err != nil {
			return err
		}
		if doc.path == to {
			out.Status = "unchanged"
			return nil
		}
		if other, err := find(ctx, tx, to); err == nil && other.id != doc.id {
			return fmt.Errorf("%w: %s already leads to %s", ErrConflict, to, other.path)
		} else if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM aliases WHERE path = ?", to); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE docs SET path=?, owner=?, repo=?, area=? WHERE id=?", to, addr.owner, addr.repo, addr.area, doc.id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO aliases (path, doc_id) VALUES (?,?)", doc.path, doc.id); err != nil {
			return err
		}
		out, err = s.finish(ctx, tx, doc.id, to, doc.body, out)
		return err
	})
	return out, err
}

// Edit replaces one part of a document, addressed by a heading or by an exact
// piece of its text.
type Edit struct {
	Section string
	Anchor  string
	Expect  *string
	Body    string
}

// Patch applies edits together or not at all. Every edit is resolved against
// the stored body, and anything ambiguous is refused rather than guessed.
func (s *Store) Patch(ctx context.Context, p, baseSHA string, edits []Edit, author, note string) (WriteResult, error) {
	var out WriteResult
	err := s.tx(ctx, func(tx *sql.Tx) error {
		doc, err := find(ctx, tx, p)
		if err != nil {
			return err
		}
		if baseSHA != "" && baseSHA != doc.sha {
			return fmt.Errorf("%w: %s changed since you read it; read it again", ErrConflict, doc.path)
		}
		body, err := applyEdits(doc.body, edits)
		if err != nil {
			return err
		}
		out, err = s.write(ctx, tx, doc.path, body, author, note)
		return err
	})
	return out, err
}

// Link is an edge of the document graph, seen from one document.
type Link struct {
	Path string `json:"path"`
	Name string `json:"name,omitempty"`
}

// Document is one document with its place in the graph.
type Document struct {
	Path      string     `json:"path"`
	Title     string     `json:"title"`
	SHA256    string     `json:"sha256"`
	UpdatedAt string     `json:"updated_at"`
	Author    string     `json:"author"`
	Body      string     `json:"body"`
	Outgoing  []Link     `json:"outgoing"`
	Backlinks []Link     `json:"backlinks"`
	Revisions []Revision `json:"revisions"`
}

// Get returns one document. A former path leads to the document's current one.
func (s *Store) Get(ctx context.Context, p string) (Document, error) {
	r, err := find(ctx, s.db, p)
	if err != nil {
		return Document{}, err
	}
	d := Document{Path: r.path, Title: r.title, SHA256: r.sha, UpdatedAt: r.updated, Author: r.author, Body: r.body}
	scan := func(r *sql.Rows) (Link, error) {
		var l Link
		return l, r.Scan(&l.Path, &l.Name)
	}
	if d.Outgoing, err = collect(ctx, s.db, scan, "SELECT COALESCE(d.path, ''), l.name FROM links l LEFT JOIN docs d ON d.id = l.dst WHERE l.src = ? ORDER BY l.name", r.id); err != nil {
		return d, err
	}
	if d.Backlinks, err = collect(ctx, s.db, scan, "SELECT DISTINCT d.path, '' FROM links l JOIN docs d ON d.id = l.src WHERE l.dst = ? AND l.src <> l.dst ORDER BY d.path", r.id); err != nil {
		return d, err
	}
	d.Revisions, err = s.Revisions(ctx, r.path, 5)
	return d, err
}

// Revision is one version of a document, the current one included.
type Revision struct {
	ID     int64  `json:"id"` // 0 is the current version
	At     string `json:"at"`
	Author string `json:"author"`
	Note   string `json:"note"`
	SHA256 string `json:"sha256"`
}

// Revisions lists a document's versions, newest first.
func (s *Store) Revisions(ctx context.Context, p string, limit int) ([]Revision, error) {
	r, err := find(ctx, s.db, p)
	if err != nil {
		return nil, err
	}
	old, err := collect(ctx, s.db, func(r *sql.Rows) (Revision, error) {
		var v Revision
		return v, r.Scan(&v.ID, &v.At, &v.Author, &v.Note, &v.SHA256)
	}, "SELECT id, created_at, author, note, sha256 FROM revisions WHERE doc_id = ? ORDER BY id DESC LIMIT ?", r.id, max(0, limit-1))
	if err != nil {
		return nil, err
	}
	return append([]Revision{{At: r.updated, Author: r.author, Note: r.note, SHA256: r.sha}}, old...), nil
}

// RevisionBody returns the text of one former version of a document.
func (s *Store) RevisionBody(ctx context.Context, p string, id int64) (string, error) {
	r, err := find(ctx, s.db, p)
	if err != nil {
		return "", err
	}
	var body string
	err = s.db.QueryRowContext(ctx, "SELECT body FROM revisions WHERE id = ? AND doc_id = ?", id, r.id).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("%w: revision %d of %s", ErrNotFound, id, r.path)
	}
	return body, err
}

// Integrity is the health of the link graph.
type Integrity struct {
	Documents   int          `json:"documents"`
	BrokenLinks []BrokenLink `json:"broken_links"`
	Orphans     []string     `json:"orphans"`    // nothing links to them
	WeakNodes   []string     `json:"weak_nodes"` // only hub documents link to them
}

// Integrity checks every link. README documents are hubs, so they are never
// orphans themselves, and an archived document may rest without links.
func (s *Store) Integrity(ctx context.Context) (Integrity, error) {
	var out Integrity
	err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM docs").Scan(&out.Documents)
	if err != nil {
		return out, err
	}
	if out.BrokenLinks, err = collect(ctx, s.db, func(r *sql.Rows) (BrokenLink, error) {
		var b BrokenLink
		return b, r.Scan(&b.From, &b.To, &b.Kind)
	}, "SELECT d.path, l.name, l.kind FROM links l JOIN docs d ON d.id = l.src WHERE l.dst IS NULL ORDER BY d.path, l.name"); err != nil {
		return out, err
	}
	images, err := collect(ctx, s.db, scanString, "SELECT id FROM images")
	if err != nil {
		return out, err
	}
	refs, err := imageRefs(ctx, s.db)
	if err != nil {
		return out, err
	}
	for _, id := range slices.Sorted(maps.Keys(refs)) {
		if !slices.Contains(images, id) {
			for _, p := range refs[id] {
				out.BrokenLinks = append(out.BrokenLinks, BrokenLink{From: p, To: "image:" + id, Kind: "image"})
			}
		}
	}
	const doc = "SELECT d.path FROM docs d WHERE d.path NOT LIKE '%/README.md' AND d.area <> 'archives' AND "
	const linked = "EXISTS (SELECT 1 FROM links l WHERE l.dst = d.id AND l.src <> d.id"
	if out.Orphans, err = collect(ctx, s.db, scanString, doc+"NOT "+linked+") ORDER BY d.path"); err != nil {
		return out, err
	}
	out.WeakNodes, err = collect(ctx, s.db, scanString, doc+linked+") AND NOT "+linked+" AND l.kind = 'wiki') ORDER BY d.path")
	return out, err
}

// Each calls f with every document's path and body, in path order.
func (s *Store) Each(ctx context.Context, f func(path, body string) error) error {
	paths, err := collect(ctx, s.db, scanString, "SELECT path FROM docs ORDER BY path")
	if err != nil {
		return err
	}
	for _, p := range paths {
		r, err := find(ctx, s.db, p)
		if err != nil {
			return err
		}
		if err := f(r.path, r.body); err != nil {
			return err
		}
	}
	return nil
}
