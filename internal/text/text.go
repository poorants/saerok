// Package text turns a document into what the index needs: a title, chunks
// with their heading path, links, and lexemes. It knows nothing about storage,
// so every storage backend ranks the same terms.
package text

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	targetChars = 700  // the size a chunk aims for
	maxChars    = 1400 // a hard cut, whatever the structure says
	maxLexeme   = 60
)

func isHangul(r rune) bool { return r >= 0xAC00 && r <= 0xD7A3 }

func isCJK(r rune) bool {
	return isHangul(r) || unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana)
}

func isWordStart(r rune) bool { return unicode.IsLetter(r) && !isCJK(r) }

func isWordPart(r rune) bool {
	return isWordStart(r) || unicode.IsDigit(r) || unicode.IsMark(r) || r == '_' || r == '.' || r == '-'
}

// Lexemes returns the terms a text is indexed and searched by, without
// duplicates, in order of appearance.
//
// Identifiers stay whole and their parts are added, so http_client_pool is
// found by the full name and by "pool". CJK text has no spaces to rely on, so
// each run is cut into two-character grams.
func Lexemes(s string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(t string) {
		if t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	rs := []rune(s)
	for i := 0; i < len(rs); {
		switch r := rs[i]; {
		case isCJK(r):
			j := i
			for j < len(rs) && isCJK(rs[j]) && isHangul(rs[j]) == isHangul(r) {
				j++
			}
			if j-i == 1 {
				add(string(r))
			}
			for k := i; k+1 < j; k++ {
				add(string(rs[k : k+2]))
			}
			i = j
		case isWordStart(r) || unicode.IsDigit(r):
			j := i
			for j < len(rs) && isWordPart(rs[j]) {
				j++
			}
			tok := strings.Trim(strings.ToLower(string(rs[i:j])), ".-")
			if n := utf8.RuneCountInString(tok); n > 0 && n <= maxLexeme {
				add(tok)
				if parts := strings.FieldsFunc(tok, func(r rune) bool { return r == '_' || r == '.' || r == '-' }); len(parts) > 1 {
					for _, p := range parts {
						if utf8.RuneCountInString(p) > 1 {
							add(p)
						}
					}
				}
			}
			i = j
		default:
			i++
		}
	}
	return out
}

var stopwords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`
a an the this that these those it its there here
is are was were be been being am do does did done doing have has had having
can could should would will shall may might must
of to in on at by for from with without into about over under as
and or but not no nor if then than so too very just only also
i me my we our you your they them their he she his her him
what which who whom whose why how when where whether`) {
		m[w] = true
	}
	return m
}()

