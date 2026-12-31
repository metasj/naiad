//go:build !no_reports

package main

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ---- Reports of errors
//
// A reader says what is wrong on a page, without an account. A report belongs to the version it was
// made on. Nothing about the reader is kept. Scripts read the open reports, look closer and close them.

const reportSchema = `
create table if not exists reports(id integer primary key, rev integer not null, time integer not null, kind text not null,
  heading text not null, words text not null, link text not null, note text not null,
  state text not null default 'open', fixed integer not null default 0, closed_by text not null default '', hidden integer not null default 0);
create index if not exists reports_open on reports(id) where state='open' and hidden=0;`

// Kind is one kind of error: its name in files, and what a reader sees.
type Kind struct{ Name, Label string }

var reportKinds = []Kind{{"link-broken", "A link does not open"}, {"link-wrong-page", "A link opens the wrong page"}, {"misread", "A word is misread"},
	{"missing", "Text is missing or cut off"}, {"misplaced", "Text is out of place"}, {"other", "Something else"}}

const maxReports = 5000 // open ones; then somebody has to look at them first

type Report struct {
	ID      int64  `json:"id"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version,omitempty"`
	Heading string `json:"heading,omitempty"`
	Words   string `json:"words,omitempty"`
	Link    string `json:"link,omitempty"`
	Site    string `json:"site,omitempty"`
	Kind    string `json:"kind,omitempty"`
	Note    string `json:"note,omitempty"`
	Time    string `json:"time,omitempty"`
	State   string `json:"state"`
	Fixed   string `json:"fixed,omitempty"`

	Label, Edit string `json:"-"`
	Unix        int64  `json:"-"`
}

func init() {
	register(Module{Name: "reports",
		Sends:  map[string]Sent{"/s/report/": Shown, "/s/reports": Checked},
		Pages:  []SpecialPage{{"tasks", 4, "reports", "Reported errors", ""}},
		Schema: reportSchema, Data: reportData,
		Wrote: func(s *Server, r *http.Request, u *User, p *Page) error {
			id, _ := strconv.ParseInt(r.FormValue("report"), 10, 64)
			if id == 0 {
				return nil
			}
			_, err := s.w.Exec(`update reports set state='corrected', fixed=?1, closed_by=?2 where id=?3 and state='open'
				and exists(select 1 from revisions a join revisions b on a.page=b.page where a.id=?1 and b.id=reports.rev)`, p.Rev, u.Name, id)
			return err
		},
		Routes: func(s *Server, m *http.ServeMux) {
			m.HandleFunc("GET /s/report/{title...}", s.askReport)
			m.HandleFunc("POST /s/report/{title...}", s.addReport)
			m.HandleFunc("GET /s/reports", s.listReports)
			m.HandleFunc("POST /s/reports", s.changeReport)
		},
		Usage: `  reports [FILE]       write the open error reports to a .jsonl file; without a file, only count them
  close-reports FILE   close the reports that a .jsonl file names: id, state, fixed
`,
		Commands: map[string]func(*Server, []string) error{"reports": writeReports, "close-reports": closeReports}})
}

func reportData(s *Server, r *http.Request, _ *User, page string, d map[string]any) error {
	p, _ := d["P"].(*Page)
	if p == nil || p.ID == 0 {
		return nil
	}
	if id := r.URL.Query().Get("report"); page == "edit" && id != "" {
		if l, err := s.reports(`e.id=? and r.page=?`, id, p.ID); err == nil && len(l) == 1 && l[0].State == "open" {
			d["Report"] = l[0]
		}
	} else if page == "view" {
		var n int
		err := s.r.QueryRow(`select count(*) from reports e join revisions r on r.id=e.rev where e.state='open' and e.hidden=0 and r.page=?`, p.ID).Scan(&n)
		d["Reports"] = n
		return err
	}
	return nil
}

// versionID gives the lasting id of a version, or its number in a wiki that has none.
func (s *Store) versionID(rev int64) string {
	var key sql.NullString
	if rev == 0 {
		return ""
	} else if s.r.QueryRow(`select key from revisions where id=?`, rev).Scan(&key) != nil || !key.Valid {
		return strconv.FormatInt(rev, 10)
	}
	return key.String
}

