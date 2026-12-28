// Package connector lets the Claude apps, which call from Anthropic's servers,
// search, read and, if the owner wants, change the documents. It is an OAuth 2.1 authorization server and
// resource server in one, as small as that can be: one client, which is Claude,
// one redirect address, one kind of grant. Who the person is comes from
// Tailscale: they say yes on a page that only their tailnet reaches.
package connector

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/poorants/saerok/internal/store"
)

const (
	// Client is how Claude names itself, and Callback the only address it may
	// send people back to. Both are in the document at Client.
	Client   = "https://claude.ai/oauth/mcp-oauth-client-metadata"
	Callback = "https://claude.ai/api/mcp/auth_callback"

	Port = 7237 // on 127.0.0.1

	codeLife    = time.Minute
	accessLife  = 15 * time.Minute
	refreshLife = 30 * 24 * time.Hour  // from the last use
	grantLife   = 180 * 24 * time.Hour // then the person is asked again
	grace       = 30 * time.Second     // for two requests that renew at the same time
	keepUses    = 500
)

const schema = `
CREATE TABLE IF NOT EXISTS settings (id INTEGER PRIMARY KEY CHECK (id = 1), json TEXT NOT NULL, problem TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS grants (id INTEGER PRIMARY KEY, who TEXT NOT NULL, created INTEGER NOT NULL, used INTEGER NOT NULL, ended INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS codes (hash TEXT PRIMARY KEY, who TEXT NOT NULL, challenge TEXT NOT NULL, expires INTEGER NOT NULL, grant_id INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS tokens (hash TEXT PRIMARY KEY, grant_id INTEGER NOT NULL, refresh INTEGER NOT NULL, expires INTEGER NOT NULL, used INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS uses (id INTEGER PRIMARY KEY, at INTEGER NOT NULL, who TEXT NOT NULL, tool TEXT NOT NULL, what TEXT NOT NULL, bytes INTEGER NOT NULL);
`

// State is what the connector remembers. It has its own file, so that the
// process that faces the internet opens the documents to write only when the
// owner allowed changes.
type State struct {
	db        *sql.DB
	documents string // the file with the documents
	now       func() time.Time
}

// Settings are what the owner chose.
type Settings struct {
	On    bool
	URL   string // the public address, as in https://kb.example.com/mcp
	All   bool
	Share []string
	Hide  []string
	Write bool   // also change, move and delete what may be read
	Limit int    // KB in an hour
	Home  string // where this server is in the tailnet; the server fills it in
}

// Open opens the connector's file, which is beside the documents.
func Open(ctx context.Context, documents string) (*State, error) {
	file := strings.TrimSuffix(documents, filepath.Ext(documents)) + "-connector.db"
	f, err := os.OpenFile(file, os.O_CREATE|os.O_RDWR, 0o600) // private from its first byte
	if err != nil {
		return nil, err
	}
	f.Close()
	u := url.URL{Scheme: "file", Opaque: (&url.URL{Path: filepath.ToSlash(file)}).EscapedPath(), RawQuery: "_pragma=busy_timeout(10000)&_txlock=immediate"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("open %s: %w", file, err)
	}
	return &State{db: db, documents: documents, now: time.Now}, nil
}

func (s *State) Close() error { return s.db.Close() }

// Settings returns the settings, and why the connector is not running although
// it is on, if it said so.
func (s *State) Settings(ctx context.Context) (Settings, string, error) {
	c := Settings{Limit: 400}
	var text, problem string
	err := s.db.QueryRowContext(ctx, "SELECT json, problem FROM settings").Scan(&text, &problem)
	if errors.Is(err, sql.ErrNoRows) {
		return c, "", nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(text), &c)
	}
	return c, problem, err
}

// Save checks and keeps the settings. With another public address every
// connection ends, because the tokens were for the old one.
func (s *State) Save(ctx context.Context, c Settings) error {
	var err error
	if c.URL != "" || c.On {
		if c.URL, err = publicURL(c.URL); err != nil {
			return err
		}
	}
	if c.Limit < 1 {
		return errors.New("the limit is how many KB may be read in an hour, so at least 1")
	}
	if c.On {
		if _, err := s.Count(ctx, c); err != nil {
			return err
		}
	}
	old, _, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	if old.URL != c.URL {
		if err := s.End(ctx, 0, ""); err != nil {
			return err
		}
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, "INSERT INTO settings (id, json) VALUES (1, ?) ON CONFLICT (id) DO UPDATE SET json = excluded.json, problem = ''", string(b))
	return err
}

// Problem notes why the connector could not run.
func (s *State) Problem(ctx context.Context, text string) {
	s.db.ExecContext(ctx, "UPDATE settings SET problem = ?", text)
}

