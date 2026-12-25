//go:build !no_notes

package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func init() {
	funcs["short"] = short
	funcs["pair"] = func(n *Note, u *User) map[string]any { return map[string]any{"N": n, "User": u} }
	register(Module{Name: "notes", Schema: noteSchema, Data: noteData,
		Saved: func(tx *sql.Tx, p *Page, _ int64) error {
			if p.Form.Get("note") == "" {
				return nil
			}
			// The suggestion has become this edit.
			_, err := tx.Exec(`update notes set state='done', closed_by=(select author from revisions where id=?1), rev=?1 where id=?2 and page=?3 and state='open'`, p.Rev, p.Form.Get("note"), p.ID)
			return err
		},
		Routes: func(s *Server, m *http.ServeMux) {
			m.HandleFunc("GET /suggestions", s.suggestions)
			m.HandleFunc("POST /note", s.addNote)
			m.HandleFunc("POST /note/{id}", s.changeNote)
		}})
}

// noteData puts the notes below their page and into recent changes, and opens the editor with a suggestion.
func noteData(s *Server, r *http.Request, u *User, page string, d map[string]any) (err error) {
	p, _ := d["P"].(*Page)
	switch page {
	case "view":
		if p.ID != 0 {
			d["Open"], d["Closed"], err = s.pageNotes(p.ID, u)
		}
	case "edit":
		id, _ := strconv.ParseInt(r.URL.Query().Get("note"), 10, 64)
		n, e := s.note(id)
		if e != nil || n.Page != p.ID || n.State != "open" || n.Hidden {
			return
		}
		d["Note"], d["Summary"] = n, noteSummary(n)
		if t, err := apply(p.Text, n.Edits); err != nil {
			d["Moved"] = err.Error()
		} else if len(n.Edits) > 0 {
			p.Text, d["Find"] = t, n.Edits[0].New
		}
		if a, z, ok := locate(p.Text, n.Quote, n.Nth); ok && d["Find"] == nil {
			d["Find"] = p.Text[a:z]
		}
	case "recent":
		rows, err := s.r.Query(`select p.title, n.author, substr(case when n.text='' then n.quote else n.text end,1,400), case when n.suggestion then 'suggestion' when n.parent then 'reply' else 'comment' end, n.time, '#note-'||n.id
			from notes n join pages p on p.id=n.page where p.deleted=0 and n.hidden=0 order by n.id desc limit 100`)
		if err != nil {
			return err
		}
		defer rows.Close()
		l := d["Rows"].([]Change)
		for rows.Next() {
			var x Change
			if err = rows.Scan(&x.Title, &x.Author, &x.Comment, &x.Kind, &x.Time, &x.Place); err != nil {
				return err
			}
			x.Comment = short(x.Comment)
			l = append(l, x)
		}
		sort.SliceStable(l, func(i, j int) bool { return l[i].Time > l[j].Time })
		var waiting int
		s.r.QueryRow(`select count(*) from notes n join pages p on p.id=n.page where n.suggestion=1 and n.state='open' and n.hidden=0 and p.deleted=0`).Scan(&waiting)
		d["Rows"], d["Waiting"] = l[:min(len(l), 100)], waiting
		return rows.Err()
	}
	return
}

// A note is a comment on a page, or a suggestion: a change that someone else
// can turn into an edit. A suggestion may carry the edit itself, as exact
// pieces of the page's text to replace, from its author or from an agent.
const noteSchema = `
create table if not exists notes(id integer primary key, page integer not null, parent integer not null default 0, time integer not null,
  author text not null, suggestion integer not null default 0, text text not null, quote text not null default '', nth integer not null default 0,
  edits text not null default '', edits_by text not null default '', state text not null default 'open', closed_by text not null default '',
  rev integer not null default 0, hidden integer not null default 0, tried integer not null default 0, answer text not null default '');
create index if not exists notes_page on notes(page, id);
create index if not exists notes_open on notes(id) where suggestion=1 and state='open' and hidden=0;
`

type Edit struct {
	Old string `json:"old"`
	New string `json:"new"`
}

type Note struct {
	ID, Page, Parent, Time, Rev, Tried                           int64
	Author, Text, Quote, EditsBy, State, ClosedBy, Title, Answer string
	Suggestion, Hidden                                           bool
	Nth                                                          int
	Edits                                                        []Edit
	Body                                                         template.HTML
	Replies                                                      []*Note
}

