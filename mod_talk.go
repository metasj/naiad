//go:build !no_talk

package main

import (
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Comments in the reader's language. The wiki does no translating itself: it keeps a list of what
// readers are waiting for, and a helper elsewhere (mods/talk/translator.py) asks for the next one and
// sends it back. A translation is made once, when someone first reads the comment, and is then kept.
// Anyone with an account can correct it; every version stays.

func init() {
	funcs["json"] = func(v any) (string, error) { b, err := json.Marshal(v); return string(b), err }
	register(Module{Name: "talk",
		Sends:  map[string]Sent{"/s/talk/": Shown, "/s/talk/lang": Quiet},
		Schema: talkSchema, Data: talkData,
		Routes: func(s *Server, m *http.ServeMux) {
			m.HandleFunc("GET /s/talk", s.talkNow)
			m.HandleFunc("POST /s/talk/lang", s.talkLang)
			m.HandleFunc("GET /s/talk/wanted", s.talkWanted)
			m.HandleFunc("GET /s/talk/{id}", s.talkOne)
			m.HandleFunc("POST /s/talk/{id}", s.talkSay)
		},
		Usage: "  translator NAME         let this account's helper program translate comments\n",
		Commands: map[string]func(*Server, []string) error{"translator": func(s *Server, args []string) error {
			if len(args) != 1 {
				return errors.New("Give one account name.")
			}
			x, err := s.w.Exec(`insert or ignore into talk_helpers select name from users where name=?`, args[0])
			if err == nil {
				if n, _ := x.RowsAffected(); n == 0 {
					return errors.New("There is no such account, or it is a helper already.")
				}
			}
			return err
		}}})
}

// talk_source: the language a comment was found to be written in. talk_langs: what each account reads.
const talkSchema = `
create table if not exists talk_texts(id integer primary key, note integer not null, lang text not null, time integer not null,
  author text not null, model text not null default '', text text not null, hidden integer not null default 0);
create index if not exists talk_texts_note on talk_texts(note, lang, id);
create table if not exists talk_wanted(note integer not null, lang text not null, given integer not null default 0, tries integer not null default 0, primary key(note, lang)) without rowid;
create table if not exists talk_source(note integer primary key, lang text not null);
create table if not exists talk_langs(user text primary key, lang text not null) without rowid;
create table if not exists talk_helpers(user text primary key) without rowid;
`

const (
	talkQueue = 500 // comments waiting at one time
	talkTries = 3   // after that a comment stays as it was written
	talkLease = 90  // seconds a helper has for one comment
)

type Said struct {
	ID, Note, Time            int64
	Lang, Author, Model, Text string
	Hidden                    bool
}

// reading says which language someone reads comments in; "" is as they were written.
func (s *Server) reading(r *http.Request, u *User) (code string) {
	if u != nil && s.r.QueryRow(`select lang from talk_langs where user=?`, u.Name).Scan(&code) == nil {
		return
	}
	if c, err := r.Cookie("talk"); err == nil && tongue(c.Value) != nil {
		code = c.Value
	}
	return
}

func talkData(s *Server, r *http.Request, u *User, page string, d map[string]any) error {
	switch page {
	case "view":
		code := s.reading(r, u)
		d["Tongues"], d["Tongue"] = tongues, tongue(code)
		if t := tongue(code); t != nil {
			open, _ := d["Open"].([]*Note)
			closed, _ := d["Closed"].([]*Note)
			_, err := s.inTongue(append(slices.Clone(open), closed...), t)
			return err
		}
	case "recent":
		if d["Before"] == true {
			return nil
		}
		rows, err := s.r.Query(`select p.title, t.author, t.lang, substr(t.text,1,400), t.time, '#note-'||n.id from talk_texts t join notes n on n.id=t.note join pages p on p.id=n.page
			where t.model='' and t.hidden=0 and n.hidden=0 and p.deleted=0 order by t.id desc limit 100`)
		if err != nil {
			return err
		}
		defer rows.Close()
		l := d["Rows"].([]Change)
		for rows.Next() {
			x, code := Change{Kind: "translation"}, ""
			if err = rows.Scan(&x.Title, &x.Author, &code, &x.Comment, &x.Time, &x.Place); err != nil {
				return err
			}
			x.Comment = short(tongueName(code) + ": " + x.Comment)
			l = append(l, x)
		}
		slices.SortStableFunc(l, func(a, b Change) int { return int(b.Time - a.Time) })
		d["Rows"] = l[:min(len(l), 100)]
		return rows.Err()
	}
	return nil
}

var saidPage = template.Must(template.New("").Parse(`<div class="said">{{if .Text}}<div lang="{{.T.Code}}" dir="auto">{{.Text}}</div><details class="dim"><summary>{{.Label}}</summary><div dir="auto"{{with .From}} lang="{{.}}"{{end}}>{{.Was}}</div></details>{{else}}<div dir="auto">{{.Was}}</div><span class="dim wait">{{.Label}}</span>{{end}} <a class="dim" href="/s/talk/{{.ID}}?lang={{.T.Code}}">✎ {{.T.Improve}}</a></div>`))

// inTongue puts the stored translations into the notes and their replies, and gives the notes that have none yet.
func (s *Server) inTongue(l []*Note, t *Tongue) (none []int64, err error) {
	var all []*Note
	for _, n := range l {
		all = append(append(all, n), n.Replies...)
	}
	if len(all) == 0 {
		return
	}
	ids := make([]int64, len(all))
	for i, n := range all {
		ids[i] = n.ID
	}
	in, _ := json.Marshal(ids)
	from, said := map[int64]string{}, map[int64]Said{}
	rows, err := s.r.Query(`select note, lang from talk_source where note in (select value from json_each(?))`, string(in))
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var code string
		rows.Scan(&id, &code)
		from[id] = code
	}
	rows.Close()
	rows, err = s.r.Query(`select id, note, author, model, text from talk_texts where id in
		(select max(id) from talk_texts where lang=? and hidden=0 and note in (select value from json_each(?)) group by note)`, t.Code, string(in))
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var x Said
		rows.Scan(&x.ID, &x.Note, &x.Author, &x.Model, &x.Text)
		said[x.Note] = x
	}
	rows.Close()
	for _, n := range all {
		x, ok := said[n.ID]
		if from[n.ID] == t.Code && !ok || n.Text == "" {
			n.Body = `<div class="said" dir="auto">` + n.Body + `</div>`
			continue
		}
		d := map[string]any{"ID": n.ID, "T": t, "Was": n.Body, "From": from[n.ID], "Label": t.Waiting}
		if ok {
			h, err := s.on(n.Title).render(x.Text)
			if err != nil {
				return nil, err
			}
			d["Text"] = h
			d["Label"] = strings.ReplaceAll(t.From, "%", tongueName(from[n.ID]))
			if x.Model == "" {
				d["Label"] = strings.ReplaceAll(t.Mended, "%", x.Author)
			}
		} else if !n.Hidden {
			none = append(none, n.ID)
		}
		var b strings.Builder
		if err = saidPage.Execute(&b, d); err != nil {
			return
		}
		n.Body = template.HTML(b.String())
	}
	return none, rows.Err()
}

