// Command saerok is a local knowledge base for coding agents.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/poorants/saerok/internal/mcpserver"
	"github.com/poorants/saerok/internal/store"
)

var version = "dev"

const usage = `saerok keeps what your coding agents learn, and brings it back.

  saerok mcp                          run as a local MCP server (your agent starts this)
  saerok ui                           open the web page for this computer
  saerok serve                        share it with your devices over Tailscale
  saerok search [--tier N] <question> search from the terminal
  saerok import [--into owner/repo] <folder>
                                      add a folder of Markdown files
  saerok export <folder>              write every document out as Markdown
  saerok path                         show where the database is
  saerok version

The database is one SQLite file. Set SAEROK_DB to keep it somewhere else.
`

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
	noOpen := fl.Bool("no-open", false, "only print the link, without opening a browser")
	switch args[0] {
	case "version", "--version":
		fmt.Println("saerok", version)
		return nil
	case "help", "-h", "--help":
		fmt.Print(usage)
		return nil
	case "mcp", "ui", "serve", "search", "import", "export", "path":
	default:
		return fmt.Errorf("unknown command %q; see saerok help", args[0])
	}
	if err := fl.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	file, err := databaseFile()
	if err != nil {
		return err
	}
	if args[0] == "path" {
		fmt.Println(file)
		return nil
	}
	if (args[0] == "import" || args[0] == "export") && fl.NArg() != 1 {
		return fmt.Errorf("%s needs one folder", args[0])
	}
	s, err := store.Open(ctx, file)
	if err != nil {
		return err
	}
	defer s.Close()
	switch args[0] {
	case "mcp":
		err := mcpserver.New(s, version).For(author(ctx), true).Run(ctx, &mcp.StdioTransport{})
		if ctx.Err() != nil {
			return nil
		}
		return err
	case "serve":
		return serve(ctx, s, *port, *owner)
	case "ui":
		return ui(ctx, s, *port, !*noOpen)
	case "search":
		return search(ctx, s, strings.Join(fl.Args(), " "), *tier)
	case "import":
		return importTree(ctx, s, fl.Arg(0), *into)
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
		res, err := s.Put(ctx, path.Join(into, filepath.ToSlash(rel)), string(body), who, "imported")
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
		return os.WriteFile(file, []byte(body), 0o600)
	})
	fmt.Printf("%d documents written to %s\n", n, dir)
	return err
}