const noteCols = `n.id, n.page, n.parent, n.time, n.rev, n.author, n.text, n.quote, n.edits_by, n.state, n.closed_by, p.title, n.answer, n.suggestion, n.hidden, n.tried, n.nth, n.edits`

func (s *Store) notes(where string, args ...any) (out []*Note, err error) {
	rows, err := s.r.Query(`select `+noteCols+` from notes n join pages p on p.id=n.page where `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		n, e := &Note{}, ""
		if err = rows.Scan(&n.ID, &n.Page, &n.Parent, &n.Time, &n.Rev, &n.Author, &n.Text, &n.Quote, &n.EditsBy, &n.State, &n.ClosedBy, &n.Title, &n.Answer,
			&n.Suggestion, &n.Hidden, &n.Tried, &n.Nth, &e); err != nil {
			return nil, err
		}
		if e != "" {
			json.Unmarshal([]byte(e), &n.Edits)
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) note(id int64) (*Note, error) {
	l, err := s.notes(`n.id=? and p.deleted=0`, id)
	if err == nil && len(l) == 0 {
		err = sql.ErrNoRows
	}
	if err != nil {
		return nil, err
	}
	return l[0], nil
}

// ---- Finding words of the shown page in its Markdown

var hiddenMarkup = regexp.MustCompile("^(?:\\[\\^[^\\]\\s]+\\]|!\\[\\[[^\\]\n]*\\]\\]|\\[\\[[^\\]|\n]*\\||\\[\\[|\\]\\]|\\]\\([^)\\s]*\\)|\\[|\\*+|`+|~~)")
var lineMarkup = regexp.MustCompile(`^[ \t]*(?:\[\^[^\]\s]+\]:[ \t]*|#{1,6} +|(?:> ?)+|[-*+] +|\d+[.)] +|\|[ :|-]*\|[ \t]*(?:\n|$)|\|)`)

// shown gives the words of a text without its markup, and where each byte came from.
func shown(src string) (string, []int) {
	var b strings.Builder
	var at []int
	put := func(i, n int) {
		for k := 0; k < n; k++ {
			at = append(at, i+k)
		}
		b.WriteString(src[i : i+n])
	}
	_, body := split(src)
	i, start := len(src)-len(body), true
	for i < len(src) {
		if start {
			start = false
			if m := lineMarkup.FindString(src[i:]); m != "" {
				i += len(m)
				start = strings.HasSuffix(m, "\n")
				continue
			}
		}
		if m := hiddenMarkup.FindString(src[i:]); m != "" {
			i += len(m)
			continue
		}
		c, n := utf8.DecodeRuneInString(src[i:])
		if c == '\\' && i+1 < len(src) && strings.IndexByte("\\`*_{}[]()#+-.!|~<>", src[i+1]) >= 0 {
			i++
			continue
		}
		if unicode.IsSpace(c) || c == '|' {
			start = c == '\n'
			if s := b.String(); s != "" && !strings.HasSuffix(s, " ") {
				at = append(at, i)
				b.WriteByte(' ')
			}
		} else {
			put(i, n)
		}
		i += n
	}
	return b.String(), at
}

func squeeze(s string) string { return strings.Join(strings.Fields(s), " ") }

// locate finds the nth place where the shown page has the quoted words.
func locate(src, quote string, nth int) (from, to int, ok bool) {
	quote = squeeze(quote)
	t, at := shown(src)
	if quote == "" {
		return
	}
	if strings.Count(t, quote) <= nth {
		nth = 0
	}
	p := 0
	for ; nth >= 0; nth-- {
		i := strings.Index(t[p:], quote)
		if i < 0 {
			return
		}
		p += i + 1
	}
	return at[p-1], at[p-1+len(quote)-1] + 1, true
}

// wording makes the edit that turns the quoted words into others. Only the words
// that differ are touched, so links around them stay.
func wording(src, quote, words string, nth int) (Edit, bool) {
	q, w := strings.Fields(quote), strings.Fields(words)
	a, z := 0, 0
	for a < len(q) && a < len(w) && q[a] == w[a] {
		a++
	}
	for z < len(q)-a && z < len(w)-a && q[len(q)-1-z] == w[len(w)-1-z] {
		z++
	}
	if a == len(q) && a == len(w) {
		return Edit{}, false
	}
	if a+z == len(q) { // only new words: keep a neighbour to hold on to
		if a > 0 {
			a--
		} else {
			z--
		}
	}
	base, _, ok := locate(src, quote, nth)
	if !ok {
		return Edit{}, false
	}
	// Look for the differing words from where the quote begins.
	mid := strings.Join(q[a:len(q)-z], " ")
	from, to, ok := locateFrom(src, base, strings.Join(q, " "), len(strings.Join(q[:a], " ")), len(mid), a > 0)
	if !ok {
		return Edit{}, false
	}
	old, now := src[from:to], strings.Join(w[a:len(w)-z], " ")
	if strings.HasSuffix(src[:from], "[[") && strings.HasPrefix(src[to:], "]]") {
		now = old + "|" + now // the link keeps its page
	}
	if strings.Count(old, "[[") != strings.Count(old, "]]") || strings.Contains(old, "\n") || strings.Count(old, "*")%2 == 1 {
		return Edit{}, false
	}
	if now == "" && from > 0 && src[from-1] == ' ' {
		from--
	}
	return anchor(src, from, to, now), true
}

func locateFrom(src string, base int, quote string, skip, n int, space bool) (int, int, bool) {
	t, at := shown(src)
	i := 0
	for i < len(at) && at[i] < base {
		i++
	}
	if space {
		skip++
	}
	if !strings.HasPrefix(t[min(i, len(t)):], quote) || n == 0 {
		return 0, 0, false
	}
	return at[i+skip], at[i+skip+n-1] + 1, true
}

// anchor widens a piece of text by whole words until it occurs only once.
func anchor(src string, from, to int, now string) Edit {
	a, z := from, to
	for strings.Count(src, src[a:z]) > 1 && (a > 0 || z < len(src)) {
		if a > 0 {
			a = strings.LastIndexAny(strings.TrimRight(src[:a], " \n"), " \n") + 1
		}
		if z < len(src) {
			t := strings.TrimLeft(src[z:], " \n")
			if i := strings.IndexAny(t, " \n"); i >= 0 {
				z = len(src) - len(t) + i
			} else {
				z = len(src)
			}
		}
	}
	return Edit{src[a:z], src[a:from] + now + src[to:z]}
}

var ErrMoved = errors.New("The page has changed since then, so the edit no longer fits.")

func apply(src string, edits []Edit) (string, error) {
	for _, e := range edits {
		if e.Old == "" || strings.Count(src, e.Old) != 1 {
			return src, ErrMoved
		}
		src = strings.Replace(src, e.Old, e.New, 1)
	}
	return src, nil
}

// ---- Leaving, answering and closing notes

func (s *Server) addNote(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == nil {
		http.Error(w, "Sign in first.", http.StatusUnauthorized)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 100<<10)
	if r.ParseForm() != nil {
		http.Error(w, "The comment is too long.", http.StatusRequestEntityTooLarge)
		return
	}
	f := func(k string) string {
		return strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(r.PostFormValue(k), "\uFFFD"), "\r\n", "\n"))
	}
	text, quote, words, sug := f("text"), squeeze(f("quote")), f("words"), f("kind") == "suggestion"
	p, err := s.load(f("title"))
	if err != nil || p.Deleted {
		http.NotFound(w, r)
		return
	}
	nth, _ := strconv.Atoi(f("nth"))
	parent, _ := strconv.ParseInt(f("parent"), 10, 64)
	if parent != 0 {
		up, err := s.note(parent)
		if err != nil || up.Page != p.ID || up.Parent != 0 || up.Hidden {
			http.NotFound(w, r)
			return
		}
		sug, quote, words = false, "", ""
	}
	if squeeze(words) == quote {
		words = "" // the form offers the quoted words to change; unchanged, they say nothing
	}
	if text == "" && (!sug || words == "") {
		http.Error(w, "Write something first.", http.StatusBadRequest)
		return
	}
	if len(text) > 10000 || len(quote) > 5000 || len(words) > 10000 {
		http.Error(w, "The comment is too long.", http.StatusRequestEntityTooLarge)
		return
	}
	edits, by := "", ""
	if sug && words != "" {
		if e, ok := wording(p.Text, quote, words, nth); ok {
			b, _ := json.Marshal([]Edit{e})
			edits, by = string(b), u.Name
		} else { // the exact place is unclear, so keep the words for whoever makes the edit
			text = strings.TrimSpace(text + "\n\nNew wording: " + words)
		}
	}
	x, err := s.w.Exec(`insert into notes(page,parent,time,author,suggestion,text,quote,nth,edits,edits_by,rev) values(?,?,?,?,?,?,?,?,?,?,?)`,
		p.ID, parent, time.Now().Unix(), u.Name, sug, text, quote, nth, edits, by, p.Rev)
	if err != nil {
		fail(w, err)
		return
	}
	id, _ := x.LastInsertId()
	w.Header().Set("X-Note", fmt.Sprint(id))
	http.Redirect(w, r, pageURL(p.Title)+"#note-"+fmt.Sprint(id), http.StatusSeeOther)
}