// QueryLexemes is Lexemes without English function words. They are dropped
// from the query only, never from the index. A query of nothing but function
// words keeps them: a weak answer beats none.
func QueryLexemes(q string) []string {
	all := Lexemes(q)
	var kept []string
	for _, t := range all {
		if !stopwords[t] {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		return all
	}
	return kept
}

// Chunk is one searchable passage and where it sits in its document.
type Chunk struct {
	HeadingPath string
	Body        string
}

var heading = regexp.MustCompile(`^(#{1,6})\s+(.*)$`)

func isFence(line string) bool { return strings.HasPrefix(line, "```") }

func lines(md string) []string {
	return strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
}

// Chunks cuts at headings first, then by size. A code fence is never split.
func Chunks(md string) []Chunk {
	var (
		out     []Chunk
		stack   []string
		buf     []string
		size    int
		inFence bool
	)
	flush := func(path string) {
		if body := strings.TrimSpace(strings.Join(buf, "\n")); body != "" {
			out = append(out, Chunk{path, body})
		}
		buf, size = nil, 0
	}
	path := ""
	for _, line := range lines(md) {
		if isFence(line) {
			inFence = !inFence
		} else if !inFence {
			if h := heading.FindStringSubmatch(line); h != nil {
				flush(path)
				if d := len(h[1]) - 1; d < len(stack) {
					stack = stack[:d]
				}
				stack = append(stack, strings.TrimSpace(h[2]))
				path = strings.Join(stack, " > ")
				continue
			}
			if size >= targetChars && strings.TrimSpace(line) == "" {
				flush(path)
				continue
			}
		}
		buf = append(buf, line)
		size += utf8.RuneCountInString(line) + 1
		if size >= maxChars && !inFence {
			flush(path)
		}
	}
	flush(path)
	return out
}

// Section is a heading and everything under it, as byte offsets.
type Section struct {
	Text, Line, Path string
	Start, End       int
}

// Sections lists every heading of a document with the range it governs: up to
// the next heading of the same or a shallower depth.
func Sections(md string) []Section {
	var (
		out     []Section
		depths  []int
		stack   []string
		inFence bool
		pos     int
	)
	for _, raw := range strings.SplitAfter(md, "\n") {
		line := strings.TrimRight(raw, "\r\n")
		if isFence(line) {
			inFence = !inFence
		} else if h := heading.FindStringSubmatch(line); h != nil && !inFence {
			d := len(h[1])
			for i := range out {
				if out[i].End < 0 && depths[i] >= d {
					out[i].End = pos
				}
			}
			if d-1 < len(stack) {
				stack = stack[:d-1]
			}
			name := strings.TrimSpace(h[2])
			stack = append(stack, name)
			out = append(out, Section{name, line, strings.Join(stack, " > "), pos, -1})
			depths = append(depths, d)
		}
		pos += len(raw)
	}
	for i := range out {
		if out[i].End < 0 {
			out[i].End = len(md)
		}
	}
	return out
}

var (
	frontMatter = regexp.MustCompile(`(?s)\A---[ \t]*\r?\n(.*?)\r?\n---[ \t]*(?:\r?\n|\z)`)
	fmTitle     = regexp.MustCompile(`(?m)^title:[ \t]*(.+?)[ \t\r]*$`)
	fenceBlock  = regexp.MustCompile("(?ms)^```.*?^```[ \t]*$")
	inlineCode  = regexp.MustCompile("`[^`\n]*`")
	wikiLink    = regexp.MustCompile(`\[\[([^\]|#]+)`)
	mdLink      = regexp.MustCompile(`\]\(([^)\s#]+\.md)(?:#[^)]*)?\)`)
)

// Title reads a document's name from its front matter, else its first line.
func Title(md string) string {
	if m := frontMatter.FindStringSubmatchIndex(md); m != nil {
		if t := fmTitle.FindStringSubmatch(md[m[2]:m[3]]); t != nil {
			return strings.Trim(strings.TrimSpace(t[1]), `"'`)
		}
		md = md[m[1]:]
	}
	for _, l := range lines(md) {
		if strings.TrimSpace(l) != "" {
			return strings.TrimSpace(strings.TrimLeft(l, "# "))
		}
	}
	return ""
}

// Links returns the [[wiki]] targets and the relative markdown targets of a
// document, sorted and without duplicates. Links inside code do not count.
func Links(md string) (wiki, rel []string) {
	src := inlineCode.ReplaceAllString(fenceBlock.ReplaceAllString(md, ""), "")
	for _, m := range wikiLink.FindAllStringSubmatch(src, -1) {
		wiki = append(wiki, strings.TrimSpace(m[1]))
	}
	for _, m := range mdLink.FindAllStringSubmatch(src, -1) {
		if !strings.Contains(m[1], "://") && !strings.HasPrefix(m[1], "/") {
			rel = append(rel, m[1])
		}
	}
	return uniq(wiki), uniq(rel)
}

// Image is a picture a document shows, and the words it is found by.
type Image struct{ Alt, ID string }

var imageLink = regexp.MustCompile(`!\[([^\]]*)\]\(image:([0-9a-f]{12})\)`)

// Images returns the kept pictures a document shows, each once. Those inside
// code do not count.
func Images(md string) []Image {
	if !strings.Contains(md, "](image:") {
		return nil
	}
	var out []Image
	src := inlineCode.ReplaceAllString(fenceBlock.ReplaceAllString(md, ""), "")
	for _, m := range imageLink.FindAllStringSubmatch(src, -1) {
		i := Image{strings.TrimSpace(m[1]), m[2]}
		// Without its words it has to be reported, whatever another says.
		if j := slices.IndexFunc(out, func(o Image) bool { return o.ID == i.ID }); j < 0 {
			out = append(out, i)
		} else if i.Alt == "" {
			out[j].Alt = ""
		}
	}
	return out
}

func uniq(in []string) []string {
	sort.Strings(in)
	var out []string
	for _, s := range in {
		if s != "" && (len(out) == 0 || out[len(out)-1] != s) {
			out = append(out, s)
		}
	}
	return out
}

// Snippet returns about n characters of a body around the first query term.
func Snippet(body, query string, n int) string {
	rs := []rune(strings.Join(strings.Fields(body), " "))
	if len(rs) <= n {
		return string(rs)
	}
	low := make([]rune, len(rs)) // rune by rune, so positions stay aligned
	for i, r := range rs {
		low[i] = unicode.ToLower(r)
	}
	flat, start := string(low), -1
	for _, t := range QueryLexemes(query) {
		if utf8.RuneCountInString(t) < 2 {
			continue
		}
		if b := strings.Index(flat, t); b >= 0 {
			if p := utf8.RuneCountInString(flat[:b]); start < 0 || p < start {
				start = p
			}
		}
	}
	start = max(0, start-n/3)
	for i := start; i > 0 && start-i < 24; i-- {
		if rs[i-1] == ' ' {
			start = i
			break
		}
	}
	end := min(len(rs), start+n)
	out := strings.TrimSpace(string(rs[start:end]))
	if start > 0 {
		out = "…" + out
	}
	if end < len(rs) {
		out += "…"
	}
	return out
}
