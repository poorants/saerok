// Package web is Saerok's page: search, read, write and manage the documents
// in a browser. The pages are plain HTML from the server, so there is nothing
// to build and nothing is loaded from anywhere else.
package web

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/poorants/saerok/internal/connector"
	"github.com/poorants/saerok/internal/store"
)

//go:embed pages assets
var files embed.FS

// User is who is asking.
type User struct {
	Name string
	Role string // store.Viewer, store.Editor or store.Admin
}

// Refusal is someone who tried to use the server and was not let in.
type Refusal struct{ ID, Device, At string }

// Config is what the page needs to know about the program around it.
type Config struct {
	Store   *store.Store
	Version string
	Program string // how to start saerok on this machine
	User    func(*http.Request) User
	// The rest is for a shared server; Address is empty on a single machine.
	Address  string // where agents connect
	Owner    string
	Refusals func() []Refusal
	// Update is a newer release and the command that brings it, if there is one.
	Update func() (version, command string)
	// Outside is the connector for the Claude apps, Home where this page is,
	// and Runs whether the connector's process is there.
	Outside *connector.State
	Home    string
	Runs    func(context.Context) bool
	Alert   func(text string)
}

type site struct {
	Config
	pages map[string]*template.Template
}

// New returns the handler for every page.
func New(c Config) http.Handler {
	s := &site{Config: c, pages: map[string]*template.Template{}}
	base := template.Must(template.New("base.html").Funcs(template.FuncMap{
		"doc": docURL, "esc": escapePath, "ago": ago, "mark": mark, "query": url.QueryEscape,
		"stem": func(p string) string { return strings.TrimSuffix(path.Base(p), ".md") },
		"repo": func(p string) string { return strings.Join(strings.SplitN(p, "/", 3)[:2], "/") },
	}).ParseFS(files, "pages/base.html"))
	names, err := files.ReadDir("pages")
	if err != nil {
		panic(err)
	}
	for _, f := range names {
		if f.Name() != "base.html" {
			s.pages[f.Name()] = template.Must(template.Must(base.Clone()).ParseFS(files, "pages/"+f.Name()))
		}
	}
	mux := http.NewServeMux()
	get := func(pattern string, h page) { mux.Handle("GET "+pattern, s.serve(store.Viewer, h)) }
	post := func(role, pattern string, h page) { mux.Handle("POST "+pattern, s.serve(role, h)) }
	get("/{$}", s.home)
	get("/search", s.search)
	get("/changes", s.changes)
	get("/in/{owner}/{repo}", s.repo)
	get("/doc/{path...}", s.doc)
	get("/version/{id}/{path...}", s.version)
	get("/image/{id}", s.image)
	post(store.Editor, "/image", s.addImage)
	get("/check", s.check)
	get("/connect", s.connect)
	mux.Handle("GET /new", s.serve(store.Editor, s.edit))
	mux.Handle("GET /edit/{path...}", s.serve(store.Editor, s.edit))
	post(store.Editor, "/save", s.save)
	post(store.Editor, "/preview", s.preview)
	post(store.Editor, "/move", s.move)
	post(store.Editor, "/restore", s.restore)
	post(store.Editor, "/delete", s.delete)
	get("/trash", s.trash)
	post(store.Editor, "/trash/restore", s.undelete)
	post(store.Admin, "/trash/erase", s.eraseTrash)
	post(store.Admin, "/erase", s.erase)
	if c.Address != "" {
		mux.Handle("GET /people", s.serve(store.Admin, s.people))
		post(store.Admin, "/people", s.setMember)
		post(store.Admin, "/people/remove", s.removeMember)
		post(store.Admin, "/people/owners", s.setOwners)
	}
	if c.Outside != nil {
		mux.Handle("GET /outside", s.serve(store.Admin, s.outside))
		post(store.Admin, "/outside", s.setOutside)
		post(store.Admin, "/outside/end", s.endOutside)
		mux.Handle("GET /outside/allow", s.serve(store.Admin, s.askOutside))
		post(store.Admin, "/outside/allow", s.allowOutside)
	}
	mux.Handle("GET /assets/", http.FileServerFS(files))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		// Nothing from outside, nothing inline, and no other site may frame us.
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; script-src 'self'; img-src 'self' data:; connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-cache")
		r.Body = http.MaxBytesReader(w, r.Body, 16<<20)
		mux.ServeHTTP(w, r)
	})
}

