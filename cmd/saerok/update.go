package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/poorants/saerok/internal/store"
)

const updateUsage = `saerok update brings this program, and the server it runs here, to the newest release.

  saerok update              download it, check it, and change over; if the new one
                             does not work, everything goes back to how it was
  saerok update --check      only say whether there is a newer one

A server can do this by itself every night: saerok service auto-update on
`

// releases is where they are published. A test build names another place.
var releases = "https://github.com/poorants/saerok/releases"

// signer is the public key of releases. The other half is not on GitHub, so
// whoever gets into the repository still cannot reach the servers that update
// themselves. See scripts/sign.sh.
var signer = "dn1klRnIBkwIWQyk7XrLgukBVeu8SYAVVBPCcxqpfQ4="

var release = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)$`)

// newer reports whether release a came after release b.
func newer(a, b string) bool {
	x, y := release.FindStringSubmatch(a), release.FindStringSubmatch(b)
	if x == nil || y == nil {
		return false
	}
	for i := 1; i < 4; i++ {
		m, _ := strconv.Atoi(x[i])
		n, _ := strconv.Atoi(y[i])
		if m != n {
			return m > n
		}
	}
	return false
}

// newest asks where "latest" leads. The API would say more, but it limits
// callers by address.
func newest(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, "HEAD", releases+"/latest", nil)
	if err != nil {
		return "", err
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		return "", err
	}
	res.Body.Close()
	v := path.Base(res.Request.URL.Path)
	if res.StatusCode != http.StatusOK || !release.MatchString(v) {
		return "", fmt.Errorf("no release was found at %s", releases)
	}
	return v, nil
}

// managed is the command that updates a copy which a package manager looks
// after, or "" for one that is ours to replace.
func managed(program string) string {
	p := strings.ToLower(filepath.ToSlash(program))
	switch {
	case strings.Contains(p, "/cellar/"):
		return "brew upgrade saerok && saerok service restart"
	case strings.Contains(p, "/winget/packages/"):
		return "saerok service stop; winget upgrade poorants.Saerok; saerok service start"
	}
	return ""
}

// thisProgram is the file that is running, without the links that lead to it.
func thisProgram() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(p)
}

func update(ctx context.Context, args []string) error {
	fl := flag.NewFlagSet("update", flag.ContinueOnError)
	fl.Usage = func() { fmt.Print(updateUsage) }
	check := fl.Bool("check", false, "")
	nightly := fl.Bool("nightly", false, "") // how the schedule calls it
	logFile := fl.String("log", "", "")
	if err := fl.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fl.NArg() > 0 {
		return fmt.Errorf("saerok update does not take %q; it always goes to the newest release", fl.Arg(0))
	}
	if *logFile != "" {
		if err := logTo(*logFile); err != nil {
			return err
		}
		fmt.Println(time.Now().Format(time.DateTime))
	}
	program, err := thisProgram()
	if err != nil {
		return err
	}
	if !release.MatchString(version) {
		return fmt.Errorf("this is not a release but a build of your own (%s); update it the way you built it", version)
	}
	by := managed(program)
	to, err := newest(ctx)
	if err != nil {
		return err
	}
	if !newer(to, version) {
		fmt.Printf("saerok %s is the newest release.\n", version)
		return nil
	}
	if *check {
		if by == "" {
			by = "saerok update"
		}
		fmt.Printf("saerok %s is out; this is %s. To update:\n  %s\n", to, version, by)
		return nil
	}
	if by != "" {
		return fmt.Errorf("saerok %s is out, and a package manager looks after this copy. To update it:\n  %s", to, by)
	}
	return changeOver(ctx, program, to, *nightly)
}

// changeOver replaces the program, and with it the server that runs here. It is
// the old version that does all this, so what it asks of the new one ("version"
// and "owners --db") has to stay.
func changeOver(ctx context.Context, program, to string, nightly bool) (err error) {
	h, err := findHere(ctx, program)
	if err != nil {
		return err
	}
	saved := filepath.Join(filepath.Dir(h.db), "before-update")
	if nightly {
		if triedInVain(h.db) == to {
			fmt.Printf("saerok %s did not work here before; waiting for the next release.\n", to)
			return nil
		}
	}
	fresh, err := download(ctx, to, program)
	if err != nil {
		return err
	}
	defer os.Remove(fresh)

	// From here on, being interrupted must not leave things half done.
	ctx = context.WithoutCancel(ctx)
	// A server that is off, or in trouble already, says nothing about the new
	// version. It is not started, and picks up the new program by itself.
	running := h.sup != nil && h.answers(ctx, 0) == nil
	if running {
		if err := h.pause(ctx); err != nil {
			return errors.Join(err, h.sup.start(ctx))
		}
	}
	backup, err := save(ctx, h.db, saved)
	if err != nil {
		if running {
			err = errors.Join(err, h.sup.start(ctx))
		}
		return fmt.Errorf("nothing was changed, because the database could not be copied first: %w", err)
	}
	old, err := swap(program, fresh)
	if err == nil {
		err = h.settle(ctx, program, running)
	}
	if err != nil {
		os.MkdirAll(saved, 0o700)
		os.WriteFile(filepath.Join(saved, "failed"), []byte(to+"\n"), 0o600)
		if back := h.goBack(ctx, program, old, backup, running); back != nil {
			return fmt.Errorf("saerok %s does not work here: %w\nGoing back to %s failed too: %w\nThe database from before is %s", to, err, version, back, backup)
		}
		return fmt.Errorf("saerok %s does not work here, so %s is back in place: %w", to, version, err)
	}
	os.Remove(filepath.Join(saved, "failed"))
	os.Remove(old) // Windows keeps it while an agent still runs it; the next update removes it
	fmt.Printf("Updated saerok %s to %s.\n", version, to)
	if backup != "" {
		fmt.Println("The database from before is", backup)
	}
	if h.sup != nil && !running {
		fmt.Println("The service was not answering, so it was left as it is. To start it: saerok service restart")
	}
	return nil
}

// here is what an update touches besides the program.
type here struct {
	sup        supervisor // nil where no service runs this program
	definition string
	db         string
}

func findHere(ctx context.Context, program string) (h here, err error) {
	if h.db, err = databaseFile(); err != nil {
		return h, err
	}
	sup, err := newSupervisor()
	if err != nil {
		return h, nil // a system without one we know
	}
	if h.definition, err = sup.read(ctx); err != nil || h.definition == "" {
		return h, err
	}
	named, err := installedProgram()
	if err != nil {
		return h, err
	}
	self, _ := os.Executable()
	if !runs(h.definition, program, named, self) {
		return h, fmt.Errorf("the Saerok service on this device runs another copy of the program, not %s; do this with that one", program)
	}
	if !elevated() {
		return h, sup.check()
	}
	h.sup = sup
	if f := databaseIn(h.definition); f != "" {
		h.db = f
	}
	return h, nil
}

// plain undoes how a definition writes paths: XML, or systemd's quoting.
func plain(definition string) string {
	if strings.Contains(definition, "[Service]") {
		return strings.NewReplacer(`%%`, `%`, `\\`, `\`, `\"`, `"`).Replace(definition)
	}
	return html.UnescapeString(definition)
}

func runs(definition string, programs ...string) bool {
	text := plain(definition)
	if runtime.GOOS == "windows" {
		text = strings.ToLower(text)
	}
	for _, p := range programs {
		if runtime.GOOS == "windows" {
			p = strings.ToLower(p)
		}
		if p != "" && strings.Contains(text, p) {
			return true
		}
	}
	return false
}

var databaseWords = []*regexp.Regexp{
	regexp.MustCompile(`"SAEROK_DB=([^"\n]+)"`),
	regexp.MustCompile(`SAEROK_DB=([^\s"]+)`),
	regexp.MustCompile(`<key>SAEROK_DB</key>\s*<string>([^<]+)</string>`),
	regexp.MustCompile(`--db "([^"]+)"`),
	regexp.MustCompile(`--db ([^\s"<]+)`),
}

