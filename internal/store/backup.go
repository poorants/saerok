package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"modernc.org/sqlite"
)

// Contents says what a database file holds.
type Contents struct{ Documents, Revisions int }

var backupName = regexp.MustCompile(`^saerok-\d{8}T\d{6}Z\.db$`)

// Backup writes the whole database, history and members included, to a new
// file in dir, and checks it. Others may read and write meanwhile. If keep is
// not zero, only that many of the newest backups stay in dir.
func (s *Store) Backup(ctx context.Context, dir string, keep int) (string, Contents, error) {
	var none Contents
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", none, err
	}
	// SQLite accepts an empty file as the target, and this one is private.
	f, err := os.CreateTemp(dir, ".saerok-*.partial")
	if err != nil {
		return "", none, err
	}
	partial := f.Name()
	f.Close()
	defer os.Remove(partial)
	if _, err := s.db.ExecContext(ctx, "VACUUM INTO ?", partial); err != nil {
		return "", none, err
	}
	c, err := Inspect(ctx, partial)
	if err != nil {
		return "", none, fmt.Errorf("the backup is not usable: %w", err)
	}
	if f, err = os.OpenFile(partial, os.O_RDWR, 0); err != nil {
		return "", none, err
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return "", none, err
	}
	// Two in the same second must not replace each other.
	at := s.now().UTC()
	file := ""
	for ; ; at = at.Add(time.Second) {
		file = filepath.Join(dir, "saerok-"+at.Format("20060102T150405Z")+".db")
		if _, err := os.Lstat(file); errors.Is(err, os.ErrNotExist) {
			break
		} else if err != nil {
			return "", none, err
		}
	}
	if err := os.Rename(partial, file); err != nil {
		return "", none, err
	}
	// An empty database pushes no good backup out.
	if keep > 0 && c.Documents > 0 {
		err = prune(dir, filepath.Base(file), keep)
	}
	return file, c, err
}

// prune never removes the backup that was just made, even if a clock that was
// set back makes it look like the oldest.
func prune(dir, made string, keep int) error {
	entries, err := os.ReadDir(dir) // sorted by name, which is by time
	if err != nil {
		return err
	}
	var ours []string
	for _, e := range entries {
		if e.Type().IsRegular() && backupName.MatchString(e.Name()) && e.Name() != made {
			ours = append(ours, e.Name())
		}
	}
	for _, n := range ours[:max(0, len(ours)+1-keep)] {
		if err := os.Remove(filepath.Join(dir, n)); err != nil {
			return err
		}
	}
	return nil
}

// Inspect checks a backup without changing it: that SQLite finds it sound, and
// that every body still is what was saved.
func Inspect(ctx context.Context, file string) (Contents, error) {
	var c Contents
	if _, err := os.Stat(file); err != nil {
		return c, err
	}
	db, err := sql.Open("sqlite", uri(file, "mode=ro&immutable=1"))
	if err != nil {
		return c, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var schema, tables int
	if err := db.QueryRowContext(ctx, `SELECT user_version, (SELECT count(*) FROM sqlite_schema WHERE name IN ('docs', 'revisions', 'aliases')) FROM pragma_user_version`).Scan(&schema, &tables); err != nil {
		return c, err
	}
	if schema < 1 || tables != 3 {
		return c, errors.New("this is not a saerok database")
	}
	if schema > len(migrations) {
		return c, errNewer(schema)
	}
	for _, q := range []string{"PRAGMA integrity_check(1)", "SELECT 'a row points at nothing in ' || \"table\" FROM pragma_foreign_key_check"} {
		found, err := collect(ctx, db, scanString, q)
		if err != nil {
			return c, err
		}
		if len(found) > 0 && found[0] != "ok" {
			return c, errors.New("the file is damaged: " + found[0])
		}
	}
	for table, n := range map[string]*int{"docs": &c.Documents, "revisions": &c.Revisions} {
		rows, err := db.QueryContext(ctx, "SELECT path, body, sha256 FROM "+table)
		if err != nil {
			return c, err
		}
		for rows.Next() {
			var p, body, sha string
			if err = rows.Scan(&p, &body, &sha); err != nil {
				break
			}
			if hash(body) != sha {
				err = fmt.Errorf("the file is damaged: %s is not what was saved", p)
				break
			}
			*n++
		}
		if err = errors.Join(err, rows.Err(), rows.Close()); err != nil {
			return c, err
		}
	}
	if schema < 4 {
		return c, nil
	}
	ids, err := collect(ctx, db, scanString, "SELECT id FROM images")
	if err != nil {
		return c, err
	}
	for _, id := range ids {
		var b []byte
		if err := db.QueryRowContext(ctx, "SELECT jpeg FROM images WHERE id = ?", id).Scan(&b); err != nil {
			return c, err
		}
		if !strings.HasPrefix(hash(string(b)), id) {
			return c, fmt.Errorf("the file is damaged: image %s is not what was saved", id)
		}
	}
	return c, nil
}

// Restore replaces everything in this database with a backup. Other programs
// that have it open see the restored documents from their next query on.
func (s *Store) Restore(ctx context.Context, file string) (Contents, error) {
	c, err := Inspect(ctx, file)
	if err != nil {
		return c, err
	}
	if err := replace(ctx, s.db, file); err != nil {
		return c, err
	}
	return c, s.migrate(ctx) // the backup may be from an older version
}

// Undo brings back a backup if the database has been migrated since, by a
// version that then turned out not to work. This version could not open it any
// more, so it does not try. Without a migration nothing needs to be undone.
func Undo(ctx context.Context, file, backup string) error {
	if _, err := Inspect(ctx, backup); err != nil {
		return err
	}
	var is, was int
	db, err := sql.Open("sqlite", uri(file, "_pragma=busy_timeout(10000)"))
	if err != nil {
		return err
	}
	defer db.Close()
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&is); err != nil {
		return err
	}
	old, err := sql.Open("sqlite", uri(backup, "mode=ro&immutable=1"))
	if err != nil {
		return err
	}
	defer old.Close()
	if err := old.QueryRowContext(ctx, "PRAGMA user_version").Scan(&was); err != nil || is == was {
		return err
	}
	return replace(ctx, db, backup)
}

func replace(ctx context.Context, db *sql.DB, file string) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	err = conn.Raw(func(driver any) error {
		b, err := driver.(interface {
			NewRestore(string) (*sqlite.Backup, error)
		}).NewRestore(uri(file, "mode=ro&immutable=1"))
		if err != nil {
			return err
		}
		_, err = b.Step(-1) // one transaction: all of it or nothing
		return errors.Join(err, b.Finish())
	})
	return errors.Join(err, conn.Close())
}
