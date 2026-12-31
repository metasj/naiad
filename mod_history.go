//go:build !no_history

package main

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"io"
	"log"
	"maps"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/epiclabs-io/diff3"
)

func init() {
	newest = rank
	pick = pickDated
	signed = signedDated
	dated = func(s *Store, rev int64) string { return dayOf(s.version(rev).Asof) }
	funcs["keys"] = linkKeys
	funcs["day"] = func(t int64) string { return time.Unix(t, 0).UTC().Format("2 January 2006") }
	register(Module{Name: "history",
		Sends: map[string]Sent{"/s/correct/": Shown},
		Start: (*Store).dated, View: dateViews,
		Data: func(s *Server, r *http.Request, u *User, page string, d map[string]any) error {
			switch p, _ := d["P"].(*Page); page {
			case "view":
				rev, _ := d["Rev"].(int64)
				v := s.version(rev)
				d["Version"], d["Asked"] = v, r.URL.Query().Has("at") || r.URL.Query().Has("rev")
				d["Correct"] = u != nil && v.Asof != "" && mayCorrect(s, u, p.Title) == nil
				if v.Asof != "" && rev == p.Rev {
					e, err := s.earlier(p)
					if err != nil {
						return err
					}
					d["Earlier"] = e
				}
			case "edit":
				d["Version"] = s.version(p.Rev)
			case "recent": // which text each edit changed, and in what
				edits := map[int64]Version{}
				l, _ := d["Rows"].([]Change)
				for _, x := range l {
					if x.Rev != 0 {
						v := s.version(x.Rev)
						v.Prev = s.before(v)
						edits[x.Rev] = v
					}
				}
				d["Edits"] = edits
			}
			return nil
		},
		Saved: func(tx *sql.Tx, p *Page, was int64) error {
			if p.Form.Get("fix") == "" || was == 0 {
				return nil
			}
			return keepDate(tx, p.Rev, was)
		},
		Routes: func(s *Server, m *http.ServeMux) {
			// A version's id leads to it wherever its page has gone.
			m.HandleFunc("GET /v/{key}", func(w http.ResponseWriter, r *http.Request) {
				var title string
				if s.r.QueryRow(`select p.title from revisions r join pages p on p.id=r.page where r.key=?`, r.PathValue("key")).Scan(&title) != nil {
					http.NotFound(w, r)
					return
				}
				http.Redirect(w, r, pageURL(title)+"?rev="+url.QueryEscape(r.PathValue("key")), http.StatusFound)
			})
			m.HandleFunc("GET /s/correct/{key}", s.correct)
			m.HandleFunc("POST /s/correct/{key}", s.correct)
		},
		Usage: `  import-history FILE  add dated versions from a .jsonl file; modern edits stay on top
  export-history FILE  write every version of every page to a .jsonl file
`,
		Commands: map[string]func(*Server, []string) error{"import-history": importFile, "export-history": exportFile}})
}

func importFile(s *Server, args []string) error {
	f, err := os.Open(strings.Join(args, " "))
	if err != nil {
		return err
	}
	a, n, under, err := s.importHistory(f)
	if err == nil {
		fmt.Printf("%d versions added, %d of them below a newer text, %d already there or left out\n", a, under, n)
		reportClashes()
	}
	return err
}

func exportFile(s *Server, args []string) error {
	f, err := os.Create(strings.Join(args, " "))
	if err != nil {
		return err
	}
	n, err := s.exportHistory(f)
	if err == nil {
		fmt.Println(n, "versions")
		err = f.Close()
	}
	return err
}

// dateViews shows the history of a page and the difference between two versions.
func dateViews(s *Server, w http.ResponseWriter, r *http.Request, p *Page, _ int64) bool {
	switch q := r.URL.Query(); {
	case q.Has("history"):
		l, err := s.versions(p)
		if err != nil {
			fail(w, err)
			return true
		}
		if u := s.user(r); u == nil || !u.Moderator {
			for i := range l {
				if l[i].Hidden { // a name or a comment can be what had to be hidden
					l[i].Author, l[i].Comment = "", ""
				}
			}
		}
		s.html(w, r, "history", p.Title, map[string]any{"P": p, "Rows": l})
	case q.Has("diff"):
		s.diff(w, r, p, s.user(r))
	default:
		return false
	}
	return true
}

// Earlier holds the pictures of an older text, for a page whose current text has none: a later edition
// that comes on top of an illustrated one would otherwise hide them.
type Earlier struct {
	Version
	First, All template.HTML
	Count      int
}

var pictureLine = regexp.MustCompile(`(?m)^!\[\[([^\]|\n]+)(?:\|[^\]\n]*)?\]\][ \t]*(?:\n{1,2}\*(.+)\*(.*))?$`)

