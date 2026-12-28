package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"modernc.org/sqlite"
)

// Scope is the part of the documents that may leave. An entry is a path or the
// beginning of one, in whole names: owner, owner/repo, owner/repo/area, and so
// on down to one document. All shares every document. Hide wins over both.
type Scope struct {
	All         bool
	Share, Hide []string
}

// where is the scope as an SQL condition on docs.path.
func (c Scope) where() (string, error) {
	any := func(entries []string) (string, error) {
		parts := make([]string, len(entries))
		for i, e := range entries {
			e = strings.TrimSuffix(e, "/")
			if e == "" || strings.HasPrefix(e, "/") || strings.ContainsAny(e, "\x00\n\r*") {
				return "", fmt.Errorf("%q is not a path; write owner, owner/repo, owner/repo/area or a document", entries[i])
			}
			q := "'" + strings.ReplaceAll(e, "'", "''") + "'"
			parts[i] = fmt.Sprintf("path = %s OR substr(path, 1, length(%s) + 1) = %s || '/'", q, q, q)
		}
		return "(" + strings.Join(parts, " OR ") + ")", nil
	}
	out, err := "1", error(nil)
	switch {
	case c.All && len(c.Share) > 0:
		return "", errors.New("share everything, or name what to share, not both")
	case len(c.Share) > 0:
		out, err = any(c.Share)
	case !c.All:
		return "", errors.New("nothing is shared")
	}
	if err != nil || len(c.Hide) == 0 {
		return out, err
	}
	hide, err := any(c.Hide)
	return out + " AND NOT " + hide, err
}

// scoped opens connections that cannot see more than a scope. Its views carry
// the names of the tables, and SQLite looks in temp first, so every query of
// this package goes through them. One that forgets about the scope is still
// held to it. They belong to a connection, so each new one gets them before
// anything else can use it.
type scoped struct {
	driver.Connector
	views []string
}

func (c scoped) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	x, ok := conn.(driver.ExecerContext)
	if !ok {
		conn.Close()
		return nil, errors.New("the database driver cannot set up a scope")
	}
	for _, v := range c.views {
		if _, err := x.ExecContext(ctx, v, nil); err != nil {
			conn.Close()
			return nil, err
		}
	}
	return conn, nil
}

// OpenShared opens an existing database to read only what is in the scope, as
// it is at each moment. Earlier versions, people and devices are never in it,
// and what looks like a secret is hidden before anything can read or cut it.
func OpenShared(ctx context.Context, file string, c Scope) (*Store, error) {
	where, err := c.where()
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(file); err != nil {
		return nil, fmt.Errorf("there is no database to share: %w", err)
	}
	base, err := sqlite.NewConnector(uri(file, "mode=ro&_pragma=busy_timeout(10000)"))
	if err != nil {
		return nil, err
	}
	none := func(table string) string {
		return "CREATE TEMP VIEW " + table + " AS SELECT * FROM main." + table + " WHERE 0"
	}
	db := sql.OpenDB(scoped{base, []string{
		"CREATE TEMP VIEW docs AS SELECT id, path, owner, repo, area, saerok_mask(title) AS title, saerok_mask(body) AS body, sha256, created_at, updated_at, author, saerok_mask(note) AS note FROM main.docs WHERE " + where,
		"CREATE TEMP VIEW aliases AS SELECT * FROM main.aliases WHERE doc_id IN (SELECT id FROM temp.docs)",
		"CREATE TEMP VIEW chunks AS SELECT id, doc_id, ord, saerok_mask(heading_path) AS heading_path, saerok_mask(body) AS body FROM main.chunks WHERE doc_id IN (SELECT id FROM temp.docs)",
		"CREATE TEMP VIEW links AS SELECT * FROM main.links WHERE src IN (SELECT id FROM temp.docs)",
		"CREATE TEMP VIEW votes AS SELECT * FROM main.votes WHERE doc_id IN (SELECT id FROM temp.docs)",
		"CREATE TEMP VIEW images AS SELECT * FROM main.images i WHERE EXISTS (SELECT 1 FROM main.docs WHERE (" + where + ") AND instr(body, '](image:' || i.id || ')') > 0)",
		none("revisions"), none("members"), none("devices"), none("owners"), none("trash"),
		"PRAGMA query_only = 1",
	}})
	db.SetMaxOpenConns(1)
	s := &Store{db: db, now: time.Now}
	if err := s.shareable(ctx, c); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) shareable(ctx context.Context, c Scope) error {
	var v int
	if err := s.db.QueryRowContext(ctx, "PRAGMA main.user_version").Scan(&v); err != nil {
		return err
	}
	if v > len(migrations) {
		return errNewer(v)
	}
	if v < len(migrations) {
		return errors.New("the database is of an older saerok; start the server of this version once, then try again")
	}
	// A misspelt entry must not pass: hidden documents would go out.
	for _, list := range [][]string{c.Share, c.Hide} {
		for _, e := range list {
			where, err := Scope{Share: []string{e}}.where()
			if err != nil {
				return err
			}
			var n int
			if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM (SELECT 1 FROM main.docs WHERE "+where+" LIMIT 1)").Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return fmt.Errorf("no document is under %q; check the spelling", e)
			}
		}
	}
	return nil
}

// holds says whether a path is in the scope, as where does in SQL.
func (c Scope) holds(p string) bool {
	under := func(entries []string) bool {
		return slices.ContainsFunc(entries, func(e string) bool {
			e = strings.TrimSuffix(e, "/")
			return p == e || strings.HasPrefix(p, e+"/")
		})
	}
	return (c.All || under(c.Share)) && !under(c.Hide)
}

// Door changes documents for a caller who sees only a scope of them. What the
// caller cannot read cannot be changed either, and no answer tells of it.
type Door struct {
	seen  *Store // what the caller reads
	all   *Store
	scope Scope
}