// Allows reports whether role may do what needs needs.
func Allows(role, needs string) bool {
	rank := []string{store.Viewer, store.Editor, store.Admin}
	return slices.Contains(rank, role) && slices.Index(rank, role) >= slices.Index(rank, needs)
}

type page func(http.ResponseWriter, *http.Request, User) error

func (s *site) serve(role string, h page) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := s.User(r)
		if !Allows(u.Role, role) {
			s.fail(w, r, u, http.StatusForbidden, "Your role does not allow this", "You are a "+u.Role+" here. Ask "+s.Owner+" to change it.")
			return
		}
		if err := h(w, r, u); err != nil {
			switch {
			case errors.Is(err, store.ErrNotFound):
				s.fail(w, r, u, http.StatusNotFound, "There is no such document", "It may have been erased, or the address is wrong.")
			case errors.Is(err, store.ErrConflict):
				s.fail(w, r, u, http.StatusConflict, "That did not go through", err.Error())
			case errors.Is(err, context.Canceled):
			case errors.As(err, new(refused)):
				s.fail(w, r, u, http.StatusBadRequest, "That did not go through", err.Error())
			default:
				log.Print(r.Method, " ", r.URL.Path, ": ", err)
				s.fail(w, r, u, http.StatusInternalServerError, "Something went wrong", err.Error())
			}
		}
	})
}

// refused is an answer to what the person entered, not a fault of ours.
type refused struct{ error }

type view struct {
	Title, Page, Q string
	User           User
	Shared         bool
	CanEdit, Admin bool
	Version        string
	Newer, Command string // for an admin
	Data           any
}

func (s *site) show(w http.ResponseWriter, r *http.Request, u User, status int, name, title string, data any) error {
	v := view{Title: title, Page: strings.TrimSuffix(name, ".html"), Q: r.FormValue("q"), User: u, Shared: s.Address != "",
		CanEdit: Allows(u.Role, store.Editor), Admin: Allows(u.Role, store.Admin), Version: s.Version, Data: data}
	if v.Admin && s.Update != nil {
		v.Newer, v.Command = s.Update()
	}
	var b bytes.Buffer
	if err := s.pages[name].Execute(&b, v); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, err := b.WriteTo(w)
	return err
}

func (s *site) fail(w http.ResponseWriter, r *http.Request, u User, status int, title, why string) {
	if err := s.show(w, r, u, status, "error.html", title, why); err != nil {
		http.Error(w, title, status)
	}
}

func (s *site) home(w http.ResponseWriter, r *http.Request, u User) error {
	repos, err := s.Store.Repos(r.Context())
	if err != nil {
		return err
	}
	changes, err := s.Store.Changes(r.Context(), 8, 0)
	if err != nil {
		return err
	}
	n := 0
	for _, x := range repos {
		n += x.Documents
	}
	return s.show(w, r, u, 200, "home.html", "Saerok", map[string]any{"Repos": repos, "Changes": changes, "Documents": n})
}

func (s *site) search(w http.ResponseWriter, r *http.Request, u User) error {
	q := strings.TrimSpace(r.FormValue("q"))
	if q == "" {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return nil
	}
	res, err := s.Store.Search(r.Context(), store.Query{Text: q, Tier: 3})
	if err != nil && !errors.Is(err, store.ErrNoWords) {
		return err
	}
	return s.show(w, r, u, 200, "search.html", q, res)
}

func (s *site) changes(w http.ResponseWriter, r *http.Request, u User) error {
	const size = 50
	from, _ := strconv.Atoi(r.FormValue("from"))
	from = max(0, from)
	c, err := s.Store.Changes(r.Context(), size+1, from)
	if err != nil {
		return err
	}
	next := 0
	if len(c) > size {
		c, next = c[:size], from+size
	}
	return s.show(w, r, u, 200, "changes.html", "Changes", map[string]any{"Changes": c, "Next": next})
}

