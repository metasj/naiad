//go:build !no_languages

package main

import (
	"database/sql"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

// The same subject in other languages. A page in another language has its code before its title, as in
// Encyclopédie/fr/Musique, and names its English subject in a line "English: [[Music]]". That one line
// is enough: the English page lists all pages that name it, and so do the pages in third languages.

func init() {
	alsoCalled = func(s *Store, names []string) ([]string, error) {
		in, args := listed(names)
		rows, err := s.r.Query(`select p.title from names n join named x on x.name=n.id join pages p on p.id=x.page where n.name in (`+in+`) and p.deleted=0 order by p.id limit 50`, args...)
		return oneColumn(rows, err)
	}
	languageNamed = func(code string) string { return languageNames[code] }
	newParent = parentSubjects
	register(Module{Name: "languages", Schema: languageSchema, Start: (*Store).startLanguages, Index: indexLanguage, Data: languageData})
}

// named: a page in another language names this English subject, or a redirect leads to it. The row with
// the name 0 holds the last page that has been looked at, because an older program may have added pages.
const languageSchema = `
create table if not exists named(name integer not null, page integer not null, primary key(name, page)) without rowid;
create index if not exists named_page on named(page);
insert into named select 0, 0 where not exists(select 1 from named where name=0);`

var languageNames = map[string]string{"ar": "العربية", "de": "Deutsch", "en": "English", "es": "Español", "fr": "Français", "hi": "हिन्दी", "id": "Bahasa Indonesia", "it": "Italiano",
	"ja": "日本語", "la": "Latina", "nl": "Nederlands", "pl": "Polski", "pt": "Português", "ru": "Русский", "sv": "Svenska", "sw": "Kiswahili", "zh": "中文"}

var workNote = regexp.MustCompile(`^(.* )\(([^,()]+), (.*\))$`)
var englishLine = regexp.MustCompile(`(?m)^[-* \t]*English:(.*)$`)

// A link to a section, as in [[Mortar#Slaking]], leads to a page that treats more than this one.
var sectionLink = regexp.MustCompile(`\[\[[^\]|#\n]+#[^\]\n]*\]\]`)

// languageOf gives the language of a title without its subwiki, and the rest of the title.
func languageOf(bare string) (code, rest string) {
	if a, b, ok := strings.Cut(bare, "/"); ok && b != "" && languageNames[a] != "" {
		return a, b
	}
	return "en", bare
}

// subjects gives the English subjects that a page belongs to by its own words.
func subjects(all []Subwiki, bare, text string) (l []string) {
	if code, _ := languageOf(bare); code != "en" {
		for _, m := range englishLine.FindAllStringSubmatch(text, -1) {
			l = append(l, linksOf(sectionLink.ReplaceAllString(m[1], ""))...)
		}
	} else if slices.Contains(tagsOf(text), "redirect") {
		_, body := split(text)
		if m := redirectRe.FindStringSubmatch(body); m != nil && m[2] == "" { // one to a section leads to more than the title says
			l = append(l, fold(m[1]))
		}
	}
	for i, n := range l { // Britannica/Music is the subject Music
		if _, b := within(all, n); b != n {
			l[i] = b
		}
	}
	return l[:min(len(l), 20)]
}

func indexLanguage(tx *sql.Tx, page int64, title, text string) error {
	if _, err := tx.Exec(`delete from named where page=? and name<>0`, page); err != nil || !strings.Contains(text, "English:") && !strings.Contains(text, "redirect") {
		return err
	}
	if err := noteParent(tx, title); err != nil {
		return err
	}
	all, err := subwikis(tx)
	if err != nil {
		return err
	}
	return nameSubjects(tx, all, page, title, text)
}

// parentSubjects: links to Britannica/Music mean the subject Music since Britannica has pages under it.
func parentSubjects(tx *sql.Tx, name string) error {
	rows, err := tx.Query(`select n.name, x.page from names n join named x on x.name=n.id where n.name>? and n.name<?`, name+"/", name+"0")
	if err != nil {
		return err
	}
	type row struct {
		name string
		page int64
	}
	var l []row
	for rows.Next() {
		var x row
		if err = rows.Scan(&x.name, &x.page); err != nil {
			return err
		}
		l = append(l, x)
	}
	if err = rows.Close(); err != nil || len(l) == 0 {
		return err
	}
	all, err := subwikis(tx)
	if err != nil {
		return err
	}
	for _, x := range l {
		_, bare := within(all, x.name)
		n, err := nameID(tx, bare)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(`insert or ignore into named values(?,?)`, n, x.page); err != nil {
			return err
		}
	}
	return nil
}

func nameSubjects(tx *sql.Tx, all []Subwiki, page int64, title, text string) error {
	_, bare := within(all, title)
	for _, name := range subjects(all, bare, text) {
		n, err := nameID(tx, name)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(`insert or ignore into named values(?,?)`, n, page); err != nil {
			return err
		}
	}
	return nil
}

// startLanguages looks at the pages that came since the last start, also those that a program without this module added.
func (s *Store) startLanguages() error {
	var last, end int64
	if err := s.r.QueryRow(`select (select max(page) from named where name=0), (select coalesce(max(id),0) from pages)`).Scan(&last, &end); err != nil || last >= end {
		return err
	}
	codes := []string{}
	for c := range languageNames {
		codes = append(codes, `(n.name>'`+c+`/' and n.name<'`+c+`0')`)
	}
	rows, err := s.r.Query(`select t.page from names n join topics t on t.name=n.id where t.page>?1 and (`+strings.Join(codes, " or ")+`) union select page from tags where tag='redirect' and page>?1`, last)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		ids = append(ids, id)
	}
	if err = rows.Close(); err != nil {
		return err
	}
	all, err := s.subwikis()
	if err != nil {
		return err
	}
	tx, err := s.w.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		var title string
		var b []byte
		if err = tx.QueryRow(`select p.title, r.text from pages p join revisions r on r.id=p.rev where p.id=?`, id).Scan(&title, &b); err == sql.ErrNoRows {
			continue
		} else if err != nil {
			return err
		}
		text, err := unpack(b)
		if err != nil {
			return err
		}
		if err = nameSubjects(tx, all, id, title, text); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(`update named set page=? where name=0`, end); err != nil {
		return err
	}
	return tx.Commit()
}

