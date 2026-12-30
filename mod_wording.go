//go:build !no_wording

package main

import (
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Comments in the wording a reader chooses: advanced, simplified or drama-free. What someone wrote never
// changes. A rewording is a row of its own beside the comment, and the page holds both, so that a reader
// can switch any comment back to the original without asking the wiki again.

func init() {
	register(Module{Name: "wording", Schema: wordingSchema, Data: wordingData,
		Routes: func(s *Server, m *http.ServeMux) {
			m.HandleFunc("POST /s/wording", s.pickWording)
			m.HandleFunc("GET /s/note/{id}/{level}", s.wordingPage)
			m.HandleFunc("POST /s/note/{id}/{level}", s.reword)
		}})
}

// wordings: every version is kept, and the newest one that is not hidden counts. An empty text says that
// the comment is fine at this level as it was written. wording_picks: the level each account reads.
const wordingSchema = `
create table if not exists wordings(id integer primary key, note integer not null, level text not null, time integer not null,
  author text not null, model text not null default '', text text not null, hidden integer not null default 0);
create index if not exists wordings_note on wordings(note, level, id);
create table if not exists wording_picks(user text primary key, level text not null) without rowid;
`

type Level struct{ Code, Name, About string }

var levels = []*Level{
	{"advanced", "Advanced", "Exact terms and full detail, for readers who know the subject."},
	{"simplified", "Simplified", "Short sentences and everyday words. Special terms are explained."},
	{"drama-free", "Drama-free", "What was said about the subject, without heat, sarcasm or remarks about people. Doubts and disagreement stay."},
}

func level(code string) *Level {
	for _, l := range levels {
		if l.Code == code {
			return l
		}
	}
	return nil
}

type Wording struct {
	ID, Note, Time      int64
	Author, Model, Text string
	Hidden              bool
}

// readsAt says at which level someone reads comments; nil is as they were written.
func (s *Server) readsAt(r *http.Request, u *User) *Level {
	var code string
	if u != nil && s.r.QueryRow(`select level from wording_picks where user=?`, u.Name).Scan(&code) == nil {
		return level(code)
	}
	if c, err := r.Cookie("wording"); err == nil {
		return level(c.Value)
	}
	return nil
}

func wordingData(s *Server, r *http.Request, u *User, page string, d map[string]any) error {
	switch page {
	case "view":
		open, _ := d["Open"].([]*Note) // notes has filled these in: its name comes first
		closed, _ := d["Closed"].([]*Note)
		l := s.readsAt(r, u)
		d["Levels"], d["Level"] = levels, l
		return s.wordNotes(append(slices.Clone(open), closed...), l, u, d)
	case "recent":
		rows, err := s.r.Query(`select p.title, w.author, w.level, substr(w.text,1,400), w.time, '#note-'||n.id from wordings w join notes n on n.id=w.note join pages p on p.id=n.page
			where w.hidden=0 and w.text<>'' and n.hidden=0 and p.deleted=0 order by w.id desc limit 100`)
		if err != nil {
			return err
		}
		defer rows.Close()
		l := d["Rows"].([]Change)
		for rows.Next() {
			x, code := Change{Kind: "rewording"}, ""
			if err = rows.Scan(&x.Title, &x.Author, &code, &x.Comment, &x.Time, &x.Place); err != nil {
				return err
			}
			x.Comment = short(code + ": " + x.Comment)
			l = append(l, x)
		}
		slices.SortStableFunc(l, func(a, b Change) int { return int(b.Time - a.Time) })
		d["Rows"] = l[:min(len(l), 100)]
		return rows.Err()
	}
	return nil
}

// wordNotes puts the rewording at a level in front of what was written, in the notes and their replies.
func (s *Server) wordNotes(l []*Note, at *Level, u *User, d map[string]any) error {
	var all []*Note
	var ids []int64
	for _, n := range l {
		for _, x := range append([]*Note{n}, n.Replies...) {
			if x.Text != "" {
				all, ids = append(all, x), append(ids, x.ID)
			}
		}
	}
	have := map[int64]Wording{}
	if at != nil && len(ids) > 0 {
		in, _ := json.Marshal(ids)
		rows, err := s.r.Query(`select note, author, model, text from wordings where id in
			(select max(id) from wordings where level=? and hidden=0 and note in (select value from json_each(?)) group by note)`, at.Code, string(in))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x Wording
			if err = rows.Scan(&x.Note, &x.Author, &x.Model, &x.Text); err != nil {
				return err
			}
			have[x.Note] = x
		}
		if err = rows.Err(); err != nil {
			return err
		}
	}
	for _, n := range all {
		x, ok := have[n.ID]
		v := map[string]any{"N": n, "At": at, "By": x, "Fine": ok && x.Text == "", "User": u}
		if x.Text != "" {
			h, err := s.on(n.Title).render(x.Text)
			if err != nil {
				return err
			}
			v["Now"] = h
		}
		var b strings.Builder
		if err := tpl.ExecuteTemplate(&b, "wording/body", v); err != nil {
			return err
		}
		n.Body = template.HTML(b.String())
	}
	d["Worded"], d["Said"] = len(have), len(all)
	return nil
}

