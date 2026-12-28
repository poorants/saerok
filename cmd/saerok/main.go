// Command saerok is a local knowledge base for coding agents.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/poorants/saerok/internal/mcpserver"
	"github.com/poorants/saerok/internal/store"
)

var version = "dev"

const usage = `saerok keeps what your coding agents learn, and brings it back.

  saerok mcp                          run as a local MCP server (your agent starts this)
  saerok mcp --server <address>       the same, with the documents of your server
  saerok ui                           open the web page for this computer
  saerok serve                        share it with your devices over Tailscale
  saerok service install              keep "saerok serve" running, also after a restart
  saerok connector [on | off]         let the Claude apps use it over the internet (off until you turn it on)
  saerok update                       go to the newest release, and take the server along
  saerok search [--tier N] <question> search from the terminal
  saerok import [--into owner/repo] <folder>
                                      add a folder of Markdown files
  saerok image <file>                 keep a small copy of a picture, for a document to show
  saerok export <folder>              write every document out as Markdown
  saerok backup [--keep N] <folder>   copy the whole database, history included
  saerok restore <file>               go back to a backup
  saerok owners [--all | name ...]    show or set whose repositories it takes
  saerok hook                         answer a Claude Code hook (the plugin runs this)
  saerok path                         show where the database is
  saerok version

The database is one SQLite file. Set SAEROK_DB to keep it somewhere else.
`

func init() {
	// "go install …@v1.2.3" sets no version, but records which one it built.
	if b, ok := debug.ReadBuildInfo(); ok && version == "dev" && strings.HasPrefix(b.Main.Version, "v") {
		version = b.Main.Version
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "saerok:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Print(usage)
		return nil
	}
	fl := flag.NewFlagSet(args[0], flag.ContinueOnError)
	tier := fl.Int("tier", 1, "1, 2 or 3: how much to show")
	into := fl.String("into", "", "owner/repo to file the documents under")
	port := fl.Int("port", 0, "port to use (serve: 7236, ui: any free one)")
	owner := fl.String("owner", "", "the Tailscale account that owns the server, if this device is tagged")
	keep := fl.Int("keep", 0, "how many backups to leave in the folder; 0 keeps all")
	all := fl.Bool("all", false, "take documents of every owner")
	https := fl.Bool("https", false, "serve: use the certificate Tailscale gives this device")
	db := fl.String("db", "", "the database to use, before SAEROK_DB")
	logFile := fl.String("log", "", "serve: write what it says to this file")
	server := fl.String("server", os.Getenv("SAEROK_SERVER"), "mcp: use the documents of this server instead of the ones here")
	noOpen := fl.Bool("no-open", false, "only print the link, without opening a browser")
	switch args[0] {
	case "version", "--version":
		fmt.Println("saerok", version)
		return nil
	case "help", "-h", "--help":
		fmt.Print(usage)
		return nil
	case "hook":
		hook(os.Stdin, os.Stdout)
		return nil
	case "service":
		file, err := databaseFile()
		if err != nil {
			return err
		}
		return service(ctx, args[1:], file)
	case "connector":
		file, err := databaseFile()
		if err != nil {
			return err
		}
		return connectorCommand(ctx, args[1:], file)
	case "update":
		return update(ctx, args[1:])
	case "mcp", "ui", "serve", "search", "image", "import", "export", "backup", "restore", "owners", "path":
	default:
		return fmt.Errorf("unknown command %q; see saerok help", args[0])
	}
	if err := fl.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *logFile != "" {
		if err := logTo(*logFile); err != nil {
			return err
		}
	}
	if args[0] == "mcp" {
		// An app whose setting is empty must not keep the documents here
		// without a word, so an empty --server is an error.
		given := *server != ""
		fl.Visit(func(f *flag.Flag) { given = given || f.Name == "server" })
		if given {
			address, err := serverAddress(*server)
			if err != nil {
				return err
			}
			return remote(ctx, address, os.Stdin, os.Stdout)
		}
	}
	file, err := databaseFile()
	if err != nil {
		return err
	}
	if *db != "" {
		file = *db
	}
	if args[0] == "path" {
		fmt.Println(file)
		return nil
	}
	switch args[0] {
	case "image", "import", "export", "backup", "restore":
		if fl.NArg() != 1 {
			return fmt.Errorf("%s needs one file or folder", args[0])
		}
	}
	if args[0] == "backup" {
		// Opening would create it, and a timer would then keep empty backups.
		if _, err := os.Stat(file); err != nil {
			return fmt.Errorf("there is no database to back up: %w", err)
		}
	}
	s, err := store.Open(ctx, file)
	if err != nil {
		return err
	}
	defer s.Close()
	switch args[0] {
	case "mcp":
		err := mcpserver.New(s, version, addFile(file)).For(author(ctx), true).Run(ctx, &mcp.StdioTransport{})
		if ctx.Err() != nil {
			return nil
		}
		return err
	case "serve":
		return serve(ctx, s, file, *port, *owner, *https)
	case "ui":
		return ui(ctx, s, *port, !*noOpen)
	case "search":
		return search(ctx, s, strings.Join(fl.Args(), " "), *tier)
	case "image":
		b, err := os.ReadFile(fl.Arg(0))
		if err != nil {
			return err
		}
		i, err := s.AddImage(ctx, b, author(ctx))
		if err != nil {
			return err
		}
		fmt.Println(i.Line())
		return nil
	case "import":
		return importTree(ctx, s, fl.Arg(0), *into)
	case "backup":
		to, c, err := s.Backup(ctx, fl.Arg(0), *keep)
		if to != "" {
			fmt.Printf("%s: %d documents, %d earlier versions, checked\n", to, c.Documents, c.Revisions)
		}
		return err
	case "restore":
		return restore(ctx, s, file, fl.Arg(0))
	case "owners":
		return owners(ctx, s, fl.Args(), *all)
	default:
		return exportTree(ctx, s, fl.Arg(0))
	}
}

