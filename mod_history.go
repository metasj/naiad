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
)

func init() {
	newest = rank
	pick = pickDated
	signed = signedDated
	dated = func(s *Store, rev int64) string { return dayOf(s.version(rev).Asof) }
	funcs["keys"] = linkKeys
	funcs["day"] = func(t int64) string { return time.Unix(t, 0).UTC().Format("2 January 2006") }
	register(Module{Name: "history", Start: (*Store).dated, View: dateViews,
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
			m.HandleFunc("GET /correct/{key}", s.correct)
			m.HandleFunc("POST /correct/{key}", s.correct)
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
		fmt.Printf("%d versions added, %d of them below a newer text, %d already there\n", a, under, n)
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
		if u := s.user(r); u == nil || !u.Admin {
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
		http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.Path), http.StatusSeeOther)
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
		http.Error(w, "An admin has hidden this text.", http.StatusForbidden)
		return
	}
	if r.Method == "GET" {
		if newest == p.Rev {
			http.Redirect(w, r, pageURL(p.Title)+"?edit", http.StatusFound)
			return
		} else if newest != rev { // go on from what others corrected
			http.Redirect(w, r, "/correct/"+s.version(newest).Key, http.StatusFound)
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
	Text     string   `json:"text"`
}

var dayRe = regexp.MustCompile(`^\d{4}-\d\d-\d\d$`)
var timeRe = regexp.MustCompile(`^\d{4}-\d\d-\d\d(T([01]\d|2[0-3]):[0-5]\d:[0-5]\d)?$`)

// clashes are texts that were corrected on the wiki at the same second as in the file being loaded.
// The rest of the file's corrections of such a text would cover the wiki's, so they stay out.
var clashes = map[string]bool{}

func reportClashes() {
	if len(clashes) == 0 {
		return
	}
	fmt.Printf("%d texts have other corrections on the wiki, so those in the file were left out. Export these texts and correct them again:\n", len(clashes))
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
		d.Title = cleanTitle(d.Title)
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
	d.Text = strings.ReplaceAll(d.Text, "\r\n", "\n")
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
	rows, err := tx.Query(`select r.id, r.text, r.asof from revisions r where `+sameText+` order by r.asof, r.id`, id, dayOf(d.To), d.Source, combines != "")
	if d.To == "" {
		rows, err = tx.Query(`select r.id, r.text, '' from revisions r where page=? and asof is null and source is ? and combines is ? order by r.id`, id, null(d.Source), null(combines))
	}
	if err != nil {
		return
	}
	last, taken := "", false
	timed := len(d.To) > 10
	for rows.Next() {
		var old int64
		var b []byte
		var asof string
		if err = rows.Scan(&old, &b, &asof); err != nil {
			rows.Close()
			return
		}
		// A correction may go back to an older text, so with a time only that or a later one is the same.
		if t, _ := unpack(b); t == d.Text && (!timed || asof >= d.To) {
			rows.Close()
			return false, false, nil
		}
		if d.To != "" && (!timed || asof < d.To) {
			fixes = old
		}
		last, taken = asof, taken || asof == d.To
	}
	rows.Close()
	if timed && fresh {
		if text := d.Title + ", " + d.To[:4] + ", " + d.Source; clashes[text] || taken {
			clashes[text] = true
			return false, false, nil
		}
	} else if last != "" && !timed {
		if d.To, err = nextSecond(last); err != nil {
			return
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
	s.r.QueryRow(`select id, time, coalesce(asof,''), coalesce(source,''), key, coalesce(combines,'') from revisions where id=?`, rev).Scan(&v.ID, &v.Time, &v.Asof, &v.Source, &v.Key, &combines)
	v.Combines = strings.Fields(combines)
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
	var t [2]string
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
		if hidden && (u == nil || !u.Admin) {
			http.Error(w, "An admin has hidden this version.", http.StatusForbidden)
			return
		}
		_, t[i] = split(text)
		v[i] = s.version(rev)
	}
	s.html(w, r, "diff", "Changes to "+p.Title, map[string]any{"P": p, "Old": v[0], "New": v[1], "Body": diffHTML(t[0], t[1])})
}

var tokenRe = regexp.MustCompile(`\s+|[^\s]+`)

func diffHTML(a, b string) template.HTML {
	para := func(s string) []string { return strings.Split(strings.TrimSpace(s), "\n") }
	var o strings.Builder
	var del []string
	flush := func(add []string) {
		if len(del)+len(add) == 0 {
			return
		}
		o.WriteString("<p>")
		edits(tokenRe.FindAllString(strings.Join(del, "\n"), -1), tokenRe.FindAllString(strings.Join(add, "\n"), -1), func(op byte, s []string) {
			t := strings.ReplaceAll(html.EscapeString(strings.Join(s, "")), "\n", "<br>")
			switch op {
			case '-':
				t = "<del>" + t + "</del>"
			case '+':
				t = "<ins>" + t + "</ins>"
			}
			o.WriteString(t)
		})
		o.WriteString("</p>")
		del = nil
	}
	edits(para(a), para(b), func(op byte, s []string) {
		switch op {
		case '-':
			flush(nil)
			del = s
		case '+':
			flush(s)
		default:
			flush(nil)
			for _, l := range s {
				if strings.TrimSpace(l) != "" {
					o.WriteString("<p class=dim>" + html.EscapeString(l) + "</p>")
				}
			}
		}
	})
	flush(nil)
	return template.HTML(o.String())
}