func (s *Store) reports(where string, args ...any) (l []Report, err error) {
	rows, err := s.r.Query(`select e.id, p.title, p.rev, e.rev, e.heading, e.words, e.link, e.kind, e.note, e.time, e.state, e.fixed
		from reports e join revisions r on r.id=e.rev join pages p on p.id=r.page where p.deleted=0 and e.hidden=0 and `+where, args...)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var x Report
		var cur, rev, fixed int64
		if err = rows.Scan(&x.ID, &x.Title, &cur, &rev, &x.Heading, &x.Words, &x.Link, &x.Kind, &x.Note, &x.Unix, &x.State, &fixed); err != nil {
			return
		}
		x.Version, x.Fixed, x.Time = s.versionID(rev), s.versionID(fixed), time.Unix(x.Unix, 0).UTC().Format(time.RFC3339)
		if u, err := url.Parse(x.Link); err == nil {
			x.Site = u.Host
		}
		for _, k := range reportKinds {
			if k.Name == x.Kind {
				x.Label = k.Label
			}
		}
		x.Edit = pageURL(x.Title) + "?edit&report=" + strconv.FormatInt(x.ID, 10)
		if rev != cur && x.Version[0] == 'r' { // an older text of a page with dated history
			x.Edit = "/s/correct/" + x.Version + "?report=" + strconv.FormatInt(x.ID, 10)
		}
		l = append(l, x)
	}
	return l, rows.Err()
}

var webLink = regexp.MustCompile(`\]\((https?://[^\s)]+)\)`)

// askReport shows the form: /s/report/TITLE?rev=VERSION. The page's script adds the selected words and the heading above them.
func (s *Server) askReport(w http.ResponseWriter, r *http.Request) {
	p, err := s.find(r.PathValue("title"))
	if err != nil || p.Deleted {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	rev, err := pick(s, p, q)
	text, hidden, e := s.text(rev)
	if err != nil || e != nil || hidden {
		http.NotFound(w, r)
		return
	}
	var links []string
	for _, m := range webLink.FindAllStringSubmatch(text, -1) {
		if !slices.Contains(links, m[1]) && len(links) < 100 {
			links = append(links, m[1])
		}
	}
	if l := q.Get("link"); l != "" && !slices.Contains(links, l) {
		links = append(links, l)
	}
	s.html(w, r, "report", "Report an error on "+p.Title, map[string]any{"For": p.Title, "Rev": rev, "Links": links, "Link": q.Get("link"),
		"Words": clipTo(q.Get("words"), 300), "Under": clipTo(q.Get("heading"), 200), "Kinds": reportKinds})
}

func clipTo(s string, n int) string {
	r := []rune(strings.Join(strings.Fields(strings.ToValidUTF8(s, "\uFFFD")), " "))
	return string(r[:min(n, len(r))])
}

func (s *Server) addReport(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 50<<10)
	if r.ParseForm() != nil {
		http.Error(w, "The report is too long.", http.StatusRequestEntityTooLarge)
		return
	}
	f := func(k string, n int) string { return clipTo(r.PostFormValue(k), n) }
	p, err := s.find(r.PathValue("title"))
	if err != nil || p.Deleted {
		http.NotFound(w, r)
		return
	}
	rev, _ := strconv.ParseInt(f("rev", 20), 10, 64)
	if s.r.QueryRow(`select id from revisions where id=? and page=? and hidden=0`, rev, p.ID).Scan(&rev) != nil {
		rev = p.Rev
	}
	kind, words, link, note := f("kind", 20), f("words", 300), f("link", 500), f("note", 1000)
	if !slices.ContainsFunc(reportKinds, func(k Kind) bool { return k.Name == kind }) || words+link+note == "" {
		http.Error(w, "Say what kind of error it is, and add the words, the link or a note, so that it can be found.", http.StatusBadRequest)
		return
	}
	if u, err := url.Parse(link); link != "" && (err != nil || u.Scheme != "http" && u.Scheme != "https") {
		link = ""
	}
	if s.user(r) == nil && tries("report "+from(r), 1) > 20 {
		http.Error(w, "Thank you. That was many reports in a short time, so please go on in 15 minutes.", http.StatusTooManyRequests)
		return
	}
	var open int
	s.r.QueryRow(`select count(*) from reports where state='open' and hidden=0`).Scan(&open)
	if open >= maxReports {
		http.Error(w, "Too many reports are waiting. Please try again later.", http.StatusServiceUnavailable)
		return
	}
	// The same report twice counts once.
	if _, err = s.w.Exec(`insert into reports(rev,time,kind,heading,words,link,note) select ?1,?2,?3,?4,?5,?6,?7
		where not exists(select 1 from reports where state='open' and hidden=0 and rev=?1 and kind=?3 and words=?5 and link=?6 and note=?7)`, rev, time.Now().Unix(), kind, f("heading", 200), words, link, note); err != nil {
		fail(w, err)
		return
	}
	s.html(w, r, "report", "Report an error on "+p.Title, map[string]any{"For": p.Title, "Thanks": true})
}