// earlier finds the newest dated text of the page that has pictures.
func (s *Server) earlier(p *Page) (*Earlier, error) {
	if hasPicture(p.Text) {
		return nil, nil
	}
	rows, err := s.r.Query(`select r.id, r.text from revisions r where r.page=? and r.hidden=0 and r.asof is not null and r.id<>? order by `+rank, p.ID, p.Rev)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var b []byte
		if err = rows.Scan(&id, &b); err != nil {
			return nil, err
		}
		text, err := unpack(b)
		if err != nil {
			return nil, err
		}
		var l []string
		seen := map[string]bool{}
		for _, m := range pictureLine.FindAllStringSubmatch(text, -1) {
			if !imageRe.MatchString(m[1]) || seen[m[1]] {
				continue
			}
			seen[m[1]] = true
			x := "![[" + m[1] + "|220]]\n\n"
			if m[2] != "" {
				x += "*" + m[2] + strings.ReplaceAll(m[3], "*", "") + "*\n\n"
			}
			l = append(l, x)
		}
		if len(l) == 0 {
			continue
		}
		rows.Close()
		e := &Earlier{Version: s.version(id), Count: len(l)}
		if e.First, err = s.on(p.Title).render(l[0]); err == nil && len(l) > 1 {
			e.All, err = s.on(p.Title).render(strings.Join(l, ""))
		}
		return e, err
	}
	return nil, rows.Err()
}

func hasPicture(text string) bool {
	for _, m := range pictureLine.FindAllStringSubmatch(text, -1) {
		if imageRe.MatchString(m[1]) {
			return true
		}
	}
	return false
}

// pickDated finds the version for ?rev=ID or ?at=DATE.
func pickDated(s *Server, p *Page, q url.Values) (rev int64, err error) {
	rev = p.Rev
	if id := q.Get("rev"); id != "" {
		if rev, err = s.revID(p.ID, id); err != nil {
			return 0, errors.New("This page has no such version.")
		}
	}
	if when := q.Get("at"); when != "" {
		if rev, err = s.at(p.ID, when); err == sql.ErrNoRows {
			err = errors.New("This page has no version as old as " + when + ".")
		}
	}
	return
}

func signedDated(s *Store, rev int64) (name, day string) {
	if v := s.version(rev); v.Source != "" && len(v.Combines) == 0 {
		return v.Source + ", " + v.Year(), ""
	}
	return basicSigned(s, rev)
}

// A revision has two dates: when it was added (time) and, for a text published
// long ago, the earliest and latest day it can have appeared (asof_from, asof).
// Without asof it is an ordinary edit, dated by time.
//
// Corrections of a text have its date too, each one second later than the last:
// 1784-09-18, then 1784-09-18T00:00:01, then 1784-09-18T00:00:02.
const asofExpr = `coalesce(r.asof, date(r.time,'unixepoch'))`

// sameText finds the versions of one text: a page, a day, a source, and whether it is a combined text.
const sameText = `r.page=? and substr(r.asof,1,10)=? and coalesce(r.source,'')=? and (r.combines is not null)=?`

func dayOf(asof string) string { return asof[:min(10, len(asof))] }

// nextSecond gives the date for a correction of a text whose latest version has the date asof.
func nextSecond(asof string) (string, error) {
	t, err := time.Parse(timeForm, asof)
	if len(asof) == 10 {
		t, err = time.Parse(time.DateOnly, asof)
	}
	next := t.Add(time.Second).Format(timeForm)
	if err == nil && dayOf(next) != dayOf(asof) {
		err = Refused("This text has no room for more corrections.")
	}
	return next, err
}

const timeForm = "2006-01-02T15:04:05"

// keepDate makes the edit rev of the dated text was a correction, which has the same source and date.
func keepDate(tx *sql.Tx, rev, was int64) error {
	var page int64
	var asof, source, last string
	var joined bool
	err := tx.QueryRow(`select r.page, coalesce(r.asof,''), coalesce(r.source,''), r.combines is not null from revisions r where id=?`, was).Scan(&page, &asof, &source, &joined)
	if err != nil || asof == "" {
		return err
	}
	if err = tx.QueryRow(`select max(r.asof) from revisions r where `+sameText+` and r.id<>?`, page, dayOf(asof), source, joined, rev).Scan(&last); err != nil {
		return err
	}
	if last, err = nextSecond(last); err != nil {
		return err
	}
	_, err = tx.Exec(`update revisions set (asof_from,asof,source,combines,fixes)=(select asof_from,?,source,combines,id from revisions where id=?) where id=?`, last, was, rev)
	return err
}

// mayCorrect says why someone can't correct the dated texts of a page. A module can replace it.
var mayCorrect = func(s *Server, u *User, title string) error { return nil }