// databaseFile is SAEROK_DB, else a file in the system's place for app data.
func databaseFile() (string, error) {
	if f := os.Getenv("SAEROK_DB"); f != "" {
		return filepath.Abs(f)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, ".local", "share")
	switch runtime.GOOS {
	case "windows":
		dir = filepath.Join(home, "AppData", "Local")
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			dir = d
		}
	case "darwin":
		dir = filepath.Join(home, "Library", "Application Support")
	default:
		if d := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(d) {
			dir = d
		}
	}
	return filepath.Join(dir, "saerok", "saerok.db"), nil
}

func author(ctx context.Context) string {
	if out, err := exec.CommandContext(ctx, "git", "config", "user.name").Output(); err == nil {
		if n := strings.TrimSpace(string(out)); n != "" {
			return n
		}
	}
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return "unknown"
}

func search(ctx context.Context, s *store.Store, q string, tier int) error {
	res, err := s.Search(ctx, store.Query{Text: q, Tier: tier})
	if err != nil {
		return err
	}
	for _, h := range res.Hits {
		fmt.Printf("%s\n", h.Path)
		if h.HeadingPath != "" {
			fmt.Printf("  %s\n", h.HeadingPath)
		}
		fmt.Printf("  %s\n\n", strings.ReplaceAll(h.Text, "\n", "\n  "))
	}
	if len(res.Hits) == 0 {
		fmt.Println("Nothing found.")
	}
	return nil
}

// restore first saves what it is about to replace.
func restore(ctx context.Context, s *store.Store, file, from string) error {
	a, err := os.Stat(from)
	if err != nil {
		return err
	}
	if b, err := os.Stat(file); err == nil && os.SameFile(a, b) {
		return errors.New("that is the database itself, not a backup")
	}
	if _, err := store.Inspect(ctx, from); err != nil {
		return err
	}
	old, _, err := s.Backup(ctx, filepath.Join(filepath.Dir(file), "before-restore"), 0)
	if err != nil {
		return fmt.Errorf("nothing was changed, because the current database could not be saved first: %w", err)
	}
	c, err := s.Restore(ctx, from)
	if err != nil {
		return err
	}
	fmt.Printf("Restored %d documents and %d earlier versions.\nWhat was there before is in %s\n", c.Documents, c.Revisions, old)
	return nil
}

