package store

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/poorants/saerok/internal/text"
)

func applyEdits(body string, edits []Edit) (string, error) {
	if len(edits) == 0 {
		return "", errors.New("no edits given")
	}
	type span struct {
		start, end int
		body       string
	}
	spans := make([]span, 0, len(edits))
	for i, e := range edits {
		start, end, err := locate(body, e)
		if err != nil {
			return "", fmt.Errorf("edit %d: %w", i+1, err)
		}
		found := body[start:end]
		if e.Expect != nil && strings.TrimRight(*e.Expect, "\r\n") != strings.TrimRight(found, "\r\n") {
			return "", fmt.Errorf("edit %d: %w: the text there is not what you expected. It is:\n%s", i+1, ErrConflict, found)
		}
		repl := e.Body
		// A section runs up to the next heading, so its replacement has to end
		// with the same line breaks or the next heading would be glued to it.
		if e.Section != "" && repl != "" {
			repl = strings.TrimRight(repl, "\r\n") + found[len(strings.TrimRight(found, "\r\n")):]
		}
		spans = append(spans, span{start, end, repl})
	}
	sort.SliceStable(spans, func(i, j int) bool { return spans[i].start < spans[j].start })
	var b strings.Builder
	pos := 0
	for _, s := range spans {
		if s.start < pos {
			return "", fmt.Errorf("%w: two edits overlap", ErrConflict)
		}
		b.WriteString(body[pos:s.start])
		b.WriteString(s.body)
		pos = s.end
	}
	b.WriteString(body[pos:])
	return b.String(), nil
}

func locate(body string, e Edit) (start, end int, err error) {
	switch {
	case (e.Section == "") == (e.Anchor == ""):
		return 0, 0, errors.New("give exactly one of section and anchor")
	case e.Anchor != "":
		i := strings.Index(body, e.Anchor)
		if i < 0 {
			return 0, 0, fmt.Errorf("%w: the anchor is not in the document", ErrConflict)
		}
		if strings.Contains(body[i+1:], e.Anchor) {
			return 0, 0, fmt.Errorf("%w: the anchor occurs more than once; extend it until it is unique", ErrConflict)
		}
		return i, i + len(e.Anchor), nil
	}
	var hits []text.Section
	for _, s := range text.Sections(body) {
		if e.Section == s.Text || e.Section == s.Line || e.Section == s.Path {
			hits = append(hits, s)
		}
	}
	if len(hits) == 0 {
		return 0, 0, fmt.Errorf("%w: no heading %q", ErrConflict, e.Section)
	}
	if len(hits) > 1 {
		var paths []string
		for _, h := range hits {
			paths = append(paths, h.Path)
		}
		return 0, 0, fmt.Errorf("%w: %q matches several headings (%s); use the full heading path", ErrConflict, e.Section, strings.Join(paths, "; "))
	}
	return hits[0].Start, hits[0].End, nil
}