// correct opens the editor with a dated text that need not be the page's current one, and saves the correction.
func (s *Server) correct(w http.ResponseWriter, r *http.Request) {
	var p Page
	var rev, newest int64
	err := s.r.QueryRow(`select r.id, p.id, p.title, p.rev from revisions r join pages p on p.id=r.page where r.key=? and r.asof is not null and p.deleted=0`, r.PathValue("key")).Scan(&rev, &p.ID, &p.Title, &p.Rev)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	u := s.user(r)
	if u == nil && r.Method == "GET" {
		http.Redirect(w, r, "/s/login?next="+url.QueryEscape(r.URL.Path), http.StatusSeeOther)
		return
	} else if u == nil {
		http.Error(w, "Not saved: sign in first, in another tab. Your text is still here.", http.StatusUnauthorized)
		return
	}
	if err = mayCorrect(s, u, p.Title); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	v := s.version(rev)
	same := []any{p.ID, dayOf(v.Asof), v.Source, len(v.Combines) > 0}
	if err = s.r.QueryRow(`select r.id from revisions r where `+sameText+` and r.hidden=0 order by r.asof desc, r.id desc limit 1`, same...).Scan(&newest); err != nil {
		http.Error(w, "A moderator has hidden this text.", http.StatusForbidden)
		return
	}
	if r.Method == "GET" {
		if newest == p.Rev {
			http.Redirect(w, r, pageURL(p.Title)+"?edit", http.StatusFound)
			return
		} else if newest != rev { // go on from what others corrected
			http.Redirect(w, r, "/s/correct/"+s.version(newest).Key, http.StatusFound)
			return
		}
		if p.Text, _, err = s.text(rev); err != nil {
			fail(w, err)
			return
		}
		p.Rev = rev
		s.html(w, r, "edit", p.Title, map[string]any{"P": &p, "Base": rev, "Action": r.URL.Path, "Keeps": true})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	if err = r.ParseForm(); err != nil {
		http.Error(w, "The page is larger than 8 MB.", http.StatusRequestEntityTooLarge)
		return
	}
	text := strings.ReplaceAll(strings.ToValidUTF8(r.PostFormValue("text"), "\uFFFD"), "\r\n", "\n")
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	if err = tooLarge(text); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	key := v.Key
	err = func() error {
		tx, err := s.w.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err = tx.QueryRow(`select r.id from revisions r where `+sameText+` and r.hidden=0 order by r.asof desc, r.id desc limit 1`, same...).Scan(&newest); err != nil {
			return err
		}
		if old, _, err := s.text(rev); newest != rev || err != nil {
			return errors.Join(err, ErrConflict)
		} else if old == text {
			return nil
		}
		d := Dated{Title: p.Title, Text: text, Comment: r.PostFormValue("comment"), Author: u.Name, Added: time.Now().Unix(), Source: v.Source, Combines: v.Combines}
		var from sql.NullString
		if err = tx.QueryRow(`select asof_from, 'r'||lower(hex(randomblob(5))) from revisions where id=?`, rev).Scan(&from, &d.ID); err != nil {
			return err
		}
		d.From = from.String
		if err = tx.QueryRow(`select max(r.asof) from revisions r where `+sameText, same...).Scan(&d.To); err != nil {
			return err
		}
		if d.To, err = nextSecond(d.To); err != nil {
			return err
		}
		key = d.ID
		if _, _, err = addDated(tx, d); err != nil {
			return err
		}
		if err = tx.QueryRow(`select id from revisions where key=?`, key).Scan(&p.Rev); err != nil {
			return err
		}
		return tx.Commit()
	}()
	switch {
	case errors.Is(err, ErrConflict):
		http.Error(w, "Not saved: someone else corrected this text since you opened it. Your text is still here.", http.StatusConflict)
		return
	case errors.As(err, new(Refused)):
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	case err != nil:
		fail(w, err)
		return
	}
	for _, m := range modules {
		if m.Wrote != nil && key != v.Key {
			if err := m.Wrote(s, r, u, &p); err != nil {
				log.Print(err)
			}
		}
	}
	to := pageURL(p.Title) + "?rev=" + key
	w.Header().Set("X-Page", to)
	if r.Header.Get("X-Editor") != "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// The usual way is far too slow for texts with many equal lines.
var byMyers = diff3.MergeOptions{Algorithm: diff3.DiffAlgorithmMyers, ExcludeFalseConflicts: true}

// again makes the change from old to new in another text, word by word. It fails where that text
// differs from old in the same words, unless it has the same change already.
func again(old, new, other string) (string, bool) {
	if old == other {
		return new, true
	}
	if tooManyLines(old, new, other) {
		return "", false
	}
	join := func(l []string) string { return strings.Join(l, "") }
	lines := func(s string) []string { return strings.SplitAfter(s, "\n") }
	var o strings.Builder
	for _, x := range diff3.Diff3MergeWithOptions(lines(new), lines(old), lines(other), byMyers) {
		if x.Conflict == nil {
			o.WriteString(join(x.Ok))
			continue
		}
		var w [3][]string
		for i, l := range [][]string{x.Conflict.A, x.Conflict.O, x.Conflict.B} {
			w[i] = wordRe.FindAllString(join(l), -1)
		}
		if len(w[1]) == 0 || len(w[1])*max(len(w[0]), len(w[2])) > 25_000_000 {
			return "", false
		}
		for _, y := range diff3.Diff3MergeWithOptions(w[0], w[1], w[2], byMyers) {
			if y.Conflict != nil {
				return "", false
			}
			o.WriteString(join(y.Ok))
		}
	}
	return o.String(), true
}

var wordRe = regexp.MustCompile(`\S+\s*|\s+`)

// rank puts modern edits after every historical text, however old the import,
// and a combined text after the source texts of its day, corrected or not.
const rank = `(r.asof is null) desc, substr(r.asof,1,10) desc, (r.combines is not null) desc, r.asof desc, r.id desc`

// Every version gets a lasting id. The trigger stays in the wiki file, so this also happens while the module is left out.
const keyTrigger = `create trigger if not exists revision_key_new after insert on revisions when new.key is null
  begin update revisions set key='r'||lower(hex(randomblob(5))) where id=new.id; end`

func (s *Store) dated() error {
	for _, c := range []string{"asof_from text", "asof text", "source text", "fixes integer", "combines text", "key text"} {
		name, _, _ := strings.Cut(c, " ")
		var n int
		if err := s.w.QueryRow(`select count(*) from pragma_table_info('revisions') where name=?`, name).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			if _, err := s.w.Exec(`alter table revisions add column ` + c); err != nil {
				return err
			}
		}
	}
	_, err := s.w.Exec(`create unique index if not exists revision_key on revisions(key);
		update revisions set key='r'||lower(hex(randomblob(5))) where key is null;` + keyTrigger)
	return err
}

var keyRe = regexp.MustCompile(`\br[0-9a-f]{10}\b`)

// linkKeys turns the version ids in an edit summary into links.
func linkKeys(comment string) template.HTML {
	return template.HTML(keyRe.ReplaceAllString(html.EscapeString(comment), `<a href="/v/$0">$0</a>`))
}

// revID reads a version's lasting id, or its number in this file.
func (s *Store) revID(page int64, id string) (rev int64, err error) {
	err = s.r.QueryRow(`select id from revisions where page=?1 and key=?2 union all select id from revisions where page=?1 and id=cast(?2 as integer) and ?2 not like 'r%' limit 1`, page, id).Scan(&rev)
	return
}

// Dated is one line of a history file.
type Dated struct {
	ID       string   `json:"id,omitempty"`       // stays the same in every copy of the wiki
	Combines []string `json:"combines,omitempty"` // ids of the versions put together in this one
	Title    string   `json:"title"`
	From     string   `json:"from,omitempty"`
	To       string   `json:"to,omitempty"` // a day, with a time for a correction
	Source   string   `json:"source,omitempty"`
	Comment  string   `json:"comment,omitempty"`
	Author   string   `json:"author,omitempty"` // of an edit; whoever made a bulk correction, if "added" is missing
	Added    int64    `json:"added,omitempty"`
	After    string   `json:"after,omitempty"` // id of the version a correction was made from; edits up to it are known to its maker
	Text     string   `json:"text"`
}

var dayRe = regexp.MustCompile(`^\d{4}-\d\d-\d\d$`)
var timeRe = regexp.MustCompile(`^\d{4}-\d\d-\d\d(T([01]\d|2[0-3]):[0-5]\d:[0-5]\d)?$`)

// clashes are texts for which a file has corrections that don't go together with those already here:
// both changed the same words, or another file has the same second. What is here stays, and the
// rest of the file's corrections of such a text stay out too.
var clashes = map[string]bool{}

const keeps = "Keeps the corrections made here by"

// kept are texts whose corrections on the wiki were carried over into a newer text from a file.
var kept = map[string]bool{}

// leftOut are texts that break the rules of a page, each with the reason.
var leftOut = map[string]string{}

func reportClashes() {
	if len(leftOut) > 0 {
		fmt.Printf("%d texts were left out:\n", len(leftOut))
		for _, t := range slices.Sorted(maps.Keys(leftOut)) {
			fmt.Println("  " + t + ": " + leftOut[t])
		}
	}
	if len(kept) > 0 {
		fmt.Printf("%d texts were corrected on the wiki too. Those corrections were kept in the new versions:\n", len(kept))
		for _, t := range slices.Sorted(maps.Keys(kept)) {
			fmt.Println("  " + t)
		}
	}
	if len(clashes) == 0 {
		return
	}
	fmt.Printf("%d texts have other corrections on the wiki, so those in the file were left out. Export these texts, correct them again, and give in \"after\" the id of the version you worked from:\n", len(clashes))
	for _, t := range slices.Sorted(maps.Keys(clashes)) {
		fmt.Println("  " + t)
	}
}

// importHistory adds dated revisions. A page shows the newest text by historical
// date, but a modern edit always stays on top. The same line twice adds nothing.
func (s *Store) importHistory(r io.Reader) (added, same, under int, err error) {
	in := bufio.NewReaderSize(r, 1<<20)
	dec := json.NewDecoder(in)
	var tx *sql.Tx
	defer func() {
		if tx != nil {
			tx.Rollback()
		}
	}()
	for n := 1; ; n++ {
		var d Dated
		if err = dec.Decode(&d); err == io.EOF {
			err = nil
			break
		} else if err != nil {
			return added, same, under, fmt.Errorf("entry %d: %w", n, err)
		}
		d.Title = nowCalled(s, cleanTitle(d.Title))
		if !validTitle(d.Title) {
			return added, same, under, fmt.Errorf("entry %d: %q: %w", n, d.Title, ErrTitle)
		}
		if d.To != "" && (!timeRe.MatchString(d.To) || d.From != "" && (!dayRe.MatchString(d.From) || d.From > d.To)) {
			return added, same, under, fmt.Errorf("entry %d, %s: dates must be YYYY-MM-DD, earliest first, and the last can have a time, as in 1784-09-18T00:00:01", n, d.Title)
		}
		if tx == nil {
			if tx, err = s.w.Begin(); err != nil {
				return
			}
		}
		new, top, e := addDated(tx, d)
		if e != nil {
			return added, same, under, fmt.Errorf("entry %d, %s: %w", n, d.Title, e)
		}
		if !new {
			same++
		} else if added++; !top {
			under++
		}
		if n%20000 == 0 {
			if err = tx.Commit(); err != nil {
				return
			}
			tx = nil
		}
	}
	if tx != nil {
		err = tx.Commit()
		tx = nil
	}
	return
}

func addDated(tx *sql.Tx, d Dated) (added, top bool, err error) {
	d.Text = tidy(d.Text)
	if e := tooLarge(d.Text); e != nil { // it could be read here, but never saved again
		why, _, _ := strings.Cut(strings.TrimPrefix(e.Error(), "Not saved: "), ". ")
		leftOut[strings.TrimSuffix(d.Title+", "+d.To, ", ")] = why
		return false, false, nil
	}
	d.To = strings.TrimSuffix(d.To, "T00:00:00")
	fresh := d.Added == 0
	if fresh && d.Author != "" && d.Author != "import" { // loaded in bulk, so not one of the recent edits
		d.Comment, d.Author = strings.TrimSuffix(d.Author+": "+d.Comment, ": "), ""
	}
	if d.Author == "" {
		d.Author = "import"
	}
	if d.Added == 0 {
		d.Added = time.Now().Unix()
	}
	var id, cur int64
	err = tx.QueryRow(`select id, rev from pages where title=?`, d.Title).Scan(&id, &cur)
	if err == sql.ErrNoRows {
		name, e := nameID(tx, fold(d.Title))
		if e != nil {
			return false, false, e
		}
		r, e := tx.Exec(`insert into pages(title,name,rev) values(?,?,0)`, d.Title, name)
		if e != nil {
			return false, false, e
		}
		id, _ = r.LastInsertId()
	} else if err != nil {
		return
	}
	if fresh && d.To == "" && cur != 0 {
		// An undated page has no place in another page's history, so what the wiki has stays.
		var modern bool
		if err = tx.QueryRow(`select asof is null from revisions where id=?`, cur).Scan(&modern); err != nil || modern {
			return false, false, err
		}
	}
	null := func(s string) any {
		if s == "" {
			return nil
		}
		return s
	}
	if d.ID != "" {
		if keyRe.FindString(d.ID) != d.ID {
			return false, false, fmt.Errorf("%q is not a version id", d.ID)
		}
		var page int64
		if e := tx.QueryRow(`select page from revisions where key=?`, d.ID).Scan(&page); e == nil {
			if page != id {
				return false, false, fmt.Errorf("version %s belongs to another page", d.ID)
			}
			return false, false, nil
		} else if e != sql.ErrNoRows {
			return false, false, e
		}
	}
	combines := strings.Join(d.Combines, " ")
	var fixes any
	rows, err := tx.Query(`select r.id, r.text, r.asof, r.author, r.hidden, coalesce(r.fixes,0), r.key from revisions r where `+sameText+` order by r.asof, r.id`, id, dayOf(d.To), d.Source, combines != "")
	if d.To == "" {
		rows, err = tx.Query(`select r.id, r.text, '', r.author, r.hidden, 0, r.key from revisions r where page=? and asof is null and source is ? and combines is ? order by r.id`, id, null(d.Source), null(combines))
	}
	if err != nil {
		return
	}
	type old struct {
		id, fixes          int64
		text, asof, author string
		hidden             bool
	}
	var l []old
	last, known := "", 0 // the first of l that the file's maker may not know
	for rows.Next() {
		var x old
		var b []byte
		var key string
		if err = rows.Scan(&x.id, &b, &x.asof, &x.author, &x.hidden, &x.fixes, &key); err == nil {
			x.text, err = unpack(b)
			x.text = tidy(x.text) // older loads stored some texts without a last line end
		}
		if err != nil {
			rows.Close()
			return
		}
		l, last = append(l, x), x.asof
		if key == d.After {
			known = len(l)
		}
	}
	rows.Close()
	if d.After != "" && known == 0 {
		return false, false, fmt.Errorf("this text has no version %s to come after", d.After)
	}
	timed := len(d.To) > 10
	// A correction may go back to an older text, so with a time only that or a later one is the same.
	there := func(text string) bool {
		return slices.ContainsFunc(l, func(x old) bool { return x.text == text && (!timed || x.asof >= d.To) })
	}
	if there(d.Text) {
		return false, false, nil
	}
	name := ""
	if fresh && d.To != "" {
		name = d.Title + ", " + d.To[:4] + ", " + d.Source
	}
	if clashes[name] {
		return false, false, nil
	}
	// A text from a file doesn't know of the corrections made on the wiki, so each of them is made
	// again in the file's text.
	var by []string
	if name != "" {
		text := d.Text
		for _, x := range l[known:] {
			if x.author == "import" || x.hidden || x.fixes == 0 {
				continue
			}
			i := slices.IndexFunc(l, func(y old) bool { return y.id == x.fixes })
			if i < 0 {
				continue
			}
			var ok bool
			if text, ok = again(l[i].text, x.text, text); !ok {
				clashes[name] = true
				return false, false, nil
			}
			if !slices.Contains(by, x.author) {
				by = append(by, x.author)
			}
		}
		if text != d.Text {
			if d.Text = text; there(text) {
				return false, false, nil
			}
			d.Comment = strings.TrimSpace(d.Comment + " " + keeps + " " + strings.Join(by, ", ") + ".")
		}
	}
	taken := slices.IndexFunc(l, func(x old) bool { return x.asof == d.To })
	switch {
	case d.To == "" || last == "":
	case !timed, len(by) > 0 && last >= d.To && (taken < 0 || l[taken].author != "import" || kept[name]):
		if d.To, err = nextSecond(last); err != nil {
			return
		}
	case fresh && taken >= 0:
		clashes[name] = true
		return false, false, nil
	}
	if strings.Contains(d.Comment, keeps) && len(by) > 0 {
		kept[name] = true
	}
	for _, x := range l {
		if d.To != "" && x.asof < d.To {
			fixes = x.id
		}
	}
	r, err := tx.Exec(`insert into revisions(page,time,author,comment,size,text,asof_from,asof,source,fixes,combines,key) values(?,?,?,?,?,?,?,?,?,?,?,coalesce(?,'r'||lower(hex(randomblob(5)))))`,
		id, d.Added, d.Author, d.Comment, len(d.Text), pack(d.Text), null(d.From), null(d.To), null(d.Source), fixes, null(combines), null(d.ID))
	if err != nil {
		return
	}
	rev, _ := r.LastInsertId()
	var best int64
	if err = tx.QueryRow(`select r.id from revisions r where page=? and hidden=0 order by `+rank+` limit 1`, id).Scan(&best); err != nil {
		return
	}
	if best != rev {
		for _, m := range modules {
			if m.Under != nil {
				if err = m.Under(tx, id); err != nil {
					return
				}
			}
		}
		return true, false, nil
	}
	if cur != 0 {
		if err = unindex(tx, id); err != nil {
			return
		}
	}
	if _, err = tx.Exec(`update pages set rev=? where id=?`, rev, id); err != nil {
		return
	}
	return true, true, index(tx, id, d.Title, d.Text)
}

func (s *Store) exportHistory(w io.Writer) (n int, err error) {
	rows, err := s.r.Query(`select p.title, coalesce(r.asof_from,''), coalesce(r.asof,''), coalesce(r.source,''), r.comment, r.author, r.time, r.text, r.key, coalesce(r.combines,'')
		from pages p join revisions r on r.page=p.id where p.deleted=0 and r.hidden=0 order by p.title, r.id`)
	if err != nil {
		return
	}
	defer rows.Close()
	out := bufio.NewWriter(w)
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	for rows.Next() {
		var d Dated
		var b []byte
		var combines string
		if err = rows.Scan(&d.Title, &d.From, &d.To, &d.Source, &d.Comment, &d.Author, &d.Added, &b, &d.ID, &combines); err != nil {
			return
		}
		d.Combines = strings.Fields(combines)
		if d.Text, err = unpack(b); err != nil {
			return
		}
		if err = enc.Encode(d); err != nil {
			return
		}
		n++
	}
	if err = rows.Err(); err == nil {
		err = out.Flush()
	}
	return
}

// Version is one row of a page's history.
type Version struct {
	ID, Time, Size, Fixes, Prev   int64
	Author, Comment, Source, From string
	Asof, Key                     string
	Combines                      []string
	Hidden, Current               bool
}

func (v Version) Year() string { return yearOf(v.Asof) }
func yearOf(day string) string {
	y, _, _ := strings.Cut(day, "-")
	return y
}

// Later says how many seconds after the text itself a correction is dated.
func (v Version) Later() int {
	if t, err := time.Parse(timeForm, v.Asof); err == nil {
		return t.Hour()*3600 + t.Minute()*60 + t.Second()
	}
	return 0
}

func (s *Store) versions(p *Page) (l []Version, err error) {
	rows, err := s.r.Query(`select r.id,r.time,r.size,r.author,r.comment,r.hidden,coalesce(r.source,''),coalesce(r.asof_from,''),coalesce(r.asof,''),coalesce(r.fixes,0),r.key,coalesce(r.combines,'')
		from revisions r where page=? order by `+rank+` limit 500`, p.ID)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var v Version
		var combines string
		if err = rows.Scan(&v.ID, &v.Time, &v.Size, &v.Author, &v.Comment, &v.Hidden, &v.Source, &v.From, &v.Asof, &v.Fixes, &v.Key, &combines); err != nil {
			return
		}
		v.Combines = strings.Fields(combines)
		v.Current = v.ID == p.Rev
		v.Prev = v.Fixes // a correction is compared with the text it corrects
		if n := len(l); n > 0 && l[n-1].Prev == 0 {
			l[n-1].Prev = v.ID
		}
		l = append(l, v)
	}
	return l, rows.Err()
}