// listReports shows the open reports to everyone, or gives them as lines of JSON: /s/reports?json&after=ID.
func (s *Server) listReports(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	after, _ := strconv.ParseInt(q.Get("after"), 10, 64)
	if q.Has("json") {
		w.Header().Set("Content-Type", "application/x-ndjson")
		if _, err := s.openReports(w, after, 1000); err != nil {
			fail(w, err)
		}
		return
	}
	const n = 100
	where, args := `e.state='open' and e.id>?`, []any{after}
	if t := q.Get("page"); t != "" {
		where, args = where+` and p.title=?`, append(args, cleanTitle(t))
	}
	l, err := someRows(r, after, n, func() (m int64) {
		s.r.QueryRow(`select coalesce(max(id),0) from reports where state='open'`).Scan(&m)
		return
	}, func(after int64, n int) ([]Report, error) {
		args[0] = after
		return s.reports(where+` order by e.id limit `+strconv.Itoa(n), args...)
	})
	if err != nil {
		fail(w, err)
		return
	}
	d := map[string]any{"L": l, "For": q.Get("page")}
	if len(l) == n {
		d["Next"] = l[n-1].ID
	}
	if after == 0 && q.Get("page") == "" { // many reports on one site mean that all its links need a look
		if d["Sites"], err = s.reportedSites(); err != nil {
			fail(w, err)
			return
		}
	}
	s.html(w, r, "reports", "Reported errors", d)
}

type siteCount struct {
	Site string
	N    int
}

func (s *Store) reportedSites() (l []siteCount, err error) {
	rows, err := s.r.Query(`select link from reports where state='open' and hidden=0 and link<>'' and kind like 'link-%'`)
	if err != nil {
		return
	}
	defer rows.Close()
	n := map[string]int{}
	for rows.Next() {
		var x string
		rows.Scan(&x)
		if u, err := url.Parse(x); err == nil {
			n[u.Host]++
		}
	}
	for k, v := range n {
		l = append(l, siteCount{k, v})
	}
	slices.SortFunc(l, func(a, b siteCount) int { return b.N - a.N })
	return l[:min(len(l), 10)], rows.Err()
}

// changeReport closes a report without a correction, or hides it.
func (s *Server) changeReport(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == nil {
		http.Error(w, "Sign in first.", http.StatusUnauthorized)
		return
	}
	set := `state='not-an-error'`
	if r.PostFormValue("do") == "hide" {
		if set = `hidden=1`; !u.Moderator {
			http.Error(w, "Only moderators can do this.", http.StatusForbidden)
			return
		}
	}
	if _, err := s.w.Exec(`update reports set `+set+`, closed_by=? where id=? and state='open'`, u.Name, r.PostFormValue("id")); err != nil {
		fail(w, err)
		return
	}
	backTo(w, r, "/s/reports")
}

func (s *Store) openReports(w io.Writer, after int64, limit int) (int, error) {
	l, err := s.reports(`e.state='open' and e.id>? order by e.id limit ?`, after, limit)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for _, x := range l {
		err = errors.Join(err, enc.Encode(x))
	}
	return len(l), err
}

func writeReports(s *Server, args []string) error {
	var out io.Writer = io.Discard
	if len(args) > 0 {
		f, err := os.Create(args[0])
		if err != nil {
			return err
		}
		defer f.Close()
		out = f
	}
	n, err := s.openReports(out, 0, maxReports)
	fmt.Println(n, "open reports")
	return err
}

func closeReports(s *Server, args []string) error {
	if len(args) != 1 {
		return errors.New("name one file")
	}
	f, err := os.Open(args[0])
	if err != nil {
		return err
	}
	defer f.Close()
	n := int64(0)
	for dec, i := json.NewDecoder(bufio.NewReader(f)), 1; ; i++ {
		var x Report
		if err = dec.Decode(&x); err == io.EOF {
			break
		} else if err != nil {
			return fmt.Errorf("entry %d: %w", i, err)
		}
		var rev int64
		switch x.State {
		case "open":
			continue
		case "not-an-error":
		case "corrected":
			column := "id"
			if strings.HasPrefix(x.Fixed, "r") {
				column = "key"
			}
			if err = s.r.QueryRow(`select id from revisions where `+column+`=?`, x.Fixed).Scan(&rev); err != nil {
				return fmt.Errorf("entry %d: the wiki has no version %q; load the corrections first", i, x.Fixed)
			}
		default:
			return fmt.Errorf("entry %d: state must be corrected or not-an-error", i)
		}
		r, err := s.w.Exec(`update reports set state=?, fixed=?, closed_by='import' where id=? and state='open'`, x.State, rev, x.ID)
		if err != nil {
			return err
		}
		k, _ := r.RowsAffected()
		n += k
	}
	fmt.Println(n, "reports closed")
	return nil
}
