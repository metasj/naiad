package main

import (
	"bytes"
	"context"
	"database/sql"
	"html/template"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
)

// ---- Addresses
//
// One letter says what kind of thing an address leads to:
//
//	/w/Crops           a page
//	/t/grain           a tag, and /t/ lists them
//	/d/wikidata/Q42    an item of a collection
//	/f/plough.jpg      a file: a picture or a source text
//	/r/                reserved for discussion forums
//	/s/recent          a special page, or what the pages of the wiki ask it for; /s/ lists those for people
//	/v/KEY             a version of a page, whatever its title is now
//
// Everything else, such as /Crops, is a topic.
//
// In a link, a tag is [[t:grain]] and an item [[d:wikidata/Q42]], and these are also their titles. Every other
// title is a page, whatever it begins with: [[t/grain]] is a page at /w/t/grain. The letter is a small one:
// D:Ream is a page.

const shortKinds = "td"

// oldPrefix gives what the beginning of a title became. Links, files and programs may still have the
// old one, so cleanTitle reads both. A module adds its own.
var oldPrefix = map[string]string{"tag": "t:"}

// oldCharters marks the pages of an older wiki that made subwikis by their titles.
var oldCharters = func(tx *sql.Tx) error { return nil }

func newPrefix(t string) string {
	if len(t) > 3 && t[0] == '/' && t[2] == '/' { // an address
		if strings.Contains(shortKinds, t[1:2]) {
			return t[1:2] + ":" + t[3:]
		} else if t[1] == 'w' {
			return t[3:]
		}
	}
	if i := strings.IndexByte(t, ':'); i > 0 && i < 10 && len(t) > i+1 {
		if hasShort(t) {
			return t[:2] + strings.TrimSpace(t[2:])
		}
		if p, ok := oldPrefix[strings.ToLower(t[:i])]; ok {
			return p + strings.TrimSpace(t[i+1:])
		}
	}
	return t
}

func hasShort(t string) bool {
	return len(t) > 2 && t[1] == ':' && strings.Contains(shortKinds, t[:1])
}

// topicURL gives the address of a topic. Where that would be the address of something else, such as /s/recent,
// the page itself has to do.
func topicURL(t string) string {
	if len(t) > 1 && t[1] == '/' && strings.Contains("dfrstvw", t[:1]) {
		return pageURL(t)
	}
	return "/" + strings.ReplaceAll(inPath(t), "%20", "_")
}

// fileOf gives the name of a page's file in an export, without .md. Tags and items stand in the folders t and d,
// because many systems don't allow a colon in a name. A page that would get in their way goes into the folder w.
func fileOf(title string) string {
	if hasShort(title) {
		return title[:1] + "/" + title[2:]
	}
	if len(title) > 2 && title[1] == '/' && strings.Contains(shortKinds+"w", strings.ToLower(title[:1])) {
		return "w/" + title
	}
	return title
}

func titleOfFile(file string) string {
	if t, ok := strings.CutPrefix(file, "w/"); ok {
		return t
	}
	if t := newPrefix("/" + file); hasShort(t) {
		return t
	}
	return file
}

// titleIn gives the title that an address of this wiki names.
func titleIn(path string) (string, bool) {
	if t, ok := strings.CutPrefix(path, "/w/"); ok {
		return t, true
	}
	if t := newPrefix(path); hasShort(t) {
		return t, true
	}
	return "", false
}

// shortRoutes answers /t/NAME and /d/COLLECTION/ITEM as /w/ answers other titles.
func shortRoutes(m *http.ServeMux, view, write http.HandlerFunc) {
	for _, k := range shortKinds {
		p, kind := "/"+string(k)+"/", string(k)+":"
		as := func(h http.HandlerFunc) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				r.SetPathValue("title", kind+r.PathValue("title"))
				h(w, r)
			}
		}
		m.HandleFunc("GET "+p+"{title...}", as(view))
		m.HandleFunc("POST "+p+"{title...}", as(write))
		m.HandleFunc("PUT "+p+"{title...}", as(write))
	}
}

// moveNames gives the pages of an older wiki their new titles. Links follow, because they lead to the name.
func moveNames(tx *sql.Tx) error {
	for old := range oldPrefix {
		rows, err := tx.Query(`select p.id, p.title, n.id, n.name from names n left join pages p on p.name=n.id where n.name>? and n.name<?`, old+":", old+";")
		if err != nil {
			return err
		}
		type row struct {
			page  sql.NullInt64
			title sql.NullString
			id    int64
			name  string
		}
		var l []row
		for rows.Next() {
			var x row
			if err = rows.Scan(&x.page, &x.title, &x.id, &x.name); err != nil {
				return err
			}
			l = append(l, x)
		}
		if err = rows.Err(); err != nil {
			return err
		}
		for _, x := range l {
			to, err := nameID(tx, fold(x.name))
			if err != nil {
				return err
			}
			if _, err = tx.Exec(`insert or ignore into links select ?, page from links where name=?`, to, x.id); err != nil {
				return err
			}
			if _, err = tx.Exec(`delete from links where name=?`, x.id); err != nil {
				return err
			}
			if !x.page.Valid {
				continue
			}
			title := cleanTitle(x.title.String)
			if err = makeWay(tx, title); err != nil {
				return err
			}
			if _, err = tx.Exec(`update pages set title=?, name=? where id=?`, title, to, x.page.Int64); err != nil {
				return err
			}
		}
	}
	return nil
}