// databaseIn finds the database again that a service was set up with.
func databaseIn(definition string) string {
	text := plain(definition)
	for _, w := range databaseWords {
		if m := w.FindStringSubmatch(text); m != nil {
			return m[1]
		}
	}
	return ""
}

func (h here) pause(ctx context.Context) error {
	if err := h.sup.pause(ctx); err != nil {
		return err
	}
	return quiet(ctx, h.sup, h.definition)
}

func (h here) answers(ctx context.Context, wait time.Duration) error {
	_, err := answers(ctx, h.sup, h.definition, wait)
	return err
}

// settle lets the new version bring the database up to date, and sees whether
// its server answers.
func (h here) settle(ctx context.Context, program string, running bool) error {
	if _, err := os.Stat(h.db); err == nil {
		// Asking for the owners opens the database, and that migrates it.
		if _, err := do(ctx, program, "owners", "--db", h.db); err != nil {
			return err
		}
	}
	if !running {
		return nil
	}
	if err := h.sup.start(ctx); err != nil {
		return err
	}
	return h.answers(ctx, time.Minute)
}

func (h here) goBack(ctx context.Context, program, old, backup string, running bool) error {
	var errs []error
	if running {
		errs = append(errs, h.pause(ctx))
	}
	if old != "" {
		bad, err := swap(program, old)
		errs = append(errs, err)
		if bad != "" {
			os.Remove(bad)
		}
	}
	if backup != "" {
		errs = append(errs, store.Undo(ctx, h.db, backup))
	}
	if running {
		if err := h.sup.start(ctx); err != nil {
			errs = append(errs, err)
		} else {
			errs = append(errs, h.answers(ctx, time.Minute))
		}
	}
	return errors.Join(errs...)
}

