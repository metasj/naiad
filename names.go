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

// special lists the special pages that people open. Keep them few: a new one needs a good reason, because
// what a page like others can show, such as [!contents], editors can shape.
var special = []struct{ Module, Name, What, For string }{
	{"", "recent", "Recent changes", ""},
	{"changes", "changes", "All edits, for reading back and for programs", ""},
	{"", "search", "Search", ""},
	{"reports", "reports", "Errors that readers have reported", ""},
	{"notes", "suggestions", "Corrections that wait for an answer", ""},
	{"tags", "orphans", "Articles without a topic", ""},
	{"drafts", "mine", "Your drafts", "you"},
	{"notes", "inbox", "Replies to your comments", "you"},
	{"hold", "waiting", "Your edits that wait for a review", "you"},
	{"welcome", "welcome", "First tasks for newcomers", "you"},
	{"hold", "review", "Edits to review", "you"},
	{"patrol", "patrol", "Accounts to look at", "moderators"},
	{"join", "accounts", "Accounts", "moderators"},
	{"", "admin", "Deleted pages", "moderators"},
}

func (s *Server) specialPages(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	type row struct{ Name, What string }
	var all, own, mods []row
	for _, x := range special {
		if x.Module != "" && !hasModule(x.Module) {
			continue
		}
		switch y := (row{x.Name, x.What}); {
		case x.For == "":
			all = append(all, y)
		case x.For == "you" && u != nil:
			own = append(own, y)
		case x.For == "moderators" && u != nil && u.Moderator:
			mods = append(mods, y)
		}
	}
	s.html(w, r, "special", "Special pages", map[string]any{"All": all, "Own": own, "Mods": mods})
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

// newAddress says where something is that had an address of its own before /s/, such as /recent.
func newAddress(path string) string {
	rest := strings.TrimPrefix(path, "/")
	first, more, _ := strings.Cut(rest, "/")
	switch {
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