func owners(ctx context.Context, s *store.Store, names []string, all bool) error {
	if all && len(names) > 0 {
		return errors.New("give names or --all, not both")
	}
	if all || len(names) > 0 {
		if err := s.SetOwners(ctx, names); err != nil {
			return err
		}
	}
	names, err := s.Owners(ctx)
	if err != nil {
		return err
	}
	if len(names) == 0 {
		fmt.Println("Documents of every owner are taken.")
		return nil
	}
	fmt.Println("Only documents of these owners are taken:", strings.Join(names, ", "))
	return nil
}

func importTree(ctx context.Context, s *store.Store, dir, into string) error {
	who, counts, skipped := author(ctx), map[string]int{}, 0
	err := filepath.WalkDir(dir, func(file string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() && file != dir && strings.HasPrefix(e.Name(), ".") {
			return filepath.SkipDir
		}
		if !e.Type().IsRegular() || filepath.Ext(file) != ".md" {
			return nil
		}
		rel, err := filepath.Rel(dir, file)
		if err != nil {
			return err
		}
		body, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		text, err := takeImages(ctx, s, string(body), filepath.Dir(file), who)
		if err != nil {
			return err
		}
		res, err := s.Put(ctx, path.Join(into, filepath.ToSlash(rel)), text, who, "imported")
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			skipped++
			fmt.Fprintf(os.Stderr, "skipped %s: %v\n", rel, err)
			return nil
		}
		counts[res.Status]++
		return nil
	})
	fmt.Printf("%d created, %d updated, %d unchanged, %d skipped\n", counts["created"], counts["updated"], counts["unchanged"], skipped)
	return err
}

var (
	fileImage = regexp.MustCompile(`(!\[[^\]]*[^\s\]][^\]]*\]\()([^)\s:]+\.(?i:png|jpe?g|webp|gif))\)`)
	keptImage = regexp.MustCompile(`(!\[[^\]]*\]\()image:([0-9a-f]+)\)`)
)

// takeImages brings along the pictures that lie beside a document. One that
// cannot be read stays the link it was.
func takeImages(ctx context.Context, s *store.Store, body, dir, who string) (string, error) {
	var failed error
	body = fileImage.ReplaceAllStringFunc(body, func(m string) string {
		p := fileImage.FindStringSubmatch(m)
		name, err := url.PathUnescape(p[2])
		if err != nil || failed != nil {
			return m
		}
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil {
			return m
		}
		i, err := s.AddImage(ctx, b, who)
		if errors.Is(err, store.ErrImage) {
			fmt.Fprintf(os.Stderr, "left out %s: %v\n", name, err)
			return m
		}
		if failed = err; err != nil {
			return m
		}
		return p[1] + "image:" + i.ID + ")"
	})
	return body, failed
}

func exportTree(ctx context.Context, s *store.Store, dir string) error {
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s is not empty", dir)
	}
	n := 0
	err := s.Each(ctx, func(p, body string) error {
		if !filepath.IsLocal(filepath.FromSlash(p)) {
			return fmt.Errorf("%s cannot be a file name on this system", p)
		}
		file := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			return err
		}
		n++
		up := strings.Repeat("../", strings.Count(p, "/"))
		body = keptImage.ReplaceAllString(body, "${1}"+up+"images/$2.jpg)")
		return os.WriteFile(file, []byte(body), 0o600)
	})
	if err != nil {
		return err
	}
	pictures, err := s.Images(ctx)
	if err != nil {
		return err
	}
	for _, i := range pictures {
		b, err := s.ImageData(ctx, i.ID)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(dir, "images"), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "images", i.ID+".jpg"), b, 0o600); err != nil {
			return err
		}
	}
	fmt.Printf("%d documents written to %s\n", n, dir)
	return err
}