// talkNow gives the open comments of a page as they are now, and asks for the translations that are missing.
// Only the page's script calls it, so a program that merely collects pages sets no translator to work.
func (s *Server) talkNow(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	t := tongue(s.reading(r, u))
	page, _ := strconv.ParseInt(r.FormValue("page"), 10, 64)
	var gone bool
	if t == nil || s.r.QueryRow(`select deleted from pages where id=?`, page).Scan(&gone) != nil || gone {
		http.NotFound(w, r)
		return
	}
	// A cheap look at whether anything is new comes first, because every open page asks every few seconds.
	var a, b, c, d, e int64
	if err := s.r.QueryRow(`select coalesce(max(id),0), coalesce(sum(hidden+2*(state='open')),0), (select coalesce(max(t.id),0) from notes n join talk_texts t on t.note=n.id where n.page=?1),
		(select coalesce(sum(t.hidden),0) from notes n join talk_texts t on t.note=n.id where n.page=?1), (select count(*) from notes n join talk_source t on t.note=n.id where n.page=?1) from notes where page=?1`, page).Scan(&a, &b, &c, &d, &e); err != nil {
		fail(w, err)
		return
	}
	who := ""
	if u != nil {
		who = u.Name
	}
	tag := `"` + hash(fmt.Sprint(t.Code, a, b, c, d, e, who))[:16] + `"`
	w.Header().Set("ETag", tag)
	w.Header().Set("Cache-Control", "private, no-cache")
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	open, _, err := s.pageNotes(page, u)
	if err != nil {
		fail(w, err)
		return
	}
	none, err := s.inTongue(open, t)
	if err == nil {
		err = s.want(none, t.Code)
	}
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	for _, n := range open {
		if err := tpl.ExecuteTemplate(w, "note", map[string]any{"N": n, "User": u}); err != nil {
			return
		}
	}
}