func (s *site) repo(w http.ResponseWriter, r *http.Request, u User) error {
	owner, repo := r.PathValue("owner"), r.PathValue("repo")
	list, err := s.Store.List(r.Context(), owner, repo)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return store.ErrNotFound
	}
	type area struct {
		Name, About string
		Entries     []store.Entry
	}
	areas := []area{{Name: "root"}, {Name: "projects", About: "work that will end"}, {Name: "areas", About: "what you keep running"},
		{Name: "resources", About: "reference"}, {Name: "archives", About: "finished"}}
	for _, e := range list {
		for i := range areas {
			if areas[i].Name == e.Area {
				areas[i].Entries = append(areas[i].Entries, e)
			}
		}
	}
	return s.show(w, r, u, 200, "repo.html", owner+"/"+repo, map[string]any{"Owner": owner, "Repo": repo, "Areas": areas, "Count": len(list)})
}

type docView struct {
	store.Document
	HTML     template.HTML
	TOC      []heading
	Archived bool
	Archive  string // where archiving would put it; empty if it cannot be
	Broken   int
}

func (s *site) doc(w http.ResponseWriter, r *http.Request, u User) error {
	p := r.PathValue("path")
	d, err := s.Store.Get(r.Context(), p)
	if err != nil {
		return err
	}
	if d.Path != p { // it moved
		http.Redirect(w, r, docURL(d.Path), http.StatusFound)
		return nil
	}
	v := docView{Document: d}
	if v.HTML, v.TOC, err = render(d.Path, d.Body, d.Outgoing); err != nil {
		return err
	}
	if v.Revisions, err = s.Store.Revisions(r.Context(), p, 200); err != nil {
		return err
	}
	if seg := strings.SplitN(d.Path, "/", 4); len(seg) == 4 {
		if v.Archived = seg[2] == "archives"; !v.Archived {
			v.Archive = seg[0] + "/" + seg[1] + "/archives/" + seg[3]
		}
	}
	for _, l := range d.Outgoing {
		if l.Path == "" {
			v.Broken++
		}
	}
	return s.show(w, r, u, 200, "doc.html", d.Title, v)
}

func (s *site) image(w http.ResponseWriter, r *http.Request, _ User) error {
	b, err := s.Store.ImageData(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable") // the id is made from the picture
	_, err = w.Write(b)
	return err
}

// addImage takes a file from an agent's curl, so it answers in plain text.
func (s *site) addImage(w http.ResponseWriter, r *http.Request, u User) error {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	b, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "the file is larger than 16 MB", http.StatusRequestEntityTooLarge)
		return nil
	}
	i, err := s.Store.AddImage(r.Context(), b, u.Name)
	if errors.Is(err, store.ErrImage) {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return nil
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(w, i.Line())
	return nil
}

func (s *site) version(w http.ResponseWriter, r *http.Request, u User) error {
	p := r.PathValue("path")
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return store.ErrNotFound
	}
	d, err := s.Store.Get(r.Context(), p)
	if err != nil {
		return err
	}
	all, err := s.Store.Revisions(r.Context(), p, 1_000_000)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(all, func(v store.Revision) bool { return v.ID == id })
	if i < 0 {
		return store.ErrNotFound
	}
	text := func(v store.Revision) (string, error) {
		if v.ID == 0 {
			return d.Body, nil
		}
		return s.Store.RevisionBody(r.Context(), p, v.ID)
	}
	body, err := text(all[i])
	if err != nil {
		return err
	}
	data := map[string]any{"Doc": d, "Version": all[i], "Number": len(all) - i, "Of": len(all), "Current": i == 0, "Body": body}
	if i+1 < len(all) {
		before, err := text(all[i+1])
		if err != nil {
			return err
		}
		data["Diff"] = diff(before, body)
		data["Older"] = all[i+1].ID
	}
	if i > 0 {
		data["Newer"], data["HasNewer"] = all[i-1].ID, true
	}
	return s.show(w, r, u, 200, "version.html", d.Title, data)
}

