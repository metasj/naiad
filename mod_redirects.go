//go:build !no_redirects

package main

import (
	"bufio"
	"compress/gzip"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ---- Redirects
//
// An authority file: many titles that lead to the title that has the article. A row takes some 30 bytes
// beside the name itself, where a redirect page takes a page, a version and a search entry.
//
// target is a name, not a page, so one row leads to the topic in every subwiki, and to pages that
// come later. broader is 1 where the target treats more than the title says, in a section or as a whole:
// "Cask staves" to "Cask". Otherwise the two are names of one thing. A page always wins over a row with its title. Rows lead straight to a page, never to
// another row; follow goes on for a few steps in case a page was deleted meanwhile.

const redirectSchema = `
create table if not exists redirects(name integer primary key, target integer not null, section text not null default '',
  title text not null default '', broader integer not null default 0, file integer not null);
create index if not exists redirects_target on redirects(target);
create table if not exists redirect_files(id integer primary key autoincrement, name text not null, time integer not null);`

const redirectSteps = 5

func init() {
	register(Module{Name: "redirects", Schema: redirectSchema, Exist: redirectsExist, Follow: followRedirects, Missing: openRedirect,
		Suggest: suggestRedirects, Data: redirectData,
		Index: func(tx *sql.Tx, page int64, title, text string) error {
			if !strings.Contains(text, "redirect") {
				return nil
			}
			to, section := redirectOf(text)
			if to == "" || fold(to) == fold(title) {
				return nil
			}
			return repoint(tx, fold(title), fold(to), section, section != "")
		},
		Usage: `  redirects load FILE ...   take in lists of "title TAB target TAB section TAB broader"; the last two may be left out
                            loading a file again replaces what it brought
  redirects drop NAME       take out what the file NAME brought
  redirects export          write all redirects in the same form
  redirects                 count them by file
`,
		Commands: map[string]func(*Server, []string) error{"redirects": redirectCommand}})
}

type redirect struct {
	To, Title, Section string // the name it leads to, that page's title ("" for a topic) and a heading
	Broader            bool
}

// redirects finds those of the names that lead to something with a page, and that have no page themselves.
func (s *Store) redirects(names []string) (map[string]redirect, error) {
	out, at := map[string]redirect{}, map[string]redirect{} // at: how far each name has come
	for step := range redirectSteps {
		rows, err := s.redirectRows(names)
		if err != nil || len(rows) == 0 {
			return out, err
		}
		ask := make([]string, 0, 2*len(rows))
		for n, r := range rows {
			ask = append(ask, n, r.To)
			if step == 0 {
				at[n] = redirect{To: n}
			}
		}
		real, err := s.exist(ask, "redirects")
		if err != nil {
			return nil, err
		}
		names = nil
		for first, x := range at {
			r, ok := rows[x.To]
			if !ok || real[x.To] {
				delete(at, first)
				continue
			}
			if x.Section != "" {
				r.Section = x.Section
			}
			if real[r.To] {
				out[first] = r
				delete(at, first)
			} else {
				at[first] = r
				names = append(names, r.To)
			}
		}
	}
	return out, nil
}

// redirectRows reads the rows of the names as they are.
func (s *Store) redirectRows(names []string) (map[string]redirect, error) {
	out := map[string]redirect{}
	for len(names) > 0 {
		n := min(len(names), 512)
		in, args := listed(names[:n])
		names = names[n:]
		rows, err := s.r.Query(`select n.name, t.name, r.section, r.broader, coalesce((select title from pages p where p.name=r.target and p.deleted=0 limit 1),'')
			from names n join redirects r on r.name=n.id join names t on t.id=r.target where n.name in (`+in+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var n string
			var r redirect
			if err = rows.Scan(&n, &r.To, &r.Section, &r.Broader, &r.Title); err != nil {
				rows.Close()
				return nil, err
			}
			out[n] = r
		}
		if err = errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func redirectsExist(s *Store, names []string, have map[string]bool) error {
	var ask []string
	for _, n := range names {
		if !have[n] {
			ask = append(ask, n)
		}
	}
	l, err := s.redirects(ask)
	for n := range l {
		have[n] = true
	}
	return err
}

// followRedirects makes links go straight to the page, or to the one that leads gives for its title.
func followRedirects(s *Server, names []string, exist map[string]bool, to map[string]string) error {
	l, err := s.redirects(names)
	if err != nil || len(l) == 0 {
		return err
	}
	var ask []string
	for _, r := range l {
		ask = append(ask, r.To)
	}
	_, deeper, err := leads(s, ask)
	if err != nil {
		return err
	}
	for n, r := range l {
		t := deeper[r.To]
		if t == "" {
			t = r.Title
		}
		if t == "" {
			t = r.To
		}
		if r.Section != "" {
			t += "#" + r.Section
		}
		exist[n], to[n] = true, t
	}
	return nil
}

// openRedirect answers the address of a title that is only in the list. With ?edit it can become a page.
func openRedirect(s *Server, w http.ResponseWriter, r *http.Request, title string) bool {
	q, n := r.URL.Query(), fold(title)
	if q.Has("edit") || r.Method != "GET" && r.Method != "HEAD" {
		return false
	}
	to := map[string]string{}
	if err := followRedirects(s.on(title), []string{n}, map[string]bool{}, to); err != nil || to[n] == "" {
		return false
	}
	page, section, _ := strings.Cut(to[n], "#")
	u := pageURL(page) + "?redirect"
	if r.URL.RawQuery != "" {
		u += "&" + r.URL.RawQuery
	}
	if section != "" {
		u += "#" + slug(section)
	}
	http.Redirect(w, r, u, http.StatusFound)
	return true
}

func suggestRedirects(s *Store, start string) (out []string, err error) {
	// The names between are those of pages and of missing pages: a rare beginning ends the search early.
	rows, err := s.r.Query(`select n.name, r.title from (select id, name from names where name>=? and name<? order by name limit 5000) n
		join redirects r on r.name=n.id order by n.name limit 24`, start, start+"\U0010FFFF")
	if err != nil {
		return
	}
	defer rows.Close()
	var names []string
	show := map[string]string{}
	for rows.Next() {
		var n, t string
		rows.Scan(&n, &t)
		names, show[n] = append(names, n), shownTitle(n, t)
	}
	if err = rows.Err(); err != nil {
		return
	}
	rows.Close()
	l, err := s.redirects(names)
	for _, n := range names {
		if _, ok := l[n]; ok {
			out = append(out, show[n])
		}
	}
	return
}

// A title is kept only where it is not just the name with a capital.
func keptTitle(title string) string {
	if shownTitle(fold(title), "") == title {
		return ""
	}
	return title
}

func shownTitle(name, kept string) string {
	if kept != "" {
		return kept
	}
	r, n := utf8.DecodeRuneInString(name)
	return string(unicode.ToUpper(r)) + name[n:]
}

const mostNames = 30 // other titles named at the foot of a page

// redirectData gives a page the titles that lead to it.
func redirectData(s *Server, _ *http.Request, _ *User, _ string, d map[string]any) error {
	p, _ := d["P"].(*Page)
	if p == nil || p.ID == 0 || d["Back"] == nil {
		return nil
	}
	names := []string{fold(p.Title)}
	if _, bare, ok := strings.Cut(names[0], "/"); ok { // the page may be its subwiki's answer to a topic
		if _, to, err := leads(s.on(p.Title), []string{bare}); err == nil && to[bare] == p.Title {
			names = append(names, bare)
		}
	}
	type row struct {
		Title, Section string
		Broader        bool
	}
	var l []row
	for _, n := range names {
		rows, err := s.r.Query(`select n.name, r.title, r.section, r.broader from redirects r join names n on n.id=r.name
			where r.target=(select id from names where name=?) and not exists(select 1 from pages p where p.name=r.name and p.deleted=0) order by r.broader limit ?`, n, mostNames+1)
		if err != nil {
			return err
		}
		for rows.Next() {
			var n, t string
			var x row
			rows.Scan(&n, &t, &x.Section, &x.Broader)
			x.Title = shownTitle(n, t)
			l = append(l, x)
		}
		if err = errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
	}
	slices.SortFunc(l, func(a, b row) int {
		if a.Broader != b.Broader {
			return map[bool]int{false: -1, true: 1}[a.Broader]
		}
		return strings.Compare(a.Title, b.Title)
	})
	d["MoreNames"] = len(l) > mostNames
	l = l[:min(len(l), mostNames)]
	broader := slices.IndexFunc(l, func(x row) bool { return x.Broader })
	if broader < 0 {
		broader = len(l)
	}
	d["Names"], d["Parts"] = l[:broader], l[broader:]
	return nil
}

// repoint moves what leads to one name on to another, so that no row leads to a redirect.
func repoint(tx *sql.Tx, from, to, section string, broader bool) error {
	var a int64
	if err := tx.QueryRow(`select n.id from names n where name=? and exists(select 1 from redirects where target=n.id)`, from).Scan(&a); err == sql.ErrNoRows {
		return nil
	} else if err != nil {
		return err
	}
	b, err := nameID(tx, to)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`delete from redirects where name=? and target=?`, b, a); err != nil {
		return err
	}
	_, err = tx.Exec(`update redirects set target=?, section=case when section='' then ? else section end, broader=max(broader,?) where target=?`, b, section, broader, a)
	return err
}

// ---- The lists

func redirectCommand(s *Server, args []string) error {
	switch {
	case len(args) == 0:
		rows, err := s.r.Query(`select f.name, count(r.name) from redirect_files f left join redirects r on r.file=f.id group by f.id order by f.id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var f string
			var n int
			rows.Scan(&f, &n)
			fmt.Printf("%9d  %s\n", n, f)
		}
		return rows.Err()
	case args[0] == "export" && len(args) == 1:
		return s.exportRedirects(os.Stdout)
	case args[0] == "drop" && len(args) == 2:
		old, err := s.redirectFiles(args[1], 0)
		if err == nil && len(old) == 0 {
			err = fmt.Errorf("no file named %q has been loaded", args[1])
		}
		if err != nil {
			return err
		}
		n, err := s.dropRedirects(old)
		fmt.Println(n, "redirects taken out")
		return err
	case args[0] == "load" && len(args) > 1:
		for _, f := range args[1:] {
			if err := s.loadRedirects(f, os.Stdout); err != nil {
				return err
			}
		}
		return nil
	}
	return errors.New("use: redirects [load FILE ... | drop NAME | export]")
}

// redirectFiles gives the numbers of the loads of a file. One that was cut off leaves an extra one.
func (s *Store) redirectFiles(name string, but int64) (ids []int64, err error) {
	rows, err := s.w.Query(`select id from redirect_files where name=? and id<>?`, name, but)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// inFiles is "in (...)" for a few numbers of files.
func inFiles(ids []int64) string {
	return "(" + strings.Trim(strings.ReplaceAll(fmt.Sprint(ids), " ", ","), "[]") + ")"
}

// dropRedirects works in small steps, so that editors can save in between.
func (s *Store) dropRedirects(files []int64) (n int64, err error) {
	if len(files) == 0 {
		return
	}
	var last, top int64
	if err = s.w.QueryRow(`select coalesce(max(name),0) from redirects`).Scan(&top); err != nil {
		return
	}
	for ; last < top; last += redirectStep {
		r, err := s.w.Exec(`delete from redirects where name>? and name<=? and file in `+inFiles(files), last, last+redirectStep)
		if err != nil {
			return n, err
		}
		k, _ := r.RowsAffected()
		n += k
		s.settle()
	}
	_, err = s.w.Exec(`delete from redirect_files where id in ` + inFiles(files))
	return
}

// settle moves what was written into the wiki file. Without it, edits that wait for each step of a load keep
// SQLite from starting its log again, and the log grows to several GB.
func (s *Store) settle() { s.w.Exec(`pragma wal_checkpoint(truncate)`) }

const redirectStep = 20000 // rows changed at once

func (s *Store) exportRedirects(w io.Writer) error {
	b := bufio.NewWriter(w)
	rows, err := s.r.Query(`select n.name, r.title, coalesce((select title from pages p where p.name=r.target limit 1),t.name), r.section, r.broader
		from redirects r join names n on n.id=r.name join names t on t.id=r.target`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var n, t, to, section string
		var broader bool
		if err = rows.Scan(&n, &t, &to, &section, &broader); err != nil {
			return err
		}
		fmt.Fprint(b, shownTitle(n, t), "\t", to)
		if broader || section != "" {
			fmt.Fprint(b, "\t", section)
		}
		if broader && section == "" { // a section says it already
			fmt.Fprint(b, "\tbroader")
		}
		fmt.Fprintln(b)
	}
	return errors.Join(rows.Err(), b.Flush())
}

// counted tells how much of a file has been read.
type counted struct {
	io.Reader
	n int64
}

func (c *counted) Read(b []byte) (int, error) {
	n, err := c.Reader.Read(b)
	c.n += int64(n)
	return n, err
}

// loadRedirects takes in a list. First come all rows, as they stand; then each is checked and, where it
// leads to another redirect, made to lead to the end. The wiki can be read and edited meanwhile: a row
// that leads nowhere yet does nothing. Lines that can't be used go to FILE.refused, with the reason.
func (s *Store) loadRedirects(path string, say io.Writer) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	read := &counted{Reader: f}
	var in io.Reader = read
	if strings.HasSuffix(path, ".gz") {
		if in, err = gzip.NewReader(read); err != nil {
			return err
		}
	}
	name := strings.TrimSuffix(filepath.Base(path), ".gz")
	out, err := os.Create(path + ".refused")
	if err != nil {
		return err
	}
	defer out.Close()
	no, reasons := bufio.NewWriter(out), map[string]int{}
	refuse := func(why, title, to, section string) {
		reasons[why]++
		fmt.Fprintf(no, "%s\t%s\t%s\t%s\n", title, to, section, why)
	}
	start, shown := time.Now(), time.Time{}
	progress := func(part, whole int64) {
		if time.Since(shown) < time.Second || part == 0 || whole == 0 {
			return
		}
		shown = time.Now()
		part = min(part, whole)
		left := time.Duration(float64(time.Since(start)) * float64(whole-part) / float64(part)).Round(time.Second)
		fmt.Fprintf(say, "\r[%-30s] %3d%%, about %v left   ", strings.Repeat("#", int(30*part/whole)), 100*part/whole, left)
	}

	s.w.Exec(`pragma cache_size=-32768`)
	r, err := s.w.Exec(`insert into redirect_files(name,time) values(?,?)`, name, time.Now().Unix())
	if err != nil {
		return err
	}
	id, _ := r.LastInsertId()
	old, err := s.redirectFiles(name, id)
	if err != nil {
		return err
	}

	lines := bufio.NewScanner(in)
	lines.Buffer(nil, 1<<20)
	taken := 0
	for more := true; more; {
		tx, err := s.w.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		get, _ := tx.Prepare(`select id from names where name=?`)
		add, _ := tx.Prepare(`insert into names(name) values(?)`)
		put, err := tx.Prepare(`insert into redirects(name,target,section,title,broader,file) values(?,?,?,?,?,?) on conflict(name) do update
			set target=excluded.target, section=excluded.section, title=excluded.title, broader=excluded.broader, file=excluded.file where file in ` + inFiles(old))
		if err != nil {
			return err
		}
		number := func(name string) (id int64, err error) {
			if err = get.QueryRow(name).Scan(&id); err == sql.ErrNoRows {
				var r sql.Result
				if r, err = add.Exec(name); err == nil {
					id, err = r.LastInsertId()
				}
			}
			return
		}
		for n := 0; n < redirectStep; n++ {
			if more = lines.Scan(); !more {
				break
			}
			line := strings.TrimPrefix(strings.TrimRight(lines.Text(), "\r"), "\ufeff")
			if strings.TrimSpace(line) == "" {
				continue
			}
			part := append(strings.Split(line, "\t"), "", "", "")
			title, to, section := cleanTitle(part[0]), cleanTitle(part[1]), cleanTitle(strings.TrimLeft(part[2], "# "))
			kind := strings.ToLower(strings.TrimSpace(part[3]))
			switch {
			case kind != "" && kind != "broader":
				refuse("the fourth part can only be \"broader\"", title, to, section)
				continue
			case !validTitle(title) || !validTitle(to) || !utf8.ValidString(line):
				refuse("not a usable title", title, to, section)
				continue
			case fold(title) == fold(to):
				refuse("leads to itself", title, to, section)
				continue
			}
			a, err := number(fold(title))
			if err != nil {
				return err
			}
			b, err := number(fold(to))
			if err != nil {
				return err
			}
			r, err := put.Exec(a, b, section, keptTitle(title), kind != "" || section != "", id)
			if err != nil {
				return err
			}
			if k, _ := r.RowsAffected(); k == 0 {
				refuse("already in this list or another", title, to, section)
				continue
			}
			taken++
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		s.settle()
		progress(read.n, 2*st.Size())
	}
	if err = lines.Err(); err != nil {
		return err
	}

	kept, err := s.checkRedirects(id, refuse, func(done int) { progress(int64(taken+done), 2*int64(taken)) })
	if err != nil {
		return err
	}
	gone, err := s.dropRedirects(old)
	if err != nil {
		return err
	}
	if err = no.Flush(); err != nil {
		return err
	}
	fmt.Fprintf(say, "\r%s: %d redirects in %v", name, kept, time.Since(start).Round(time.Second/10))
	if len(old) > 0 {
		fmt.Fprintf(say, "; %d that it no longer has were taken out", gone)
	}
	fmt.Fprintf(say, "%30s\n", "")
	for _, why := range slices.Sorted(maps.Keys(reasons)) {
		fmt.Fprintf(say, "%9d  %s\n", reasons[why], why)
	}
	if len(reasons) > 0 {
		fmt.Fprintln(say, "           see", out.Name())
	} else {
		out.Close()
		os.Remove(out.Name())
	}
	return nil
}

const noHeading = "kept, but the page has no such heading"

// checkRedirects goes over the rows of one load.
func (s *Store) checkRedirects(file int64, refuse func(why, title, to, section string), progress func(int)) (kept int, err error) {
	type row struct {
		id              int64
		name, title, to string
		section         string
		broader         bool
	}
	headings := map[string]map[string]string{}
	seen := 0
	for last := int64(0); ; {
		rows, err := s.r.Query(`select r.name, n.name, r.title, t.name, r.section, r.broader from redirects r join names n on n.id=r.name join names t on t.id=r.target
			where r.name>? and r.file=? order by r.name limit 2000`, last, file)
		if err != nil {
			return kept, err
		}
		var l []row
		var ask []string
		for rows.Next() {
			var x row
			if err = rows.Scan(&x.id, &x.name, &x.title, &x.to, &x.section, &x.broader); err != nil {
				rows.Close()
				return kept, err
			}
			l, ask = append(l, x), append(ask, x.name, x.to)
			last = x.id
		}
		if err = errors.Join(rows.Err(), rows.Close()); err != nil || len(l) == 0 {
			return kept, err
		}
		real, err := s.exist(ask, "redirects")
		if err != nil {
			return kept, err
		}
		stubs, err := s.stubs(ask)
		if err != nil {
			return kept, err
		}
		tx, err := s.w.Begin()
		if err != nil {
			return kept, err
		}
		defer tx.Rollback()
		for _, x := range l {
			to, section, broader, why := x.to, x.section, x.broader, ""
			if real[x.name] {
				why = "a page has this title"
			} else if !real[to] || stubs[to] {
				to, section, broader, why = s.endOf(x.name, to, section, broader)
			}
			if why != "" {
				refuse(why, shownTitle(x.name, x.title), x.to, x.section)
				if _, err = tx.Exec(`delete from redirects where name=?`, x.id); err != nil {
					return kept, err
				}
				continue
			}
			if section != "" {
				h, ok := headings[to]
				if !ok {
					if len(headings) > 500 {
						clear(headings)
					}
					h = s.headings(to)
					headings[to] = h
				}
				if as, ok := h[strings.ToLower(slug(section))]; ok {
					section = as
				} else if h != nil {
					refuse(noHeading, shownTitle(x.name, x.title), x.to, x.section)
				}
			}
			if to != x.to || section != x.section || broader != x.broader {
				b, err := nameID(tx, to)
				if err != nil {
					return kept, err
				}
				if _, err = tx.Exec(`update redirects set target=?, section=?, broader=? where name=?`, b, section, broader, x.id); err != nil {
					return kept, err
				}
			}
			if err = repoint(tx, x.name, to, section, broader); err != nil { // rows from when this title had a page
				return kept, err
			}
			kept++
		}
		if err = tx.Commit(); err != nil {
			return kept, err
		}
		s.settle()
		seen += len(l)
		progress(seen)
	}
}

// stubs says which of the names are pages tagged "redirect".
func (s *Store) stubs(names []string) (map[string]bool, error) {
	out := map[string]bool{}
	for len(names) > 0 {
		n := min(len(names), 512)
		in, args := listed(names[:n])
		names = names[n:]
		rows, err := s.r.Query(`select n.name from names n join pages p on p.name=n.id join tags t on t.page=p.id and t.tag='redirect' where p.deleted=0 and n.name in (`+in+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var x string
			rows.Scan(&x)
			out[x] = true
		}
		if err = errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// endOf goes on from a title that is itself a redirect, in the list or as a page, to the one with the article.
func (s *Store) endOf(from, to, section string, broader bool) (string, string, bool, string) {
	const nowhere = "the target has no page"
	for range redirectSteps {
		if to == from {
			return to, section, broader, "leads in a circle"
		}
		next, part, wide := "", "", false
		if real, err := s.exist([]string{to}, "redirects"); err != nil {
			return to, section, broader, err.Error()
		} else if real[to] {
			p, err := s.load(to)
			if err != nil || p.Deleted { // a topic of the subwikis
				return to, section, broader, ""
			}
			if next, part = redirectOf(p.Text); next == "" || fold(next) == to {
				return to, section, broader, ""
			}
		} else {
			l, err := s.redirectRows([]string{to})
			if err != nil {
				return to, section, broader, err.Error()
			}
			if next, part, wide = l[to].To, l[to].Section, l[to].Broader; next == "" {
				return to, section, broader, nowhere
			}
		}
		broader = broader || wide || part != ""
		if to = fold(next); section == "" {
			section = part
		}
	}
	return to, section, broader, "leads through too many redirects"
}

var headingLine = regexp.MustCompile(`(?m)^ {0,3}#{1,6}[ \t]+(.+?)[ \t#]*$`)

// headings gives the headings of a page by their place in its address, in small letters; nil for a topic with several pages.
func (s *Store) headings(title string) map[string]string {
	p, err := s.load(title)
	if err != nil {
		if _, to, e := leads(&Server{Store: s}, []string{title}); e == nil && to[title] != "" { // a topic with one page
			p, err = s.load(to[title])
		}
	}
	if err != nil || p.Deleted {
		return nil
	}
	out := map[string]string{}
	_, text := split(p.Text)
	for _, m := range headingLine.FindAllStringSubmatch(text, -1) {
		h := cleanTitle(markup.ReplaceAllString(m[1], " "))
		if k := strings.ToLower(slug(h)); out[k] == "" {
			out[k] = h
		}
	}
	return out
}
