//go:build !no_subwikis

package main

import (
	"bufio"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ---- Subwikis
//
// A subwiki is a group of pages under one name: Britannica/Wheat is the page Wheat of the subwiki
// Britannica. It exists when it has a charter, the page subwiki:Britannica. "kind: source" at the top
// of a charter says that its pages hold texts published elsewhere: every edit is a correction of the
// transcription and keeps the date of the text.
//
// Pages with the same title in different subwikis are about one topic. /w/Wheat leads to the topic
// when the wiki has no page Wheat outside the subwikis.

const subwikiSchema = `
create table if not exists topics(name integer not null, page integer not null, primary key(name, page)) without rowid;
create index if not exists topics_page on topics(page);`

func init() {
	mayCorrect = func(s *Server, u *User, title string) error {
		all, err := subwikis(s.r)
		if w, _ := within(all, title); w != nil && err == nil {
			err = w.refuses(u)
		}
		return err
	}
	funcs["skip"] = func(n int, t string) string { return t[min(n, len(t)):] }
	leads = subwikiLeads
	register(Module{Name: "subwikis", Schema: subwikiSchema,
		Index: indexTopic, Exist: topicsExist, Suggest: suggestTopics, Missing: showTopic, Data: subwikiData, View: subwikiView,
		Saved: func(tx *sql.Tx, p *Page, was int64) error {
			all, err := subwikis(tx)
			if err != nil {
				return err
			}
			u := &User{}
			tx.QueryRow(`select u.name, u.admin from users u join revisions r on r.author=u.name where r.id=?`, p.Rev).Scan(&u.Name, &u.Admin)
			if w, _ := within(all, p.Title); w != nil && w.Source {
				if was == 0 {
					return Refused("Pages of " + w.Name + " are only added in bulk, from a source.")
				}
				if err = w.refuses(u); err != nil {
					return err
				}
				return keepDate(tx, p.Rev, was)
			}
			if _, ok := charterOf(p.Title); ok && !u.Admin {
				return Refused("Only admins can change the charter of a subwiki.")
			}
			return nil
		},
		Renamed: func(tx *sql.Tx, p *Page, old string) error {
			all, err := subwikis(tx)
			if err != nil {
				return err
			}
			for _, t := range []string{old, p.Title} {
				if w, _ := within(all, t); w != nil && w.Source {
					return Refused("The pages of " + w.Name + " keep the titles of their source.")
				}
				if _, ok := charterOf(t); ok {
					return Refused("A charter can't be renamed, because its title names the subwiki.")
				}
			}
			return nil
		},
		Routes: func(s *Server, m *http.ServeMux) {
			m.HandleFunc("GET /subwikis", s.listSubwikis)
			m.HandleFunc("GET /subwikis/{name}", s.listSubwiki)
		},
		Usage: `  subwikis FILE ...   move or load versions into the subwikis that a .jsonl or .jsonl.gz file names; needs their charters
`,
		Commands: map[string]func(*Server, []string) error{"subwikis": sortFiles}})
}

type Subwiki struct {
	Name     string
	Source   bool
	Curators []string // who may correct its texts; everyone signed in if empty
	Rules    string   // the first paragraph of its charter
	Pages    int
}

// refuses says why someone can't correct a source text.
func (w Subwiki) refuses(u *User) error {
	if !w.Source || len(w.Curators) == 0 || u.Admin || slices.ContainsFunc(w.Curators, func(n string) bool { return strings.EqualFold(n, u.Name) }) {
		return nil
	}
	return Refused("Only its curators can correct the texts of " + w.Name + ". Say in a comment what is wrong.")
}

func (w Subwiki) Charter() string { return "subwiki:" + w.Name }

func charterOf(title string) (string, bool) {
	if len(title) > 8 && strings.EqualFold(title[:8], "subwiki:") {
		return strings.TrimSpace(title[8:]), true
	}
	return "", false
}

var kindRe = regexp.MustCompile(`(?m)^kind:\s*source\s*$`)
var curatorsRe = regexp.MustCompile(`(?m)^curators:[ \t]*(.+)$`)

type queryer interface {
	Query(string, ...any) (*sql.Rows, error)
}

func subwikis(q queryer) (l []Subwiki, err error) {
	rows, err := q.Query(`select p.title, r.text from names n join pages p on p.name=n.id join revisions r on r.id=p.rev where n.name>'subwiki:' and n.name<'subwiki;' and p.deleted=0 order by n.name`)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var t string
		var b []byte
		if err = rows.Scan(&t, &b); err != nil {
			return
		}
		text, err := unpack(b)
		if err != nil {
			return nil, err
		}
		head, body := split(text)
		name, _ := charterOf(t)
		w := Subwiki{Name: name, Source: kindRe.MatchString(head), Rules: lead(body)}
		if m := curatorsRe.FindStringSubmatch(head); m != nil {
			for _, n := range strings.Split(strings.Trim(strings.TrimSpace(m[1]), "[]"), ",") {
				if n = strings.Trim(n, ` "'`); n != "" {
					w.Curators = append(w.Curators, n)
				}
			}
		}
		l = append(l, w)
	}
	return l, rows.Err()
}