var talkBell = make(chan bool, 1) // rings when a comment is wanted

func (s *Server) want(notes []int64, code string) error {
	if len(notes) == 0 {
		return nil
	}
	in, _ := json.Marshal(notes)
	s.w.Exec(`delete from talk_wanted where tries>=? and given<?`, talkTries, time.Now().Unix()-24*3600) // may be asked for again
	_, err := s.w.Exec(`insert or ignore into talk_wanted(note, lang) select value, ?1 from json_each(?2) where (select count(*) from talk_wanted)<?3`, code, string(in), talkQueue)
	select {
	case talkBell <- true:
	default:
	}
	return err
}

func (s *Server) helper(u *User) bool {
	var n int
	return u != nil && s.r.QueryRow(`select 1 from talk_helpers where user=?`, u.Name).Scan(&n) == nil
}

// talkWanted hands a helper the next comment to translate, the newest first. With nothing to do the answer waits up to 25 seconds.
func (s *Server) talkWanted(w http.ResponseWriter, r *http.Request) {
	if !s.helper(s.user(r)) {
		http.Error(w, "This account is not a translator. The wiki's keeper can make it one.", http.StatusForbidden)
		return
	}
	type job struct {
		Note int64  `json:"note"`
		To   string `json:"to"`
		From string `json:"from,omitempty"` // what is known, or what its author reads
		Page string `json:"page"`           // what the comment is about, which tells a plough from a digger
		Text string `json:"text"`
	}
	for end := time.Now().Add(25 * time.Second); ; {
		var j job
		now := time.Now().Unix()
		err := s.w.QueryRow(`update talk_wanted set given=?1, tries=tries+1 where (note, lang)=(select w.note, w.lang from talk_wanted w join notes n on n.id=w.note join pages p on p.id=n.page
			where w.given<?1-?2 and w.tries<?3 and n.hidden=0 and p.deleted=0 order by w.note desc limit 1) returning note, lang`, now, talkLease, talkTries).Scan(&j.Note, &j.To)
		if err == nil {
			err = s.r.QueryRow(`select p.title, text, coalesce((select lang from talk_source where note=n.id), (select lang from talk_langs where user=n.author), '') from notes n join pages p on p.id=n.page where n.id=?`, j.Note).Scan(&j.Page, &j.Text, &j.From)
		}
		if err == nil {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(j)
			return
		}
		if !errors.Is(err, sql.ErrNoRows) {
			fail(w, err)
			return
		}
		left := time.Until(end)
		if left <= 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		select {
		case <-talkBell:
		case <-time.After(min(left, 5*time.Second)):
		case <-r.Context().Done():
			return
		}
	}
}