// OpenDoor opens the database to change what is in the scope. seen is what
// OpenShared gave for the same scope.
func OpenDoor(ctx context.Context, file string, c Scope, seen *Store) (*Door, error) {
	all, err := Open(ctx, file)
	if err != nil {
		return nil, err
	}
	return &Door{seen: seen, all: all, scope: c}, nil
}

// Close closes what OpenDoor opened.
func (d *Door) Close() error { return d.all.Close() }

var errOutside = errors.New("this place is not open to you; ask the person to make the change where all documents can be reached")

// visible finds a document as the caller sees it. A path that is free is
// ErrNotFound; one that is taken by something hidden is errOutside.
func (d *Door) visible(ctx context.Context, p string) (row, error) {
	r, err := find(ctx, d.seen.db, p)
	if !errors.Is(err, ErrNotFound) {
		return r, err
	}
	if !d.scope.holds(p) {
		return r, errOutside
	}
	if _, hidden := find(ctx, d.all.db, p); hidden == nil {
		return r, errOutside
	}
	return r, err
}

func (d *Door) free(ctx context.Context, p string) error {
	if !d.scope.holds(p) {
		return errOutside
	}
	if _, err := d.visible(ctx, p); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	return nil
}

// plain leaves out what says something about hidden text.
func plain(r WriteResult, err error) (WriteResult, error) {
	r.SHA256 = ""
	return r, err
}

var errHidden = fmt.Errorf("%w: %q stands for text that is hidden from you, so it cannot be written, replaced or removed here. Change another part, or ask the person to do it where the text can be seen", ErrConflict, Masked)

// Put is Store.Put inside the scope.
func (d *Door) Put(ctx context.Context, p, body, author, note string) (WriteResult, error) {
	if strings.Contains(body, Masked) {
		return WriteResult{}, errHidden
	}
	if err := d.free(ctx, p); err != nil {
		return WriteResult{}, err
	}
	if r, err := d.visible(ctx, p); err == nil && strings.Contains(r.body, Masked) {
		return WriteResult{}, fmt.Errorf("%w. Use brain_patch", errHidden)
	}
	return plain(d.all.Put(ctx, p, body, author, note))
}

// Patch is Store.Patch inside the scope. The edits are first tried on the text
// the caller can see, so that neither a match nor an error tells what is hidden.
func (d *Door) Patch(ctx context.Context, p, baseSHA string, edits []Edit, author, note string) (WriteResult, error) {
	r, err := d.visible(ctx, p)
	if err != nil {
		return WriteResult{}, err
	}
	if baseSHA != "" && baseSHA != r.sha {
		return WriteResult{}, fmt.Errorf("%w: %s changed since you read it; read it again", ErrConflict, r.path)
	}
	after, err := applyEdits(r.body, edits)
	if err != nil {
		return WriteResult{}, err
	}
	checked := slices.Clone(edits)
	for i, e := range edits {
		if strings.Contains(e.Body, Masked) {
			return WriteResult{}, errHidden
		}
		checked[i].Expect = nil // it was compared above, with what the caller sees
	}
	if strings.Count(after, Masked) != strings.Count(r.body, Masked) {
		return WriteResult{}, errHidden
	}
	return plain(d.all.Patch(ctx, r.path, r.sha, checked, author, note))
}

// Move is Store.Move inside the scope.
func (d *Door) Move(ctx context.Context, from, to string) (WriteResult, error) {
	r, err := d.visible(ctx, from)
	if err != nil {
		return WriteResult{}, err
	}
	if err := d.free(ctx, to); err != nil {
		return WriteResult{}, err
	}
	return plain(d.all.Move(ctx, r.path, to))
}

// Delete is Store.Delete inside the scope.
func (d *Door) Delete(ctx context.Context, p, author, note string) (WriteResult, error) {
	r, err := d.visible(ctx, p)
	if err != nil {
		return WriteResult{}, err
	}
	out, err := d.all.Delete(ctx, r.path, author, note)
	out.BrokenLinks = slices.DeleteFunc(out.BrokenLinks, func(b BrokenLink) bool { return !d.scope.holds(b.From) })
	if len(out.BrokenLinks) == 0 {
		out.Warning = ""
	}
	return plain(out, err)
}

// Vote is Store.Vote inside the scope.
func (d *Door) Vote(ctx context.Context, paths []string, kind, question, author, note string) ([]VoteResult, error) {
	var known []string
	out := []VoteResult{}
	for _, p := range paths {
		if r, err := d.visible(ctx, p); err == nil {
			known = append(known, r.path)
		} else if errors.Is(err, ErrNotFound) || errors.Is(err, errOutside) {
			out = append(out, VoteResult{p, "no such document"})
		} else {
			return nil, err
		}
	}
	if len(known) == 0 && len(paths) > 0 {
		return out, nil
	}
	got, err := d.all.Vote(ctx, known, kind, question, author, note)
	return append(got, out...), err
}

// Revisions is Store.Revisions inside the scope, without the names of people.
func (d *Door) Revisions(ctx context.Context, p string, limit int) ([]Revision, error) {
	r, err := d.visible(ctx, p)
	if err != nil {
		return nil, err
	}
	out, err := d.all.Revisions(ctx, r.path, limit)
	for i := range out {
		out[i].Author, out[i].SHA256, out[i].Note = "", "", mask(out[i].Note)
	}
	return out, err
}

// RevisionBody is Store.RevisionBody inside the scope.
func (d *Door) RevisionBody(ctx context.Context, p string, id int64) (string, error) {
	r, err := d.visible(ctx, p)
	if err != nil {
		return "", err
	}
	body, err := d.all.RevisionBody(ctx, r.path, id)
	return mask(body), err
}
