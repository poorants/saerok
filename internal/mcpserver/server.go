// Package mcpserver offers a store to coding agents as MCP tools.
package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/poorants/saerok/internal/store"
)

const instructions = `saerok is this person's long-term knowledge base, shared by all their repositories and sessions: their projects, business, apps, services and machines, plans, records and decisions, and what earlier sessions worked out.

Search it BEFORE you answer a question about this person's own things, and before investigating anything that may have been worked out already: decisions, conventions, traps, runbooks, past investigations. Ask with the whole question. brain_search starts with a few short snippets; if the answer is not there, ask the SAME question with the tier the result names before rephrasing.

Update it in the same turn, without being asked, when something is decided, a fact is verified, a problem is solved, or a document turns out to be wrong or old. Save what the next session would otherwise have to find out again: the conclusion and its reason, not a log of the work. Search first and change the document that is already there, with brain_patch: replace what no longer holds, and do not leave the old text beside the new. The replaced version stays in its history. Never store the value of a password, key or token.

Addresses are <owner>/<repo>/<area>/<name>.md. Take owner and repo from the working repository's git origin, or outside a repository from the documents a search finds. area is projects (has an end), areas (ongoing), resources (reference) or archives (finished). Knowledge that belongs to no single repository goes to <owner>/shared/. <owner>/<repo>/README.md is a repository's hub document. Connect documents with [[name]] links.

When a document answered, say so with brain_feedback and the question: the next similar question then finds it first.

A finished document is moved to archives, not deleted. brain_delete is for one that should not be there at all: wrong, doubled, or what the person wants gone.`

// Server makes the tools for each caller of one store.
type Server struct {
	store   *store.Store
	version string
	addFile string
	recent  recent
}

// New offers s. addFile is the command that adds a picture from a file, with
// FILE where its name goes.
func New(s *store.Store, version, addFile string) *Server {
	return &Server{store: s, version: version, addFile: addFile}
}

const (
	aboutSearch = "Search the knowledge base. Returns passages with their heading path; open a document with brain_get for its full text."
	aboutImage  = "Look at a picture in a document, by its image id. Open one only when its description is not enough."
)

type searchIn struct {
	Query     string   `json:"query" jsonschema:"The whole question, as a sentence"`
	Tier      int      `json:"tier,omitempty" jsonschema:"1 (default): up to 4 documents as short snippets. 2: up to 6 full passages. 3: up to 12 documents, archives included"`
	Repo      string   `json:"repo,omitempty" jsonschema:"The repository you are working in; its documents rank a little higher"`
	OnlyRepos []string `json:"onlyRepos,omitempty" jsonschema:"Search these repositories only"`
}

func (in searchIn) query() store.Query {
	return store.Query{Text: in.Query, Tier: in.Tier, Repo: in.Repo, OnlyRepos: in.OnlyRepos}
}

func picture(b []byte) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.ImageContent{Data: b, MIMEType: "image/jpeg"}}}
}

