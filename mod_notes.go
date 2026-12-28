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
	register(Module{Name: "notes", Schema: noteSchema, Start: (*Store).startNotes, Data: noteData,
		Saved: noteSaved,
		Under: noteUnder,
		Routes: func(s *Server, m *http.ServeMux) {
			m.HandleFunc("GET /suggestions", s.suggestions)
			m.HandleFunc("POST /note", s.addNote)
			m.HandleFunc("POST /note/{id}", s.changeNote)
		}})
}

func noteSaved(tx *sql.Tx, p *Page, was int64) error {
	if p.Form.Get("note") != "" {
		// The suggestion has become this edit.
		if _, err := tx.Exec(`update notes set state='done', closed_by=(select author from revisions where id=?1), rev=?1 where id=?2 and page=?3 and state='open'`, p.Rev, p.Form.Get("note"), p.ID); err != nil {
			return err
		}
	}
	return movePageAnchors(tx, p, was)
}

func noteUnder(tx *sql.Tx, page int64) error {
	return syncPageAnchorsTx(tx, page)
}

// noteData puts the notes below their page and into recent changes, and opens the editor with a suggestion.
func noteData(s *Server, r *http.Request, u *User, page string, d map[string]any) (err error) {
	p, _ := d["P"].(*Page)
	switch page {
	case "view":
		if p.ID != 0 {
			old, _ := d["Old"].(bool)
			if !old {
				_ = s.catchUpPageAnchors(p)
			}
			d["Open"], d["Closed"], err = s.pageNotes(p.ID, u)
		}
	case "edit":
		id, _ := strconv.ParseInt(r.URL.Query().Get("note"), 10, 64)
		if id == 0 {
			return
		}
		_ = s.catchUpPageAnchors(p)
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
		if d["Find"] == nil && n.Status != "removed" {
			if n.AnchorRev == p.Rev && n.FromPos >= 0 && n.ToPos > n.FromPos && int(n.ToPos) <= len(p.Text) {
				d["Find"] = p.Text[n.FromPos:n.ToPos]
			} else if a, z, ok := locate(p.Text, n.Quote, n.Nth); ok {
				d["Find"] = p.Text[a:z]
			}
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
// note_anchors tracks where each quoted note sits in the current revision of its page.
const noteSchema = `
create table if not exists notes(id integer primary key, page integer not null, parent integer not null default 0, time integer not null,
  author text not null, suggestion integer not null default 0, text text not null, quote text not null default '', nth integer not null default 0,
  edits text not null default '', edits_by text not null default '', state text not null default 'open', closed_by text not null default '',
  rev integer not null default 0, hidden integer not null default 0, tried integer not null default 0, answer text not null default '');
create index if not exists notes_page on notes(page, id);
create index if not exists notes_open on notes(id) where suggestion=1 and state='open' and hidden=0;
create table if not exists note_anchors(note integer primary key, page integer not null, rev integer not null,
  from_pos integer not null, to_pos integer not null, nth integer not null default 0,
  prefix text not null default '', suffix text not null default '', exact text not null default '',
  status text not null default 'ok', was_rev integer not null default 0);
create index if not exists note_anchors_page on note_anchors(page);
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
	FromPos, ToPos, AnchorRev, WasRev                            int64
	AnchorNth                                                    int
	Prefix, Suffix, Exact, Status                                string
	Edits                                                        []Edit
	Body                                                         template.HTML
	Replies                                                      []*Note
}

const noteCols = `n.id, n.page, n.parent, n.time, n.rev, n.author, n.text, n.quote, n.edits_by, n.state, n.closed_by, p.title, n.answer, n.suggestion, n.hidden, n.tried, n.nth, n.edits,
  coalesce(a.from_pos,0), coalesce(a.to_pos,0), coalesce(a.rev,0), coalesce(a.was_rev,0), coalesce(a.nth,n.nth), coalesce(a.prefix,''), coalesce(a.suffix,''), coalesce(a.exact,n.quote), coalesce(a.status,'')`

func (s *Store) notes(where string, args ...any) (out []*Note, err error) {
	rows, err := s.r.Query(`select `+noteCols+` from notes n join pages p on p.id=n.page left join note_anchors a on a.note=n.id where `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		n, e := &Note{}, ""
		if err = rows.Scan(&n.ID, &n.Page, &n.Parent, &n.Time, &n.Rev, &n.Author, &n.Text, &n.Quote, &n.EditsBy, &n.State, &n.ClosedBy, &n.Title, &n.Answer,
			&n.Suggestion, &n.Hidden, &n.Tried, &n.Nth, &e,
			&n.FromPos, &n.ToPos, &n.AnchorRev, &n.WasRev, &n.AnchorNth, &n.Prefix, &n.Suffix, &n.Exact, &n.Status); err != nil {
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
	b.Grow(len(src))
	at := make([]int, 0, len(src))
	put := func(i, n int) {
		for k := 0; k < n; k++ {
			at = append(at, i+k)
		}
		b.WriteString(src[i : i+n])
	}
	_, body := split(src)
	i, start, sp := len(src)-len(body), true, true
	for i < len(src) {
		if start {
			start = false
			if m := lineMarkup.FindString(src[i:]); m != "" {
				i += len(m)
				start = strings.HasSuffix(m, "\n")
				continue
			}
		}
		switch src[i] {
		case '[', '!', ']', '*', '`', '~':
			if m := hiddenMarkup.FindString(src[i:]); m != "" {
				i += len(m)
				continue
			}
		}
		c, n := utf8.DecodeRuneInString(src[i:])
		if c == '\\' && i+1 < len(src) && strings.IndexByte("\\`*_{}[]()#+-.!|~<>", src[i+1]) >= 0 {
			i++
			continue
		}
		if unicode.IsSpace(c) || c == '|' {
			start = c == '\n'
			if !sp {
				at = append(at, i)
				b.WriteByte(' ')
				sp = true
			}
		} else {
			put(i, n)
			sp = false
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
	prefix, suffix := lastRunes(f("prefix"), anchorContext), firstRunes(f("suffix"), anchorContext)
	p, err := s.load(f("title"))
	if err != nil || p.Deleted {
		http.NotFound(w, r)
		return
	}
	nth, _ := strconv.Atoi(f("nth"))
	baseRev, _ := strconv.ParseInt(f("rev"), 10, 64)
	if baseRev == 0 {
		baseRev = p.Rev
	}
	parent, _ := strconv.ParseInt(f("parent"), 10, 64)
	if parent != 0 {
		up, err := s.note(parent)
		if err != nil || up.Page != p.ID || up.Parent != 0 || up.Hidden {
			http.NotFound(w, r)
			return
		}
		sug, quote, words, prefix, suffix = false, "", "", "", ""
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
		p.ID, parent, time.Now().Unix(), u.Name, sug, text, quote, nth, edits, by, baseRev)
	if err != nil {
		fail(w, err)
		return
	}
	id, _ := x.LastInsertId()
	if parent == 0 && quote != "" {
		a := s.initialAnchor(id, p, baseRev, quote, nth, prefix, suffix)
		_, _ = s.w.Exec(`insert or replace into note_anchors(note,page,rev,from_pos,to_pos,nth,prefix,suffix,exact,status,was_rev) values(?,?,?,?,?,?,?,?,?,?,?)`,
			a.Note, a.Page, a.Rev, a.FromPos, a.ToPos, a.Nth, a.Prefix, a.Suffix, a.Exact, a.Status, a.WasRev)
	}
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

// ---- Tracking highlights across edits

const anchorContext = 32 // runes kept before and after a highlight, for fallback search

type noteAnchor struct {
	Note, Page, Rev, FromPos, ToPos, WasRev int64
	Nth                                     int
	Prefix, Suffix, Exact, OrigQuote        string
	Status                                  string
}

func firstRunes(s string, n int) string {
	i := 0
	for k := 0; k < n && i < len(s); k++ {
		_, w := utf8.DecodeRuneInString(s[i:])
		i += w
	}
	return s[:i]
}

func lastRunes(s string, n int) string {
	i := len(s)
	for k := 0; k < n && i > 0; k++ {
		_, w := utf8.DecodeLastRuneInString(s[:i])
		i -= w
	}
	return s[i:]
}

func countBefore(text, sub string, pos int, cache map[string][]int) int {
	if sub == "" || pos <= 0 {
		return 0
	}
	if cache != nil {
		hits, ok := cache[sub]
		if !ok {
			for i := 0; i < len(text); {
				j := strings.Index(text[i:], sub)
				if j < 0 {
					break
				}
				hits = append(hits, i+j)
				i += j + 1
			}
			cache[sub] = hits
		}
		return sort.SearchInts(hits, pos)
	}
	n := 0
	for i := 0; i < pos; {
		j := strings.Index(text[i:], sub)
		if j < 0 || i+j >= pos {
			break
		}
		n++
		i += j + 1
	}
	return n
}

// spanToShown projects a Markdown byte range [from, to) onto the shown text and computes context and nth.
func spanToShown(shownText string, at []int, from, to int, cache map[string][]int) (exact, prefix, suffix string, nth int, ok bool) {
	if from < 0 || to <= from || len(at) == 0 {
		return
	}
	sFrom := sort.SearchInts(at, from)
	sTo := sort.SearchInts(at, to)
	if sFrom >= len(shownText) || sTo <= sFrom {
		return
	}
	for sFrom < sTo && shownText[sFrom] == ' ' {
		sFrom++
	}
	for sTo > sFrom && shownText[sTo-1] == ' ' {
		sTo--
	}
	if sTo <= sFrom {
		return
	}
	exact = shownText[sFrom:sTo]
	prefix = lastRunes(shownText[:sFrom], anchorContext)
	suffix = firstRunes(shownText[sTo:], anchorContext)
	nth = countBefore(shownText, exact, sFrom, cache)
	return exact, prefix, suffix, nth, true
}

// contextScore scores how well shownText around [pos, pos+qlen) matches prefix and suffix (0..1).
func contextScore(shownText string, pos, qlen int, prefix, suffix string) float64 {
	var parts, score float64
	if prefix != "" {
		parts++
		got := lastRunes(shownText[:pos], anchorContext)
		score += suffixSim(prefix, got)
	}
	if suffix != "" {
		parts++
		got := firstRunes(shownText[pos+qlen:], anchorContext)
		score += prefixSim(suffix, got)
	}
	if parts == 0 {
		return 0
	}
	return score / parts
}

func suffixSim(want, got string) float64 {
	a, b := []rune(want), []rune(got)
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	k := 0
	for k < len(a) && k < len(b) && a[len(a)-1-k] == b[len(b)-1-k] {
		k++
	}
	edge := float64(k) / float64(len(a))
	return max(edge, trigramJaccard(want, got))
}

func prefixSim(want, got string) float64 {
	a, b := []rune(want), []rune(got)
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	k := 0
	for k < len(a) && k < len(b) && a[k] == b[k] {
		k++
	}
	edge := float64(k) / float64(len(a))
	return max(edge, trigramJaccard(want, got))
}

func trigramJaccard(a, b string) float64 {
	ra, rb := []rune(strings.ToLower(a)), []rune(strings.ToLower(b))
	if len(ra) < 3 || len(rb) < 3 {
		if strings.EqualFold(a, b) && a != "" {
			return 1
		}
		return 0
	}
	sa := make(map[string]struct{}, len(ra))
	for i := 0; i+3 <= len(ra); i++ {
		sa[string(ra[i:i+3])] = struct{}{}
	}
	seen := make(map[string]struct{}, len(rb))
	inter := 0
	for i := 0; i+3 <= len(rb); i++ {
		g := string(rb[i : i+3])
		if _, dup := seen[g]; dup {
			continue
		}
		seen[g] = struct{}{}
		if _, ok := sa[g]; ok {
			inter++
		}
	}
	union := len(sa) + len(seen) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

// findByContext locates quote in shownText using prefix/suffix context.
// It refuses ambiguous or low-confidence matches rather than guessing silently.
func findByContext(shownText string, at []int, quote, prefix, suffix string) (from, to int, ok bool) {
	quote = squeeze(quote)
	if quote == "" || len(at) == 0 {
		return 0, 0, false
	}
	var hits []int
	for i := 0; i < len(shownText); {
		j := strings.Index(shownText[i:], quote)
		if j < 0 {
			break
		}
		hits = append(hits, i+j)
		i += j + 1
	}
	if len(hits) == 0 {
		return 0, 0, false
	}
	if len(hits) == 1 {
		pos := hits[0]
		if prefix != "" || suffix != "" {
			sc := contextScore(shownText, pos, len(quote), prefix, suffix)
			minSc := 0.30
			if len(quote) >= 40 {
				minSc = 0.15
			}
			if sc < minSc {
				return 0, 0, false
			}
		}
		return at[pos], at[pos+len(quote)-1] + 1, true
	}
	if prefix == "" && suffix == "" {
		return 0, 0, false
	}
	bestPos, bestScore, secondScore := -1, -1.0, -1.0
	for _, pos := range hits {
		sc := contextScore(shownText, pos, len(quote), prefix, suffix)
		if sc > bestScore {
			secondScore = bestScore
			bestScore = sc
			bestPos = pos
		} else if sc > secondScore {
			secondScore = sc
		}
	}
	if bestScore < 0.45 || bestScore-secondScore < 0.20 {
		return 0, 0, false
	}
	return at[bestPos], at[bestPos+len(quote)-1] + 1, true
}

// locateShown locates quote at initial comment creation using context first, then nth.
func locateShown(shownText string, at []int, quote string, nth int, prefix, suffix string) (from, to int, ok bool) {
	quote = squeeze(quote)
	if quote == "" || len(at) == 0 {
		return 0, 0, false
	}
	var hits []int
	for i := 0; i < len(shownText); {
		j := strings.Index(shownText[i:], quote)
		if j < 0 {
			break
		}
		hits = append(hits, i+j)
		i += j + 1
	}
	if len(hits) == 0 {
		return 0, 0, false
	}
	pos := hits[0]
	if nth >= 0 && nth < len(hits) {
		pos = hits[nth]
	}
	if len(hits) > 1 && (prefix != "" || suffix != "") {
		best, bestDist := -1.0, len(hits)+1
		for idx, p := range hits {
			sc := contextScore(shownText, p, len(quote), prefix, suffix)
			d := idx - nth
			if d < 0 {
				d = -d
			}
			if sc > best || (sc == best && d < bestDist) {
				best, bestDist, pos = sc, d, p
			}
		}
	}
	return at[pos], at[pos+len(quote)-1] + 1, true
}

// ---- Move-aware diff map (reusable for both highlight tracking and live editing)

const (
	segEqual = iota
	segReplace
	segDelete
)

type textSeg struct {
	oldStart, oldEnd int
	newStart, newEnd int
	kind             byte
}

type textMap struct {
	segs     []textSeg
	inserted [][2]int
}

func (tm textMap) inInserted(from, to int) bool {
	for _, sp := range tm.inserted {
		if from >= sp[0] && to <= sp[1] {
			return true
		}
	}
	return false
}

type lineSpan struct {
	text       string
	trim       string
	start, end int
}

func splitLineSpans(s string) []lineSpan {
	if s == "" {
		return nil
	}
	out := make([]lineSpan, 0, strings.Count(s, "\n")+1)
	for i := 0; i < len(s); {
		j := strings.IndexByte(s[i:], '\n')
		end := len(s)
		if j >= 0 {
			end = i + j + 1
		}
		t := s[i:end]
		out = append(out, lineSpan{text: t, trim: strings.TrimSpace(t), start: i, end: end})
		i = end
	}
	return out
}

type lineHunk struct {
	equal          bool
	a0, a1, b0, b1 int
}

// diffLines compares line slices with common-prefix/suffix trimming and Patience unique-line anchoring for large diffs.
func diffLines(a, b []lineSpan) []lineHunk {
	var out []lineHunk
	emit := func(eq bool, a0, a1, b0, b1 int) {
		if a0 == a1 && b0 == b1 {
			return
		}
		if len(out) > 0 && out[len(out)-1].equal == eq && out[len(out)-1].a1 == a0 && out[len(out)-1].b1 == b0 {
			out[len(out)-1].a1, out[len(out)-1].b1 = a1, b1
			return
		}
		out = append(out, lineHunk{equal: eq, a0: a0, a1: a1, b0: b0, b1: b1})
	}
	var walk func(a0, a1, b0, b1 int)
	walk = func(a0, a1, b0, b1 int) {
		for a0 < a1 && b0 < b1 && a[a0].text == b[b0].text {
			emit(true, a0, a0+1, b0, b0+1)
			a0++
			b0++
		}
		suf := 0
		for a0 < a1-suf && b0 < b1-suf && a[a1-1-suf].text == b[b1-1-suf].text {
			suf++
		}
		ma1, mb1 := a1-suf, b1-suf
		if a0 == ma1 || b0 == mb1 {
			emit(false, a0, ma1, b0, mb1)
		} else if (ma1-a0)*(mb1-b0) <= 400_000 {
			sa := make([]string, ma1-a0)
			for i := range sa {
				sa[i] = a[a0+i].text
			}
			sb := make([]string, mb1-b0)
			for i := range sb {
				sb[i] = b[b0+i].text
			}
			ai, bi := a0, b0
			edits(sa, sb, func(op byte, s []string) {
				switch op {
				case '=':
					emit(true, ai, ai+len(s), bi, bi+len(s))
					ai += len(s)
					bi += len(s)
				case '-':
					emit(false, ai, ai+len(s), bi, bi)
					ai += len(s)
				case '+':
					emit(false, ai, ai, bi, bi+len(s))
					bi += len(s)
				}
			})
		} else {
			anchors := patienceAnchors(a, a0, ma1, b, b0, mb1)
			if len(anchors) == 0 {
				emit(false, a0, ma1, b0, mb1)
			} else {
				pa, pb := a0, b0
				for _, anc := range anchors {
					walk(pa, anc[0], pb, anc[1])
					emit(true, anc[0], anc[0]+1, anc[1], anc[1]+1)
					pa, pb = anc[0]+1, anc[1]+1
				}
				walk(pa, ma1, pb, mb1)
			}
		}
		if suf > 0 {
			emit(true, ma1, a1, mb1, b1)
		}
	}
	walk(0, len(a), 0, len(b))
	return out
}

// patienceAnchors returns the LIS of lines unique to both a[a0:a1] and b[b0:b1].
func patienceAnchors(a []lineSpan, a0, a1 int, b []lineSpan, b0, b1 int) [][2]int {
	ca := make(map[string]int, a1-a0)
	for i := a0; i < a1; i++ {
		if a[i].trim != "" {
			ca[a[i].text]++
		}
	}
	cb := make(map[string]int, b1-b0)
	posB := make(map[string]int, b1-b0)
	for j := b0; j < b1; j++ {
		if ca[b[j].text] == 1 {
			cb[b[j].text]++
			posB[b[j].text] = j
		}
	}
	var pairs [][2]int
	for i := a0; i < a1; i++ {
		if ca[a[i].text] == 1 && cb[a[i].text] == 1 {
			pairs = append(pairs, [2]int{i, posB[a[i].text]})
		}
	}
	if len(pairs) == 0 {
		return nil
	}
	// Longest increasing subsequence on pairs[k][1].
	tails := make([]int, 0, len(pairs))
	prev := make([]int, len(pairs))
	for k, p := range pairs {
		idx := sort.Search(len(tails), func(t int) bool { return pairs[tails[t]][1] >= p[1] })
		if idx > 0 {
			prev[k] = tails[idx-1]
		} else {
			prev[k] = -1
		}
		if idx == len(tails) {
			tails = append(tails, k)
		} else {
			tails[idx] = k
		}
	}
	res := make([][2]int, len(tails))
	for k, i := tails[len(tails)-1], len(tails)-1; i >= 0; i-- {
		res[i] = pairs[k]
		k = prev[k]
	}
	return res
}

type paraBlock struct {
	hunk       int
	start, end int
	words      map[string]struct{}
	charLen    int
}

func wordSet(s string) map[string]struct{} {
	out := map[string]struct{}{}
	for _, f := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}) {
		if len(f) >= 2 {
			out[f] = struct{}{}
		}
	}
	return out
}

func wordJaccard(a, b map[string]struct{}) (float64, int) {
	if len(a) == 0 || len(b) == 0 {
		return 0, 0
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	inter := 0
	for w := range a {
		if _, ok := b[w]; ok {
			inter++
		}
	}
	return float64(inter) / float64(len(a)+len(b)-inter), inter
}

// buildTextMap constructs a sorted, non-overlapping segment map from old to new,
// tracking unchanged regions, moved lines/paragraphs, and in-place token edits.
func buildTextMap(old, new string) textMap {
	if old == new {
		if old == "" {
			return textMap{}
		}
		return textMap{segs: []textSeg{{0, len(old), 0, len(new), segEqual}}}
	}
	if old == "" {
		return textMap{}
	}
	if new == "" {
		return textMap{segs: []textSeg{{0, len(old), 0, 0, segDelete}}}
	}
	la, lb := splitLineSpans(old), splitLineSpans(new)
	hunks := diffLines(la, lb)

	var segs []textSeg
	usedA := make([]bool, len(la))
	usedB := make([]bool, len(lb))

	type chgRef struct{ hunk, a0, a1, b0, b1 int }
	var chgs []chgRef
	for hi, h := range hunks {
		if h.equal {
			for k := 0; k < h.a1-h.a0; k++ {
				usedA[h.a0+k] = true
				usedB[h.b0+k] = true
			}
			segs = append(segs, textSeg{
				oldStart: la[h.a0].start, oldEnd: la[h.a1-1].end,
				newStart: lb[h.b0].start, newEnd: lb[h.b1-1].end,
				kind: segEqual,
			})
			continue
		}
		chgs = append(chgs, chgRef{hi, h.a0, h.a1, h.b0, h.b1})
	}

	// Pass 1: exact cross-hunk line-run move matching.
	delByTrim := map[string][]int{}
	insByTrim := map[string][]int{}
	hunkOfA := make([]int, len(la))
	hunkOfB := make([]int, len(lb))
	for _, c := range chgs {
		for i := c.a0; i < c.a1; i++ {
			hunkOfA[i] = c.hunk
			if la[i].trim != "" {
				delByTrim[la[i].trim] = append(delByTrim[la[i].trim], i)
			}
		}
		for j := c.b0; j < c.b1; j++ {
			hunkOfB[j] = c.hunk
			if lb[j].trim != "" {
				insByTrim[lb[j].trim] = append(insByTrim[lb[j].trim], j)
			}
		}
	}
	for _, c := range chgs {
		for i := c.a0; i < c.a1; i++ {
			if usedA[i] || la[i].trim == "" {
				continue
			}
			cands := insByTrim[la[i].trim]
			if len(cands) == 0 {
				continue
			}
			// Pick the best cross-hunk candidate by maximal contiguous matching run length.
			bestJ, bestRun, bestNonBlank, ties := -1, 0, 0, 0
			for _, j := range cands {
				if usedB[j] || hunkOfB[j] == c.hunk {
					continue
				}
				r, nb := 0, 0
				for i+r < c.a1 && j+r < len(lb) && !usedA[i+r] && !usedB[j+r] && hunkOfB[j+r] == hunkOfB[j] && la[i+r].trim == lb[j+r].trim {
					if la[i+r].trim != "" {
						nb++
					}
					r++
				}
				if nb > bestNonBlank || (nb == bestNonBlank && r > bestRun) {
					bestJ, bestRun, bestNonBlank, ties = j, r, nb, 1
				} else if nb == bestNonBlank && r == bestRun {
					ties++
				}
			}
			if bestJ < 0 {
				continue
			}
			// Accept if unambiguous multi-line run, or unambiguous single line >= 12 chars.
			if ties > 1 || (bestNonBlank == 1 && len(la[i].trim) < 12) {
				continue
			}
			// Also require unique in deleted pool if single line, to avoid ambiguous swaps.
			if bestNonBlank == 1 && len(delByTrim[la[i].trim]) > 1 {
				continue
			}
			for k := 0; k < bestRun; k++ {
				usedA[i+k], usedB[bestJ+k] = true, true
				if la[i+k].text == lb[bestJ+k].text {
					segs = append(segs, textSeg{la[i+k].start, la[i+k].end, lb[bestJ+k].start, lb[bestJ+k].end, segEqual})
				} else {
					segs = append(segs, refinePair(old, new, la[i+k].start, la[i+k].end, lb[bestJ+k].start, lb[bestJ+k].end)...)
				}
			}
			i += bestRun - 1
		}
	}

	// Collect remaining unmatched paragraphs per hunk.
	collectParas := func(lines []lineSpan, used []bool, hunk, from, to int) []paraBlock {
		var ps []paraBlock
		for i := from; i < to; {
			if used[i] || lines[i].trim == "" {
				i++
				continue
			}
			j := i
			chars := 0
			for j < to && !used[j] && lines[j].trim != "" {
				chars += len(lines[j].trim)
				j++
			}
			s, e := lines[i].start, lines[j-1].end
			src := old
			if &lines[0] == &lb[0] {
				src = new
			}
			ps = append(ps, paraBlock{hunk: hunk, start: s, end: e, words: wordSet(src[s:e]), charLen: chars})
			i = j
		}
		return ps
	}

	var remDel, remIns []paraBlock
	for _, c := range chgs {
		var dParas, iParas []paraBlock
		if c.a0 < c.a1 {
			dParas = collectParas(la, usedA, c.hunk, c.a0, c.a1)
		}
		if c.b0 < c.b1 {
			iParas = collectParas(lb, usedB, c.hunk, c.b0, c.b1)
		}
		// Pair same-hunk paragraphs only when they share words; unrelated ones may match moved paragraphs in Pass 2.
		if len(dParas) > 0 && len(iParas) > 0 {
			matchedD := make([]bool, len(dParas))
			matchedI := make([]bool, len(iParas))
			for di, dp := range dParas {
				bestI, bestSc := -1, 0.25
				for ii, ip := range iParas {
					if matchedI[ii] {
						continue
					}
					if sc, inter := wordJaccard(dp.words, ip.words); sc >= bestSc && inter >= 1 {
						bestSc, bestI = sc, ii
					}
				}
				if bestI >= 0 {
					matchedD[di], matchedI[bestI] = true, true
					segs = append(segs, refinePair(old, new, dp.start, dp.end, iParas[bestI].start, iParas[bestI].end)...)
				}
			}
			for di, dp := range dParas {
				if !matchedD[di] {
					remDel = append(remDel, dp)
				}
			}
			for ii, ip := range iParas {
				if !matchedI[ii] {
					remIns = append(remIns, ip)
				}
			}
			continue
		}
		remDel = append(remDel, dParas...)
		remIns = append(remIns, iParas...)
	}

	// Pass 2: cross-hunk moved-and-edited paragraph matching.
	matchedIns := make([]bool, len(remIns))
	matchedDel := make([]bool, len(remDel))
	for di, dp := range remDel {
		if dp.charLen < 20 {
			continue
		}
		bestI, bestSc := -1, 0.50
		for ii, ip := range remIns {
			if matchedIns[ii] || ip.hunk == dp.hunk || ip.charLen < 20 {
				continue
			}
			if sc, inter := wordJaccard(dp.words, ip.words); sc >= bestSc && inter >= 3 {
				bestSc, bestI = sc, ii
			}
		}
		if bestI >= 0 {
			matchedDel[di], matchedIns[bestI] = true, true
			segs = append(segs, refinePair(old, new, dp.start, dp.end, remIns[bestI].start, remIns[bestI].end)...)
		}
	}

	// Pair leftover same-hunk unmatched paragraphs if any (complete in-place rewrite).
	var inserted [][2]int
	for di, dp := range remDel {
		if matchedDel[di] {
			continue
		}
		paired := false
		for ii, ip := range remIns {
			if !matchedIns[ii] && ip.hunk == dp.hunk {
				matchedDel[di], matchedIns[ii] = true, true
				segs = append(segs, refinePair(old, new, dp.start, dp.end, ip.start, ip.end)...)
				inserted = append(inserted, [2]int{ip.start, ip.end})
				paired = true
				break
			}
		}
		if !paired {
			segs = append(segs, textSeg{oldStart: dp.start, oldEnd: dp.end, kind: segDelete})
		}
	}
	for ii, ip := range remIns {
		if !matchedIns[ii] {
			inserted = append(inserted, [2]int{ip.start, ip.end})
		}
	}

	sort.Slice(segs, func(i, j int) bool { return segs[i].oldStart < segs[j].oldStart })
	return textMap{segs: segs, inserted: inserted}
}

type tokSpan struct {
	text       string
	start, end int
}

func tokenize(s string, base int) []tokSpan {
	var out []tokSpan
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		j := i + w
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			for j < len(s) {
				r2, w2 := utf8.DecodeRuneInString(s[j:])
				if !unicode.IsLetter(r2) && !unicode.IsNumber(r2) {
					break
				}
				j += w2
			}
		} else if unicode.IsSpace(r) {
			for j < len(s) {
				r2, w2 := utf8.DecodeRuneInString(s[j:])
				if !unicode.IsSpace(r2) {
					break
				}
				j += w2
			}
		}
		out = append(out, tokSpan{text: s[i:j], start: base + i, end: base + j})
		i = j
	}
	return out
}

// refinePair computes a token-level segment map between paired regions old[o0:o1] and new[n0:n1].
func refinePair(old, new string, o0, o1, n0, n1 int) []textSeg {
	a, b := old[o0:o1], new[n0:n1]
	if a == b {
		return []textSeg{{o0, o1, n0, n1, segEqual}}
	}
	ta, tb := tokenize(a, o0), tokenize(b, n0)
	if len(ta)*len(tb) > 250_000 {
		return []textSeg{{o0, o1, n0, n1, segReplace}}
	}
	sa, sb := make([]string, len(ta)), make([]string, len(tb))
	for i, t := range ta {
		sa[i] = t.text
	}
	for i, t := range tb {
		sb[i] = t.text
	}
	type opRun struct {
		op     byte
		a0, a1 int
		b0, b1 int
	}
	var ops []opRun
	ai, bi := 0, 0
	edits(sa, sb, func(op byte, s []string) {
		switch op {
		case '=':
			ops = append(ops, opRun{'=', ai, ai + len(s), bi, bi + len(s)})
			ai += len(s)
			bi += len(s)
		case '-':
			ops = append(ops, opRun{'-', ai, ai + len(s), bi, bi})
			ai += len(s)
		case '+':
			ops = append(ops, opRun{'+', ai, ai, bi, bi + len(s)})
			bi += len(s)
		}
	})
	var segs []textSeg
	for i := 0; i < len(ops); i++ {
		op := ops[i]
		switch op.op {
		case '=':
			segs = append(segs, textSeg{ta[op.a0].start, ta[op.a1-1].end, tb[op.b0].start, tb[op.b1-1].end, segEqual})
		case '-':
			oS, oE := ta[op.a0].start, ta[op.a1-1].end
			if i+1 < len(ops) && ops[i+1].op == '+' {
				nxt := ops[i+1]
				nS, nE := tb[nxt.b0].start, tb[nxt.b1-1].end
				i++
				segs = append(segs, trimReplace(old, new, oS, oE, nS, nE)...)
			} else {
				segs = append(segs, textSeg{oldStart: oS, oldEnd: oE, kind: segDelete})
			}
		}
	}
	return segs
}

// trimReplace peels off shared rune prefixes/suffixes inside a small replacement (e.g. "plough" -> "ploughs").
func trimReplace(old, new string, oS, oE, nS, nE int) []textSeg {
	var out []textSeg
	pre := 0
	for oS+pre < oE && nS+pre < nE {
		r1, w1 := utf8.DecodeRuneInString(old[oS+pre : oE])
		r2, w2 := utf8.DecodeRuneInString(new[nS+pre : nE])
		if r1 != r2 || w1 != w2 {
			break
		}
		pre += w1
	}
	if pre > 0 {
		out = append(out, textSeg{oS, oS + pre, nS, nS + pre, segEqual})
		oS += pre
		nS += pre
	}
	suf := 0
	for oS < oE-suf && nS < nE-suf {
		r1, w1 := utf8.DecodeLastRuneInString(old[oS : oE-suf])
		r2, w2 := utf8.DecodeLastRuneInString(new[nS : nE-suf])
		if r1 != r2 || w1 != w2 {
			break
		}
		suf += w1
	}
	if oS < oE-suf {
		if nS < nE-suf {
			out = append(out, textSeg{oS, oE - suf, nS, nE - suf, segReplace})
		} else {
			out = append(out, textSeg{oldStart: oS, oldEnd: oE - suf, kind: segDelete})
		}
	}
	if suf > 0 {
		out = append(out, textSeg{oE - suf, oE, nE - suf, nE, segEqual})
	}
	return out
}

// mapSpan maps Markdown byte range [from, to) through tm.
// Returns status "ok", "edited", or "removed".
func (tm textMap) mapSpan(from, to int) (newFrom, newTo int, status string) {
	if from < 0 || to <= from || len(tm.segs) == 0 {
		return 0, 0, "removed"
	}
	idx := sort.Search(len(tm.segs), func(i int) bool { return tm.segs[i].oldEnd > from })
	if idx >= len(tm.segs) || tm.segs[idx].oldStart >= to {
		return 0, 0, "removed"
	}
	// Fast path: entirely inside a single equal (or verbatim-moved) segment.
	if s := tm.segs[idx]; s.kind == segEqual && s.oldStart <= from && s.oldEnd >= to {
		d := s.newStart - s.oldStart
		return from + d, to + d, "ok"
	}

	origLen := to - from
	maxSpread := max(2*origLen+80, 200)
	type piece struct {
		n0, n1 int
		eq     bool
		bytes  int
	}
	var pieces []piece
	for i := idx; i < len(tm.segs) && tm.segs[i].oldStart < to; i++ {
		s := tm.segs[i]
		ov0, ov1 := max(from, s.oldStart), min(to, s.oldEnd)
		if ov1 <= ov0 {
			continue
		}
		switch s.kind {
		case segEqual:
			d := s.newStart - s.oldStart
			pieces = append(pieces, piece{ov0 + d, ov1 + d, true, ov1 - ov0})
		case segReplace:
			if s.newEnd > s.newStart {
				pieces = append(pieces, piece{s.newStart, s.newEnd, false, 0})
			}
		}
	}
	if len(pieces) == 0 {
		return 0, 0, "removed"
	}
	// Group mapped pieces into contiguous new-text clusters so a highlight split across distant moves never spans the whole page.
	sort.Slice(pieces, func(i, j int) bool { return pieces[i].n0 < pieces[j].n0 })
	bestN0, bestN1, bestEq, bestHasRep := 0, 0, 0, false
	cN0, cN1, cEq, cRep := pieces[0].n0, pieces[0].n1, pieces[0].bytes, !pieces[0].eq
	flush := func() {
		if cEq > bestEq || (cEq == bestEq && bestN1 == 0) {
			bestN0, bestN1, bestEq, bestHasRep = cN0, cN1, cEq, cRep
		}
	}
	for _, p := range pieces[1:] {
		if p.n1-cN0 <= maxSpread {
			cN1 = max(cN1, p.n1)
			cEq += p.bytes
			if !p.eq {
				cRep = true
			}
		} else {
			flush()
			cN0, cN1, cEq, cRep = p.n0, p.n1, p.bytes, !p.eq
		}
	}
	flush()

	if bestN1 <= bestN0 {
		return 0, 0, "removed"
	}
	if bestEq == origLen && !bestHasRep && bestN1-bestN0 == origLen {
		return bestN0, bestN1, "ok"
	}
	// Require enough original text to have survived rather than guessing on a rewrite.
	if bestEq == 0 || float64(bestEq)/float64(origLen) < 0.40 {
		return 0, 0, "removed"
	}
	return bestN0, bestN1, "edited"
}

func wordOverlap(orig, now string) float64 {
	a, b := wordSet(orig), wordSet(now)
	if len(a) == 0 {
		if strings.EqualFold(squeeze(orig), squeeze(now)) {
			return 1
		}
		return 0
	}
	inter := 0
	for w := range a {
		if _, ok := b[w]; ok {
			inter++
		}
	}
	return float64(inter) / float64(len(a))
}

func advanceAnchor(a noteAnchor, tm textMap, newShown string, newAt []int, newRev int64, cache map[string][]int) noteAnchor {
	if a.Status == "removed" {
		// Only revive a removed highlight when this edit re-inserts its words with exact surrounding context (e.g. undo/revert).
		if len(tm.inserted) > 0 && (a.Prefix != "" || a.Suffix != "") {
			if f, t, ok := findByContext(newShown, newAt, a.OrigQuote, a.Prefix, a.Suffix); ok && tm.inInserted(f, t) {
				sPos := sort.SearchInts(newAt, f)
				sEnd := sPos + len(a.OrigQuote)
				if sPos < len(newShown) && sEnd <= len(newShown) &&
					lastRunes(newShown[:sPos], anchorContext) == a.Prefix &&
					firstRunes(newShown[sEnd:], anchorContext) == a.Suffix {
					if ex, pre, suf, nth, ok2 := spanToShown(newShown, newAt, f, t, cache); ok2 {
						return noteAnchor{
							Note: a.Note, Page: a.Page, Rev: newRev, FromPos: int64(f), ToPos: int64(t),
							Nth: nth, Prefix: pre, Suffix: suf, Exact: ex, OrigQuote: a.OrigQuote, Status: "ok", WasRev: newRev,
						}
					}
				}
			}
		}
		a.Rev = newRev
		return a
	}

	nf, nt, st := tm.mapSpan(int(a.FromPos), int(a.ToPos))
	if st != "removed" {
		if ex, pre, suf, nth, ok := spanToShown(newShown, newAt, nf, nt, cache); ok {
			if ex == a.OrigQuote {
				return noteAnchor{
					Note: a.Note, Page: a.Page, Rev: newRev, FromPos: int64(nf), ToPos: int64(nt),
					Nth: nth, Prefix: pre, Suffix: suf, Exact: ex, OrigQuote: a.OrigQuote, Status: "ok", WasRev: newRev,
				}
			}
			if ex == a.Exact && a.Status == "ok" {
				return noteAnchor{
					Note: a.Note, Page: a.Page, Rev: newRev, FromPos: int64(nf), ToPos: int64(nt),
					Nth: nth, Prefix: pre, Suffix: suf, Exact: ex, OrigQuote: a.OrigQuote, Status: "ok", WasRev: newRev,
				}
			}
			if wordOverlap(a.OrigQuote, ex) >= 0.40 {
				wasRev := a.WasRev
				if wasRev == 0 {
					wasRev = a.Rev
				}
				return noteAnchor{
					Note: a.Note, Page: a.Page, Rev: newRev, FromPos: int64(nf), ToPos: int64(nt),
					Nth: nth, Prefix: pre, Suffix: suf, Exact: ex, OrigQuote: a.OrigQuote, Status: "edited", WasRev: wasRev,
				}
			}
		}
	}

	// Fallback: search by 32-rune prefix/suffix context without ever guessing silently.
	// When we have a diff (len(tm.segs) > 0), a deleted highlight can only have moved into newly inserted text,
	// never onto an untouched paragraph that already existed before the edit.
	if len(tm.segs) == 0 || len(tm.inserted) > 0 {
		for _, q := range []string{a.Exact, a.OrigQuote} {
			if q == "" {
				continue
			}
			if f, t, ok := findByContext(newShown, newAt, q, a.Prefix, a.Suffix); ok && (len(tm.segs) == 0 || tm.inInserted(f, t)) {
				if ex, pre, suf, nth, ok2 := spanToShown(newShown, newAt, f, t, cache); ok2 {
					st2 := "ok"
					wasRev := newRev
					if ex != a.OrigQuote {
						st2 = "edited"
						wasRev = a.WasRev
						if wasRev == 0 {
							wasRev = a.Rev
						}
					}
					return noteAnchor{
						Note: a.Note, Page: a.Page, Rev: newRev, FromPos: int64(f), ToPos: int64(t),
						Nth: nth, Prefix: pre, Suffix: suf, Exact: ex, OrigQuote: a.OrigQuote, Status: st2, WasRev: wasRev,
					}
				}
			}
		}
	}

	wasRev := a.WasRev
	if wasRev == 0 {
		wasRev = a.Rev
	}
	return noteAnchor{
		Note: a.Note, Page: a.Page, Rev: newRev, FromPos: 0, ToPos: 0,
		Nth: a.Nth, Prefix: a.Prefix, Suffix: a.Suffix, Exact: a.Exact, OrigQuote: a.OrigQuote, Status: "removed", WasRev: wasRev,
	}
}

func anchorFromText(noteID, pageID, rev int64, src, quote string, nth int, prefix, suffix string) noteAnchor {
	t, at := shown(src)
	return anchorFromShown(noteID, pageID, rev, t, at, quote, nth, prefix, suffix, nil)
}

func anchorFromShown(noteID, pageID, rev int64, t string, at []int, quote string, nth int, prefix, suffix string, cache map[string][]int) noteAnchor {
	if f, to, ok := locateShown(t, at, quote, nth, prefix, suffix); ok {
		if ex, pre, suf, rn, ok2 := spanToShown(t, at, f, to, cache); ok2 {
			return noteAnchor{
				Note: noteID, Page: pageID, Rev: rev, FromPos: int64(f), ToPos: int64(to),
				Nth: rn, Prefix: pre, Suffix: suf, Exact: ex, OrigQuote: quote, Status: "ok", WasRev: rev,
			}
		}
	}
	return noteAnchor{
		Note: noteID, Page: pageID, Rev: rev, Nth: nth, Prefix: prefix, Suffix: suffix,
		Exact: quote, OrigQuote: quote, Status: "removed", WasRev: rev,
	}
}

func (s *Store) initialAnchor(noteID int64, p *Page, baseRev int64, quote string, nth int, prefix, suffix string) noteAnchor {
	if baseRev != 0 && baseRev != p.Rev {
		if oldText, _, err := s.text(baseRev); err == nil {
			a := anchorFromText(noteID, p.ID, baseRev, oldText, quote, nth, prefix, suffix)
			tm := buildTextMap(oldText, p.Text)
			ns, na := shown(p.Text)
			return advanceAnchor(a, tm, ns, na, p.Rev, nil)
		}
	}
	return anchorFromText(noteID, p.ID, p.Rev, p.Text, quote, nth, prefix, suffix)
}

func loadRevTextTx(tx *sql.Tx, rev int64) (string, bool) {
	if rev == 0 {
		return "", false
	}
	var b []byte
	if err := tx.QueryRow(`select text from revisions where id=?`, rev).Scan(&b); err != nil {
		return "", false
	}
	t, err := unpack(b)
	return t, err == nil
}

// movePageAnchors updates every quoted note's anchor on p.ID when p.Rev is saved on top of was.
func movePageAnchors(tx *sql.Tx, p *Page, was int64) error {
	rows, err := tx.Query(`select n.id, n.quote, n.rev,
		coalesce(a.rev,0), coalesce(a.from_pos,0), coalesce(a.to_pos,0), coalesce(a.nth,n.nth),
		coalesce(a.prefix,''), coalesce(a.suffix,''), coalesce(a.exact,''), coalesce(a.status,''), coalesce(a.was_rev,0)
		from notes n left join note_anchors a on a.note=n.id
		where n.page=? and n.parent=0 and n.quote<>''`, p.ID)
	if err != nil {
		return err
	}
	type item struct {
		a       noteAnchor
		hasRow  bool
		noteRev int64
	}
	var list []item
	for rows.Next() {
		var it item
		var aRev int64
		if err := rows.Scan(&it.a.Note, &it.a.OrigQuote, &it.noteRev,
			&aRev, &it.a.FromPos, &it.a.ToPos, &it.a.Nth,
			&it.a.Prefix, &it.a.Suffix, &it.a.Exact, &it.a.Status, &it.a.WasRev); err != nil {
			rows.Close()
			return err
		}
		it.a.Page = p.ID
		it.a.Rev = aRev
		it.hasRow = it.a.Status != ""
		if it.a.Exact == "" {
			it.a.Exact = it.a.OrigQuote
		}
		list = append(list, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(list) == 0 {
		return err
	}

	revText := map[int64]string{p.Rev: p.Text}
	getText := func(rev int64) (string, bool) {
		if t, ok := revText[rev]; ok {
			return t, true
		}
		t, ok := loadRevTextTx(tx, rev)
		if ok {
			revText[rev] = t
		}
		return t, ok
	}
	maps := map[int64]textMap{}
	getMap := func(fromRev int64) (textMap, bool) {
		if m, ok := maps[fromRev]; ok {
			return m, true
		}
		ot, ok := getText(fromRev)
		if !ok {
			return textMap{}, false
		}
		m := buildTextMap(ot, p.Text)
		maps[fromRev] = m
		return m, true
	}
	shownCache := map[int64]struct {
		t  string
		at []int
	}{}
	getShown := func(rev int64) (string, []int, bool) {
		if c, ok := shownCache[rev]; ok {
			return c.t, c.at, true
		}
		txt, ok := getText(rev)
		if !ok {
			return "", nil, false
		}
		t, at := shown(txt)
		shownCache[rev] = struct {
			t  string
			at []int
		}{t, at}
		return t, at, true
	}

	newShown, newAt := shown(p.Text)
	shownCache[p.Rev] = struct {
		t  string
		at []int
	}{newShown, newAt}
	occCache := map[string][]int{}

	var insStmt, updStmt *sql.Stmt
	defer func() {
		if insStmt != nil {
			insStmt.Close()
		}
		if updStmt != nil {
			updStmt.Close()
		}
	}()

	for _, it := range list {
		a := it.a
		if !it.hasRow {
			srcRev := it.noteRev
			if srcRev == 0 {
				srcRev = was
			}
			if srcRev == 0 {
				srcRev = p.Rev
			}
			if st, sat, ok := getShown(srcRev); ok {
				a = anchorFromShown(a.Note, p.ID, srcRev, st, sat, a.OrigQuote, a.Nth, "", "", nil)
			} else {
				a = anchorFromShown(a.Note, p.ID, p.Rev, newShown, newAt, a.OrigQuote, a.Nth, "", "", occCache)
			}
		}
		if a.Rev != p.Rev {
			fromRev := a.Rev
			if fromRev == 0 {
				fromRev = was
			}
			if tm, ok := getMap(fromRev); ok {
				a = advanceAnchor(a, tm, newShown, newAt, p.Rev, occCache)
			} else {
				// No previous revision text available; use strict context fallback only.
				a = advanceAnchor(a, textMap{}, newShown, newAt, p.Rev, occCache)
			}
		}
		if it.hasRow {
			if updStmt == nil {
				if updStmt, err = tx.Prepare(`update note_anchors set rev=?,from_pos=?,to_pos=?,nth=?,prefix=?,suffix=?,exact=?,status=?,was_rev=? where note=?`); err != nil {
					return err
				}
			}
			if _, err := updStmt.Exec(a.Rev, a.FromPos, a.ToPos, a.Nth, a.Prefix, a.Suffix, a.Exact, a.Status, a.WasRev, a.Note); err != nil {
				return err
			}
		} else {
			if insStmt == nil {
				if insStmt, err = tx.Prepare(`insert or replace into note_anchors(note,page,rev,from_pos,to_pos,nth,prefix,suffix,exact,status,was_rev) values(?,?,?,?,?,?,?,?,?,?,?)`); err != nil {
					return err
				}
			}
			if _, err := insStmt.Exec(a.Note, a.Page, a.Rev, a.FromPos, a.ToPos, a.Nth, a.Prefix, a.Suffix, a.Exact, a.Status, a.WasRev); err != nil {
				return err
			}
		}
	}
	return nil
}

func syncPageAnchorsTx(tx *sql.Tx, page int64) error {
	var rev int64
	var b []byte
	if err := tx.QueryRow(`select p.rev, r.text from pages p join revisions r on r.id=p.rev where p.id=?`, page).Scan(&rev, &b); err != nil {
		return nil
	}
	text, err := unpack(b)
	if err != nil {
		return err
	}
	return movePageAnchors(tx, &Page{ID: page, Rev: rev, Text: text}, 0)
}

// startNotes backfills anchors for existing quoted comments in older wiki files.
func (s *Store) startNotes() error {
	rows, err := s.r.Query(`select distinct n.page from notes n left join note_anchors a on a.note=n.id
		join pages p on p.id=n.page
		where n.parent=0 and n.quote<>'' and (a.note is null or a.rev<>p.rev)`)
	if err != nil {
		return err
	}
	var pages []int64
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		pages = append(pages, id)
	}
	rows.Close()
	if len(pages) == 0 {
		return rows.Err()
	}
	tx, err := s.w.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, pid := range pages {
		if err := syncPageAnchorsTx(tx, pid); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// catchUpPageAnchors brings a page's anchors up to date if another program saved the page without this module.
// Pages without stale notes do one indexed lookup and no write.
func (s *Store) catchUpPageAnchors(p *Page) error {
	if p == nil || p.ID == 0 || p.Rev == 0 {
		return nil
	}
	var stale int
	if err := s.r.QueryRow(`select exists(select 1 from notes n left join note_anchors a on a.note=n.id
		where n.page=? and n.parent=0 and n.quote<>'' and (a.note is null or a.rev<>?))`, p.ID, p.Rev).Scan(&stale); err != nil || stale == 0 {
		return err
	}
	tx, err := s.w.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := movePageAnchors(tx, p, 0); err != nil {
		return err
	}
	return tx.Commit()
}

