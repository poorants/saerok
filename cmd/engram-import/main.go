// Command engram-import moves a whole engram store into Saerok: documents,
// their history, former paths and votes. It reads a backup of engram, the .sql.gz file
// that engram's server/deploy/backup.sh writes, and never touches engram.
//
//	go run ./cmd/engram-import engram-20260301-030000.sql.gz new.db
package main

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/poorants/saerok/internal/store"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: engram-import <engram backup .sql.gz> <new Saerok database>")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, "engram-import:", err)
		os.Exit(1)
	}
}

func run(from, to string) error {
	if _, err := os.Stat(to); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s already exists; name a new file", to)
	}
	f, err := os.Open(from)
	if err != nil {
		return err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	docs, left, err := read(z)
	if err != nil {
		return err
	}
	ctx := context.Background()
	s, err := store.Open(ctx, to)
	if err != nil {
		return err
	}
	defer s.Close()
	c, err := s.Adopt(ctx, docs)
	if err != nil {
		return err
	}
	fmt.Printf("%d documents, %d earlier versions, %d former paths, %d votes\n", c.Documents, c.Revisions, c.Aliases, c.Votes)
	votes := 0
	for _, d := range docs {
		votes += len(d.Votes)
	}
	if votes > c.Votes {
		fmt.Printf("%d votes were repeats: the same person, document, question and day\n", votes-c.Votes)
	}
	for _, l := range left {
		fmt.Println("left behind:", l)
	}
	return nil
}

type record map[string]string

// read takes the tables that hold what exists nowhere else.
func read(r io.Reader) ([]store.Past, []string, error) {
	tables := map[string][]record{"docs": nil, "revisions": nil, "aliases": nil, "feedback": nil, "searches": nil}
	seen := map[string]bool{}
	in := bufio.NewReaderSize(r, 1<<20)
	var table string
	var columns []string
	for {
		line, err := in.ReadString('\n')
		if err == io.EOF && line == "" {
			break
		}
		if err != nil {
			return nil, nil, err // a backup that was cut short, too
		}
		line = strings.TrimSuffix(line, "\n")
		if columns == nil {
			if rest, ok := strings.CutPrefix(line, "COPY public."); ok {
				name, list, ok := strings.Cut(rest, " (")
				list, _, end := strings.Cut(list, ") FROM stdin;")
				if !ok || !end {
					return nil, nil, fmt.Errorf("cannot read %q", line)
				}
				table, columns = name, strings.Split(list, ", ")
				seen[table] = true
			}
			continue
		}
		if line == `\.` {
			columns = nil
			continue
		}
		if _, wanted := tables[table]; !wanted {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) != len(columns) {
			return nil, nil, fmt.Errorf("a row of %s has %d fields, not %d", table, len(fields), len(columns))
		}
		rec := record{}
		for i, c := range columns {
			if table == "searches" && c != "id" && c != "q" {
				continue
			}
			if fields[i] != `\N` {
				rec[c] = unescape(fields[i])
			}
		}
		tables[table] = append(tables[table], rec)
	}
	for t := range tables {
		if !seen[t] {
			return nil, nil, fmt.Errorf("this is not a backup of engram: it has no table %s", t)
		}
	}
	return assemble(tables)
}

var escapes = strings.NewReplacer(`\\`, `\`, `\n`, "\n", `\t`, "\t", `\r`, "\r", `\b`, "\b", `\f`, "\f", `\v`, "\v")

func unescape(s string) string { return escapes.Replace(s) }

func assemble(tables map[string][]record) ([]store.Past, []string, error) {
	byDoc := func(table string) map[string][]record {
		out := map[string][]record{}
		for _, r := range tables[table] {
			out[r["doc_id"]] = append(out[r["doc_id"]], r)
		}
		return out
	}
	history, aliases, votes := byDoc("revisions"), byDoc("aliases"), byDoc("feedback")
	questions := map[string]string{}
	for _, r := range tables["searches"] {
		questions[r["id"]] = r["q"]
	}
	var fail error
	at := func(r record, column string) string {
		t, err := time.Parse("2006-01-02 15:04:05.999999999-07", r[column])
		if err != nil {
			fail = errors.Join(fail, err)
		}
		return t.UTC().Format(time.RFC3339)
	}
	sound := func(r record) {
		if h := sha256.Sum256([]byte(r["body"])); hex.EncodeToString(h[:]) != r["sha256"] {
			fail = errors.Join(fail, fmt.Errorf("%s %s is not what engram saved", r["path"], r["id"]))
		}
	}
	var docs []store.Past
	var left []string
	for _, d := range tables["docs"] {
		sound(d)
		revisions := history[d["id"]]
		delete(history, d["id"])
		if d["deleted_at"] != "" {
			left = append(left, fmt.Sprintf("%s, deleted in engram, with %d earlier versions", d["path"], len(revisions)))
			continue
		}
		slices.SortFunc(revisions, func(a, b record) int { // bigserial ids, as text
			if len(a["id"]) != len(b["id"]) {
				return len(a["id"]) - len(b["id"])
			}
			return strings.Compare(a["id"], b["id"])
		})
		// engram files the body that was replaced with the author and note of
		// the write that replaced it. Saerok files a body with its own. So each
		// body takes the author and note of the revision before it, and nobody
		// is on record for the first.
		p := store.Past{Path: d["path"]}
		next := store.PastVersion{Author: "unknown", Note: "first version; engram did not record who wrote it", At: at(d, "created_at")}
		for _, r := range revisions {
			sound(r)
			next.Path, next.Body = r["path"], r["body"]
			p.Versions = append(p.Versions, next)
			next = store.PastVersion{Author: r["author"], Note: r["note"], At: at(r, "created_at")}
		}
		next.Path, next.Body, next.At = d["path"], d["body"], at(d, "updated_at")
		p.Versions = append(p.Versions, next)
		for _, a := range aliases[d["id"]] {
			if a["path"] != d["path"] {
				p.Aliases = append(p.Aliases, a["path"])
			}
		}
		for _, v := range votes[d["id"]] {
			p.Votes = append(p.Votes, store.PastVote{Kind: v["kind"], Question: questions[v["search_id"]], Author: v["author"], Note: v["note"], At: at(v, "created_at")})
		}
		docs = append(docs, p)
	}
	for _, revisions := range history {
		left = append(left, fmt.Sprintf("%s, removed from engram, with %d earlier versions", revisions[0]["path"], len(revisions)))
	}
	slices.Sort(left)
	return docs, left, fail
}