func (s *Store) version(rev int64) (v Version) {
	var combines string
	s.r.QueryRow(`select id, time, author, comment, coalesce(asof,''), coalesce(source,''), coalesce(fixes,0), key, coalesce(combines,'') from revisions where id=?`, rev).
		Scan(&v.ID, &v.Time, &v.Author, &v.Comment, &v.Asof, &v.Source, &v.Fixes, &v.Key, &combines)
	v.Combines = strings.Fields(combines)
	return
}

// before finds the version that v is compared with: the text it corrects, or else the next one down in the history.
func (s *Store) before(v Version) (id int64) {
	if v.Fixes != 0 {
		return v.Fixes
	}
	s.r.QueryRow(`select prev from (select r.id, lead(r.id) over (order by `+rank+`) prev from revisions r where page=(select page from revisions where id=?1)) where id=?1 and prev is not null`, v.ID).Scan(&id)
	return
}

// at finds the text a reader could have seen on a day: never a later one.
func (s *Store) at(page int64, when string) (int64, error) {
	switch when = strings.TrimSpace(when); {
	case regexp.MustCompile(`^\d{4}$`).MatchString(when):
		when += "-12-31"
	case regexp.MustCompile(`^\d{4}-\d\d$`).MatchString(when):
		when += "-31"
	case !dayRe.MatchString(when):
		return 0, fmt.Errorf("write the date as 1775, 1775-06 or 1775-06-30")
	}
	var rev int64
	err := s.r.QueryRow(`select r.id from revisions r where page=? and hidden=0 and `+asofExpr+`<=? order by `+rank+` limit 1`, page, when+"T99").Scan(&rev)
	return rev, err
}

