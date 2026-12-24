package web

import (
	"bytes"
	"html/template"
	"net/url"
	"path"
	"strconv"
	"strings"
	"unicode"

	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/extension"
	"github.com/yuin/goldmark/v2/parser"
	"github.com/yuin/goldmark/v2/renderer/html"
	"github.com/yuin/goldmark/v2/text"
	"github.com/yuin/goldmark/v2/util"

	"github.com/poorants/saerok/internal/store"
)

type heading struct {
	ID, Text string
	Level    int
}

// render turns a document into HTML. HTML inside the document is left out, so
// a document cannot run anything in the reader's browser. links are the
// document's own, which say where each [[name]] leads.
func render(docPath, body string, links []store.Link) (template.HTML, []heading, error) {
	to := map[string]string{}
	for _, l := range links {
		to[l.Name] = l.Path
	}
	p := parser.New(parser.WithExtensions(extension.NewGFMParser()),
		parser.WithInlineParsers(util.Prioritized[parser.InlineParser](wikiParser{to}, 150)))
	r := html.New(html.WithExtensions(
		extension.NewTableHTMLRenderer(extension.WithTableCellAlignMethod(extension.TableCellAlignAttribute)),
		extension.NewStrikethroughHTMLRenderer(), extension.NewTaskListItemHTMLRenderer()))
	src := []byte(body)
	doc := p.Parse(src)

	var toc []heading
	used := map[string]int{}
	err := ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.Heading:
			h := heading{Text: plain(n, src), Level: n.Level}
			h.ID = slug(h.Text)
			if used[h.ID]++; used[h.ID] > 1 {
				h.ID += "-" + strconv.Itoa(used[h.ID])
			}
			n.SetAttribute("id", text.NewMultiLineValueFromString(h.ID, text.IdentityDecoder))
			toc = append(toc, h)
		case *ast.Image:
			if id, ok := strings.CutPrefix(n.Destination.Value(src), "image:"); ok {
				n.Destination = text.NewSingleLineValueFromString("/image/"+url.PathEscape(id), text.IdentityDecoder)
			}
		case *ast.Link:
			if to, ok := docLink(docPath, n.Destination.Value(src)); ok {
				n.Destination = text.NewSingleLineValueFromString(to, text.IdentityDecoder)
			}
		}
		return ast.WalkContinue, nil
	})
	if err != nil {
		return "", nil, err
	}
	var b bytes.Buffer
	if err := r.Render(&b, src, doc); err != nil {
		return "", nil, err
	}
	return template.HTML(b.String()), toc, nil
}

// docLink points a relative link to another document at that document's page.
func docLink(from, dest string) (string, bool) {
	u, err := url.Parse(dest)
	if err != nil || u.Scheme != "" || u.Host != "" || !strings.HasSuffix(u.Path, ".md") || strings.HasPrefix(u.Path, "/") {
		return "", false
	}
	to := docURL(path.Join(path.Dir(from), u.Path))
	if u.Fragment != "" {
		to += "#" + url.PathEscape(slug(u.Fragment))
	}
	return to, true
}

// docURL is a document's page. Names may hold any character, so each part is
// escaped.
func docURL(p string) string { return "/doc/" + escapePath(p) }

func escapePath(p string) string {
	seg := strings.Split(p, "/")
	for i := range seg {
		seg[i] = url.PathEscape(seg[i])
	}
	return strings.Join(seg, "/")
}

func plain(n ast.Node, src []byte) string {
	var b strings.Builder
	ast.Walk(n, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			switch n := n.(type) {
			case *ast.Text:
				b.WriteString(n.Value.Value(src))
			case *ast.CodeSpan:
				b.WriteString(n.Value.Value(src))
			}
		}
		return ast.WalkContinue, nil
	})
	return b.String()
}

func slug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_':
			b.WriteRune(r)
		case r == ' ' || r == '-':
			b.WriteByte('-')
		}
	}
	if b.Len() == 0 {
		return "section"
	}
	return b.String()
}

// wikiParser reads [[name]], [[name|label]] and [[name#heading]].
type wikiParser struct{ to map[string]string }

func (wikiParser) Trigger() []byte { return []byte{'['} }

func (p wikiParser) Parse(_ ast.Node, block text.Reader, _ parser.Context) ast.Node {
	line, _ := block.PeekLine()
	if !bytes.HasPrefix(line, []byte("[[")) {
		return nil
	}
	end := bytes.Index(line, []byte("]]"))
	if end < 3 {
		return nil
	}
	target, label, labeled := strings.Cut(string(line[2:end]), "|")
	name, anchor, _ := strings.Cut(target, "#")
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	if !labeled {
		label = target
	}
	block.Advance(end + 2)
	dest, class := "", "wiki"
	if to := p.to[name]; to != "" {
		dest = docURL(to)
		if anchor != "" {
			dest += "#" + url.PathEscape(slug(anchor))
		}
	} else {
		// A link to nothing yet offers to write the document.
		dest, class = "/new?name="+url.QueryEscape(name), "wiki missing"
	}
	n := ast.NewLink(text.NewSingleLineValueFromString(dest, text.IdentityDecoder))
	n.SetAttribute("class", text.NewMultiLineValueFromString(class, text.IdentityDecoder))
	n.AppendChild(ast.NewText(text.NewSingleLineValueFromString(strings.TrimSpace(label), text.IdentityDecoder)))
	return n
}
