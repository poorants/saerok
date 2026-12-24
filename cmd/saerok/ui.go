package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/poorants/saerok/internal/store"
	"github.com/poorants/saerok/internal/web"
)

// ui shows the web page to the person at this computer, and to no one else.
func ui(ctx context.Context, s *store.Store, port int, open bool) error {
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return err
	}
	me := web.User{Name: author(ctx), Role: store.Admin}
	h, token := web.Local(web.New(web.Config{Store: s, Version: version, Program: program(), User: func(*http.Request) web.User { return me }}))
	link := fmt.Sprintf("http://%s/open?token=%s", l.Addr(), token)
	fmt.Printf("Saerok is open in your browser. If it is not, use this link; it works once:\n\n  %s\n\nPress Ctrl+C to stop.\n", link)
	if open {
		remove := openBrowser(link)
		defer remove()
	}
	return listen(ctx, l, nil, h)
}

// program is the command that starts saerok here, for the agent's settings.
func program() string {
	p, err := installedProgram()
	if err != nil {
		return "saerok"
	}
	if strings.ContainsAny(p, " \t") {
		return `"` + p + `"`
	}
	return p
}

// addFile is the command that keeps a picture in this very database: an agent's
// shell may not have the SAEROK_DB its server was started with.
func addFile(db string) string {
	c := program() + " image "
	if os.Getenv("SAEROK_DB") != "" {
		c += `--db "` + db + `" `
	}
	return c + `"FILE"`
}

// openBrowser hands the browser a file that leads to the link. A link on the
// command line would show its token to everyone who can list processes.
func openBrowser(link string) (remove func()) {
	dir, err := os.MkdirTemp("", "saerok-") // readable only by this user
	if err != nil {
		return func() {}
	}
	remove = func() { os.RemoveAll(dir) }
	file := filepath.Join(dir, "saerok.html")
	if os.WriteFile(file, []byte(`<!doctype html><meta http-equiv="refresh" content="0;url=`+link+`"><title>Saerok</title>`), 0o600) != nil {
		return remove
	}
	name, args := "xdg-open", []string{file}
	switch runtime.GOOS {
	case "darwin":
		name = "open"
	case "windows":
		name, args = "rundll32", []string{"url.dll,FileProtocolHandler", file}
	}
	cmd := exec.Command(name, args...)
	if cmd.Start() == nil {
		go cmd.Wait()
	}
	return remove
}
