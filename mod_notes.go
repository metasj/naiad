//go:build !no_notes

package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func init() {
	funcs["short"] = short
	funcs["mediaLabel"] = mediaLabel
	funcs["pair"] = func(n *Note, u *User) map[string]any { return map[string]any{"N": n, "User": u} }
	register(Module{Name: "notes",
		Sends:  map[string]Sent{"/s/note": Shown, "/s/note/": Shown},
		Pages:  []SpecialPage{{"tasks", 3, "suggestions", "Corrections and bug reports", ""}, {"home", 2, "replies", "Replies to you", "editors"}},
		Schema: noteSchema, Start: (*Store).startNotes, Data: noteData,
		Saved: noteSaved,
		Under: noteUnder,
		View:  noteView,
		Routes: func(s *Server, m *http.ServeMux) {
			m.HandleFunc("GET /s/suggestions", s.suggestions)
			m.HandleFunc("GET /s/replies", s.inbox)
			m.HandleFunc("POST /s/note", s.addNote)
			m.HandleFunc("POST /s/note/{id}", s.changeNote)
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
			d["Comments"] = !old && !p.Deleted
			if !old {
				_ = s.catchUpPageAnchors(p)
			}
			d["Open"], d["Closed"], err = s.pageNotes(p.ID, u)
		}
	case "edit":
		if p.ID == 0 {
			return
		}
		var curRev int64
		if s.r.QueryRow(`select rev from pages where id=? and deleted=0`, p.ID).Scan(&curRev) != nil || curRev != p.Rev {
			return
		}
		_ = s.catchUpPageAnchors(p)
		savedText, hidden, e := s.text(curRev)
		if e != nil || hidden {
			return
		}
		if id, _ := strconv.ParseInt(r.URL.Query().Get("note"), 10, 64); id != 0 {
			if n, e := s.note(id); e == nil && n.Page == p.ID && n.State == "open" && !n.Hidden {
				d["Note"], d["Summary"] = n, noteSummary(n)
				if t, err := apply(p.Text, n.Edits); err != nil {
					d["Moved"] = err.Error()
				} else if len(n.Edits) > 0 {
					p.Text, d["Find"] = t, n.Edits[0].New
				}
				if d["Find"] == nil && n.Status != "removed" {
					if n.AnchorRev == curRev && savedText == p.Text && n.FromPos >= 0 && n.ToPos > n.FromPos && int(n.ToPos) <= len(p.Text) {
						d["Find"] = p.Text[n.FromPos:n.ToPos]
					} else if a, z, ok := locate(p.Text, n.Quote, n.Nth); ok {
						d["Find"] = p.Text[a:z]
					}
				}
			}
		}
		if marks := s.editNoteMarks(p, savedText); marks != "" {
			d["NoteMarks"] = marks
		}
	case "recent":
		if d["Before"] == true {
			return
		}
		rows, err := s.r.Query(`select p.title, n.author, substr(case when n.text='' then n.quote else n.text end,1,400), case when n.suggestion then 'correction' when n.bug then 'bug report' when n.parent then 'reply' else 'comment' end, n.time, '#note-'||n.id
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
		var waiting, bugs int
		s.r.QueryRow(`select count(*) from notes n join pages p on p.id=n.page where n.bug=1 and n.state='open' and n.hidden=0 and p.deleted=0`).Scan(&bugs)
		s.r.QueryRow(`select count(*) from notes n join pages p on p.id=n.page where n.suggestion=1 and n.state='open' and n.hidden=0 and p.deleted=0`).Scan(&waiting)
		d["Rows"], d["Waiting"], d["Bugs"] = l[:min(len(l), 100)], waiting, bugs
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
create index if not exists notes_parent on notes(parent, id) where parent<>0;
create index if not exists notes_author on notes(author, parent, id);
create index if not exists notes_open on notes(id) where suggestion=1 and state='open' and hidden=0;
create table if not exists note_anchors(note integer primary key, page integer not null, rev integer not null,
  from_pos integer not null, to_pos integer not null, nth integer not null default 0,
  prefix text not null default '', suffix text not null default '', exact text not null default '',
  status text not null default 'ok', was_rev integer not null default 0);
create index if not exists note_anchors_page on note_anchors(page);
create table if not exists note_targets(note integer primary key, media text not null, fragment text not null);
`

type Edit struct {
	Old string `json:"old"`
	New string `json:"new"`
}

type Note struct {
	ID, Page, Parent, Time, Rev, Tried                           int64
	Author, Text, Quote, EditsBy, State, ClosedBy, Title, Answer string
	Suggestion, Bug, Hidden                                      bool // a suggestion is what readers see as a correction
	Nth                                                          int
	FromPos, ToPos, AnchorRev, WasRev                            int64
	AnchorNth                                                    int
	Prefix, Suffix, Exact, Status, Media, Fragment               string
	Edits                                                        []Edit
	Body                                                         template.HTML
	Replies                                                      []*Note
}

func (n *Note) Target() string {
	if n.Media != "" && n.Fragment != "" {
		return n.Media + "#" + n.Fragment
	}
	return ""
}

const noteCols = `n.id, n.page, n.parent, n.time, n.rev, n.author, n.text, n.quote, n.edits_by, n.state, n.closed_by, p.title, n.answer, n.suggestion, n.bug, n.hidden, n.tried, n.nth, n.edits,
  coalesce(a.from_pos,0), coalesce(a.to_pos,0), coalesce(a.rev,0), coalesce(a.was_rev,0), coalesce(a.nth,n.nth), coalesce(a.prefix,''), coalesce(a.suffix,''), coalesce(a.exact,n.quote), coalesce(a.status,''), coalesce(t.media,''), coalesce(t.fragment,'')`

func (s *Store) notes(where string, args ...any) (out []*Note, err error) {
	rows, err := s.r.Query(`select `+noteCols+` from notes n join pages p on p.id=n.page left join note_anchors a on a.note=n.id left join note_targets t on t.note=n.id where `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		n, e := &Note{}, ""
		if err = rows.Scan(&n.ID, &n.Page, &n.Parent, &n.Time, &n.Rev, &n.Author, &n.Text, &n.Quote, &n.EditsBy, &n.State, &n.ClosedBy, &n.Title, &n.Answer,
			&n.Suggestion, &n.Bug, &n.Hidden, &n.Tried, &n.Nth, &e,
			&n.FromPos, &n.ToPos, &n.AnchorRev, &n.WasRev, &n.AnchorNth, &n.Prefix, &n.Suffix, &n.Exact, &n.Status, &n.Media, &n.Fragment); err != nil {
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

var hiddenMarkup = regexp.MustCompile("^(?:\\[@[\\pL\\pN_][^\\]\\[\n]*\\]|\\[\\^[^\\]\\s]+\\]|!\\[\\[[^\\]\n]*\\]\\]|\\[\\[[^\\]|\n]*\\||\\[\\[|\\]\\]|\\]\\([^)\\s]*\\)|\\[|\\*+|`+|~~)")
var lineMarkup = regexp.MustCompile(`^[ \t]*(?:\[\^[^\]\s]+\]:[ \t]*|#{1,6} +|(?:> ?)+(?:\[!\w+\][+-]?[ \t]*)?|[-*+] +|\d+[.)] +|\|[ :|-]*\|[ \t]*(?:\n|$)|\|)`)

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
	t, at := shown(src)
	return locateShown(t, at, quote, nth, "", "", nil)
}

func utf16Off(s string, byteOff int) int {
	if byteOff <= 0 {
		return 0
	}
	if byteOff > len(s) {
		byteOff = len(s)
	}
	n := 0
	for _, r := range s[:byteOff] {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// editNoteMarks returns JSON for open anchored notes as UTF-16 offsets into the editor body (after frontmatter).
func (s *Store) editNoteMarks(p *Page, origText string) string {
	l, err := s.notes(`n.page=? and n.hidden=0 order by n.id limit 1000`, p.ID)
	if err != nil || len(l) == 0 {
		return ""
	}
	replies := map[int64]int{}
	for _, n := range l {
		if n.Parent != 0 {
			replies[n.Parent]++
		}
	}
	_, body := split(p.Text)
	headLen := len(p.Text) - len(body)
	var tm textMap
	if origText != p.Text {
		tm = buildTextMap(origText, p.Text)
	}
	type mark struct {
		ID      int64  `json:"id"`
		From    int    `json:"from"`
		To      int    `json:"to"`
		Author  string `json:"author"`
		Kind    string `json:"kind"`
		Status  string `json:"status"`
		Quote   string `json:"quote"`
		Text    string `json:"text"`
		Replies int    `json:"replies,omitempty"`
		URL     string `json:"url"`
	}
	var out []mark
	for _, n := range l {
		if n.Parent != 0 || n.State != "open" || n.Quote == "" || n.Status == "removed" {
			continue
		}
		f, t, st := int(n.FromPos), int(n.ToPos), n.Status
		if st == "" {
			st = "ok"
		}
		if origText != p.Text {
			if nf, nt, nst, ambig := tm.mapSpan(f, t); nst != "removed" {
				f, t = nf, nt
				if ambig || nst == "edited" {
					st = "edited"
				}
			} else {
				continue
			}
		}
		if f < headLen {
			f = headLen
		}
		if t > len(p.Text) {
			t = len(p.Text)
		}
		if t <= f {
			continue
		}
		kind := "comment"
		if n.Suggestion {
			kind = "suggestion"
		}
		out = append(out, mark{
			ID:      n.ID,
			From:    utf16Off(body, f-headLen),
			To:      utf16Off(body, t-headLen),
			Author:  n.Author,
			Kind:    kind,
			Status:  st,
			Quote:   short(n.Quote),
			Text:    short(n.Text),
			Replies: replies[n.ID],
			URL:     pageURL(p.Title) + "#note-" + strconv.FormatInt(n.ID, 10),
		})
	}
	if len(out) == 0 {
		return ""
	}
	b, _ := json.Marshal(out)
	return string(b)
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

// ---- Media-fragment targets (W3C Media Fragments 1.0: #xywh= and #t=)

func fmtNum(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func parseMediaTarget(raw, pageTitle string) (media, frag string, ok bool) {
	filePart, fragPart, hasHash := strings.Cut(strings.TrimSpace(raw), "#")
	if !hasHash || fragPart == "" {
		return "", "", false
	}
	media = cleanTitle(filePart)
	if media == "" {
		media = pageTitle
	}
	if !validTitle(media) || len(media) > 300 {
		return "", "", false
	}
	if rest, isBox := strings.CutPrefix(fragPart, "xywh="); isBox {
		unit := "pixel"
		if r, p := strings.CutPrefix(rest, "pixel:"); p {
			rest = r
		} else if r, p := strings.CutPrefix(rest, "percent:"); p {
			unit, rest = "percent", r
		}
		parts := strings.Split(rest, ",")
		if len(parts) != 4 {
			return "", "", false
		}
		var vals [4]float64
		for i, s := range parts {
			v, err := strconv.ParseFloat(s, 64)
			if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
				return "", "", false
			}
			vals[i] = v
		}
		if vals[2] <= 0 || vals[3] <= 0 {
			return "", "", false
		}
		if unit == "percent" {
			if vals[0] > 100 || vals[1] > 100 || vals[0]+vals[2] > 100.5 || vals[1]+vals[3] > 100.5 {
				return "", "", false
			}
			for i := range vals {
				vals[i] = math.Round(vals[i]*100) / 100
			}
		} else {
			for i := range vals {
				if vals[i] > 1e6 {
					return "", "", false
				}
				vals[i] = math.Round(vals[i])
			}
		}
		return media, fmt.Sprintf("xywh=%s:%s,%s,%s,%s", unit, fmtNum(vals[0]), fmtNum(vals[1]), fmtNum(vals[2]), fmtNum(vals[3])), true
	}
	if rest, isTime := strings.CutPrefix(fragPart, "t="); isTime {
		rest = strings.TrimPrefix(rest, "npt:")
		parts := strings.Split(rest, ",")
		if len(parts) < 1 || len(parts) > 2 {
			return "", "", false
		}
		var vals [2]float64
		for i, s := range parts {
			v, err := strconv.ParseFloat(s, 64)
			if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 864000 {
				return "", "", false
			}
			vals[i] = math.Round(v*100) / 100
		}
		if len(parts) == 2 {
			if vals[1] < vals[0] {
				return "", "", false
			}
			return media, "t=" + fmtNum(vals[0]) + "," + fmtNum(vals[1]), true
		}
		return media, "t=" + fmtNum(vals[0]), true
	}
	return "", "", false
}

func fmtClock(sec float64) string {
	n := int(math.Round(sec))
	if n >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", n/3600, (n%3600)/60, n%60)
	}
	return fmt.Sprintf("%d:%02d", n/60, n%60)
}

func mediaLabel(frag string) string {
	if strings.HasPrefix(frag, "xywh=") {
		return "region"
	}
	if rest, ok := strings.CutPrefix(frag, "t="); ok {
		a, b, hasEnd := strings.Cut(rest, ",")
		sa, err := strconv.ParseFloat(a, 64)
		if err != nil {
			return frag
		}
		if hasEnd {
			if sb, err := strconv.ParseFloat(b, 64); err == nil {
				return fmtClock(sa) + "–" + fmtClock(sb)
			}
		}
		return fmtClock(sa)
	}
	return frag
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
	text, quote, words, sug := f("text"), squeeze(f("quote")), f("words"), f("kind") == "suggestion" || f("correction") != ""
	bug := f("bug") != ""
	targetRaw := f("target")
	prefix, suffix := clipRunes(f("prefix"), anchorContext, true), clipRunes(f("suffix"), anchorContext, false)
	p, err := s.load(f("title"))
	if err != nil || p.Deleted {
		http.NotFound(w, r)
		return
	}
	nth, _ := strconv.Atoi(f("nth"))
	baseRev, _ := strconv.ParseInt(f("rev"), 10, 64)
	if baseRev == 0 {
		baseRev = p.Rev
	} else if baseRev != p.Rev {
		var ok int
		if s.r.QueryRow(`select 1 from revisions where id=? and page=? and hidden=0`, baseRev, p.ID).Scan(&ok) != nil {
			baseRev = p.Rev
		}
	}
	parent, _ := strconv.ParseInt(f("parent"), 10, 64)
	if parent != 0 {
		up, err := s.note(parent)
		if err != nil || up.Page != p.ID || up.Parent != 0 || up.Hidden {
			http.NotFound(w, r)
			return
		}
		sug, bug, quote, words, prefix, suffix, targetRaw = false, false, "", "", "", "", ""
	}
	var media, frag string
	if targetRaw != "" {
		var ok bool
		if media, frag, ok = parseMediaTarget(targetRaw, p.Title); !ok {
			http.Error(w, "Invalid media fragment target.", http.StatusBadRequest)
			return
		}
		quote, words, prefix, suffix = "", "", "", ""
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
	var anc noteAnchor
	hasAnc := parent == 0 && quote != ""
	if hasAnc {
		anc = s.initialAnchor(0, p, baseRev, quote, nth, prefix, suffix)
	}
	edits, by := "", ""
	if sug && words != "" {
		var (
			e  Edit
			ok bool
		)
		if hasAnc && anc.Status != "removed" && anc.Exact != "" {
			e, ok = wording(p.Text, anc.Exact, words, anc.Nth)
		} else if !hasAnc {
			e, ok = wording(p.Text, quote, words, nth)
		}
		if ok {
			b, _ := json.Marshal([]Edit{e})
			edits, by = string(b), u.Name
		} else { // the exact place is unclear, so keep the words for whoever makes the edit
			text = strings.TrimSpace(text + "\n\nNew wording: " + words)
		}
	}
	x, err := s.w.Exec(`insert into notes(page,parent,time,author,suggestion,bug,text,quote,nth,edits,edits_by,rev) values(?,?,?,?,?,?,?,?,?,?,?,?)`,
		p.ID, parent, time.Now().Unix(), u.Name, sug, bug, text, quote, nth, edits, by, baseRev)
	if err != nil {
		fail(w, err)
		return
	}
	id, _ := x.LastInsertId()
	if hasAnc {
		anc.Note = id
		_, _ = s.w.Exec(`insert or replace into note_anchors(note,page,rev,from_pos,to_pos,nth,prefix,suffix,exact,status,was_rev) values(?,?,?,?,?,?,?,?,?,?,?)`,
			anc.Note, anc.Page, anc.Rev, anc.FromPos, anc.ToPos, anc.Nth, anc.Prefix, anc.Suffix, anc.Exact, anc.Status, anc.WasRev)
	}
	if media != "" {
		if _, err = s.w.Exec(`insert or replace into note_targets(note,media,fragment) values(?,?,?)`, id, media, frag); err != nil {
			fail(w, err)
			return
		}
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
		if !u.Moderator {
			http.Error(w, "Only moderators can do this.", http.StatusForbidden)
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

// pageNotes gives a page's notes with the replies under each. Hidden ones are for moderators.
func (s *Server) pageNotes(page int64, u *User) (open, closed []*Note, err error) {
	where := `n.page=? order by n.id limit 1000`
	if u == nil || !u.Moderator {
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

func writeJSON(w http.ResponseWriter, ct string, v any) {
	w.Header().Set("Content-Type", ct)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
}

func noteLinks(title string, id, thread int64, suggestion bool) map[string]string {
	u := pageURL(title)
	tid := strconv.FormatInt(thread, 10)
	edit := u + "?edit"
	if suggestion {
		edit += "&note=" + tid
	}
	return map[string]string{
		"comment":     u + "#note-" + strconv.FormatInt(id, 10),
		"thread":      u + "#note-" + tid,
		"raw":         u + "?raw",
		"edit":        edit,
		"annotations": u + "?format=w3c",
		"reply":       "/s/note",
		"action":      "/s/note/" + tid,
	}
}

// suggestions lists the open corrections of the whole wiki, or with ?bugs the open bug reports, for editors and, with ?json, for agents.
func (s *Server) suggestions(w http.ResponseWriter, r *http.Request) {
	after, _ := strconv.ParseInt(r.FormValue("after"), 10, 64)
	const n = 100
	which, heading, bugs := `n.suggestion=1`, "Open corrections", r.Form.Has("bugs")
	if bugs {
		which, heading = `n.bug=1`, "Open bug reports"
	}
	l, err := someRows(r, after, n, func() (m int64) {
		s.r.QueryRow(`select coalesce(max(n.id),0) from notes n where ` + which + ` and n.state='open' and n.hidden=0`).Scan(&m)
		return
	}, func(after int64, n int) ([]*Note, error) {
		return s.notes(which+` and n.state='open' and n.hidden=0 and p.deleted=0 and n.id>? order by n.id limit ?`, after, n)
	})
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
			ID     int64             `json:"id"`
			Title  string            `json:"title"`
			Author string            `json:"author"`
			Text   string            `json:"text"`
			Quote  string            `json:"quote,omitempty"`
			Target string            `json:"target,omitempty"`
			Edits  []Edit            `json:"edits,omitempty"`
			URL    string            `json:"url"`
			Links  map[string]string `json:"links"`
		}
		out := []item{}
		for _, x := range l {
			u := pageURL(x.Title) + "#note-" + strconv.FormatInt(x.ID, 10)
			out = append(out, item{x.ID, x.Title, x.Author, x.Text, x.Quote, x.Target(), x.Edits, u, noteLinks(x.Title, x.ID, x.ID, x.Suggestion)})
		}
		writeJSON(w, "application/json", out)
		return
	}
	s.html(w, r, "suggestions", heading, map[string]any{"L": l, "Next": next, "Bugs": bugs})
}

// inbox lists replies to a user's threads and the threads they follow (HTML and ?json for agents).
func (s *Server) inbox(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	who := strings.TrimSpace(r.FormValue("user"))
	if who == "" && u != nil {
		who = u.Name
	}
	if who == "" {
		if r.Form.Has("json") {
			http.Error(w, "Sign in or pass ?user=NAME.", http.StatusBadRequest)
			return
		}
		http.Redirect(w, r, "/s/login?next=/s/replies", http.StatusSeeOther)
		return
	}
	before, _ := strconv.ParseInt(r.FormValue("before"), 10, 64)
	state := r.FormValue("state")
	if state != "all" {
		state = "open"
	}
	const lim = 50
	type replyRow struct {
		ID         int64             `json:"id"`
		Thread     int64             `json:"thread"`
		Time       int64             `json:"time"`
		Author     string            `json:"author"`
		Text       string            `json:"text"`
		Title      string            `json:"title"`
		Quote      string            `json:"quote,omitempty"`
		Target     string            `json:"target,omitempty"`
		RootTxt    string            `json:"thread_text,omitempty"`
		State      string            `json:"state"`
		Suggestion bool              `json:"-"`
		URL        string            `json:"url"`
		Links      map[string]string `json:"links"`
	}
	replies := []replyRow{}
	rows, err := s.r.Query(`with mine(id, since) as (
			select id, 0 from notes where author=?1 and parent=0 and hidden=0
			union all
			select parent, min(id) from notes where author=?1 and parent<>0 and hidden=0 group by parent
		), followed(id, since) as (
			select id, min(since) from mine group by id
		)
		select r.id, r.parent, r.time, r.author, r.text, p.title, root.quote, coalesce(t.media,''), coalesce(t.fragment,''), root.text, root.state, root.suggestion
		from followed f
		join notes root on root.id=f.id and root.parent=0 and root.hidden=0
		join pages p on p.id=root.page and p.deleted=0
		left join note_targets t on t.note=root.id
		join notes r on r.parent=root.id and r.parent<>0 and r.hidden=0 and r.author<>?1 and r.id>f.since
		where (?2=0 or r.id<?2)
		order by r.id desc limit ?3`, who, before, lim)
	if err != nil {
		fail(w, err)
		return
	}
	for rows.Next() {
		var x replyRow
		var media, frag string
		if err = rows.Scan(&x.ID, &x.Thread, &x.Time, &x.Author, &x.Text, &x.Title, &x.Quote, &media, &frag, &x.RootTxt, &x.State, &x.Suggestion); err != nil {
			rows.Close()
			fail(w, err)
			return
		}
		if media != "" && frag != "" {
			x.Target = media + "#" + frag
		}
		x.URL = pageURL(x.Title) + "#note-" + strconv.FormatInt(x.ID, 10)
		x.Links = noteLinks(x.Title, x.ID, x.Thread, x.Suggestion)
		replies = append(replies, x)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		fail(w, err)
		return
	}
	next := int64(0)
	if len(replies) == lim {
		next = replies[lim-1].ID
	}

	type threadRow struct {
		ID         int64             `json:"id"`
		Title      string            `json:"title"`
		Author     string            `json:"author"`
		Suggestion bool              `json:"suggestion,omitempty"`
		Text       string            `json:"text"`
		Quote      string            `json:"quote,omitempty"`
		Target     string            `json:"target,omitempty"`
		State      string            `json:"state"`
		Replies    int               `json:"replies"`
		LastTime   int64             `json:"last_time"`
		URL        string            `json:"url"`
		Links      map[string]string `json:"links"`
	}
	threads := []threadRow{}
	trows, err := s.r.Query(`with followed(id) as (
			select id from notes where author=?1 and parent=0 and hidden=0
			union
			select parent from notes where author=?1 and parent<>0 and hidden=0
		)
		select root.id, p.title, root.author, root.suggestion, root.text, root.quote, coalesce(t.media,''), coalesce(t.fragment,''), root.state,
			count(r.id), coalesce(max(r.time), root.time) as last_time
		from followed f
		join notes root on root.id=f.id and root.parent=0 and root.hidden=0
		join pages p on p.id=root.page and p.deleted=0
		left join note_targets t on t.note=root.id
		left join notes r on r.parent=root.id and r.parent<>0 and r.hidden=0
		where (?2='all' or root.state='open')
		group by root.id order by last_time desc, root.id desc limit ?3`, who, state, lim)
	if err != nil {
		fail(w, err)
		return
	}
	for trows.Next() {
		var x threadRow
		var media, frag string
		if err = trows.Scan(&x.ID, &x.Title, &x.Author, &x.Suggestion, &x.Text, &x.Quote, &media, &frag, &x.State, &x.Replies, &x.LastTime); err != nil {
			trows.Close()
			fail(w, err)
			return
		}
		if media != "" && frag != "" {
			x.Target = media + "#" + frag
		}
		x.URL = pageURL(x.Title) + "#note-" + strconv.FormatInt(x.ID, 10)
		x.Links = noteLinks(x.Title, x.ID, x.ID, x.Suggestion)
		threads = append(threads, x)
	}
	trows.Close()
	if err = trows.Err(); err != nil {
		fail(w, err)
		return
	}

	if r.Form.Has("json") {
		writeJSON(w, "application/json", map[string]any{"user": who, "replies": replies, "threads": threads, "next": next})
		return
	}
	s.html(w, r, "inbox", "Replies for "+who, map[string]any{
		"Who": who, "UserParam": r.FormValue("user"), "State": state,
		"Replies": replies, "Threads": threads, "Next": next,
	})
}

// noteView exports a page's annotations as W3C Web Annotation JSON-LD on /w/TITLE?format=w3c.
func noteView(s *Server, w http.ResponseWriter, r *http.Request, p *Page, rev int64) bool {
	if r.URL.Query().Get("format") != "w3c" {
		return false
	}
	isCur := rev == p.Rev
	if isCur {
		_ = s.catchUpPageAnchors(p)
	}
	l, err := s.notes(`n.page=? and n.hidden=0 order by n.id limit 1000`, p.ID)
	if err != nil {
		fail(w, err)
		return true
	}
	onlyOpen := r.URL.Query().Get("state") == "open"
	origin := ""
	if r.Host != "" {
		scheme := "http"
		if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
			scheme = "https"
		}
		origin = scheme + "://" + r.Host
	}
	base := origin + pageURL(p.Title)
	var sh string
	var at []int
	if isCur {
		sh, at = shown(p.Text)
	}

	type quoteSel struct {
		Type   string `json:"type"`
		Exact  string `json:"exact"`
		Prefix string `json:"prefix,omitempty"`
		Suffix string `json:"suffix,omitempty"`
	}
	type posSel struct {
		Type  string `json:"type"`
		Start int    `json:"start"`
		End   int    `json:"end"`
	}
	type fragSel struct {
		Type       string `json:"type"`
		ConformsTo string `json:"conformsTo"`
		Value      string `json:"value"`
	}
	type body struct {
		Type    string `json:"type"`
		Purpose string `json:"purpose,omitempty"`
		Value   string `json:"value"`
		Format  string `json:"format"`
	}
	type annotation struct {
		ID         string `json:"id"`
		Type       string `json:"type"`
		Motivation string `json:"motivation"`
		Creator    string `json:"creator"`
		Created    string `json:"created"`
		Body       any    `json:"body"`
		Target     any    `json:"target"`
		State      string `json:"naiad:state,omitempty"`
		Status     string `json:"naiad:status,omitempty"`
		WasRev     int64  `json:"naiad:wasRev,omitempty"`
		Edits      []Edit `json:"naiad:edits,omitempty"`
	}
	items := []annotation{}
	kept := map[int64]bool{}
	for _, n := range l {
		if n.Parent == 0 {
			if onlyOpen && n.State != "open" {
				continue
			}
			kept[n.ID] = true
		} else if !kept[n.Parent] {
			continue
		}
		mot := "commenting"
		if n.Parent != 0 {
			mot = "replying"
		} else if n.Suggestion {
			mot = "editing"
		}
		var target any = base
		if n.Parent != 0 {
			target = base + "#note-" + strconv.FormatInt(n.Parent, 10)
		} else if n.Media != "" && n.Fragment != "" {
			target = map[string]any{
				"type":   "SpecificResource",
				"source": origin + "/f/" + url.PathEscape(n.Media),
				"selector": fragSel{
					Type:       "FragmentSelector",
					ConformsTo: "http://www.w3.org/TR/media-frags/",
					Value:      n.Fragment,
				},
			}
		} else if n.Quote != "" {
			// For removed anchors or older revisions, export only the original quote so hidden context
			// is never leaked and positions always match the requested revision.
			var sels []any
			if isCur && n.Status != "removed" {
				exact := n.Exact
				if exact == "" {
					exact = n.Quote
				}
				sels = append(sels, quoteSel{Type: "TextQuoteSelector", Exact: exact, Prefix: n.Prefix, Suffix: n.Suffix})
				if n.AnchorRev == p.Rev {
					if a, z, ok := shownBounds(sh, at, int(n.FromPos), int(n.ToPos)); ok {
						sels = append(sels, posSel{
							Type:  "TextPositionSelector",
							Start: utf8.RuneCountInString(sh[:a]),
							End:   utf8.RuneCountInString(sh[:z]),
						})
					}
				}
			} else {
				sels = append(sels, quoteSel{Type: "TextQuoteSelector", Exact: n.Quote})
			}
			target = map[string]any{"type": "SpecificResource", "source": base, "selector": sels}
		}
		var bod any
		if len(n.Edits) == 0 {
			bod = body{Type: "TextualBody", Value: n.Text, Format: "text/markdown"}
		} else {
			var parts []body
			if n.Text != "" {
				parts = append(parts, body{Type: "TextualBody", Purpose: "describing", Value: n.Text, Format: "text/markdown"})
			}
			for _, e := range n.Edits {
				parts = append(parts, body{Type: "TextualBody", Purpose: "editing", Value: e.New, Format: "text/markdown"})
			}
			if len(parts) == 1 {
				bod = parts[0]
			} else {
				bod = parts
			}
		}
		ann := annotation{
			ID:         base + "#note-" + strconv.FormatInt(n.ID, 10),
			Type:       "Annotation",
			Motivation: mot,
			Creator:    n.Author,
			Created:    time.Unix(n.Time, 0).UTC().Format(time.RFC3339),
			Body:       bod,
			Target:     target,
		}
		if n.Parent == 0 {
			ann.State, ann.Status, ann.Edits = n.State, n.Status, n.Edits
			if n.Status == "removed" || n.Status == "edited" {
				ann.WasRev = n.WasRev
			}
		}
		items = append(items, ann)
	}
	writeJSON(w, `application/ld+json; profile="http://www.w3.org/ns/anno.jsonld"; charset=utf-8`, map[string]any{
		"@context": []any{
			"http://www.w3.org/ns/anno.jsonld",
			map[string]string{"naiad": "https://github.com/metasj/naiad/blob/main/FORMAT.md#"},
		},
		"id":    base + "?format=w3c",
		"type":  "AnnotationCollection",
		"total": len(items),
		"first": map[string]any{
			"id":    base + "?format=w3c&page=0",
			"type":  "AnnotationPage",
			"items": items,
		},
	})
	return true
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

func clipRunes(s string, n int, tail bool) string {
	if tail {
		i := len(s)
		for k := 0; k < n && i > 0; k++ {
			_, w := utf8.DecodeLastRuneInString(s[:i])
			i -= w
		}
		return s[i:]
	}
	i := 0
	for k := 0; k < n && i < len(s); k++ {
		_, w := utf8.DecodeRuneInString(s[i:])
		i += w
	}
	return s[:i]
}

func findHits(text, sub string, cache map[string][]int) []int {
	if sub == "" {
		return nil
	}
	if cache != nil {
		if hits, ok := cache[sub]; ok {
			return hits
		}
	}
	var hits []int
	for i := 0; i < len(text); {
		j := strings.Index(text[i:], sub)
		if j < 0 {
			break
		}
		hits = append(hits, i+j)
		i += j + 1
	}
	if cache != nil {
		cache[sub] = hits
	}
	return hits
}

func shownBounds(sh string, at []int, from, to int) (a, z int, ok bool) {
	if from < 0 || to <= from || len(at) == 0 {
		return
	}
	a, z = sort.SearchInts(at, from), sort.SearchInts(at, to)
	for a < z && a < len(sh) && sh[a] == ' ' {
		a++
	}
	for z > a && z <= len(sh) && sh[z-1] == ' ' {
		z--
	}
	return a, z, z > a && z <= len(sh)
}

// spanToShown projects Markdown byte range [from, to) onto shown text with 32-rune context and nth.
func spanToShown(sh string, at []int, from, to int, cache map[string][]int) (exact, pre, suf string, nth int, ok bool) {
	a, z, ok := shownBounds(sh, at, from, to)
	if !ok {
		return
	}
	exact = sh[a:z]
	pre, suf = clipRunes(sh[:a], anchorContext, true), clipRunes(sh[z:], anchorContext, false)
	nth = sort.SearchInts(findHits(sh, exact, cache), a)
	return exact, pre, suf, nth, true
}

func wordSet(s string) map[string]struct{} {
	out := map[string]struct{}{}
	for _, f := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) }) {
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

func edgeSim(want, got string, rev bool) float64 {
	a, b := []rune(want), []rune(got)
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	k := 0
	for k < len(a) && k < len(b) {
		x, y := a[k], b[k]
		if rev {
			x, y = a[len(a)-1-k], b[len(b)-1-k]
		}
		if x != y {
			break
		}
		k++
	}
	j, _ := wordJaccard(wordSet(want), wordSet(got))
	return max(float64(k)/float64(len(a)), j)
}

func contextScore(sh string, pos, qlen int, pre, suf string) float64 {
	var n, sum float64
	if pre != "" {
		n++
		sum += edgeSim(pre, clipRunes(sh[:pos], anchorContext, true), true)
	}
	if suf != "" {
		n++
		sum += edgeSim(suf, clipRunes(sh[pos+qlen:], anchorContext, false), false)
	}
	if n == 0 {
		return 0
	}
	return sum / n
}

// findByContext finds quote in sh using prefix/suffix context, refusing ambiguous or weak matches.
func findByContext(sh string, at []int, quote, pre, suf string, cache map[string][]int) (int, int, bool) {
	quote = squeeze(quote)
	hits := findHits(sh, quote, cache)
	if len(hits) == 0 || len(at) == 0 {
		return 0, 0, false
	}
	if len(hits) == 1 {
		p := hits[0]
		if pre != "" || suf != "" {
			minSc := 0.30
			if len(quote) >= 40 {
				minSc = 0.15
			}
			if contextScore(sh, p, len(quote), pre, suf) < minSc {
				return 0, 0, false
			}
		}
		return at[p], at[p+len(quote)-1] + 1, true
	}
	if pre == "" && suf == "" {
		return 0, 0, false
	}
	bestPos, best, second := -1, -1.0, -1.0
	for _, p := range hits {
		if sc := contextScore(sh, p, len(quote), pre, suf); sc > best {
			best, second, bestPos = sc, best, p
		} else if sc > second {
			second = sc
		}
	}
	if best < 0.45 || best-second < 0.20 {
		return 0, 0, false
	}
	return at[bestPos], at[bestPos+len(quote)-1] + 1, true
}

// locateShown locates a quote at comment creation using context first, then nth.
func locateShown(sh string, at []int, quote string, nth int, pre, suf string, cache map[string][]int) (int, int, bool) {
	quote = squeeze(quote)
	hits := findHits(sh, quote, cache)
	if len(hits) == 0 || len(at) == 0 {
		return 0, 0, false
	}
	pos := hits[0]
	if nth >= 0 && nth < len(hits) {
		pos = hits[nth]
	}
	if len(hits) > 1 && (pre != "" || suf != "") {
		best, bestDist := -1.0, len(hits)+1
		for idx, p := range hits {
			sc, d := contextScore(sh, p, len(quote), pre, suf), idx-nth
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

// ---- Move-aware diff map (reusable for highlight tracking and live editing)

type textSeg struct {
	o0, o1, n0, n1 int
	eq, ambig      bool
}

type textMap struct {
	segs []textSeg
	ins  [][2]int
}

func (tm textMap) inInserted(from, to int) bool {
	for _, sp := range tm.ins {
		if from >= sp[0] && to <= sp[1] {
			return true
		}
	}
	return false
}

// nonBlankLines returns the non-blank lines of s and their byte [start, end) ranges,
// so blank separator lines never split neighboring paragraphs into isolated diff hunks.
func nonBlankLines(s string) (lines []string, starts, ends []int) {
	if s == "" {
		return nil, nil, nil
	}
	n := strings.Count(s, "\n") + 1
	lines = make([]string, 0, n)
	starts = make([]int, 0, n)
	ends = make([]int, 0, n)
	for i := 0; i < len(s); {
		j := strings.IndexByte(s[i:], '\n')
		end := len(s)
		if j >= 0 {
			end = i + j + 1
		}
		if strings.TrimSpace(s[i:end]) != "" {
			lines = append(lines, s[i:end])
			starts = append(starts, i)
			ends = append(ends, end)
		}
		i = end
	}
	return lines, starts, ends
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func buildTextMap(old, new string) textMap {
	if old == new {
		if old == "" {
			return textMap{}
		}
		return textMap{segs: []textSeg{{0, len(old), 0, len(new), true, false}}}
	}
	if old == "" || new == "" {
		return textMap{}
	}
	la, sa, ea := nonBlankLines(old)
	lb, sb, eb := nonBlankLines(new)

	type para struct {
		hunk, start, end int
		trim             string
		words            map[string]struct{}
	}
	addParas := func(src string, starts, ends []int, hunk, from, to int, dst *[]para) {
		for i := from; i < to; {
			j := i + 1
			for j < to && ends[j-1] == starts[j] {
				j++
			}
			s, e := starts[i], ends[j-1]
			*dst = append(*dst, para{hunk, s, e, strings.TrimSpace(src[s:e]), wordSet(src[s:e])})
			i = j
		}
	}

	var segs []textSeg
	var dels, inss []para
	ai, bi, hunk := 0, 0, 0
	edits(la, lb, func(op byte, s []string) {
		switch op {
		case '=':
			for k := range s {
				o0, o1, n0, n1 := sa[ai+k], ea[ai+k], sb[bi+k], eb[bi+k]
				if n := len(segs); n > 0 && segs[n-1].eq && old[segs[n-1].o1:o0] == new[segs[n-1].n1:n0] {
					segs[n-1].o1, segs[n-1].n1 = o1, n1
				} else {
					segs = append(segs, textSeg{o0, o1, n0, n1, true, false})
				}
			}
			ai, bi, hunk = ai+len(s), bi+len(s), hunk+1
		case '-':
			addParas(old, sa, ea, hunk, ai, ai+len(s), &dels)
			ai += len(s)
		case '+':
			addParas(new, sb, eb, hunk, bi, bi+len(s), &inss)
			bi += len(s)
		}
	})

	usedD, usedI := make([]bool, len(dels)), make([]bool, len(inss))
	pair := func(di, ii int, ambig bool) {
		usedD[di], usedI[ii] = true, true
		d, in := dels[di], inss[ii]
		if old[d.start:d.end] == new[in.start:in.end] {
			segs = append(segs, textSeg{d.start, d.end, in.start, in.end, true, ambig})
		} else {
			segs = append(segs, refinePair(old, new, d.start, d.end, in.start, in.end, ambig)...)
		}
	}

	// Pass 1: exact trimmed block match (handles verbatim moves of paragraphs/lines).
	insByTrim := map[string][]int{}
	delCount := map[string]int{}
	for i, in := range inss {
		insByTrim[in.trim] = append(insByTrim[in.trim], i)
	}
	for _, d := range dels {
		delCount[d.trim]++
	}
	for di, d := range dels {
		cands := insByTrim[d.trim]
		if len(cands) == 1 && delCount[d.trim] == 1 && !usedI[cands[0]] && (len(d.trim) >= 12 || absInt(d.hunk-inss[cands[0]].hunk) <= 1) {
			pair(di, cands[0], false)
		}
	}

	// Pass 2: best-match fuzzy pairing across same/neighboring hunks (and distant moves).
	// Near-equal top candidates mark the paired paragraph as ambiguous so comments warn "changed".
	var remD, remI []int
	for di := range dels {
		if !usedD[di] {
			remD = append(remD, di)
		}
	}
	for ii := range inss {
		if !usedI[ii] {
			remI = append(remI, ii)
		}
	}
	const ambigMargin = 0.05
	if len(remD) > 0 && len(remI) > 0 {
		full := len(remD)*len(remI) <= 50_000
		byWord := map[string][]int{}
		for _, ii := range remI {
			for w := range inss[ii].words {
				byWord[w] = append(byWord[w], ii)
			}
		}
		{
			type cand struct {
				di, ii   int
				sc       float64
				hunkDist int
				idxDist  int
			}
			var cands []cand
			top1, top2 := make([]float64, len(dels)), make([]float64, len(dels))
			for rdi, di := range remD {
				d := dels[di]
				try := remI
				if !full {
					set := map[int]bool{}
					mid := rdi * len(remI) / len(remD)
					for _, ii := range remI[max(0, mid-8):min(len(remI), mid+8)] {
						set[ii] = true
					}
					for w := range d.words {
						if l := byWord[w]; len(l) <= 8 {
							for _, ii := range l {
								set[ii] = true
							}
						}
					}
					try = nil
					for ii := range set {
						try = append(try, ii)
					}
					slices.Sort(try)
				}
				for _, ii := range try {
					in := inss[ii]
					hd := absInt(d.hunk - in.hunk)
					if hd > 1 && (len(d.trim) < 20 || len(in.trim) < 20) {
						continue
					}
					sc, inter := wordJaccard(d.words, in.words)
					if (hd <= 1 && (sc < 0.25 || inter < 1)) || (hd > 1 && (sc < 0.50 || inter < 3)) {
						continue
					}
					if sc > top1[di] {
						top2[di], top1[di] = top1[di], sc
					} else if sc > top2[di] {
						top2[di] = sc
					}
					cands = append(cands, cand{di, ii, sc, hd, absInt(di - ii)})
				}
			}
			sort.Slice(cands, func(i, j int) bool {
				a, b := cands[i], cands[j]
				if a.sc != b.sc {
					return a.sc > b.sc
				}
				if a.hunkDist != b.hunkDist {
					return a.hunkDist < b.hunkDist
				}
				return a.idxDist < b.idxDist
			})
			for _, c := range cands {
				if !usedD[c.di] && !usedI[c.ii] {
					pair(c.di, c.ii, top2[c.di] > 0 && top1[c.di]-top2[c.di] < ambigMargin)
				}
			}
		}
	}

	var ins [][2]int
	for ii, in := range inss {
		if !usedI[ii] {
			ins = append(ins, [2]int{in.start, in.end})
		}
	}
	sort.Slice(segs, func(i, j int) bool { return segs[i].o0 < segs[j].o0 })
	return textMap{segs: segs, ins: ins}
}

func tokenize(s string, base int) ([]string, []int) {
	var toks []string
	var off []int
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		j := i + w
		isWord := unicode.IsLetter(r) || unicode.IsNumber(r)
		isSp := unicode.IsSpace(r)
		for j < len(s) && (isWord || isSp) {
			r2, w2 := utf8.DecodeRuneInString(s[j:])
			if (isWord && !unicode.IsLetter(r2) && !unicode.IsNumber(r2)) || (isSp && !unicode.IsSpace(r2)) {
				break
			}
			j += w2
		}
		toks, off = append(toks, s[i:j]), append(off, base+i)
		i = j
	}
	return toks, append(off, base+len(s))
}

func refinePair(old, new string, o0, o1, n0, n1 int, ambig bool) []textSeg {
	ta, oa := tokenize(old[o0:o1], o0)
	tb, ob := tokenize(new[n0:n1], n0)
	if len(ta)*len(tb) > 250_000 {
		return []textSeg{{o0, o1, n0, n1, false, ambig}}
	}
	type run struct {
		op     byte
		a0, a1 int
		b0, b1 int
	}
	var ops []run
	ai, bi := 0, 0
	edits(ta, tb, func(op byte, s []string) {
		switch op {
		case '=':
			ops = append(ops, run{'=', ai, ai + len(s), bi, bi + len(s)})
			ai, bi = ai+len(s), bi+len(s)
		case '-':
			ops = append(ops, run{'-', ai, ai + len(s), bi, bi})
			ai += len(s)
		case '+':
			ops = append(ops, run{'+', ai, ai, bi, bi + len(s)})
			bi += len(s)
		}
	})
	var segs []textSeg
	for i := 0; i < len(ops); i++ {
		op := ops[i]
		if op.op == '=' {
			segs = append(segs, textSeg{oa[op.a0], oa[op.a1], ob[op.b0], ob[op.b1], true, ambig})
		} else if op.op == '-' && i+1 < len(ops) && ops[i+1].op == '+' {
			nxt := ops[i+1]
			i++
			a0, a1, b0, b1 := oa[op.a0], oa[op.a1], ob[nxt.b0], ob[nxt.b1]
			pre, suf := 0, 0
			for a0+pre < a1 && b0+pre < b1 {
				r1, w1 := utf8.DecodeRuneInString(old[a0+pre : a1])
				r2, w2 := utf8.DecodeRuneInString(new[b0+pre : b1])
				if r1 != r2 || w1 != w2 {
					break
				}
				pre += w1
			}
			if pre > 0 {
				segs = append(segs, textSeg{a0, a0 + pre, b0, b0 + pre, true, ambig})
				a0, b0 = a0+pre, b0+pre
			}
			for a0 < a1-suf && b0 < b1-suf {
				r1, w1 := utf8.DecodeLastRuneInString(old[a0 : a1-suf])
				r2, w2 := utf8.DecodeLastRuneInString(new[b0 : b1-suf])
				if r1 != r2 || w1 != w2 {
					break
				}
				suf += w1
			}
			if a0 < a1-suf && b0 < b1-suf {
				segs = append(segs, textSeg{a0, a1 - suf, b0, b1 - suf, false, ambig})
			}
			if suf > 0 {
				segs = append(segs, textSeg{a1 - suf, a1, b1 - suf, b1, true, ambig})
			}
		}
	}
	return segs
}

func (tm textMap) mapSpan(from, to int) (int, int, string, bool) {
	if from < 0 || to <= from || len(tm.segs) == 0 {
		return 0, 0, "removed", false
	}
	idx := sort.Search(len(tm.segs), func(i int) bool { return tm.segs[i].o1 > from })
	if idx >= len(tm.segs) || tm.segs[idx].o0 >= to {
		return 0, 0, "removed", false
	}
	if s := tm.segs[idx]; s.eq && s.o0 <= from && s.o1 >= to {
		d := s.n0 - s.o0
		return from + d, to + d, "ok", s.ambig
	}
	origLen, maxSpread := to-from, max(2*(to-from)+80, 200)
	type piece struct {
		n0, n1, eqBytes int
		rep, ambig      bool
	}
	var ps []piece
	for i := idx; i < len(tm.segs) && tm.segs[i].o0 < to; i++ {
		s := tm.segs[i]
		ov0, ov1 := max(from, s.o0), min(to, s.o1)
		if ov1 <= ov0 {
			continue
		}
		if s.eq {
			d := s.n0 - s.o0
			ps = append(ps, piece{ov0 + d, ov1 + d, ov1 - ov0, false, s.ambig})
		} else if s.n1 > s.n0 {
			ps = append(ps, piece{s.n0, s.n1, 0, true, s.ambig})
		}
	}
	if len(ps) == 0 {
		return 0, 0, "removed", false
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i].n0 < ps[j].n0 })
	best := piece{}
	cur := ps[0]
	for _, p := range ps[1:] {
		if p.n1-cur.n0 <= maxSpread {
			cur.n1, cur.eqBytes, cur.rep, cur.ambig = max(cur.n1, p.n1), cur.eqBytes+p.eqBytes, cur.rep || p.rep, cur.ambig || p.ambig
		} else {
			if cur.eqBytes > best.eqBytes || (cur.eqBytes == best.eqBytes && best.n1 == 0) {
				best = cur
			}
			cur = p
		}
	}
	if cur.eqBytes > best.eqBytes || (cur.eqBytes == best.eqBytes && best.n1 == 0) {
		best = cur
	}
	if best.n1 <= best.n0 || best.eqBytes == 0 || float64(best.eqBytes)/float64(origLen) < 0.40 {
		return 0, 0, "removed", false
	}
	if best.eqBytes == origLen && !best.rep && best.n1-best.n0 == origLen {
		return best.n0, best.n1, "ok", best.ambig
	}
	return best.n0, best.n1, "edited", best.ambig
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

func makeAnchor(a noteAnchor, rev, wasRev int64, f, t int, st, sh string, at []int, cache map[string][]int) (noteAnchor, bool) {
	ex, pre, suf, nth, ok := spanToShown(sh, at, f, t, cache)
	if !ok {
		return noteAnchor{}, false
	}
	return noteAnchor{a.Note, a.Page, rev, int64(f), int64(t), wasRev, nth, pre, suf, ex, a.OrigQuote, st}, true
}

func advanceAnchor(a noteAnchor, tm textMap, sh string, at []int, rev int64, cache map[string][]int) noteAnchor {
	wasRev := a.WasRev
	if wasRev == 0 {
		wasRev = a.Rev
	}
	if a.Status == "removed" {
		// Revive only when re-inserted with verbatim surrounding context (e.g. undo/revert).
		if len(tm.ins) > 0 && (a.Prefix != "" || a.Suffix != "") {
			if f, t, ok := findByContext(sh, at, a.OrigQuote, a.Prefix, a.Suffix, cache); ok && tm.inInserted(f, t) {
				sPos := sort.SearchInts(at, f)
				sEnd := sPos + len(a.OrigQuote)
				if sPos < len(sh) && sEnd <= len(sh) && clipRunes(sh[:sPos], anchorContext, true) == a.Prefix && clipRunes(sh[sEnd:], anchorContext, false) == a.Suffix {
					if out, ok := makeAnchor(a, rev, rev, f, t, "ok", sh, at, cache); ok {
						return out
					}
				}
			}
		}
		a.Rev = rev
		return a
	}

	if nf, nt, st, ambig := tm.mapSpan(int(a.FromPos), int(a.ToPos)); st != "removed" {
		if out, ok := makeAnchor(a, rev, rev, nf, nt, "ok", sh, at, cache); ok {
			if !ambig && (out.Exact == a.OrigQuote || (out.Exact == a.Exact && a.Status == "ok")) {
				return out
			}
			if wordOverlap(a.OrigQuote, out.Exact) >= 0.40 {
				out.Status, out.WasRev = "edited", wasRev
				return out
			}
		}
	}

	// Context fallback: when we have a diff, never jump deleted highlights onto untouched text.
	if len(tm.segs) == 0 || len(tm.ins) > 0 {
		for _, q := range []string{a.Exact, a.OrigQuote} {
			if f, t, ok := findByContext(sh, at, q, a.Prefix, a.Suffix, cache); ok && (len(tm.segs) == 0 || tm.inInserted(f, t)) {
				if out, ok := makeAnchor(a, rev, rev, f, t, "ok", sh, at, cache); ok {
					if out.Exact != a.OrigQuote {
						out.Status, out.WasRev = "edited", wasRev
					}
					return out
				}
			}
		}
	}
	return noteAnchor{a.Note, a.Page, rev, 0, 0, wasRev, a.Nth, a.Prefix, a.Suffix, a.Exact, a.OrigQuote, "removed"}
}

func anchorFromShown(noteID, pageID, rev int64, sh string, at []int, quote string, nth int, pre, suf string, cache map[string][]int) noteAnchor {
	base := noteAnchor{Note: noteID, Page: pageID, OrigQuote: quote}
	if f, to, ok := locateShown(sh, at, quote, nth, pre, suf, cache); ok {
		if out, ok := makeAnchor(base, rev, rev, f, to, "ok", sh, at, cache); ok {
			return out
		}
	}
	return noteAnchor{noteID, pageID, rev, 0, 0, rev, nth, pre, suf, quote, quote, "removed"}
}

func (s *Store) initialAnchor(noteID int64, p *Page, baseRev int64, quote string, nth int, pre, suf string) noteAnchor {
	ns, na := shown(p.Text)
	if baseRev != 0 && baseRev != p.Rev {
		var ok int
		if s.r.QueryRow(`select 1 from revisions where id=? and page=? and hidden=0`, baseRev, p.ID).Scan(&ok) == nil {
			if oldText, hidden, err := s.text(baseRev); err == nil && !hidden {
				os, oa := shown(oldText)
				a := anchorFromShown(noteID, p.ID, baseRev, os, oa, quote, nth, pre, suf, nil)
				return advanceAnchor(a, buildTextMap(oldText, p.Text), ns, na, p.Rev, nil)
			}
		}
	}
	return anchorFromShown(noteID, p.ID, p.Rev, ns, na, quote, nth, pre, suf, nil)
}

func movePageAnchors(tx *sql.Tx, p *Page, was int64) error {
	rows, err := tx.Query(`select n.id, n.quote, n.rev, coalesce(a.rev,0), coalesce(a.from_pos,0), coalesce(a.to_pos,0),
		coalesce(a.nth,n.nth), coalesce(a.prefix,''), coalesce(a.suffix,''), coalesce(a.exact,''), coalesce(a.status,''), coalesce(a.was_rev,0)
		from notes n left join note_anchors a on a.note=n.id where n.page=? and n.parent=0 and n.quote<>''`, p.ID)
	if err != nil {
		return err
	}
	type row struct {
		a       noteAnchor
		hasRow  bool
		noteRev int64
	}
	var list []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.a.Note, &r.a.OrigQuote, &r.noteRev, &r.a.Rev, &r.a.FromPos, &r.a.ToPos,
			&r.a.Nth, &r.a.Prefix, &r.a.Suffix, &r.a.Exact, &r.a.Status, &r.a.WasRev); err != nil {
			rows.Close()
			return err
		}
		r.a.Page, r.hasRow = p.ID, r.a.Status != ""
		if r.a.Exact == "" {
			r.a.Exact = r.a.OrigQuote
		}
		list = append(list, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(list) == 0 {
		return err
	}

	revText := map[int64]string{p.Rev: p.Text}
	getText := func(rev int64) (string, bool) {
		if rev == 0 {
			return "", false
		}
		if t, ok := revText[rev]; ok {
			return t, true
		}
		var b []byte
		if tx.QueryRow(`select text from revisions where id=? and page=? and hidden=0`, rev, p.ID).Scan(&b) != nil {
			return "", false
		}
		t, err := unpack(b)
		if err != nil {
			return "", false
		}
		revText[rev] = t
		return t, true
	}
	maps := map[int64]textMap{}
	newShown, newAt := shown(p.Text)
	occ := map[string][]int{}

	stmt, err := tx.Prepare(`insert or replace into note_anchors(note,page,rev,from_pos,to_pos,nth,prefix,suffix,exact,status,was_rev) values(?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, it := range list {
		a := it.a
		if !it.hasRow {
			srcRev := it.noteRev
			if srcRev == 0 {
				srcRev = was
			}
			if txt, ok := getText(srcRev); ok && srcRev != p.Rev {
				os, oa := shown(txt)
				a = anchorFromShown(a.Note, p.ID, srcRev, os, oa, a.OrigQuote, a.Nth, "", "", nil)
			} else {
				a = anchorFromShown(a.Note, p.ID, p.Rev, newShown, newAt, a.OrigQuote, a.Nth, "", "", occ)
			}
		}
		if a.Rev != p.Rev {
			fromRev := a.Rev
			if fromRev == 0 {
				fromRev = was
			}
			tm, ok := maps[fromRev]
			if !ok {
				if ot, has := getText(fromRev); has {
					tm = buildTextMap(ot, p.Text)
					maps[fromRev] = tm
				}
			}
			a = advanceAnchor(a, tm, newShown, newAt, p.Rev, occ)
		}
		if _, err = stmt.Exec(a.Note, a.Page, a.Rev, a.FromPos, a.ToPos, a.Nth, a.Prefix, a.Suffix, a.Exact, a.Status, a.WasRev); err != nil {
			return err
		}
	}
	return nil
}

func syncPageAnchorsTx(tx *sql.Tx, page int64) error {
	var has int
	if tx.QueryRow(`select exists(select 1 from notes where page=? and parent=0 and quote<>'')`, page).Scan(&has) != nil || has == 0 {
		return nil
	}
	var rev int64
	var b []byte
	if tx.QueryRow(`select p.rev, r.text from pages p join revisions r on r.id=p.rev where p.id=? and p.deleted=0 and r.hidden=0`, page).Scan(&rev, &b) != nil {
		return nil
	}
	text, err := unpack(b)
	if err != nil {
		return err
	}
	return movePageAnchors(tx, &Page{ID: page, Rev: rev, Text: text}, 0)
}

func (s *Store) startNotes() error {
	var has int
	if err := s.r.QueryRow(`select count(*) from pragma_table_info('notes') where name='bug'`).Scan(&has); err != nil {
		return err
	}
	if has == 0 {
		if _, err := s.w.Exec(`alter table notes add column bug integer not null default 0`); err != nil {
			return err
		}
	}
	rows, err := s.r.Query(`select distinct n.page from notes n join pages p on p.id=n.page left join note_anchors a on a.note=n.id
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

func (s *Store) catchUpPageAnchors(p *Page) error {
	if p == nil || p.ID == 0 || p.Rev == 0 {
		return nil
	}
	var curRev int64
	if err := s.r.QueryRow(`select rev from pages where id=? and deleted=0`, p.ID).Scan(&curRev); err != nil || curRev != p.Rev {
		return nil
	}
	var stale int
	if err := s.r.QueryRow(`select exists(select 1 from notes n left join note_anchors a on a.note=n.id
		where n.page=? and n.parent=0 and n.quote<>'' and (a.note is null or a.rev<>?))`, p.ID, curRev).Scan(&stale); err != nil || stale == 0 {
		return err
	}
	tx, err := s.w.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := syncPageAnchorsTx(tx, p.ID); err != nil {
		return err
	}
	return tx.Commit()
}
