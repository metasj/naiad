//go:build !no_collections

package main

import (
	"net/http"
	"net/url"
	"strings"
)

// ---- Collections
//
// The page d:wikidata/Q42 is the item Q42 of the collection wikidata, at the address /d/wikidata/Q42.
// The page of a collection lists its items, and may be there without a text of its own.

func init() {
	register(Module{Name: "collections", Data: itemData,
		Exist: func(s *Store, names []string, have map[string]bool) error {
			for _, n := range names {
				if !have[n] && isCollection(n) {
					var some bool
					if err := s.r.QueryRow(`select exists(select 1 from names n join pages p on p.name=n.id where n.name>? and n.name<? and p.deleted=0)`, n+"/", n+"0").Scan(&some); err != nil {
						return err
					}
					if some {
						have[n] = true
					}
				}
			}
			return nil
		},
		Routes: func(s *Server, m *http.ServeMux) { m.HandleFunc("GET /d/{$}", s.collections) }})
}

func isCollection(title string) bool {
	rest, ok := strings.CutPrefix(title, "d:")
	return ok && rest != "" && !strings.Contains(rest, "/")
}

type item struct {
	Title, Name, Says string
	N                 int
}

type items struct {
	L    []item
	N    int
	More string
}

func itemData(s *Server, r *http.Request, _ *User, page string, d map[string]any) error {
	p, _ := d["P"].(*Page)
	if p == nil || page != "view" || !strings.HasPrefix(p.Title, "d:") {
		return nil
	}
	if !isCollection(p.Title) {
		d["InCollection"] = "d:" + strings.TrimPrefix(strings.Split(p.Title, "/")[0], "d:")
		return nil
	}
	const n = 200
	from, end := fold(p.Title)+"/", fold(p.Title)+"0"
	x := &items{}
	if err := s.r.QueryRow(`select count(*) from names n join pages p on p.name=n.id where n.name>? and n.name<? and p.deleted=0`, from, end).Scan(&x.N); err != nil || x.N == 0 {
		return err
	}
	rows, err := s.r.Query(`select p.title, n.name, r.text from names n join pages p on p.name=n.id join revisions r on r.id=p.rev
		where n.name>? and n.name<? and p.deleted=0 and r.hidden=0 order by n.name limit ?`, max(from, r.URL.Query().Get("after")), end, n)
	if err != nil {
		return err
	}
	defer rows.Close()
	last := ""
	for rows.Next() {
		var i item
		var b []byte
		if err = rows.Scan(&i.Title, &last, &b); err != nil {
			return err
		}
		text, err := unpack(b)
		if err != nil {
			return err
		}
		i.Name = i.Title[len(from):]
		_, body := split(text)
		if h, ok := strings.CutPrefix(strings.TrimLeft(body, "\n"), "# "); ok {
			if h, _, _ = strings.Cut(h, "\n"); h != i.Name && h != i.Title {
				i.Says = cleanTitle(markup.ReplaceAllString(h, " "))
			}
		}
		x.L = append(x.L, i)
	}
	if len(x.L) == n {
		x.More = pageURL(p.Title) + "?after=" + url.QueryEscape(last)
	}
	d["Items"], d["Missing"] = x, false
	return rows.Err()
}

// collections lists them, by looking for the next name after each.
func (s *Server) collections(w http.ResponseWriter, r *http.Request) {
	var l []item
	seen := map[string]bool{}
	for at := "d:"; len(l) < 500; {
		var title string
		var name string
		err := s.r.QueryRow(`select p.title, n.name from names n join pages p on p.name=n.id where n.name>? and n.name<'d;' and p.deleted=0 order by n.name limit 1`, at).Scan(&title, &name)
		if err != nil {
			if strings.Contains(err.Error(), "no rows") {
				break
			}
			fail(w, err)
			return
		}
		x := item{Name: strings.TrimPrefix(strings.Split(title, "/")[0], "d:")}
		x.Title = "d:" + x.Name
		f := fold(x.Title)
		if err = s.r.QueryRow(`select count(*) from names n join pages p on p.name=n.id where n.name>? and n.name<? and p.deleted=0`, f+"/", f+"0").Scan(&x.N); err != nil {
			fail(w, err)
			return
		}
		if at = f; name != f { // an item: go on after the last one, since "0" comes after "/"
			at = f + "0"
		}
		if !seen[f] {
			l, seen[f] = append(l, x), true
		}
	}
	s.html(w, r, "collections", "Collections", map[string]any{"L": l})
}
