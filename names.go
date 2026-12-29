package main

import (
	"database/sql"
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
// Everything else, such as /Crops, is a topic. In a link, a tag and an item are written as in their address,
// [[t/grain]], and all else is a page.

const shortKinds = "td"

// oldPrefix gives what the beginning of a title became. Links, files and programs may still have the
// old one, so cleanTitle reads both. A module adds its own.
var oldPrefix = map[string]string{"tag": "t/"}

// oldCharters marks the pages of an older wiki that made subwikis by their titles.
var oldCharters = func(tx *sql.Tx) error { return nil }

func newPrefix(t string) string {
	if len(t) > 2 && t[1] == '/' && strings.Contains(strings.ToUpper(shortKinds), t[:1]) {
		return strings.ToLower(t[:1]) + t[1:]
	}
	if i := strings.IndexByte(t, ':'); i > 0 && i < 10 && len(t) > i+1 {
		if p, ok := oldPrefix[strings.ToLower(t[:i])]; ok {
			return p + strings.TrimSpace(t[i+1:])
		}
	}
	return t
}

func hasShort(t string) bool {
	return len(t) > 2 && t[1] == '/' && strings.Contains(shortKinds, t[:1])
}

// otherLetter says that a title begins like the address of something that isn't a page.
func otherLetter(t string) bool { return len(t) > 1 && t[1] == '/' && strings.Contains("frsvw", t[:1]) }

// titleIn gives the title that an address of this wiki names.
func titleIn(path string) (string, bool) {
	if t, ok := strings.CutPrefix(path, "/w/"); ok {
		return t, true
	}
	if t := strings.TrimPrefix(path, "/"); hasShort(t) {
		return t, true
	}
	return "", false
}

// shortRoutes answers /t/NAME and /d/COLLECTION/ITEM as /w/ answers other titles.
func shortRoutes(m *http.ServeMux, view, write http.HandlerFunc) {
	for _, k := range shortKinds {
		p := string(k) + "/"
		as := func(h http.HandlerFunc) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				r.SetPathValue("title", p+r.PathValue("title"))
				h(w, r)
			}
		}
		m.HandleFunc("GET /"+p+"{title...}", as(view))
		m.HandleFunc("POST /"+p+"{title...}", as(write))
		m.HandleFunc("PUT /"+p+"{title...}", as(write))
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

type part struct{ Module, Path, What, For string }

// special lists the special pages that people open, and their parts. Keep them few: what one more list could
// show belongs to a page that is here already, or editors can shape it with a block such as [!contents].
var special = []struct {
	Name, What string
	Parts      []part
}{
	{"recent", "Recent changes", []part{{"", "recent", "Newest", ""}, {"changes", "recent/all", "All edits", ""}}},
	{"search", "Search", []part{{"", "search", "Search", ""}}},
	{"todo", "To do", []part{{"reports", "todo/reports", "Reported errors", ""}, {"notes", "todo/suggestions", "Corrections", ""},
		{"hold", "todo/review", "Edits to review", "editors"}, {"tags", "todo/topics", "Articles without a topic", ""}}},
	{"mine", "Yours", []part{{"drafts", "mine", "Drafts", "editors"}, {"notes", "mine/replies", "Replies", "editors"},
		{"hold", "mine/waiting", "Waiting for review", "editors"}, {"welcome", "mine/tasks", "First tasks", "editors"}}},
	{"accounts", "Accounts", []part{{"join", "accounts", "Accounts", "moderators"}, {"patrol", "accounts/patrol", "Patrol", "moderators"},
		{"", "accounts/deleted", "Deleted pages", "moderators"}}},
}

// partsOf gives the parts of a special page that u can open here.
func partsOf(name string, u *User) (l []part) {
	for _, x := range special {
		if x.Name != name {
			continue
		}
		for _, p := range x.Parts {
			if (p.Module == "" || hasModule(p.Module)) && (p.For == "" || u != nil && (p.For == "editors" || u.Moderator)) {
				l = append(l, p)
			}
		}
	}
	return l
}

// tabs gives the parts to show above a special page: none if it has only one, or if path is not one of them.
func tabs(path string, u *User) []part {
	path = strings.TrimPrefix(path, "/s/")
	name, _, _ := strings.Cut(path, "/")
	l := partsOf(name, u)
	for _, p := range l {
		if p.Path == path && len(l) > 1 {
			return l
		}
	}
	return nil
}

func (s *Server) specialPages(w http.ResponseWriter, r *http.Request) {
	type row struct {
		What  string
		Parts []part
	}
	var l []row
	for _, x := range special {
		if p := partsOf(x.Name, s.user(r)); len(p) > 0 {
			l = append(l, row{x.What, p})
		}
	}
	s.html(w, r, "special", "Special pages", map[string]any{"All": l})
}

// specialRoutes leads /s/todo, and other special pages without a list of their own, to their first part.
func (s *Server) specialRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /s/{$}", s.specialPages)
next:
	for _, x := range special {
		for _, p := range x.Parts {
			if p.Path == x.Name && (p.Module == "" || hasModule(p.Module)) {
				continue next
			}
		}
		m.HandleFunc("GET /s/"+x.Name, func(w http.ResponseWriter, r *http.Request) {
			if l := partsOf(x.Name, s.user(r)); len(l) > 0 {
				http.Redirect(w, r, "/s/"+l[0].Path, http.StatusFound)
			} else if s.user(r) == nil {
				http.Redirect(w, r, "/s/login?next=/s/"+x.Name, http.StatusSeeOther)
			} else {
				http.NotFound(w, r)
			}
		})
	}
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

// joined says which part of a special page took over what had a page of its own.
var joined = map[string]string{"admin": "accounts/deleted", "changes": "recent/all", "inbox": "mine/replies", "patrol": "accounts/patrol",
	"reports": "todo/reports", "review": "todo/review", "suggestions": "todo/suggestions", "waiting": "mine/waiting", "welcome": "mine/tasks"}

// newAddress says where something is that had an address of its own before /s/, such as /recent.
func newAddress(path string) string {
	rest := strings.TrimPrefix(path, "/")
	first, more, _ := strings.Cut(rest, "/")
	switch {
	case joined[rest] != "":
		return "/s/" + joined[rest]
	case oldWords[first]:
		return "/s/" + rest
	case rest == "tags":
		return "/t/"
	case rest == "tags/orphans":
		return "/s/todo/topics"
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