// For builds the tools for one caller. author signs every change; a reader gets
// only the tools that change nothing.
func (sv *Server) For(author string, canWrite bool) *mcp.Server {
	s, version := sv.store, sv.version
	srv := mcp.NewServer(&mcp.Implementation{Name: "saerok", Version: version}, &mcp.ServerOptions{Instructions: instructions})
	closed := false
	read := &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &closed}

	add(srv, "brain_search", aboutSearch, read,
		func(ctx context.Context, in searchIn) (any, error) {
			res, err := s.Search(ctx, in.query())
			if canWrite {
				sv.recent.remember(author, in.Query, res.Hits)
			}
			return res, err
		})

	type getIn struct {
		Path     string `json:"path" jsonschema:"Document path, usually from a brain_search hit"`
		Revision int64  `json:"revision,omitempty" jsonschema:"Return the text of this former version instead (an id from brain_revisions)"`
	}
	add(srv, "brain_get", "Read one document: its text, links in both directions and latest changes.", read,
		func(ctx context.Context, in getIn) (any, error) {
			if in.Revision != 0 {
				body, err := s.RevisionBody(ctx, in.Path, in.Revision)
				return map[string]any{"path": in.Path, "revision": in.Revision, "body": body}, err
			}
			doc, err := s.Get(ctx, in.Path)
			if q, ok := sv.recent.question(author, doc.Path); ok && err == nil && canWrite {
				// The document is what was asked for. A lost vote is not worth an error.
				s.Vote(ctx, []string{doc.Path}, store.Opened, q, author, "")
			}
			return doc, err
		})

	type imageIn struct {
		ID string `json:"id,omitempty" jsonschema:"The id from image:<id>. Without it, the tool says how to add a picture"`
	}
	about := aboutImage
	if canWrite {
		about += " Call it without an id to learn how to add a picture for reference, such as a design."
	}
	mcp.AddTool(srv, &mcp.Tool{Name: "brain_image", Description: about, Annotations: read},
		func(ctx context.Context, _ *mcp.CallToolRequest, in imageIn) (*mcp.CallToolResult, any, error) {
			if in.ID == "" {
				if !canWrite {
					return nil, nil, errors.New("give the id of a picture")
				}
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: sv.howToAdd()}}}, nil, nil
			}
			b, err := s.ImageData(ctx, in.ID)
			if err != nil {
				return nil, nil, err
			}
			return picture(b), nil, nil
		})

	if canWrite {
		addWriting(srv, s, author, func(p string) string { q, _ := sv.recent.question(author, p); return q }, nil)
	}

	type revisionsIn struct {
		Path  string `json:"path" jsonschema:"Document path"`
		Limit int    `json:"limit,omitempty" jsonschema:"How many versions (default 20)"`
	}
	add(srv, "brain_revisions", "List a document's versions: who changed it, when and why. Read an older one with brain_get and its id.", read,
		func(ctx context.Context, in revisionsIn) (any, error) {
			if in.Limit <= 0 {
				in.Limit = 20
			}
			return s.Revisions(ctx, in.Path, in.Limit)
		})

	type integrityIn struct {
		Limit int `json:"limit,omitempty" jsonschema:"How many of each kind to list (default 50). Broken links are always all listed"`
	}
	add(srv, "brain_integrity", "Check the link graph: broken links, documents nothing links to, and documents only a hub links to.", read,
		func(ctx context.Context, in integrityIn) (any, error) {
			i, err := s.Integrity(ctx)
			return shorten(i, in.Limit), err
		})
	return srv
}

// shorten keeps a large base's link check from filling the agent's context.
// Broken links stay whole: each one is a defect to fix.
func shorten(i store.Integrity, limit int) any {
	if limit < 1 {
		limit = 50
	}
	out := struct {
		store.Integrity
		OrphanCount   int `json:"orphan_count"`
		WeakNodeCount int `json:"weak_node_count"`
	}{i, len(i.Orphans), len(i.WeakNodes)}
	out.Orphans = i.Orphans[:min(limit, len(i.Orphans))]
	out.WeakNodes = i.WeakNodes[:min(limit, len(i.WeakNodes))]
	return out
}

func (sv *Server) howToAdd() string {
	return `Run this where the file is, with its name for FILE (PNG, JPEG, WebP or GIF):

  ` + sv.addFile + `

It keeps a small copy, enough for an agent to rebuild the screen from but not the original, and prints a line to put into a document with brain_put or brain_patch:

  ![what it shows](image:<id>)

Write between the brackets what a later search would ask for: what the picture shows, its style, and why it was kept. Beside it, say where the original is. A picture that no document shows is removed after a while. Do not add one that shows a password, a key or someone's private data.`
}

// writer is what the tools change documents through: a whole store, or the
// part of it that a caller from outside sees.
type writer interface {
	Put(ctx context.Context, p, body, author, note string) (store.WriteResult, error)
	Patch(ctx context.Context, p, baseSHA string, edits []store.Edit, author, note string) (store.WriteResult, error)
	Move(ctx context.Context, from, to string) (store.WriteResult, error)
	Delete(ctx context.Context, p, author, note string) (store.WriteResult, error)
	Vote(ctx context.Context, paths []string, kind, question, author, note string) ([]store.VoteResult, error)
}

