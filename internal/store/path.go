package store

import (
	"fmt"
	"strings"
)

// maxDepth is how deep a document may sit below <owner>/<repo>. Depth is
// replaced by links and hub documents.
const maxDepth = 5

var areas = map[string]bool{"projects": true, "areas": true, "resources": true, "archives": true}

type address struct{ owner, repo, area string }

const addressForm = "<owner>/<repo>/<projects|areas|resources|archives>/<name>.md, or <owner>/<repo>/README.md for a repo's hub document"

func parsePath(p string) (address, error) {
	bad := func(why string) (address, error) {
		return address{}, fmt.Errorf("invalid path %q: %s. The form is %s", p, why, addressForm)
	}
	if !strings.HasSuffix(p, ".md") {
		return bad("it must end in .md")
	}
	seg := strings.Split(p, "/")
	for _, s := range seg {
		if s == "" || s == "." || s == ".." || s != strings.TrimSpace(s) || strings.ContainsAny(s, "\\\x00\n\r") {
			return bad("it has an empty or unusable segment")
		}
	}
	switch rest := len(seg) - 2; {
	case rest < 1:
		return bad("the owner or the repo is missing")
	case rest == 1:
		if seg[2] != "README.md" {
			return bad("the area is missing")
		}
		return address{seg[0], seg[1], "root"}, nil
	case !areas[seg[2]]:
		return bad("unknown area " + seg[2])
	case rest > maxDepth:
		return bad(fmt.Sprintf("it is deeper than %d levels; link documents instead of nesting them", maxDepth))
	}
	return address{seg[0], seg[1], seg[2]}, nil
}