// reword takes a new wording of a comment, or hides one.
func (s *Server) reword(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == nil {
		http.Error(w, "Sign in first.", http.StatusUnauthorized)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 200<<10)
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	n, err := s.note(id)
	at := level(r.PathValue("level"))
	if err != nil || at == nil || n.Hidden && !u.Admin {
		http.NotFound(w, r)
		return
	}
	do := r.PostFormValue("do")
	if do == "hide" || do == "show" {
		if !u.Admin {
			http.Error(w, "Only admins can do this.", http.StatusForbidden)
			return
		}
		if _, err = s.w.Exec(`update wordings set hidden=? where id=? and note=?`, do == "hide", r.PostFormValue("version"), id); err != nil {
			fail(w, err)
			return
		}
		http.Redirect(w, r, fmt.Sprintf("/s/note/%d/%s", id, at.Code), http.StatusSeeOther)
		return
	}
	text := strings.TrimSpace(strings.ToValidUTF8(r.PostFormValue("text"), "\uFFFD"))
	if do == "fine" {
		text = ""
	} else if text == "" || len(text) > 30000 {
		http.Error(w, "Write the new wording first. It can have up to 30,000 letters.", http.StatusBadRequest)
		return
	}
	// People know best what they meant: a wording by the comment's own author is not replaced by others.
	x, err := s.w.Exec(`insert into wordings(note,level,time,author,model,text) select ?1,?2,?3,?4,?5,?6
		where ?7 or not exists(select 1 from wordings where note=?1 and level=?2 and hidden=0 and author=?8)`,
		id, at.Code, time.Now().Unix(), u.Name, short(strings.TrimSpace(r.PostFormValue("model"))), text, u.Admin || u.Name == n.Author, n.Author)
	if err != nil {
		fail(w, err)
		return
	}
	if k, _ := x.RowsAffected(); k == 0 {
		http.Error(w, n.Author+" has worded this comment themselves. Leave a reply if something is unclear.", http.StatusForbidden)
		return
	}
	http.Redirect(w, r, pageURL(n.Title)+"#note-"+fmt.Sprint(id), http.StatusSeeOther)
}

// wordingPage shows a comment, its wording at one level to improve, and the earlier versions of it.
func (s *Server) wordingPage(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	n, err := s.note(id)
	at := level(r.PathValue("level"))
	if err != nil || at == nil || n.Hidden && (u == nil || !u.Admin) {
		http.NotFound(w, r)
		return
	}
	if n.Body, err = s.on(n.Title).render(n.Text); err != nil {
		fail(w, err)
		return
	}
	rows, err := s.r.Query(`select id, note, time, author, model, text, hidden from wordings where note=? and level=? order by id desc limit 200`, id, at.Code)
	if err != nil {
		fail(w, err)
		return
	}
	defer rows.Close()
	var l []Wording
	now, own := "", false
	for rows.Next() {
		var x Wording
		if err = rows.Scan(&x.ID, &x.Note, &x.Time, &x.Author, &x.Model, &x.Text, &x.Hidden); err != nil {
			fail(w, err)
			return
		}
		if x.Hidden && (u == nil || !u.Admin) {
			continue
		}
		if now == "" && !x.Hidden {
			now = x.Text
		}
		own = own || x.Author == n.Author && !x.Hidden
		l = append(l, x)
	}
	s.html(w, r, "wording", at.Name+" wording", map[string]any{"N": n, "At": at, "Levels": levels, "L": l, "Now": now,
		"May": u != nil && (!own || u.Admin || u.Name == n.Author), "Own": own})
}

func (s *Server) pickWording(w http.ResponseWriter, r *http.Request) {
	code, u := r.PostFormValue("level"), s.user(r)
	if code != "" && level(code) == nil {
		http.Error(w, "There is no such level.", http.StatusBadRequest)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "wording", Value: code, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 365 * 24 * 3600})
	if u != nil {
		if _, err := s.w.Exec(`insert or replace into wording_picks values(?,?)`, u.Name, code); err != nil {
			fail(w, err)
			return
		}
	}
	http.Redirect(w, r, pageURL(cleanTitle(r.PostFormValue("title")))+"#notes", http.StatusSeeOther)
}