func (s *Server) diff(w http.ResponseWriter, r *http.Request, p *Page, u *User) {
	var head, t [2]string
	var v [2]Version
	for i, k := range []string{"diff", "with"} {
		rev, err := s.revID(p.ID, r.URL.Query().Get(k))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		text, hidden, err := s.text(rev)
		if err != nil {
			fail(w, err)
			return
		}
		if hidden && (u == nil || !u.Moderator) {
			http.Error(w, "A moderator has hidden this version.", http.StatusForbidden)
			return
		}
		head[i], t[i] = split(text)
		v[i] = s.version(rev)
	}
	whole := r.URL.Query().Has("whole")
	d := map[string]any{"P": p, "Old": v[0], "New": v[1], "Whole": whole, "Body": diffHTML(t[0], t[1], whole),
		"Same": dayOf(v[0].Asof) == dayOf(v[1].Asof) && v[0].Source == v[1].Source && len(v[0].Combines) > 0 == (len(v[1].Combines) > 0),
		"Next": s.before(v[1]) == v[0].ID}
	if head[0] != head[1] {
		d["Head"] = diffHTML(head[0], head[1], false)
	}
	s.html(w, r, "diff", "Changes to "+p.Title, d)
}

var tokenRe = regexp.MustCompile(`\s+|[^\s]+`)

