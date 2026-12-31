package main

import (
	"bytes"
	"context"
	"html/template"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// topicURL gives the address of a topic. Where that would be the address of something else, such as /s/recent,
// the page itself has to do.
func topicURL(t string) string {
	if len(t) > 1 && t[1] == '/' && strings.Contains("dfrstvw", t[:1]) {
		return pageURL(t)
	}
	return "/" + strings.ReplaceAll(inPath(t), "%20", "_")
}

// with gives an address with one value of its query added, or taken out if it is there.
func with(path string, q url.Values, key, value string) string {
	n := url.Values{}
	found := false
	for k, l := range q {
		for _, v := range l {
			if k == key && v == value {
				found = true
			} else if k != "after" {
				n.Add(k, v)
			}
		}
	}
	if !found {
		n.Add(key, value)
	}
	if len(n) == 0 {
		return path
	}
	return path + "?" + n.Encode()
}

// ---- Special pages
//
// They are a flat set, each at /s/NAME. Two show others as sections: /s/tasks and /s/home.

// SpecialPage is one of them. A module names its own in Module.Pages.
type SpecialPage struct {
	Group string // "" for everyone, tasks, home or moderators
	Order int    // its place in the group, from 1
	Name  string // its address is /s/NAME
	What  string // its heading
	For   string // "" for everyone, editors or moderators
}

func (p SpecialPage) here(u *User) bool {
	return p.For == "" || u != nil && (p.For == "editors" || u.Moderator)
}

// ownPages are the special pages of the core.
var ownPages = []SpecialPage{{"", 1, "recent", "Recent changes", ""}, {"", 2, "search", "Search", ""}, {"moderators", 9, "deleted", "Deleted pages", "moderators"}}

// groups are what /s/ shows, in this order. Together are those whose pages one page shows as its sections.
// Keep special pages few: what one more list could show belongs to a page that is here already, or editors can
// shape it with a block such as [!contents].
var groups = []struct {
	Name, What string
	Together   bool
}{{"", "", false}, {"tasks", "Open tasks", true}, {"home", "Home", true}, {"moderators", "Moderators", false}}

// pagesIn gives the pages of a group that u can open here.
func pagesIn(name string, u *User) (l []SpecialPage) {
	add := func(from []SpecialPage) {
		for _, p := range from {
			if p.Group == name && p.here(u) {
				l = append(l, p)
			}
		}
	}
	add(ownPages)
	for _, m := range modules {
		add(m.Pages)
	}
	slices.SortStableFunc(l, func(a, b SpecialPage) int { return a.Order - b.Order })
	return l
}

func (s *Server) specialPages(w http.ResponseWriter, r *http.Request) {
	type row struct {
		Name, What string
		Pages      []SpecialPage
	}
	var l []row
	for _, x := range groups {
		if y := (row{"", x.What, pagesIn(x.Name, s.user(r))}); y.Pages != nil {
			if x.Together {
				y.Name = x.Name
			}
			l = append(l, y)
		}
	}
	s.html(w, r, "special", "Special pages", map[string]any{"All": l})
}

type sectionKey struct{}

// inSection says whether a page is being made as a section of another one. Then it shows only a few of its rows.
func inSection(r *http.Request) bool { return r.Context().Value(sectionKey{}) != nil }

const fewRows = 5

// someRows asks for n rows after the number that r names. A section gets a few from anywhere, so that each look finds
// others: rows after a random number, or the first ones where that gives too few.
func someRows[T any](r *http.Request, after int64, n int, most func() int64, get func(after int64, n int) ([]T, error)) ([]T, error) {
	if !inSection(r) {
		return get(after, n)
	}
	l, err := get(rand.Int64N(max(most(), 0)+1), fewRows)
	if err == nil && len(l) < fewRows {
		return get(0, fewRows)
	}
	return l, err
}

// heldBack is an answer that stays here.
type heldBack struct {
	bytes.Buffer
	head http.Header
	code int
}

func (k *heldBack) Header() http.Header { return k.head }
func (k *heldBack) WriteHeader(c int)   { k.code = c }

// together shows special pages as the sections of one: each is made as it would be at its own address, by m.
func (s *Server) together(m *http.ServeMux, name, title string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u := s.user(r)
		pages := pagesIn(name, u)
		if u == nil && len(pages) == 0 {
			http.Redirect(w, r, "/s/login?next=/s/"+name, http.StatusSeeOther)
			return
		}
		var l []template.HTML
		for _, p := range pages {
			q := r.Clone(context.WithValue(r.Context(), sectionKey{}, true))
			q.URL, q.RequestURI, q.Form = &url.URL{Path: "/s/" + p.Name}, "/s/"+p.Name, nil
			k := &heldBack{head: http.Header{}, code: 200}
			if m.ServeHTTP(k, q); k.code != 200 { // not for this account
				continue
			}
			b := strings.NewReplacer("<h2", "<h3", "</h2>", "</h3>", "<h1>", `<h2><a href="/s/`+p.Name+`">`, "</h1>", "</a></h2>").Replace(k.String())
			l = append(l, template.HTML(b))
		}
		w.Header().Set("Cache-Control", "no-store")
		s.html(w, r, "together", title, map[string]any{"L": l, "Refresh": name == "tasks"})
	}
}

func (s *Server) specialRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /s/{$}", s.specialPages)
	for _, x := range groups {
		if x.Together {
			m.HandleFunc("GET /s/"+x.Name, s.together(m, x.Name, x.What))
		}
	}
}

// backTo leads to a special page after something was done on it, or to the page that shows it as a section if it was done there.
func backTo(w http.ResponseWriter, r *http.Request, path string) {
	if u, err := url.Parse(r.Referer()); err == nil && (u.Path == "/s/tasks" || u.Path == "/s/home") {
		path = u.Path
	}
	http.Redirect(w, r, path, http.StatusSeeOther)
}