func (s *Server) changeNote(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == nil {
		http.Error(w, "Sign in first.", http.StatusUnauthorized)
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	n, err := s.note(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	switch do := r.PostFormValue("do"); do {
	case "close", "decline", "reopen":
		if n.Hidden {
			http.NotFound(w, r)
			return
		}
		state, by := map[string]string{"close": "done", "decline": "declined", "reopen": "open"}[do], u.Name
		if do == "reopen" {
			by = ""
		}
		_, err = s.w.Exec(`update notes set state=?, closed_by=? where id=?`, state, by, id)
	case "hide", "show":
		if !u.Admin {
			http.Error(w, "Only admins can do this.", http.StatusForbidden)
			return
		}
		_, err = s.w.Exec(`update notes set hidden=? where id=?`, do == "hide", id)
	default:
		http.Error(w, "Unknown action.", http.StatusBadRequest)
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	http.Redirect(w, r, pageURL(n.Title)+"#note-"+fmt.Sprint(id), http.StatusSeeOther)
}

// pageNotes gives a page's notes with the replies under each. Hidden ones are for admins.
func (s *Server) pageNotes(page int64, u *User) (open, closed []*Note, err error) {
	where := `n.page=? order by n.id limit 1000`
	if u == nil || !u.Admin {
		where = `n.page=? and n.hidden=0 order by n.id limit 1000`
	}
	l, err := s.notes(where, page)
	if err != nil {
		return
	}
	byID := map[int64]*Note{}
	for _, n := range l {
		if n.Body, err = s.on(n.Title).render(n.Text); err != nil {
			return
		}
		if n.Parent != 0 {
			if up := byID[n.Parent]; up != nil {
				up.Replies = append(up.Replies, n)
			}
			continue
		}
		byID[n.ID] = n
		if n.State == "open" && !n.Hidden {
			open = append(open, n)
		} else {
			closed = append(closed, n)
		}
	}
	return
}

// suggestions lists the open suggestions of the whole wiki, for editors and, with ?json, for agents.
func (s *Server) suggestions(w http.ResponseWriter, r *http.Request) {
	after, _ := strconv.ParseInt(r.FormValue("after"), 10, 64)
	const n = 100
	l, err := s.notes(`n.suggestion=1 and n.state='open' and n.hidden=0 and p.deleted=0 and n.id>? order by n.id limit ?`, after, n)
	if err != nil {
		fail(w, err)
		return
	}
	next := int64(0)
	if len(l) == n {
		next = l[n-1].ID
	}
	if r.Form.Has("json") {
		type item struct {
			ID     int64  `json:"id"`
			Title  string `json:"title"`
			Author string `json:"author"`
			Text   string `json:"text"`
			Quote  string `json:"quote,omitempty"`
			Edits  []Edit `json:"edits,omitempty"`
		}
		out := []item{}
		for _, x := range l {
			out = append(out, item{x.ID, x.Title, x.Author, x.Text, x.Quote, x.Edits})
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(out)
		return
	}
	s.html(w, r, "suggestions", "Open suggestions", map[string]any{"L": l, "Next": next})
}

func short(t string) string {
	x := []rune(squeeze(t))
	if len(x) > 90 {
		return string(x[:89]) + "…"
	}
	return string(x)
}

// noteSummary is the "What changed?" text for an edit that follows a suggestion.
func noteSummary(n *Note) string {
	t := n.Text
	if t == "" && len(n.Edits) > 0 {
		t = "new wording"
	}
	return "Suggestion by " + n.Author + ": " + short(t)
}
