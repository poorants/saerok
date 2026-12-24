package main

import (
	"encoding/xml"
	"io"
	"strings"
	"testing"
)

// Paths and names a person may really have must survive every system's quoting.
func TestServiceDefinitions(t *testing.T) {
	s := server{program: "/opt/my apps/$x/100%/saerok", db: "/home/a&b/50% off/s.db", log: "/l", port: 7300, owner: "a&b@example.com", https: true}
	u := unit(s, false)
	for _, want := range []string{
		`ExecStart="/opt/my apps/$x/100%%/saerok" "serve" "--port" "7300" "--owner" "a&b@example.com" "--https"`,
		`Environment="SAEROK_DB=/home/a&b/50%% off/s.db"`,
		"WantedBy=default.target",
	} {
		if !strings.Contains(u, want) {
			t.Errorf("no %s in\n%s", want, u)
		}
	}
	if strings.Contains(u, "tailscaled.service") || !strings.Contains(unit(s, true), "After=tailscaled.service") {
		t.Error("only the system's own service can wait for tailscaled")
	}
	all := map[string]string{"unit": u, "plist": plist(s, "/l&g"), "task": task(s, "S-1-5-21-1")}
	for name, text := range all {
		if !strings.Contains(text, serviceMark) {
			t.Errorf("%s has no mark", name)
		}
		if m := portIn.FindStringSubmatch(text); m == nil || m[1] != "7300" || !httpsIn.MatchString(text) {
			t.Errorf("the address is not found again in %s:\n%s", name, text)
		}
		if name == "unit" {
			continue
		}
		d := xml.NewDecoder(strings.NewReader(text))
		d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
		said := ""
		for {
			tok, err := d.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("%s: %v\n%s", name, err, text)
			}
			if c, ok := tok.(xml.CharData); ok {
				said += string(c)
			}
		}
		for _, want := range []string{s.program, s.db, s.owner} {
			if !strings.Contains(said, want) {
				t.Errorf("%s lost %s", name, want)
			}
		}
	}
	if !strings.Contains(all["task"], `--db &#34;/home/a&amp;b/50% off/s.db&#34;`) {
		t.Error("a path with a space is not quoted for Windows")
	}
	s.https = false
	if httpsIn.MatchString(plist(s, "/l")) || httpsIn.MatchString(task(s, "x")) {
		t.Error("https where none was asked for")
	}
}
