package web

import (
	"crypto/rand"
	"crypto/subtle"
	"net"
	"net/http"
	"strings"
	"sync"
)

const cookie = "saerok"

// Local guards the page of a single machine. Other people may have accounts on
// the machine and can reach its loopback address, so the page opens only for a
// browser that came with the link the program made. The link works once and
// leaves a cookie behind; there is no password.
func Local(next http.Handler) (h http.Handler, token string) {
	token, session := rand.Text(), rand.Text()
	var mu sync.Mutex
	used := false
	next = http.NewCrossOriginProtection().Handler(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Another site's name that was pointed at this machine is not us.
		host := r.Host
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		if host = strings.Trim(host, "[]"); host != "localhost" && host != "127.0.0.1" && host != "::1" {
			http.Error(w, "unknown host name", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/open" {
			mu.Lock()
			ok := !used && subtle.ConstantTimeCompare([]byte(r.FormValue("token")), []byte(token)) == 1
			used = used || ok
			mu.Unlock()
			if ok {
				http.SetCookie(w, &http.Cookie{Name: cookie, Value: session, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
				// Not a redirect: a strict cookie is not sent along when the
				// chain began outside this page, as opening a link does.
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.Header().Set("Referrer-Policy", "same-origin")
				w.Write([]byte(`<!doctype html><meta http-equiv="refresh" content="0;url=/"><title>Saerok</title>`))
				return
			}
		}
		c, err := r.Cookie(cookie)
		if err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(session)) != 1 {
			http.Error(w, "This link was already used or is from an earlier start. Run saerok ui again.", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	}), token
}
