package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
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
		none("revisions"), none("members"), none("devices"), none("owners"),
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