// save copies the database, if there is one yet.
func save(ctx context.Context, db, dir string) (string, error) {
	if _, err := os.Stat(db); errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	s, err := store.Open(ctx, db)
	if err != nil {
		return "", err
	}
	defer s.Close()
	file, _, err := s.Backup(ctx, dir, 3)
	return file, err
}

// swap puts fresh in the place of program and returns where the old one is
// now. A program that is running can be renamed on every system, but on
// Windows not overwritten.
func swap(program, fresh string) (string, error) {
	leftovers, _ := filepath.Glob(globSafe(program) + ".old-*")
	for _, f := range leftovers {
		if f != fresh {
			os.Remove(f)
		}
	}
	old := program + ".old-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if runtime.GOOS != "windows" && os.Link(program, old) == nil {
		if err := os.Rename(fresh, program); err != nil {
			os.Remove(old)
			return "", err
		}
		return old, nil
	}
	if err := os.Rename(program, old); err != nil {
		return "", err
	}
	if err := os.Rename(fresh, program); err != nil {
		return "", errors.Join(err, os.Rename(old, program))
	}
	return old, nil
}

func globSafe(p string) string {
	if runtime.GOOS == "windows" {
		return p // no escapes there, and * ? cannot be in a name
	}
	return regexp.MustCompile(`[\\*?\[]`).ReplaceAllString(p, `\$0`)
}

// download puts release v beside program, after checking it.
func download(ctx context.Context, v, program string) (string, error) {
	exe, ext := "saerok", ".tar.gz"
	if runtime.GOOS == "windows" {
		exe, ext = "saerok.exe", ".zip"
	}
	name := fmt.Sprintf("saerok_%s_%s_%s%s", v, runtime.GOOS, runtime.GOARCH, ext)
	sums, err := fetch(ctx, releases+"/download/"+v+"/SHA256SUMS")
	if err != nil {
		return "", err
	}
	sig, err := fetch(ctx, releases+"/download/"+v+"/SHA256SUMS.sig")
	if err != nil {
		return "", fmt.Errorf("release %s is not signed yet, so it is not used; try again later: %w", v, err)
	}
	key, err := base64.StdEncoding.DecodeString(signer)
	if err != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, sums, sig) {
		return "", fmt.Errorf("the signature of release %s is wrong; nothing was changed", v)
	}
	want := ""
	for _, l := range strings.Split(string(sums), "\n") {
		if f := strings.Fields(l); len(f) == 2 && f[1] == name {
			want = f[0]
		}
	}
	if want == "" {
		return "", fmt.Errorf("release %s has no download for %s/%s", v, runtime.GOOS, runtime.GOARCH)
	}
	archive, err := fetch(ctx, releases+"/download/"+v+"/"+name)
	if err != nil {
		return "", err
	}
	if got := sha256.Sum256(archive); hex.EncodeToString(got[:]) != want {
		return "", fmt.Errorf("the checksum of %s is wrong; nothing was changed", name)
	}
	b, err := unpack(archive, exe)
	if err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	// Beside the old one, so that it can take its place by a rename. Windows
	// only runs it with this ending.
	f, err := os.CreateTemp(filepath.Dir(program), "saerok-new-*"+filepath.Ext(exe))
	if err != nil {
		return "", fmt.Errorf("the program cannot be replaced where it is: %w", err)
	}
	fresh := f.Name()
	_, err = f.Write(b)
	if err = errors.Join(err, f.Chmod(0o755), f.Sync(), f.Close()); err == nil {
		var said string
		if said, err = do(ctx, fresh, "version"); err == nil && strings.TrimSpace(said) != "saerok "+v {
			err = fmt.Errorf("the download says it is %q, not %s", strings.TrimSpace(said), v)
		}
	}
	if err != nil {
		os.Remove(fresh)
		return "", err
	}
	return fresh, nil
}