// A piece of a comparison: '=' for text in both versions, '-' for the older one only, '+' for the newer.
type piece struct {
	op   byte
	text string
}

// compare finds the paragraphs that differ, and in them the words.
func compare(a, b string) (l []piece) {
	put := func(op byte, t string) {
		if n := len(l); t == "" {
		} else if n > 0 && l[n-1].op == op {
			l[n-1].text += t
		} else {
			l = append(l, piece{op, t})
		}
	}
	var del string
	flush := func(add string) {
		edits(tokenRe.FindAllString(del, -1), tokenRe.FindAllString(add, -1), func(op byte, s []string) { put(op, strings.Join(s, "")) })
		del = ""
	}
	lines := func(s string) []string { return strings.SplitAfter(strings.TrimSpace(s)+"\n", "\n") }
	edits(lines(a), lines(b), func(op byte, s []string) {
		switch t := strings.Join(s, ""); op {
		case '-':
			flush("")
			del = t
		case '+':
			flush(t)
		default:
			flush("")
			put('=', t)
		}
	})
	flush("")
	return
}

const around = 300 // bytes of unchanged text shown on each side of a change

var underRe = regexp.MustCompile(`(?m)^#{2,6} +(.+)$`)

// diffHTML shows what changed from a to b: each change with the text around it and the heading it is
// under, or with whole everything.
func diffHTML(a, b string, whole bool) template.HTML {
	l := compare(a, b)
	if len(l) == 0 || len(l) == 1 && l[0].op == '=' {
		return ""
	}
	var o strings.Builder
	heading := ""
	under := func(t string) {
		if m := underRe.FindAllStringSubmatch(t, -1); m != nil {
			heading = m[len(m)-1][1]
		}
	}
	start := func(cut bool) {
		if heading != "" && cut {
			o.WriteString("<p class=dim>Under “" + html.EscapeString(heading) + "”</p>")
		}
		o.WriteString("<div>")
		if cut {
			o.WriteString("<span class=dim>… </span>")
		}
	}
	for i, x := range l {
		t := html.EscapeString(x.text)
		switch {
		case x.op == '-':
			t = "<del>" + t + "</del>"
		case x.op == '+':
			t = "<ins>" + t + "</ins>"
			under(x.text)
		case !whole:
			from, to := 0, len(x.text) // what is left out
			if i > 0 {
				from = cutAfter(x.text)
			}
			if i < len(l)-1 {
				to = cutBefore(x.text)
			}
			if from >= to {
				under(x.text)
				break
			}
			if i > 0 {
				o.WriteString(html.EscapeString(x.text[:from]) + "<span class=dim> …</span></div>")
			}
			under(x.text[:to])
			if i < len(l)-1 {
				start(true)
				o.WriteString(html.EscapeString(strings.TrimLeft(x.text[to:], "\n")))
				under(x.text[to:])
			}
			continue
		}
		if i == 0 {
			start(false)
		}
		o.WriteString(t)
	}
	if whole || l[len(l)-1].op != '=' || cutAfter(l[len(l)-1].text) >= len(l[len(l)-1].text) {
		o.WriteString("</div>")
	}
	return template.HTML(o.String())
}

// cutAfter says how much of t to show after a change, up to the end of a sentence if there is one.
func cutAfter(t string) int {
	if len(t) <= around {
		return len(t)
	}
	if i := strings.LastIndexAny(t[:around], "\n"); i > around/3 {
		return i
	}
	if i := strings.LastIndex(t[:around], ". "); i > around/3 {
		return i + 1
	}
	if i := strings.LastIndexByte(t[:around], ' '); i > around/3 {
		return i
	}
	n := around
	for !utf8.RuneStart(t[n]) {
		n--
	}
	return n
}

// cutBefore says where to begin showing t before a change.
func cutBefore(t string) int {
	n := len(t) - around
	if n <= 0 {
		return 0
	}
	for _, x := range []string{"\n", ". ", " "} {
		if i := strings.Index(t[n:], x); i >= 0 && i < around*2/3 {
			return n + i + len(x)
		}
	}
	for !utf8.RuneStart(t[n]) {
		n++
	}
	return n
}