// within finds the subwiki of a page, and the page's title inside it.
func within(all []Subwiki, title string) (*Subwiki, string) {
	for i, w := range all {
		if n := len(w.Name); len(title) > n+1 && title[n] == '/' && strings.EqualFold(title[:n], w.Name) {
			return &all[i], title[n+1:]
		}
	}
	return nil, title
}

func indexTopic(tx *sql.Tx, page int64, title, _ string) error {
	if name, ok := charterOf(title); ok { // its pages may have been here before it
		f := fold(name) + "/"
		rows, err := tx.Query(`select p.id, p.title from names n join pages p on p.name=n.id where n.name>? and n.name<?`, f, f[:len(f)-1]+"0")
		if err != nil {
			return err
		}
		ids, titles := []int64{}, []string{}
		for rows.Next() {
			var id int64
			var t string
			rows.Scan(&id, &t)
			ids, titles = append(ids, id), append(titles, t[len(f):])
		}
		rows.Close()
		for i := range ids {
			if err = addTopic(tx, ids[i], titles[i]); err != nil {
				return err
			}
		}
		return nil
	}
	if _, err := tx.Exec(`delete from topics where page=?`, page); err != nil || !strings.Contains(title, "/") {
		return err
	}
	all, err := subwikis(tx)
	if err != nil {
		return err
	}
	if w, bare := within(all, title); w != nil {
		// Its links count for the pages of its own subwiki.
		if _, err = tx.Exec(`insert or ignore into links(name, page) select n.id, l.page from links l join names o on o.id=l.name join names n on n.name=?||o.name where l.page=?`, fold(w.Name)+"/", page); err != nil {
			return err
		}
		return addTopic(tx, page, bare)
	}
	return nil
}

func addTopic(tx *sql.Tx, page int64, bare string) error {
	n, err := nameID(tx, fold(bare))
	if err == nil {
		_, err = tx.Exec(`insert or ignore into topics values(?,?)`, n, page)
	}
	return err
}

// Topic is a title, folded, with its pages in the subwikis. Main says that there is one outside them too.
type Topic struct {
	Pages []string
	Main  bool
}

// topics finds those of the titles that subwikis have.
func (s *Store) topics(names []string) (map[string]*Topic, error) {
	out := map[string]*Topic{}
	for len(names) > 0 {
		n := min(len(names), 500)
		args := make([]any, n)
		for i, x := range names[:n] {
			args[i] = x
		}
		names = names[n:]
		rows, err := s.r.Query(`select n.name, p.title, exists(select 1 from pages q where q.name=n.id and q.deleted=0) from names n join topics t on t.name=n.id join pages p on p.id=t.page where p.deleted=0 and n.name in (?`+strings.Repeat(",?", n-1)+`) order by p.title`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var name, title string
			var main bool
			rows.Scan(&name, &title, &main)
			if out[name] == nil {
				out[name] = &Topic{Main: main}
			}
			out[name].Pages = append(out[name].Pages, title)
		}
		rows.Close()
	}
	return out, nil
}

func topicsExist(s *Store, names []string, have map[string]bool) error {
	t, err := s.topics(names)
	for n := range t {
		have[n] = true
	}
	return err
}

// subwikiLeads leads a link to the page of the same subwiki, then to a page outside all of them, then to
// the topic, or straight to its page where there is only one.
func subwikiLeads(s *Server, names []string, _ map[string]bool) (map[string]string, error) {
	to, err := s.topics(names)
	if err != nil || len(to) == 0 {
		return nil, err
	}
	all, err := subwikis(s.r)
	if err != nil {
		return nil, err
	}
	home, _ := within(all, s.page)
	out := map[string]string{}
	for n, x := range to {
		if len(x.Pages) == 1 && !x.Main {
			out[n] = x.Pages[0]
		}
		for _, t := range x.Pages {
			if w, _ := within(all, t); w != nil && home != nil && w.Name == home.Name {
				out[n] = t
			}
		}
	}
	return out, nil
}