// talkSay takes a translation: from a helper, with the name of its model, or from an editor.
func (s *Server) talkSay(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == nil {
		http.Error(w, "Sign in first.", http.StatusUnauthorized)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 200<<10)
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	n, err := s.note(id)
	t := tongue(r.PostFormValue("lang"))
	if err != nil || t == nil || n.Hidden && !u.Moderator {
		http.NotFound(w, r)
		return
	}
	text, model, from := strings.TrimSpace(strings.ToValidUTF8(r.PostFormValue("text"), "\uFFFD")), short(r.PostFormValue("model")), tongue(r.PostFormValue("from"))
	switch do := r.PostFormValue("do"); {
	case do == "hide" || do == "show":
		if !u.Moderator {
			http.Error(w, "Only moderators can do this.", http.StatusForbidden)
			return
		}
		_, err = s.w.Exec(`update talk_texts set hidden=? where id=? and note=?`, do == "hide", r.PostFormValue("said"), id)
	case model != "":
		if !s.helper(u) {
			http.Error(w, "This account is not a translator.", http.StatusForbidden)
			return
		}
		if from == nil || from.Code != t.Code && text == "" || utf8.RuneCountInString(text) > 30000 {
			http.Error(w, "The language or the text is missing, or the text is too long.", http.StatusBadRequest)
			return
		}
		tx, e := s.w.Begin()
		if e != nil {
			fail(w, e)
			return
		}
		defer tx.Rollback()
		// No longer waited for: an editor was faster.
		if x, e := tx.Exec(`delete from talk_wanted where note=? and lang=?`, id, t.Code); e != nil {
			fail(w, e)
			return
		} else if k, _ := x.RowsAffected(); k == 0 {
			http.Error(w, "Nobody is waiting for this.", http.StatusConflict)
			return
		}
		_, err = tx.Exec(`insert or replace into talk_source values(?,?)`, id, from.Code)
		if err == nil && from.Code != t.Code {
			_, err = tx.Exec(`insert into talk_texts(note,lang,time,author,model,text) values(?,?,?,?,?,?)`, id, t.Code, time.Now().Unix(), u.Name, model, text)
		}
		if err == nil {
			err = tx.Commit()
		}
		if err == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	default:
		if text == "" || len(text) > 30000 {
			http.Error(w, "Write the translation first. It can have up to 30,000 letters.", http.StatusBadRequest)
			return
		}
		_, err = s.w.Exec(`insert into talk_texts(note,lang,time,author,text) values(?,?,?,?,?)`, id, t.Code, time.Now().Unix(), u.Name, text)
		if err == nil {
			_, err = s.w.Exec(`delete from talk_wanted where note=? and lang=?`, id, t.Code)
		}
		if err == nil {
			http.Redirect(w, r, pageURL(n.Title)+"#note-"+fmt.Sprint(id), http.StatusSeeOther)
			return
		}
	}
	if err != nil {
		fail(w, err)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/s/talk/%d?lang=%s", id, t.Code), http.StatusSeeOther)
}

// talkOne shows a comment, its translation to correct, and the earlier versions of it.
func (s *Server) talkOne(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	n, err := s.note(id)
	t := tongue(r.FormValue("lang"))
	if err != nil || t == nil || n.Hidden && (u == nil || !u.Moderator) {
		http.NotFound(w, r)
		return
	}
	if n.Body, err = s.on(n.Title).render(n.Text); err != nil {
		fail(w, err)
		return
	}
	rows, err := s.r.Query(`select id, note, lang, time, author, model, text, hidden from talk_texts where note=? and lang=? order by id desc limit 200`, id, t.Code)
	if err != nil {
		fail(w, err)
		return
	}
	defer rows.Close()
	var l []Said
	now := ""
	for rows.Next() {
		var x Said
		if err = rows.Scan(&x.ID, &x.Note, &x.Lang, &x.Time, &x.Author, &x.Model, &x.Text, &x.Hidden); err != nil {
			fail(w, err)
			return
		}
		if x.Hidden && (u == nil || !u.Moderator) {
			continue
		}
		if now == "" && !x.Hidden {
			now = x.Text
		}
		l = append(l, x)
	}
	s.html(w, r, "talk", t.Improve, map[string]any{"N": n, "T": t, "L": l, "Now": now})
}

func (s *Server) talkLang(w http.ResponseWriter, r *http.Request) {
	code, u := r.PostFormValue("lang"), s.user(r)
	if code != "" && tongue(code) == nil {
		http.Error(w, "The wiki does not have this language yet.", http.StatusBadRequest)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "talk", Value: code, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 365 * 24 * 3600})
	if u != nil {
		if _, err := s.w.Exec(`insert or replace into talk_langs values(?,?)`, u.Name, code); err != nil {
			fail(w, err)
			return
		}
	}
	http.Redirect(w, r, pageURL(cleanTitle(r.PostFormValue("title")))+"#notes", http.StatusSeeOther)
}

// Tongue is a language that comments can be read in, with the words around them.
type Tongue struct {
	Code, Name                     string
	From, Mended, Waiting, Improve string // % is a language's own name, or an editor's
	Words                          map[string]string
}

//go:embed mods/talk/tongues.json
var tonguesFile []byte

var tongues = func() (l []*Tongue) {
	if err := json.Unmarshal(tonguesFile, &l); err != nil {
		panic(err)
	}
	return
}()

func tongue(code string) *Tongue {
	for _, t := range tongues {
		if t.Code == code {
			return t
		}
	}
	return nil
}

func tongueName(code string) string {
	if t := tongue(code); t != nil {
		return t.Name
	}
	return "?"
}