// makeWay moves a page that already has a title which another page needs.
func makeWay(tx *sql.Tx, title string) error {
	p, err := findIn(tx, title)
	if err == sql.ErrNoRows {
		return nil
	} else if err != nil {
		return err
	}
	to := p.Title + " (page)"
	name, err := nameID(tx, fold(to))
	if err == nil {
		_, err = tx.Exec(`update pages set title=?, name=? where id=?`, to, name, p.ID)
	}
	return err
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

type specialPage struct{ Module, Name, What, For string }

func (p specialPage) here(u *User) bool {
	return (p.Module == "" || hasModule(p.Module)) && (p.For == "" || u != nil && (p.For == "editors" || u.Moderator))
}

// special lists the special pages that people open, in groups. Keep them few: what one more list could show
// belongs to a page that is here already, or editors can shape it with a block such as [!contents].
var special = []struct {
	Name, What string // the page that shows the others as sections, if there is one
	Pages      []specialPage
}{
	{"", "", []specialPage{{"", "recent", "Recent changes", ""}, {"", "search", "Search", ""}}},
	{"tasks", "Open tasks", []specialPage{{"welcome", "welcome", "First tasks", "editors"}, {"hold", "review", "Edits to review", "editors"},
		{"notes", "suggestions", "Corrections and bug reports", ""}, {"reports", "reports", "Reported errors", ""}, {"tags", "orphans", "Articles without a topic", ""}}},
	{"home", "Home", []specialPage{{"drafts", "drafts", "Your drafts", "editors"}, {"notes", "replies", "Replies to you", "editors"}, {"hold", "waiting", "Your edits that wait for a review", "editors"}}},
	{"", "Moderators", []specialPage{{"join", "accounts", "Accounts", "moderators"}, {"patrol", "patrol", "Patrol", "moderators"}, {"", "deleted", "Deleted pages", "moderators"}}},
}

// pagesIn gives the pages of a group that u can open here.
func pagesIn(name string, u *User) (l []specialPage) {
	for _, x := range special {
		if x.Name == name {
			for _, p := range x.Pages {
				if p.here(u) {
					l = append(l, p)
				}
			}
		}
	}
	return l
}

func (s *Server) specialPages(w http.ResponseWriter, r *http.Request) {
	type row struct {
		Name, What string
		Pages      []specialPage
	}
	var l []row
	for _, x := range special {
		y := row{x.Name, x.What, nil}
		for _, p := range x.Pages {
			if p.here(s.user(r)) {
				y.Pages = append(y.Pages, p)
			}
		}
		if y.Pages != nil {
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
	for _, x := range special {
		if x.Name != "" {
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

// ---- Older addresses

var oldWords = func() map[string]bool {
	m := map[string]bool{}
	for _, x := range strings.Fields(`accounts admin changes correct draft drafts edits elsewhere exists images inbox join
		list listed login logout mine note patrol preview recent rename report reports review search static suggest
		suggestions talk to undo upload waiting welcome`) {
		m[x] = true
	}
	return m
}()

// newName gives the special pages that had another name before.
var newName = map[string]string{"admin": "deleted", "drafts": "batch", "inbox": "replies", "mine": "home"}

// newAddress says where something is that had an address of its own before /s/, such as /recent.
func newAddress(path string) string {
	rest := strings.TrimPrefix(path, "/")
	first, more, _ := strings.Cut(rest, "/")
	switch {
	case newName[rest] != "":
		return "/s/" + newName[rest]
	case oldWords[first]:
		return "/s/" + rest
	case rest == "tags":
		return "/t/"
	case rest == "tags/orphans":
		return "/s/orphans"
	case first == "subwikis" && strings.HasSuffix(more, "/map"):
		return "/s/map/" + strings.TrimSuffix(more, "/map")
	}
	return ""
}

// isTopic says whether pages have this title. The module subwikis has it.
var isTopic = func(s *Server, title string) bool { return false }

// older lets old addresses work. Programs get their answer there, because many don't follow a redirect, and
// readers are led on. A word such as /mine is a topic once an article has that title.
func (s *Server) older(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		to := newAddress(r.URL.Path)
		switch {
		case to == "":
		case r.Method != "GET" && r.Method != "HEAD" || r.Header.Get("Authorization") != "":
			u := *r.URL
			u.Path = to
			if u.RawPath != "" {
				u.RawPath = newAddress(u.RawPath)
			}
			q := *r
			q.URL = &u
			r = &q
		case r.URL.RawQuery != "" || strings.Count(r.URL.Path, "/") > 1 || !isTopic(s, r.URL.Path[1:]):
			if to = newAddress(r.URL.EscapedPath()); r.URL.RawQuery != "" {
				to += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, to, http.StatusFound)
			return
		}
		next.ServeHTTP(w, r)
	})
}