type draft struct {
	Path, Base, Body, Note string
	New                    bool
	Repos                  []store.Repo
	Repo, Area, Name       string
	Problem                string
	Theirs                 []line // what changed under the person's hands
}

func (s *site) edit(w http.ResponseWriter, r *http.Request, u User) error {
	p := r.PathValue("path")
	if p != "" {
		d, err := s.Store.Get(r.Context(), p)
		if err != nil {
			return err
		}
		return s.show(w, r, u, 200, "edit.html", "Edit "+d.Title, draft{Path: d.Path, Base: d.SHA256, Body: d.Body})
	}
	f := draft{New: true, Name: r.FormValue("name"), Repo: r.FormValue("repo"), Area: "resources"}
	if f.Name != "" {
		f.Body = "# " + f.Name + "\n\n"
	}
	return s.showDraft(w, r, u, 200, f)
}

func (s *site) showDraft(w http.ResponseWriter, r *http.Request, u User, status int, f draft) (err error) {
	title := "Edit " + f.Path
	if f.New {
		title = "New document"
		if f.Repos, err = s.Store.Repos(r.Context()); err != nil {
			return err
		}
	}
	return s.show(w, r, u, status, "edit.html", title, f)
}

func (s *site) save(w http.ResponseWriter, r *http.Request, u User) error {
	// Browsers send line breaks as CRLF.
	f := draft{Path: r.FormValue("path"), Base: r.FormValue("base"), Note: strings.TrimSpace(r.FormValue("note")),
		Body: strings.ReplaceAll(r.FormValue("body"), "\r\n", "\n"), Repo: strings.Trim(r.FormValue("repo"), "/ "), Area: r.FormValue("area"), Name: r.FormValue("name")}
	note := f.Note
	if f.Base == "" {
		f.New = true
		f.Path = f.Repo + "/" + f.Area + "/" + fileName(f.Name)
	}
	if note == "" {
		note = "edited on the web page"
		if f.New {
			note = "written on the web page"
		}
	}
	res, err := s.Store.Replace(r.Context(), f.Path, f.Base, f.Body, u.Name, note)
	if err == nil {
		http.Redirect(w, r, docURL(res.Path), http.StatusSeeOther)
		return nil
	}
	if r.Context().Err() != nil {
		return err
	}
	// Whatever went wrong, the text goes back into the editor.
	f.Problem = err.Error()
	if errors.Is(err, store.ErrConflict) && !f.New {
		d, derr := s.Store.Get(r.Context(), f.Path)
		if derr != nil {
			return derr
		}
		f.Problem = "Someone changed this document while you were editing. Below is how the current text differs from yours. Put what you want to keep into your text, then save again to replace theirs."
		f.Base, f.Theirs = d.SHA256, diff(f.Body, d.Body)
	}
	return s.showDraft(w, r, u, http.StatusConflict, f)
}

var spaces = regexp.MustCompile(`[\s/\\]+`)

func fileName(title string) string {
	n := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(title)), ".md")
	if n = strings.Trim(spaces.ReplaceAllString(n, "-"), "-"); n == "" {
		return "" // the store explains what is missing
	}
	return n + ".md"
}

func (s *site) preview(w http.ResponseWriter, r *http.Request, _ User) error {
	d, err := s.Store.Get(r.Context(), r.FormValue("path")) // for where its links lead
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	h, _, err := render(r.FormValue("path"), r.FormValue("body"), d.Outgoing)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, err = w.Write([]byte(h))
	return err
}

func (s *site) move(w http.ResponseWriter, r *http.Request, _ User) error {
	res, err := s.Store.Move(r.Context(), r.FormValue("path"), strings.TrimSpace(r.FormValue("to")))
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrConflict) {
		return err
	} else if err != nil {
		return refused{err}
	}
	http.Redirect(w, r, docURL(res.Path), http.StatusSeeOther)
	return nil
}