var hostName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z][a-z0-9-]*[a-z0-9]$`)

// publicURL takes what a person types: a name, or an address.
func publicURL(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("the public address is missing, such as kb.example.com")
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	switch {
	case err != nil:
		return "", fmt.Errorf("%q is not an address", s)
	case u.Scheme != "https":
		return "", errors.New("the public address has to begin with https://")
	case u.Port() != "" && u.Port() != "443":
		return "", errors.New("Claude only connects to port 443, so the public address cannot have another one")
	case u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/" && u.Path != "/mcp"):
		return "", errors.New("the public address is a name only, such as kb.example.com")
	}
	host := strings.ToLower(u.Hostname())
	if !hostName.MatchString(host) {
		return "", fmt.Errorf("%q is not a public name, such as kb.example.com", host)
	}
	return "https://" + host + "/mcp", nil
}

func (c Settings) scope() store.Scope { return store.Scope{All: c.All, Share: c.Share, Hide: c.Hide} }

// Origin is the public address without the path. It names the issuer.
func (c Settings) Origin() string { return strings.TrimSuffix(c.URL, "/mcp") }

// Documents opens what may be read.
func (s *State) Documents(ctx context.Context, c Settings) (*store.Store, error) {
	return store.OpenShared(ctx, s.documents, c.scope())
}

// Door opens the same documents to be changed, if the owner allowed that.
func (s *State) Door(ctx context.Context, c Settings, seen *store.Store) (*store.Door, error) {
	if !c.Write {
		return nil, nil
	}
	return store.OpenDoor(ctx, s.documents, c.scope(), seen)
}

// Count says how many documents may be read with these settings.
func (s *State) Count(ctx context.Context, c Settings) (int, error) {
	d, err := s.Documents(ctx, c)
	if err != nil {
		return 0, err
	}
	defer d.Close()
	n := 0
	return n, errors.Join(d.Each(ctx, func(string, string) error { n++; return nil }), nil)
}

// Reach asks for the connector at its public address, as Claude will.
func (s *State) Reach(ctx context.Context, c Settings) error {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, "GET", c.Origin()+resourceMeta, nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		var dns *net.DNSError
		if errors.As(err, &dns) {
			return fmt.Errorf("the name %s does not lead anywhere yet", r.URL.Host)
		}
		return fmt.Errorf("%s did not answer: %w", r.URL.Host, errors.Unwrap(err))
	}
	defer res.Body.Close()
	var m struct{ Resource string }
	if json.NewDecoder(http.MaxBytesReader(nil, res.Body, 1<<16)).Decode(&m) != nil || m.Resource != c.URL {
		return fmt.Errorf("%s answers, but it is not this connector (status %d). Point it to http://127.0.0.1:%d", r.URL.Host, res.StatusCode, Port)
	}
	return nil
}

// Request is what Claude asks for on behalf of a person.
type Request struct{ State, Challenge string }

// Asked checks an authorization request. Nothing is sent back to the address
// in it before that address is known to be Claude's.
func (c Settings) Asked(q url.Values) (Request, error) {
	for k, v := range q {
		if len(v) > 1 {
			return Request{}, fmt.Errorf("the request has %q twice", k)
		}
	}
	switch challenge, err := base64.RawURLEncoding.DecodeString(q.Get("code_challenge")); {
	case !c.On:
		return Request{}, errors.New("the connector is off")
	case q.Get("client_id") != Client:
		return Request{}, errors.New("only Claude can be connected, and this request is from another program")
	case q.Get("redirect_uri") != Callback:
		return Request{}, errors.New("the request would send you to another address than Claude's")
	case q.Get("response_type") != "code":
		return Request{}, errors.New("the request is of a kind that is not supported")
	case q.Get("code_challenge_method") != "S256" || err != nil || len(challenge) != sha256.Size:
		return Request{}, errors.New("the request lacks its protection against theft (PKCE with S256)")
	case q.Has("resource") && q.Get("resource") != c.URL:
		return Request{}, fmt.Errorf("the request is for %q, and this is %s", q.Get("resource"), c.URL)
	case len(q.Get("state")) > 4096:
		return Request{}, errors.New("the request is too long")
	}
	return Request{State: q.Get("state"), Challenge: q.Get("code_challenge")}, nil
}

// Allow answers a request with yes, and returns where to send the browser.
func (s *State) Allow(ctx context.Context, c Settings, r Request, who string) (string, error) {
	code := secret()
	_, err := s.db.ExecContext(ctx, "INSERT INTO codes (hash, who, challenge, expires) VALUES (?, ?, ?, ?)", hash(code), who, r.Challenge, s.now().Add(codeLife).Unix())
	return c.back(r, "code", code), err
}

// Deny is where to send the browser after a no.
func (c Settings) Deny(r Request) string { return c.back(r, "error", "access_denied") }

func (c Settings) back(r Request, key, value string) string {
	q := url.Values{key: {value}, "iss": {c.Origin()}}
	if r.State != "" {
		q.Set("state", r.State)
	}
	return Callback + "?" + q.Encode()
}

// Tokens is a new pair.
type Tokens struct{ Access, Refresh string }

// ErrGrant is the answer to a code or token that is wrong, old or used up.
var ErrGrant = errors.New("invalid_grant")

// Redeem turns a code into tokens. A code that comes twice was seen by someone
// else, so what it gave is taken back.
func (s *State) Redeem(ctx context.Context, code, verifier string) (Tokens, error) {
	return s.inTx(ctx, func(tx *sql.Tx) (t Tokens, err error) {
		var who, challenge string
		var expires, grant int64
		err = tx.QueryRowContext(ctx, "SELECT who, challenge, expires, grant_id FROM codes WHERE hash = ?", hash(code)).Scan(&who, &challenge, &expires, &grant)
		if errors.Is(err, sql.ErrNoRows) {
			return t, ErrGrant
		} else if err != nil {
			return t, err
		}
		if grant != 0 {
			return t, s.end(ctx, tx, grant)
		}
		now := s.now()
		sum := sha256.Sum256([]byte(verifier))
		if expires <= now.Unix() || len(verifier) < 43 || len(verifier) > 128 ||
			subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(challenge)) != 1 {
			if _, err := tx.ExecContext(ctx, "DELETE FROM codes WHERE hash = ?", hash(code)); err != nil {
				return t, err
			}
			return t, ErrGrant
		}
		res, err := tx.ExecContext(ctx, "INSERT INTO grants (who, created, used) VALUES (?, ?, ?)", who, now.Unix(), now.Unix())
		if err != nil {
			return t, err
		}
		if grant, err = res.LastInsertId(); err != nil {
			return t, err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE codes SET grant_id = ? WHERE hash = ?", grant, hash(code)); err != nil {
			return t, err
		}
		return s.issue(ctx, tx, grant)
	})
}

// Renew turns a refresh token into a new pair. One that comes again later was
// stolen, from us or from the thief, so the connection ends for both.
func (s *State) Renew(ctx context.Context, refresh string) (Tokens, error) {
	return s.inTx(ctx, func(tx *sql.Tx) (t Tokens, err error) {
		var grant, expires, used, created, ended int64
		err = tx.QueryRowContext(ctx, "SELECT t.grant_id, t.expires, t.used, g.created, g.ended FROM tokens t JOIN grants g ON g.id = t.grant_id WHERE t.hash = ? AND t.refresh = 1", hash(refresh)).
			Scan(&grant, &expires, &used, &created, &ended)
		now := s.now()
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return t, ErrGrant
		case err != nil:
			return t, err
		case ended != 0 || expires <= now.Unix() || now.Sub(time.Unix(created, 0)) >= grantLife:
			return t, ErrGrant
		case used != 0 && now.Sub(time.Unix(used, 0)) > grace:
			return t, s.end(ctx, tx, grant)
		case used == 0:
			if _, err := tx.ExecContext(ctx, "UPDATE tokens SET used = ? WHERE hash = ?", now.Unix(), hash(refresh)); err != nil {
				return t, err
			}
		}
		return s.issue(ctx, tx, grant)
	})
}

func (s *State) issue(ctx context.Context, tx *sql.Tx, grant int64) (Tokens, error) {
	now := s.now()
	t := Tokens{Access: secret(), Refresh: secret()}
	for _, q := range []struct {
		text string
		args []any
	}{
		{"INSERT INTO tokens (hash, grant_id, refresh, expires) VALUES (?, ?, 0, ?)", []any{hash(t.Access), grant, now.Add(accessLife).Unix()}},
		{"INSERT INTO tokens (hash, grant_id, refresh, expires) VALUES (?, ?, 1, ?)", []any{hash(t.Refresh), grant, now.Add(refreshLife).Unix()}},
		{"UPDATE grants SET used = ? WHERE id = ?", []any{now.Unix(), grant}},
		{"DELETE FROM tokens WHERE expires <= ?", []any{now.Unix()}},
		{"DELETE FROM codes WHERE expires <= ?", []any{now.Add(-time.Hour).Unix()}},
	} {
		if _, err := tx.ExecContext(ctx, q.text, q.args...); err != nil {
			return Tokens{}, err
		}
	}
	return t, nil
}

// end takes a connection back inside a transaction, which still has to commit.
func (s *State) end(ctx context.Context, tx *sql.Tx, grant int64) error {
	if _, err := tx.ExecContext(ctx, "UPDATE grants SET ended = ? WHERE id = ? AND ended = 0", s.now().Unix(), grant); err != nil {
		return err
	}
	return ErrGrant
}

// inTx commits also when the answer is ErrGrant: a refusal has consequences.
func (s *State) inTx(ctx context.Context, f func(*sql.Tx) (Tokens, error)) (Tokens, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Tokens{}, err
	}
	defer tx.Rollback()
	t, err := f(tx)
	if err != nil && !errors.Is(err, ErrGrant) {
		return Tokens{}, err
	}
	if cerr := tx.Commit(); cerr != nil {
		return Tokens{}, cerr
	}
	return t, err
}

// Who says whose a token is. It is looked up for every request, so that ending
// a connection or turning the connector off counts at once.
func (s *State) Who(ctx context.Context, access string) (who string, until time.Time, err error) {
	c, _, err := s.Settings(ctx)
	if err != nil {
		return "", until, err
	}
	if !c.On {
		return "", until, errors.New("the connector is off")
	}
	var expires int64
	err = s.db.QueryRowContext(ctx, "SELECT g.who, t.expires FROM tokens t JOIN grants g ON g.id = t.grant_id WHERE t.hash = ? AND t.refresh = 0 AND t.expires > ? AND g.ended = 0",
		hash(access), s.now().Unix()).Scan(&who, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		err = errors.New("unknown, too old, or taken back")
	}
	return who, time.Unix(expires, 0), err
}

// Connection is one yes of a person that still counts.
type Connection struct {
	ID            int64
	Who           string
	Created, Used string
}

// Connections lists them, the newest first.
func (s *State) Connections(ctx context.Context) ([]Connection, error) {
	now := s.now()
	rows, err := s.db.QueryContext(ctx, `SELECT id, who, created, used FROM grants g WHERE ended = 0 AND created > ?
		AND EXISTS (SELECT 1 FROM tokens WHERE grant_id = g.id AND expires > ?) ORDER BY id DESC`, now.Add(-grantLife).Unix(), now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Connection
	for rows.Next() {
		var c Connection
		var created, used int64
		if err := rows.Scan(&c.ID, &c.Who, &created, &used); err != nil {
			return nil, err
		}
		c.Created, c.Used = stamp(created), stamp(used)
		out = append(out, c)
	}
	return out, rows.Err()
}

// End takes back one connection, all of one person, or with neither, all. A tag
// stands for all its devices, which are named "tag:ci (runner)".
func (s *State) End(ctx context.Context, id int64, who string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE grants SET ended = ? WHERE ended = 0 AND (? = 0 OR id = ?) AND "+ofPerson, s.now().Unix(), id, id, who, who, who)
	if err == nil && id == 0 { // also what was allowed a moment ago
		_, err = s.db.ExecContext(ctx, "DELETE FROM codes WHERE grant_id = 0 AND "+ofPerson, who, who, who)
	}
	return err
}

const ofPerson = "(? = '' OR who = ? OR instr(who, ? || ' (') = 1)"

// KeepOnly ends the connections of everyone who is not among these.
func (s *State) KeepOnly(ctx context.Context, admins []string) error {
	all, err := s.Connections(ctx)
	if err != nil {
		return err
	}
	for _, c := range all {
		id, _, _ := strings.Cut(c.Who, " (")
		if !slices.Contains(admins, id) {
			if err := s.End(ctx, 0, id); err != nil {
				return err
			}
		}
	}
	return nil
}

// Use is one thing that was read or changed.
type Use struct {
	At, Who, Tool, What string
	Bytes               int
}

func (s *State) noteUse(ctx context.Context, who, tool, what string, bytes int) error {
	if r := []rune(what); len(r) > 300 {
		what = string(r[:300]) + "…"
	}
	if _, err := s.db.ExecContext(ctx, "INSERT INTO uses (at, who, tool, what, bytes) VALUES (?, ?, ?, ?, ?)", s.now().Unix(), who, tool, what, bytes); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, "DELETE FROM uses WHERE id <= (SELECT max(id) FROM uses) - ?", keepUses)
	return err
}

// Uses lists what was read, the latest first.
func (s *State) Uses(ctx context.Context, n int) ([]Use, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT at, who, tool, what, bytes FROM uses ORDER BY id DESC LIMIT ?", n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Use
	for rows.Next() {
		var u Use
		var at int64
		if err := rows.Scan(&at, &u.Who, &u.Tool, &u.What, &u.Bytes); err != nil {
			return nil, err
		}
		u.At = stamp(at)
		out = append(out, u)
	}
	return out, rows.Err()
}

func stamp(unix int64) string { return time.Unix(unix, 0).UTC().Format(time.RFC3339) }

func secret() string {
	b := make([]byte, 32)
	rand.Read(b) // never fails
	return base64.RawURLEncoding.EncodeToString(b)
}

// hash is what is kept of a secret. It is random and long, so it needs no salt.
func hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