// addWriting adds the tools that change something. question knows what a
// document was searched with. used, if there is one, is told first, and can
// refuse.
func addWriting(srv *mcp.Server, s writer, author string, question func(path string) string, used func(tool, what string) error) {
	if used == nil {
		used = func(string, string) error { return nil }
	}
	closed, yes := false, true
	additive := &mcp.ToolAnnotations{DestructiveHint: &closed, OpenWorldHint: &closed}

	type putIn struct {
		Path string `json:"path" jsonschema:"<owner>/<repo>/<area>/<name>.md"`
		Body string `json:"body" jsonschema:"The whole document in Markdown, starting with a # title. It replaces the current text; to change a part, use brain_patch"`
		Note string `json:"note" jsonschema:"One line on why this change exists"`
	}
	add(srv, "brain_put", "Create a document or replace its whole text. The replaced text stays in the history.", additive,
		func(ctx context.Context, in putIn) (any, error) {
			if err := used("brain_put", in.Path); err != nil {
				return nil, err
			}
			return s.Put(ctx, in.Path, in.Body, author, in.Note)
		})

	type editIn struct {
		Section string  `json:"section,omitempty" jsonschema:"A heading: replaces the heading and everything under it, so repeat the heading in body. If two headings share the text, give the full heading path (A > B)"`
		Anchor  string  `json:"anchor,omitempty" jsonschema:"Exact text that occurs once in the document: replaces just that text"`
		Expect  *string `json:"expect,omitempty" jsonschema:"The text you believe is there now. The edit is refused if it differs"`
		Body    string  `json:"body" jsonschema:"The replacement. Empty removes the addressed text"`
	}
	type patchIn struct {
		Path       string   `json:"path" jsonschema:"Document path"`
		Edits      []editIn `json:"edits" jsonschema:"Applied together or not at all. Each has either section or anchor"`
		BaseSHA256 string   `json:"baseSha256,omitempty" jsonschema:"The sha256 brain_get returned; refuses the change if the document has moved on since"`
		Note       string   `json:"note" jsonschema:"One line on why this change exists"`
	}
	add(srv, "brain_patch", "Change part of a document. Prefer this to brain_put for a document that exists.", additive,
		func(ctx context.Context, in patchIn) (any, error) {
			if err := used("brain_patch", in.Path); err != nil {
				return nil, err
			}
			edits := make([]store.Edit, len(in.Edits))
			for i, e := range in.Edits {
				edits[i] = store.Edit(e)
			}
			return s.Patch(ctx, in.Path, in.BaseSHA256, edits, author, in.Note)
		})

	type feedbackIn struct {
		Paths    []string `json:"paths" jsonschema:"The documents this vote is about"`
		Question string   `json:"question,omitempty" jsonschema:"The question they answered, as you asked it. Without it, the last search that showed the document is used"`
		Kind     string   `json:"kind,omitempty" jsonschema:"useful (default): it answered. noise: it got in the way"`
		Note     string   `json:"note,omitempty" jsonschema:"Why, in one line"`
	}
	add(srv, "brain_feedback", "Say which documents answered, or got in the way. The ranking learns from it: the next similar question finds the answer first.", additive,
		func(ctx context.Context, in feedbackIn) (any, error) {
			if in.Kind == "" {
				in.Kind = store.Useful
			}
			if in.Kind == store.Opened {
				return nil, errors.New("kind must be useful or noise")
			}
			if err := used("brain_feedback", strings.Join(in.Paths, ", ")); err != nil {
				return nil, err
			}
			for _, p := range in.Paths {
				if in.Question == "" {
					in.Question = question(p)
				}
			}
			return s.Vote(ctx, in.Paths, in.Kind, in.Question, author, in.Note)
		})

	type moveIn struct {
		Path string `json:"path" jsonschema:"Current path"`
		To   string `json:"to" jsonschema:"New path. To archive a document, change its area to archives"`
	}
	add(srv, "brain_move", "Rename, reclassify or archive a document. Links to the old path keep working.", additive,
		func(ctx context.Context, in moveIn) (any, error) {
			if err := used("brain_move", in.Path+" → "+in.To); err != nil {
				return nil, err
			}
			return s.Move(ctx, in.Path, in.To)
		})

	type deleteIn struct {
		Path string `json:"path" jsonschema:"Document path"`
		Note string `json:"note" jsonschema:"One line on why the document goes"`
	}
	add(srv, "brain_delete", fmt.Sprintf("Delete a document. For %d days a person can bring it back from the trash on the web page; you cannot. A finished document is not deleted but moved to archives, with brain_move.", store.TrashDays),
		&mcp.ToolAnnotations{DestructiveHint: &yes, OpenWorldHint: &closed},
		func(ctx context.Context, in deleteIn) (any, error) {
			if err := used("brain_delete", in.Path); err != nil {
				return nil, err
			}
			return s.Delete(ctx, in.Path, author, in.Note)
		})
}

// add registers a tool whose result is JSON text. A refusal goes back to the
// model as a readable tool error, so it can correct the call.
func add[In any](srv *mcp.Server, name, description string, a *mcp.ToolAnnotations, f func(context.Context, In) (any, error)) {
	mcp.AddTool(srv, &mcp.Tool{Name: name, Description: description, Annotations: a},
		func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
			v, err := f(ctx, in)
			if err != nil {
				return nil, nil, err
			}
			b, err := json.MarshalIndent(v, "", "  ")
			if err != nil {
				return nil, nil, err
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}, nil, nil
		})
}