func fetch(ctx context.Context, url string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("could not download %s: %s", url, res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, 200<<20))
}

// unpack takes the program out of a download.
func unpack(archive []byte, exe string) ([]byte, error) {
	if strings.HasSuffix(exe, ".exe") {
		z, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
		if err != nil {
			return nil, err
		}
		f, err := z.Open(exe)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		return io.ReadAll(f)
	}
	g, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	for t := tar.NewReader(g); ; {
		h, err := t.Next()
		if err != nil {
			return nil, fmt.Errorf("there is no %s in it: %w", exe, err)
		}
		if h.Name == exe {
			return io.ReadAll(t)
		}
	}
}

// notice asks once a day whether there is a newer release, for the web page of
// a server. SAEROK_UPDATE_CHECK_DISABLE=1 turns it off.
type notice struct {
	db    string
	found atomic.Value
}

func (n *notice) watch(ctx context.Context) {
	if !release.MatchString(version) || os.Getenv("SAEROK_UPDATE_CHECK_DISABLE") != "" {
		return
	}
	said := false
	for wait := time.Minute; ; wait = 24 * time.Hour {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		v, err := newest(ctx)
		if err != nil {
			if !said {
				log.Print("looking for a newer release: ", err)
			}
			said = true
			continue
		}
		n.found.Store(v)
	}
}

// text is the newer release and how to get it, or nothing. There is no command
// for one that was tried here and did not work.
func (n *notice) text() (v, command string) {
	v, _ = n.found.Load().(string)
	if !newer(v, version) {
		return "", ""
	}
	if triedInVain(n.db) == v {
		return v, ""
	}
	command = "saerok update"
	if p, err := thisProgram(); err == nil && managed(p) != "" {
		command = managed(p)
	}
	return v, command
}

// autoUpdate is "saerok service auto-update".
func autoUpdate(ctx context.Context, sup supervisor, how string) error {
	switch how {
	case "off":
		if err := sup.unschedule(ctx); err != nil {
			return err
		}
		fmt.Println("Saerok does not update itself here. To do it by hand: saerok update")
		return nil
	case "on":
	default:
		return errors.New("say on or off: saerok service auto-update on")
	}
	program, err := thisProgram()
	if err != nil {
		return err
	}
	if by := managed(program); by != "" {
		return fmt.Errorf("a package manager looks after this copy, so Saerok leaves it alone. To update it:\n  %s", by)
	}
	if _, err := findHere(ctx, program); err != nil {
		return err
	}
	if err := sup.schedule(ctx, program); err != nil {
		return err
	}
	fmt.Println("Every night after 4 o'clock, Saerok looks for a newer release and changes over to it. To end that: saerok service auto-update off")
	return nil
}

// triedInVain is the release that did not work with this database.
func triedInVain(db string) string {
	b, _ := os.ReadFile(filepath.Join(filepath.Dir(db), "before-update", "failed"))
	return strings.TrimSpace(string(b))
}