func (s *site) restore(w http.ResponseWriter, r *http.Request, u User) error {
	p := r.FormValue("path")
	id, err := strconv.ParseInt(r.FormValue("version"), 10, 64)
	if err != nil {
		return store.ErrNotFound
	}
	body, err := s.Store.RevisionBody(r.Context(), p, id)
	if err != nil {
		return err
	}
	res, err := s.Store.Replace(r.Context(), p, r.FormValue("base"), body, u.Name, "restored version "+r.FormValue("number"))
	if err != nil {
		return err
	}
	http.Redirect(w, r, docURL(res.Path), http.StatusSeeOther)
	return nil
}

func (s *site) erase(w http.ResponseWriter, r *http.Request, _ User) error {
	p := r.FormValue("path")
	if strings.TrimSpace(r.FormValue("confirm")) != strings.TrimSuffix(path.Base(p), ".md") {
		return refused{errors.New("the name you typed does not match, so nothing was erased")}
	}
	if err := s.Store.Erase(r.Context(), p); err != nil {
		return err
	}
	return s.toRepo(w, r, p)
}

// toRepo goes to the list a document was in, or home if that is empty now.
func (s *site) toRepo(w http.ResponseWriter, r *http.Request, p string) error {
	seg := strings.SplitN(p, "/", 3)
	if list, err := s.Store.List(r.Context(), seg[0], seg[1]); err != nil || len(list) == 0 {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return err
	}
	http.Redirect(w, r, "/in/"+escapePath(seg[0]+"/"+seg[1]), http.StatusSeeOther)
	return nil
}

func (s *site) delete(w http.ResponseWriter, r *http.Request, u User) error {
	res, err := s.Store.Delete(r.Context(), r.FormValue("path"), u.Name, "deleted on the web page")
	if err != nil {
		return err
	}
	return s.toRepo(w, r, res.Path)
}

func (s *site) trash(w http.ResponseWriter, r *http.Request, u User) error {
	list, err := s.Store.Trash(r.Context())
	if err != nil {
		return err
	}
	return s.show(w, r, u, 200, "trash.html", "Trash", map[string]any{"Trash": list, "Days": store.TrashDays})
}

func (s *site) undelete(w http.ResponseWriter, r *http.Request, _ User) error {
	id, err := strconv.ParseInt(r.FormValue("id"), 10, 64)
	if err != nil {
		return store.ErrNotFound
	}
	p, err := s.Store.Undelete(r.Context(), id)
	if err != nil {
		return err
	}
	http.Redirect(w, r, docURL(p), http.StatusSeeOther)
	return nil
}

func (s *site) eraseTrash(w http.ResponseWriter, r *http.Request, _ User) error {
	id, err := strconv.ParseInt(r.FormValue("id"), 10, 64)
	if err != nil {
		return store.ErrNotFound
	}
	if err := s.Store.EraseTrash(r.Context(), id); err != nil {
		return err
	}
	http.Redirect(w, r, "/trash", http.StatusSeeOther)
	return nil
}

func (s *site) check(w http.ResponseWriter, r *http.Request, u User) error {
	i, err := s.Store.Integrity(r.Context())
	if err != nil {
		return err
	}
	pictures, err := s.Store.Images(r.Context())
	if err != nil {
		return err
	}
	bytes := 0
	for _, p := range pictures {
		bytes += p.Bytes
	}
	return s.show(w, r, u, 200, "check.html", "Links", map[string]any{"Links": i, "Pictures": len(pictures),
		"MB": fmt.Sprintf("%.1f", max(0.1, float64(bytes)/(1<<20))), "Limit": store.MaxImages >> 20, "Nearly": bytes > store.MaxImages/10*8})
}

func (s *site) connect(w http.ResponseWriter, r *http.Request, u User) error {
	return s.show(w, r, u, 200, "connect.html", "Connect", map[string]any{"Address": s.Address, "Program": s.Program, "Outside": s.Outside != nil && Allows(u.Role, store.Admin)})
}