func suggestTopics(s *Store, start string) (out []string, err error) {
	rows, err := s.r.Query(`select n.name, p.title from names n join topics t on t.name=n.id join pages p on p.id=t.page where n.name>=? and n.name<? and p.deleted=0
		and not exists(select 1 from pages q where q.name=n.id and q.deleted=0) order by n.name limit 40`, start, start+"\U0010FFFF")
	if err != nil {
		return
	}
	defer rows.Close()
	last := ""
	for rows.Next() {
		var n, t string
		rows.Scan(&n, &t)
		if n != last {
			out = append(out, t[max(0, len(t)-len(n)):])
		}
		last = n
	}
	return out, rows.Err()
}

// lead gives the first real paragraph of a text, without the lines that say where it comes from.
func lead(body string) string {
	for _, p := range strings.Split(body, "\n\n") {
		var keep []string
		for _, l := range strings.Split(strings.TrimSpace(p), "\n") {
			if l != "" && !strings.ContainsAny(l[:1], "#|>:!") && !(l[0] == '*' && strings.HasSuffix(l, "*")) && !strings.Contains(l, " Published 1") {
				keep = append(keep, l)
			}
		}
		if t := strings.Join(keep, "\n"); t != "" {
			if len(t) > 700 {
				if i := strings.LastIndex(t[:700], ". "); i > 100 {
					t = t[:i+1] + " …"
				}
			}
			return t
		}
	}
	return ""
}

type topicRow struct {
	Subwiki
	Title string
	Lead  template.HTML
	Years []string
}

// showTopic answers a title that only subwikis have, which is also what an address from before the subwikis looks like.
func showTopic(s *Server, w http.ResponseWriter, r *http.Request, title string) bool {
	q := r.URL.Query()
	if q.Has("edit") || r.Method != "GET" && r.Method != "HEAD" {
		return false
	}
	t, err := s.topics([]string{fold(title)})
	if err != nil || t[fold(title)] == nil {
		return false
	}
	l := t[fold(title)].Pages
	if key := q.Get("rev"); keyRe.MatchString(key) {
		http.Redirect(w, r, "/v/"+url.PathEscape(key), http.StatusFound)
		return true
	}
	if len(l) == 1 {
		to := pageURL(l[0])
		if r.URL.RawQuery != "" {
			to += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, to, http.StatusFound)
		return true
	}
	if q.Has("raw") {
		return false
	}
	all, err := subwikis(s.r)
	if err != nil {
		fail(w, err)
		return true
	}
	var rows []topicRow
	for _, t := range l {
		p, err := s.load(t)
		if err != nil {
			fail(w, err)
			return true
		}
		x := topicRow{Title: t}
		if in, bare := within(all, t); in != nil {
			x.Subwiki, title = *in, bare
		}
		_, body := split(p.Text)
		if x.Lead, err = s.on(t).render(lead(body)); err != nil {
			fail(w, err)
			return true
		}
		if x.Years, err = s.years(p.ID); err != nil {
			fail(w, err)
			return true
		}
		rows = append(rows, x)
	}
	s.html(w, r, "topic", title, map[string]any{"Topic": title, "Rows": rows})
	return true
}

func (s *Store) years(page int64) (l []string, err error) {
	rows, err := s.r.Query(`select distinct substr(asof,1,4) from revisions where page=? and asof is not null and hidden=0 order by 1`, page)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var y string
		rows.Scan(&y)
		l = append(l, y)
	}
	return l, rows.Err()
}

// subwikiData names the subwiki of a page and where else its topic has a page.
func subwikiData(s *Server, _ *http.Request, u *User, page string, d map[string]any) error {
	p, _ := d["P"].(*Page)
	if p == nil {
		return nil
	}
	all, err := subwikis(s.r)
	if err != nil {
		return err
	}
	in, bare := within(all, p.Title)
	if in != nil {
		d["Subwiki"], d["Keeps"] = in, in.Source
		d["Fixed"] = in.Source && (p.ID == 0 || u != nil && in.refuses(u) != nil)
		d["Title"] = bare + " · " + in.Name
	} else if name, ok := charterOf(p.Title); ok {
		d["Charter"] = name
	}
	if page == "view" {
		t, err := s.topics([]string{fold(bare)})
		if err != nil {
			return err
		}
		type also struct{ Name, Title string }
		var l []also
		if x := t[fold(bare)]; x != nil {
			for _, t := range x.Pages {
				if w, _ := within(all, t); w != nil && t != p.Title {
					l = append(l, also{w.Name, t})
				}
			}
		}
		d["AlsoIn"], d["Topic"] = l, bare
	}
	return nil
}