type otherPage struct{ Title, Label string }
type otherWork struct {
	Name        string
	Pages, More []otherPage
}
type otherLanguage struct {
	Code, Name string
	Works      []*otherWork
}

const otherShown = 4 // pages of one work that show at once

// languageData lists the pages on the same subject in other languages, English first.
func languageData(s *Server, _ *http.Request, _ *User, page string, d map[string]any) error {
	p, _ := d["P"].(*Page)
	if p == nil || page != "view" || fold(p.Title) == "index" { // the front page has no subject
		return nil
	}
	all, err := s.subwikis()
	if err != nil {
		return err
	}
	_, bare := within(all, p.Title)
	own, _ := languageOf(bare)
	names := []string{fold(bare)}
	if own != "en" {
		names = subjects(all, bare, p.Text)
	}
	if len(names) == 0 {
		return nil
	}
	names, main, err := s.sameSubject(names)
	if err != nil {
		return err
	}
	var titles []string
	if own != "en" {
		t, err := s.topics(main)
		if err != nil {
			return err
		}
		for _, n := range main {
			if x := t[n]; x != nil {
				titles = append(titles, x.Pages...)
			}
		}
	}
	later := map[string]bool{} // these name the subject by another name
	for i, l := range [][]string{main, names} {
		if len(l) == 0 {
			continue
		}
		in, args := listed(l)
		rows, err := s.r.Query(`select p.title from names n join named x on x.name=n.id join pages p on p.id=x.page where n.name in (`+in+`) and p.deleted=0 limit 300`, args...)
		found, err := oneColumn(rows, err)
		if err != nil {
			return err
		}
		for _, t := range found {
			if _, b := within(all, t); !slices.Contains(titles, t) {
				if code, _ := languageOf(b); code != "en" {
					titles = append(titles, t)
					later[t] = i > 0
				}
			}
		}
	}
	var out []*otherLanguage
	seen := map[string]bool{p.Title: true}
	slices.SortFunc(titles, func(a, b string) int { // the closest and plainest titles first
		if later[a] != later[b] {
			if later[b] {
				return -1
			}
			return 1
		}
		if x, y := strings.Count(a, "("), strings.Count(b, "("); x != y {
			return x - y
		}
		if len(a) != len(b) {
			return len(a) - len(b)
		}
		return strings.Compare(a, b)
	})
	for _, t := range titles {
		w, b := within(all, t)
		code, label := languageOf(b)
		if seen[t] || code == own {
			continue
		}
		seen[t] = true
		i := slices.IndexFunc(out, func(x *otherLanguage) bool { return x.Code == code })
		if i < 0 {
			i, out = len(out), append(out, &otherLanguage{Code: code, Name: languageNames[code]})
		}
		name := ""
		if w != nil {
			name = w.Name
		}
		if m := workNote.FindStringSubmatch(label); m != nil && slices.Contains(strings.Fields(fold(unaccented(name))), fold(unaccented(m[2]))) {
			label = m[1] + "(" + m[3] // "Horloge (Méthodique, Marine)" stands behind the name of the work already
		}
		k := slices.IndexFunc(out[i].Works, func(x *otherWork) bool { return x.Name == name })
		if k < 0 {
			k, out[i].Works = len(out[i].Works), append(out[i].Works, &otherWork{Name: name})
		}
		if x := out[i].Works[k]; len(x.Pages) < otherShown {
			x.Pages = append(x.Pages, otherPage{t, label})
		} else {
			x.More = append(x.More, otherPage{t, label})
		}
	}
	slices.SortFunc(out, func(a, b *otherLanguage) int {
		if (a.Code == "en") != (b.Code == "en") {
			if a.Code == "en" {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Code, b.Code)
	})
	for _, x := range out {
		slices.SortFunc(x.Works, func(a, b *otherWork) int { return strings.Compare(a.Name, b.Name) })
	}
	d["Languages"] = out
	return nil
}

// sameSubject gives the names that stand for the same subject as these: main are the ones with the
// articles, others the redirects to them. Redirects to a broader article stay out.
func (s *Server) sameSubject(names []string) (others, main []string, err error) {
	// A redirect is a page, or a line in the lists of the module redirects.
	to := `select n.name, o.name from names n join topics t on t.name=n.id join named x on x.page=t.page and x.name<>0 join names o on o.id=x.name where n.name in (%s)`
	from := `select o.name, o.name from names n join named x on x.name=n.id join topics t on t.page=x.page join names o on o.id=t.name where n.name in (%s)`
	if slices.ContainsFunc(modules, func(m Module) bool { return m.Name == "redirects" }) {
		to += ` union all select n.name, o.name from names n join redirects r on r.name=n.id and r.broader=0 join names o on o.id=r.target where n.name in (%[1]s)`
		from += ` union all select o.name, o.name from names n join redirects r on r.target=n.id and r.broader=0 join names o on o.id=r.name where n.name in (%[1]s)`
	}
	ask := func(q string, names []string) (map[string]string, error) {
		in, args := listed(names)
		if strings.Contains(q, "[1]") {
			args = append(args, args...)
		}
		rows, err := s.r.Query(fmt.Sprintf(q, in)+` limit 500`, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := map[string]string{}
		for rows.Next() {
			var a, b string
			if err = rows.Scan(&a, &b); err != nil {
				return nil, err
			}
			out[a] = b
		}
		return out, rows.Err()
	}
	main = names
	for range 2 { // a line in the lists can lead to a page that is itself a redirect
		up, err := ask(to, main)
		if err != nil {
			return nil, nil, err
		}
		var l []string
		for _, n := range main {
			if up[n] != "" {
				n = up[n]
			}
			if !slices.Contains(l, n) {
				l = append(l, n)
			}
		}
		main = l
	}
	last := main
	for round := 0; round < 2 && len(last) > 0; round++ {
		down, err := ask(from, last)
		if err != nil {
			return nil, nil, err
		}
		last = nil
		for n := range down {
			if code, _ := languageOf(n); code == "en" && !slices.Contains(main, n) && !slices.Contains(others, n) {
				last = append(last, n)
			}
		}
		others = append(others, last...)
	}
	return
}

func oneColumn(rows *sql.Rows, err error) (l []string, e error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var t string
		if err = rows.Scan(&t); err != nil {
			return nil, err
		}
		l = append(l, t)
	}
	return l, rows.Err()
}
