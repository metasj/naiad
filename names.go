package main

import (
	"database/sql"
	"net/http"
	"net/url"
	"strings"
)

// ---- Short names
//
// Two kinds of page have an address of their own beside /w/: a tag, /t/grain, and an item of a
// collection, /d/wikidata/Q42. In a link they are written the same way, [[t/grain]]. All else is /w/.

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