func subwikiView(s *Server, w http.ResponseWriter, r *http.Request, p *Page, _ int64) bool {
	if !r.URL.Query().Has("edit") {
		return false
	}
	if u := s.user(r); u != nil {
		if err := mayCorrect(s, u, p.Title); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return true
		}
	}
	return false
}

func (s *Server) listSubwikis(w http.ResponseWriter, r *http.Request) {
	l, err := subwikis(s.r)
	type row struct {
		Subwiki
		About template.HTML
	}
	var rows []row
	for _, x := range l {
		f := fold(x.Name)
		if err == nil {
			err = s.r.QueryRow(`select count(*) from names n join pages p on p.name=n.id where n.name>? and n.name<? and p.deleted=0`, f+"/", f+"0").Scan(&x.Pages)
		}
		h, e := s.on(x.Charter()).render(x.Rules)
		err = errors.Join(err, e)
		rows = append(rows, row{x, h})
	}
	if err != nil {
		fail(w, err)
		return
	}
	s.html(w, r, "subwikis", "Subwikis", map[string]any{"Rows": rows})
}

func (s *Server) listSubwiki(w http.ResponseWriter, r *http.Request) {
	after, f := r.URL.Query().Get("after"), fold(r.PathValue("name"))
	const n = 300
	rows, err := s.r.Query(`select p.title, n.name from names n join pages p on p.name=n.id where n.name>? and n.name<? and p.deleted=0 order by n.name limit ?`, max(f+"/", after), f+"0", n)
	if err != nil {
		fail(w, err)
		return
	}
	defer rows.Close()
	var l []string
	next := ""
	for rows.Next() {
		var t string
		rows.Scan(&t, &next)
		l = append(l, t)
	}
	if len(l) < n {
		next = ""
	}
	s.html(w, r, "subwiki", "Pages of "+cleanTitle(r.PathValue("name")), map[string]any{"L": l, "Next": next, "Skip": len(f) + 1})
}

// ---- Moving versions into subwikis

type sorted struct {
	Dated
	Subwiki string `json:"subwiki"`
}

func slugOf(s string) string { return strings.ReplaceAll(fold(s), " ", "-") }

func sortFiles(s *Server, files []string) error {
	if len(files) == 0 {
		return errors.New("name at least one file")
	}
	charters, err := subwikis(s.r)
	if err != nil {
		return err
	}
	names := map[string]*Subwiki{}
	for i, c := range charters {
		names[slugOf(c.Name)] = &charters[i]
	}
	pages, order := map[string][]sorted{}, []string{}
	for _, name := range files {
		f, err := os.Open(name)
		if err != nil {
			return err
		}
		var in io.Reader = bufio.NewReaderSize(f, 1<<20)
		if strings.HasSuffix(name, ".gz") {
			if in, err = gzip.NewReader(in); err != nil {
				return err
			}
		}
		for dec, n := json.NewDecoder(in), 1; ; n++ {
			var d sorted
			if err := dec.Decode(&d); err == io.EOF {
				break
			} else if err != nil {
				return fmt.Errorf("%s, entry %d: %w", name, n, err)
			}
			if names[slugOf(d.Subwiki)] == nil {
				return fmt.Errorf("%s, entry %d: there is no charter for the subwiki %q", name, n, d.Subwiki)
			}
			d.Title = cleanTitle(d.Title)
			if pages[d.Title] == nil {
				order = append(order, d.Title)
			}
			pages[d.Title] = append(pages[d.Title], d)
		}
		f.Close()
	}
	var moved, added int
	for i := 0; i < len(order); i += 1000 {
		tx, err := s.w.Begin()
		if err != nil {
			return err
		}
		for _, t := range order[i:min(i+1000, len(order))] {
			m, a, err := sortPage(tx, names, t, pages[t])
			if err != nil {
				tx.Rollback()
				return fmt.Errorf("%s: %w", t, err)
			}
			moved, added = moved+m, added+a
		}
		if err = tx.Commit(); err != nil {
			return err
		}
	}
	fmt.Printf("%d titles: %d versions moved, %d added\n", len(order), moved, added)
	reportClashes()
	return nil
}