func (s *site) people(w http.ResponseWriter, r *http.Request, u User) error {
	return s.showPeople(w, r, u, 200, "")
}

func (s *site) showPeople(w http.ResponseWriter, r *http.Request, u User, status int, problem string) error {
	members, err := s.Store.Members(r.Context())
	if err != nil {
		return err
	}
	devices, err := s.Store.Devices(r.Context())
	if err != nil {
		return err
	}
	owners, err := s.Store.Owners(r.Context())
	if err != nil {
		return err
	}
	return s.show(w, r, u, status, "people.html", "People and devices", map[string]any{"Owner": s.Owner, "Members": members,
		"Devices": devices, "Refusals": s.Refusals(), "Problem": problem, "Owners": strings.Join(owners, ", "), "Roles": []string{store.Viewer, store.Editor, store.Admin}})
}

func (s *site) setMember(w http.ResponseWriter, r *http.Request, u User) error {
	if err := s.Store.SetMember(r.Context(), r.FormValue("id"), r.FormValue("role"), u.Name); err != nil {
		return s.showPeople(w, r, u, http.StatusBadRequest, err.Error())
	}
	if r.FormValue("role") != store.Admin {
		if err := s.endFor(r); err != nil {
			return err
		}
	}
	http.Redirect(w, r, "/people", http.StatusSeeOther)
	return nil
}

func (s *site) removeMember(w http.ResponseWriter, r *http.Request, _ User) error {
	if err := s.Store.RemoveMember(r.Context(), r.FormValue("id")); err != nil {
		return err
	}
	if err := s.endFor(r); err != nil {
		return err
	}
	http.Redirect(w, r, "/people", http.StatusSeeOther)
	return nil
}

func (s *site) setOwners(w http.ResponseWriter, r *http.Request, u User) error {
	names := strings.FieldsFunc(r.FormValue("owners"), func(c rune) bool { return c == ',' || unicode.IsSpace(c) })
	if err := s.Store.SetOwners(r.Context(), names); err != nil {
		return s.showPeople(w, r, u, http.StatusBadRequest, err.Error())
	}
	http.Redirect(w, r, "/people", http.StatusSeeOther)
	return nil
}

// ago is a time as people say it. The page keeps the exact time beside it.
func ago(at string) string {
	t, err := time.Parse(time.RFC3339, at)
	if err != nil {
		return at
	}
	n := func(v int, unit string) string {
		if v == 1 {
			return "1 " + unit + " ago"
		}
		return fmt.Sprintf("%d %ss ago", v, unit)
	}
	switch d := time.Since(t); {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return n(int(d.Minutes()), "minute")
	case d < 24*time.Hour:
		return n(int(d.Hours()), "hour")
	case d < 30*24*time.Hour:
		return n(int(d.Hours()/24), "day")
	}
	return t.Format("2 Jan 2006")
}

// markup is the Markdown that only gets in the way inside a snippet.
var markup = strings.NewReplacer("**", "", "`", "", "[[", "", "]]", "")

// mark shows the words of the question inside a snippet.
func mark(text, q string) template.HTML {
	text = markup.Replace(text)
	var words []string
	for _, w := range strings.FieldsFunc(q, func(r rune) bool { return strings.ContainsRune(" \t.,?!\"'()", r) }) {
		if len([]rune(w)) > 1 {
			words = append(words, regexp.QuoteMeta(w))
		}
	}
	if len(words) == 0 {
		return template.HTML(template.HTMLEscapeString(text))
	}
	slices.SortFunc(words, func(a, b string) int { return len(b) - len(a) })
	var b strings.Builder
	pos := 0
	for _, m := range regexp.MustCompile("(?i)"+strings.Join(words, "|")).FindAllStringIndex(text, -1) {
		b.WriteString(template.HTMLEscapeString(text[pos:m[0]]) + "<mark>" + template.HTMLEscapeString(text[m[0]:m[1]]) + "</mark>")
		pos = m[1]
	}
	b.WriteString(template.HTMLEscapeString(text[pos:]))
	return template.HTML(b.String())
}
