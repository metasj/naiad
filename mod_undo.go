//go:build !no_undo

package main

import (
	"errors"
	"html"
	"html/template"
	"net/http"
	"strings"
	"time"
)

func init() {
	register(Module{Name: "undo",
		Sends: map[string]Sent{"/s/undo": Shown},
		View:  undoView, Routes: func(s *Server, m *http.ServeMux) { m.HandleFunc("POST /s/undo", s.undo) }})
}

var errLater = errors.New("Later edits changed the same words, so this one can't be taken out by itself. Edit the page by hand instead.")

// without gives the current text of p with the edit that made version rev taken out. Later edits stay.
func (s *Server) without(p *Page, rev int64, u *User) (now, text, comment string, err error) {
	var author string
	var made, before int64
	if err = s.r.QueryRow(`select author, time from revisions where id=? and page=?`, rev, p.ID).Scan(&author, &made); err != nil {
		return "", "", "", errors.New("This page has no such version.")
	}
	if author == "import" {
		return "", "", "", errors.New("This version was loaded from a source. Only edits can be undone.")
	}
	var older bool // the columns are there with the module history
	if s.r.QueryRow(`select a.asof is not null and substr(a.asof,1,10) is not substr(b.asof,1,10) from revisions a, revisions b where a.id=? and b.id=?`, rev, p.Rev).Scan(&older); older {
		return "", "", "", errors.New("This edit is of an older text, not of the current one. Open that version and correct it there.")
	}
	// The version it was made on is the one before it in the page's own order.
	rows, err := s.r.Query(`select r.id from revisions r where r.page=? order by `+newest, p.ID)
	if err != nil {
		return "", "", "", err
	}
	for seen := false; rows.Next() && before == 0; {
		var id int64
		rows.Scan(&id)
		if seen {
			before = id
		}
		seen = seen || id == rev
	}
	rows.Close()
	if before == 0 {
		return "", "", "", errors.New("This edit made the page. A moderator can delete the page.")
	}
	var get [3]string
	for i, id := range []int64{p.Rev, rev, before} {
		var hidden bool
		if get[i], hidden, err = s.text(id); err != nil {
			return "", "", "", err
		}
		if hidden && !u.Moderator {
			return "", "", "", errors.New("A moderator has hidden this version or the one before it.")
		}
	}
	now = get[0]
	if rev == p.Rev {
		text = get[2]
	} else if text, err = merge(p.Rev, get[1], now, get[2]); err != nil {
		return "", "", "", errLater
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n" // as every saved text ends
	}
	if text == now {
		return "", "", "", errors.New("Nothing is left of this edit in the page.")
	}
	return now, text, "Undid the edit by " + author + " of " + time.Unix(made, 0).UTC().Format("2006-01-02 15:04"), nil
}

// undoView shows what would change: /w/TITLE?undo&rev=VERSION
func undoView(s *Server, w http.ResponseWriter, r *http.Request, p *Page, rev int64) bool {
	if !r.URL.Query().Has("undo") {
		return false
	}
	u := s.user(r)
	if u == nil {
		http.Error(w, "Sign in first.", http.StatusUnauthorized)
		return true
	}
	now, text, _, err := s.without(p, rev, u)
	d := map[string]any{"P": p, "Rev": rev}
	if err != nil {
		w.WriteHeader(http.StatusConflict)
		d["Why"] = err.Error()
	} else {
		d["Body"] = changed(now, text)
	}
	s.html(w, r, "undo", "Undo an edit of "+p.Title, d)
	return true
}

// changed shows the lines that differ, each with one line around it.
func changed(a, b string) template.HTML {
	var o strings.Builder
	edits(strings.SplitAfter(a, "\n"), strings.SplitAfter(b, "\n"), func(op byte, l []string) {
		switch op {
		case '-':
			o.WriteString("<del>" + html.EscapeString(strings.Join(l, "")) + "</del>")
		case '+':
			o.WriteString("<ins>" + html.EscapeString(strings.Join(l, "")) + "</ins>")
		default:
			if len(l) > 2 {
				l = []string{l[0], "…\n", l[len(l)-1]}
			}
			o.WriteString(html.EscapeString(strings.Join(l, "")))
		}
	})
	return template.HTML(o.String())
}

func (s *Server) undo(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == nil {
		http.Error(w, "Sign in first.", http.StatusUnauthorized)
		return
	}
	p, err := s.find(r.PostFormValue("title"))
	if err != nil || p.Deleted {
		http.NotFound(w, r)
		return
	}
	rev, err := pick(s, p, r.PostForm)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	_, text, comment, err := s.without(p, rev, u)
	if err == nil {
		// Saved on the version it was worked out from. If someone saves in between, both are joined.
		if _, _, err = s.save(p.Title, text, u.Name, comment, p.Rev); err == nil {
			http.Redirect(w, r, pageURL(p.Title), http.StatusSeeOther)
			return
		}
	}
	http.Error(w, err.Error(), http.StatusConflict)
}