// sortPage gives the versions of the page title to the subwikis. The page itself, with its comments,
// goes to the first of them. Versions that no line names, such as later edits, stay at the old title.
func sortPage(tx *sql.Tx, names map[string]*Subwiki, title string, l []sorted) (moved, added int, err error) {
	var old int64
	if err = tx.QueryRow(`select id from pages where title=?`, title).Scan(&old); err != nil && err != sql.ErrNoRows {
		return
	}
	err = nil
	at := map[string]int64{} // subwiki: page
	touched, changed := map[int64]string{}, false
	place := func(sub string) (id int64, err error) {
		if id = at[sub]; id != 0 {
			return
		}
		to := sub + "/" + title
		if !validTitle(to) {
			return 0, ErrTitle
		}
		err = tx.QueryRow(`select id from pages where title=?`, to).Scan(&id)
		if err == sql.ErrNoRows {
			var name int64
			if name, err = nameID(tx, fold(to)); err != nil {
				return
			}
			if old != 0 && len(at) == 0 {
				id, changed = old, true
				_, err = tx.Exec(`update pages set title=?, name=? where id=?`, to, name, id)
				if err == nil {
					for _, m := range modules {
						if m.Renamed != nil && m.Name != "subwikis" && err == nil {
							err = m.Renamed(tx, &Page{ID: id, Title: to}, title)
						}
					}
				}
			} else {
				var r sql.Result
				if r, err = tx.Exec(`insert into pages(title,name,rev) values(?,?,0)`, to, name); err == nil {
					id, err = r.LastInsertId()
				}
			}
		}
		if err == nil {
			at[sub], touched[id] = id, to
		}
		return
	}
	var fresh []sorted
	for _, d := range l {
		d.Subwiki = names[slugOf(d.Subwiki)].Name
		var rev, page int64
		if d.ID != "" {
			if err = tx.QueryRow(`select id, page from revisions where key=?`, d.ID).Scan(&rev, &page); err != nil && err != sql.ErrNoRows {
				return
			}
		}
		err = nil
		if rev == 0 {
			fresh = append(fresh, d)
			continue
		}
		to, e := place(d.Subwiki)
		if e != nil {
			return 0, 0, e
		}
		if to != page {
			if _, err = tx.Exec(`update revisions set page=? where id=?`, to, rev); err != nil {
				return
			}
			changed = true
			moved++
		}
	}
	if id := old; changed && touched[id] != "" { // what nobody named goes back to the old title
		keys := make([]any, 0, len(l)+1)
		keys = append(keys, id)
		for _, d := range l {
			keys = append(keys, d.ID)
		}
		var n int
		where := ` where page=? and key not in (?` + strings.Repeat(",?", len(l)-1) + `)`
		if err = tx.QueryRow(`select count(*) from revisions`+where, keys...).Scan(&n); err != nil {
			return
		}
		if n > 0 {
			name, e := nameID(tx, fold(title))
			if e != nil {
				return 0, 0, e
			}
			r, e := tx.Exec(`insert into pages(title,name,rev) values(?,?,0)`, title, name)
			if e != nil {
				return 0, 0, e
			}
			stay, _ := r.LastInsertId()
			if _, err = tx.Exec(`update revisions set page=`+strconv.FormatInt(stay, 10)+where, keys...); err != nil {
				return
			}
			touched[stay] = title
		}
	}
	for id, t := range touched {
		if !changed {
			break
		}
		if err = refresh(tx, id, t); err != nil {
			return
		}
	}
	for _, d := range fresh {
		d.Title = d.Subwiki + "/" + d.Title
		n, _, e := addDated(tx, d.Dated)
		if e != nil {
			return 0, 0, e
		}
		if n {
			added++
		}
	}
	return
}

// refresh makes the first version in the page's order the current one, after versions came or went.
func refresh(tx *sql.Tx, id int64, title string) error {
	var rev int64
	var b []byte
	if err := tx.QueryRow(`select r.id, r.text from revisions r where page=? and hidden=0 order by `+newest+` limit 1`, id).Scan(&rev, &b); err != nil {
		return err
	}
	text, err := unpack(b)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`update pages set rev=? where id=?`, rev, id); err != nil {
		return err
	}
	if err = unindex(tx, id); err != nil {
		return err
	}
	if err = index(tx, id, title, text); err != nil {
		return err
	}
	for _, m := range modules {
		if m.Under != nil {
			if err = m.Under(tx, id); err != nil {
				return err
			}
		}
	}
	return nil
}
