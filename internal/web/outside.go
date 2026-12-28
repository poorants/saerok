package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/poorants/saerok/internal/connector"
)

var errNoConnection = errors.New("there is no such connection")

func (s *site) outside(w http.ResponseWriter, r *http.Request, u User) error {
	c, _, err := s.Outside.Settings(r.Context())
	if err != nil {
		return err
	}
	return s.showOutside(w, r, u, http.StatusOK, c, "")
}

// showOutside says in one line what state the connector is in, and what is in
// the way if something is.
func (s *site) showOutside(w http.ResponseWriter, r *http.Request, u User, status int, c connector.Settings, problem string) error {
	ctx := r.Context()
	saved, down, err := s.Outside.Settings(ctx)
	if err != nil {
		return err
	}
	n, trouble := 0, ""
	if saved.On {
		if n, err = s.Outside.Count(ctx, saved); err != nil {
			trouble = err.Error()
		} else if down != "" {
			trouble = "It does not run: " + down
		} else if !s.Runs(ctx) {
			trouble = "It is starting. Load this page again in a moment."
		} else if err := s.Outside.Reach(ctx, saved); err != nil {
			trouble = "Claude cannot reach it yet: " + err.Error() + "."
		}
	}
	people, err := s.Outside.Connections(ctx)
	if err != nil {
		return err
	}
	uses, err := s.Outside.Uses(ctx, 20)
	if err != nil {
		return err
	}
	return s.show(w, r, u, status, "outside.html", "Claude apps", map[string]any{"Set": c, "Share": strings.Join(c.Share, "\n"), "Hide": strings.Join(c.Hide, "\n"),
		"Saved": saved, "Count": n, "Trouble": trouble, "Problem": problem, "People": people, "Uses": uses, "Port": connector.Port})
}

func (s *site) setOutside(w http.ResponseWriter, r *http.Request, u User) error {
	c, _, err := s.Outside.Settings(r.Context())
	if err != nil {
		return err
	}
	if r.FormValue("turn") == "off" {
		c.On = false
	} else {
		c.On, c.Home, c.URL, c.All = true, s.Home, r.FormValue("url"), r.FormValue("what") == "all"
		c.Share, c.Hide = paths(r.FormValue("share")), paths(r.FormValue("hide"))
		c.Write = r.FormValue("write") == "yes"
		if c.All {
			c.Share = nil
		}
		c.Limit, _ = strconv.Atoi(strings.TrimSpace(r.FormValue("limit")))
	}
	if err := s.Outside.Save(r.Context(), c); err != nil {
		return s.showOutside(w, r, u, http.StatusBadRequest, c, err.Error())
	}
	http.Redirect(w, r, "/outside", http.StatusSeeOther)
	return nil
}

func paths(text string) []string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func (s *site) endOutside(w http.ResponseWriter, r *http.Request, _ User) error {
	id, err := strconv.ParseInt(r.FormValue("id"), 10, 64)
	if err != nil || id < 1 {
		return refused{errNoConnection}
	}
	if err := s.Outside.End(r.Context(), id, ""); err != nil {
		return err
	}
	http.Redirect(w, r, "/outside", http.StatusSeeOther)
	return nil
}

// endFor ends the connections of someone who is no longer an admin.
func (s *site) endFor(r *http.Request) error {
	id := strings.ToLower(strings.TrimSpace(r.FormValue("id")))
	if s.Outside == nil || id == "" {
		return nil
	}
	return s.Outside.End(r.Context(), 0, id)
}

// askOutside is where Claude sends the person's browser. It always asks: the
// link may come from someone who wants to connect their own Claude account.
func (s *site) askOutside(w http.ResponseWriter, r *http.Request, u User) error {
	c, _, err := s.Outside.Settings(r.Context())
	if err != nil {
		return err
	}
	q := r.URL.Query()
	if _, err := c.Asked(q); err != nil {
		return refused{err}
	}
	n, err := s.Outside.Count(r.Context(), c)
	if err != nil {
		return refused{err}
	}
	w.Header().Set("Cache-Control", "no-store")
	allowForm(w)
	return s.show(w, r, u, http.StatusOK, "allow.html", "Allow Claude?", map[string]any{"Set": c, "Count": n, "Request": q.Encode()})
}

func (s *site) allowOutside(w http.ResponseWriter, r *http.Request, u User) error {
	c, _, err := s.Outside.Settings(r.Context())
	if err != nil {
		return err
	}
	q, err := url.ParseQuery(r.PostFormValue("request"))
	if err != nil {
		return refused{err}
	}
	ask, err := c.Asked(q)
	if err != nil {
		return refused{err}
	}
	to := c.Deny(ask)
	if r.PostFormValue("answer") == "allow" {
		if to, err = s.Outside.Allow(r.Context(), c, ask, u.Name); err != nil {
			return err
		}
		if s.Alert != nil {
			what := "read"
			if c.Write {
				what = "read and change"
			}
			s.Alert(u.Name + " allowed Claude to " + what + " the documents")
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	allowForm(w)
	http.Redirect(w, r, to, http.StatusSeeOther)
	return nil
}

// allowForm lets the answer end at Claude: some browsers hold the redirect
// after a form to form-action too.
func allowForm(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", strings.Replace(h.Get("Content-Security-Policy"), "form-action 'self'", "form-action 'self' https://claude.ai", 1))
}
