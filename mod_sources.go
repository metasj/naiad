//go:build !no_sources

package main

import (
	"database/sql"
	"fmt"
	"html/template"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// ---- Sources
//
// A text taken over from a book begins with lines that say where it comes from: a note in italics and a
// line with the work, the volume and the page. A view shows them as one short line above the title:
//
//	Britannica, 3rd Ed. (1797), vol. 17, p. 791. [source]
//
// [source] leads to the page about the work, such as Britannica/Encyclopædia Britannica, third edition.
// Its top gives the short name of the work ("label:") and lists the sentences that hold for all of it
// ("hide:"), which the articles then need not repeat. Whatever else their notes say stands small below
// the text. The stored texts stay as they are, and a work without these two is shown as before.
// Older wikis had this on a page of its own, such as source:Britannica 3rd Ed.

func init() {
	laidOut = shortHead
	mayAdd = func(p *Page) bool { return editionText(p.Title, p.Text) }
	register(Module{
		Name:   "sources",
		Data:   sourceData,
		Schema: `create table if not exists editions(page integer primary key)`,
		Move:   moveSources,
		Index: func(tx *sql.Tx, page int64, title, text string) error {
			_, err := tx.Exec(`delete from editions where page=?`, page)
			if err == nil && editionText(title, text) {
				_, err = tx.Exec(`insert into editions values(?)`, page)
			}
			return err
		},
		Saved: func(tx *sql.Tx, p *Page, was int64) error {
			var is bool
			if err := tx.QueryRow(`select exists(select 1 from editions where page=?)`, p.ID).Scan(&is); err != nil {
				return err
			}
			if !is && was != 0 { // it may have been one until now
				var b []byte
				if err := tx.QueryRow(`select text from revisions where id=?`, was).Scan(&b); err != nil {
					return err
				}
				old, err := unpack(b)
				if err != nil {
					return err
				}
				is = editionText(p.Title, old)
			}
			if !is {
				return nil
			}
			var may bool // its top sets the first line of thousands of articles
			tx.QueryRow(`select u.admin or u.name in moderators from users u join revisions r on r.author=u.name where r.id=?`, p.Rev).Scan(&may)
			if !may {
				return Refused("Only moderators can change this page, because the first line of many articles comes from \"label:\" and \"hide:\" at its top. Everyone can comment on it.")
			}
			return nil
		},
	})
}

var tagRe = regexp.MustCompile(`<[^>]*>`)

// Head is what the first lines of a text say about where it comes from.
type Head struct {
	Title string
	Notes []string // the notes in italics, without the asterisks
	Line  string   // the line that Ref was read from
	Ref
}

// Ref is a line such as "[[Medicine]]. [[Work|Label]], vol. 1, pp. [2](URL)-[3](URL). Published 1797. Transcribed by N."
type Ref struct {
	Parents []string // links to the articles this one is a part of
	Work    string   // the title of the page about the work
	Place   string   // volume and pages, in Markdown
	Rest    []string // the sentences after that
}

// Leaf is a printed page: its number and what it links to, an address or the title of a page.
type Leaf struct{ Label, To string }

var (
	parentRe   = regexp.MustCompile(`^(\[\[[^\]\n]+\]\])\. `)
	workRe     = regexp.MustCompile(`^\[\[([^\]|\n]+)(?:\|[^\]\n]*)?\]\], `)
	leafRe     = regexp.MustCompile(`\[\[([^\]|\n]+)\|([^\]\n]+)\]\]|\[([^\]\[\n]+)\]\(([^)\s]+)\)`)
	volumeRe   = regexp.MustCompile(`\[\[[^\]|\n]* - Volume ([IVXLC]+|\d+)\b`)
	volumePage = regexp.MustCompile(`^(?:vol\. \S+, )?pp?\. \w+`)
	copiedRe   = regexp.MustCompile(`^(?:Transcribed (?:by machine )?from the .*? \(\d{4}\)[^.]*\.) ?`)
	yearRe     = regexp.MustCompile(`\b1[5-9]\d\d\b`)
	spanRe     = regexp.MustCompile(`(?:^|, )(1[5-9]\d\d)(?: to (1[5-9]\d\d))?$`)
	bracketRe  = regexp.MustCompile(`\([^()]*\)`)
)

// parseHead takes the lines about the source from the beginning of a text. body is the text without its
// title and those lines. ok is false if there is no line that names a work.
func parseHead(text string) (h Head, body string, ok bool) {
	_, body = split(text)
	body = strings.TrimLeft(body, "\n")
	if strings.HasPrefix(body, "# ") {
		h.Title, body, _ = strings.Cut(body[2:], "\n")
	}
	whole, keep := body, ""
	for n := 0; n < 6; n++ {
		p, rest, _ := strings.Cut(strings.TrimLeft(body, "\n"), "\n\n")
		p = strings.TrimSpace(p)
		if r, isRef := parseRef(p); isRef {
			h.Line, h.Ref = p, r
			return h, keep + strings.TrimLeft(rest, "\n"), true
		}
		switch {
		case p == "" || strings.HasPrefix(p, "#"):
			n = 6
		case len(p) > 2 && p[0] == '*' && p[1] != '*' && p[1] != ' ' && strings.HasSuffix(p, "*") && !strings.HasSuffix(p, "**"):
			h.Notes = append(h.Notes, p[1:len(p)-1])
		case strings.HasPrefix(p, "See [[") && len(p) < 400: // a redirect that also has a text
			keep += p + "\n\n"
		default:
			n = 6
		}
		body = rest
	}
	return h, whole, false
}

// parseRef reads a line that names a work and a place in it.
func parseRef(p string) (r Ref, ok bool) {
	if !strings.HasPrefix(p, "[[") || strings.Contains(p, "\n") {
		return
	}
	for m := parentRe.FindStringSubmatch(p); m != nil; m = parentRe.FindStringSubmatch(p) {
		r.Parents, p = append(r.Parents, m[1]), p[len(m[0]):]
	}
	m := workRe.FindStringSubmatch(p)
	if m == nil {
		return
	}
	r.Work = m[1]
	l := refSentences(p[len(m[0]):])
	r.Place, r.Rest = strings.Replace(l[0], " page ", " p. ", -1), l[1:]
	if len(r.Rest) == 0 || !leafRe.MatchString(r.Place) && !volumePage.MatchString(r.Place) {
		return Ref{}, false
	}
	return r, true
}

// refSentences cuts at each ". " that is not in brackets or behind an abbreviation.
func refSentences(p string) (l []string) {
	depth, from := 0, 0
	for i := 0; i < len(p); i++ {
		switch p[i] {
		case '(', '[':
			depth++
		case ')', ']':
			depth--
		case '.':
			if depth > 0 || i+1 < len(p) && p[i+1] != ' ' {
				continue
			}
			w := p[from:i]
			if w = w[strings.LastIndexAny(w, " (")+1:]; i+1 < len(p) && slices.Contains([]string{"vol", "vols", "p", "pp", "col", "no", "Dr", "St"}, w) {
				continue
			}
			l = append(l, strings.TrimSpace(p[from:i]))
			from = i + 1
		}
	}
	if t := strings.TrimSpace(p[from:]); t != "" || len(l) == 0 {
		l = append(l, t)
	}
	return
}

// Leaves are the printed pages that the place names, in order.
func (r Ref) Leaves() (l []Leaf) {
	for _, m := range leafRe.FindAllStringSubmatch(r.Place, -1) {
		if m[3] != "" {
			l = append(l, Leaf{m[3], m[4]})
		} else if !strings.HasPrefix(m[2], "vol. ") {
			l = append(l, Leaf{m[2], m[1]})
		}
	}
	return
}

// Year is the year of the volume, or the years of a work that came out over a time.
func (h Head) Year() string {
	for _, n := range h.Notes {
		l := yearRe.FindAllString(strings.Join(bracketRe.FindAllString(n, -1), " "), -1)
		if len(l) > 1 && !strings.HasPrefix(n, "Combination of") && slices.IsSorted(l) {
			return strings.Join(slices.Compact(l), ", ")
		} else if len(l) > 0 {
			return l[len(l)-1]
		}
	}
	return h.Ref.Year()
}

func (r Ref) Year() string {
	for _, t := range r.Rest {
		if from, ok := strings.CutPrefix(t, "Published "); ok && strings.Contains(from, " to ") {
			t = from
		}
		if m := spanRe.FindStringSubmatch(t); m != nil && !strings.HasPrefix(t, "Published") {
			if m[2] != "" && m[2] != m[1] {
				return m[1] + "-" + m[2]
			}
			return m[1]
		}
		if l := yearRe.FindAllString(t, -1); l != nil && strings.HasPrefix(t, "Published") {
			return l[len(l)-1]
		}
	}
	return ""
}

// ---- The pages about whole works

// Source is a page such as Britannica/Encyclopædia Britannica, third edition.
type Source struct {
	Title string
	Of    string   // the work, or the beginning of the titles of its parts
	In    string   // the publisher's name, as a subwiki has it
	Short string   // how the work is called beside that; the part of the work if empty
	Says  []string // the sentences in articles that this page makes needless
}

// editionText tells whether a page with this title and text says how a work is cited.
func editionText(title, text string) bool {
	head, _ := split(text)
	return strings.Contains(title, "/") && editionRe.MatchString(head) || strings.HasPrefix(fold(title), "d/source/") && archiveRe.MatchString(head)
}

var archiveRe = regexp.MustCompile(`(?m)^(?:article|search|text|copy):`) // where the module listed fetches texts
var workOf = regexp.MustCompile(`(?m)^work:[ \t]*"?([^"/\n]+?)"?[ \t]*$`)
var editionRe = regexp.MustCompile(`(?m)^(?:label:[ \t]*\S|hide:[ \t]*$)`)
var sourceField = regexp.MustCompile(`(?m)^(of|in|short|label):[ \t]*(.+?)[ \t]*$`)
var saysRe = regexp.MustCompile(`(?m)^(?:says|hide):[ \t]*\n((?:[ \t]*- .*(?:\n|$))+)`)

func readSource(title, text string) (x Source) {
	head, _ := split(text)
	x.Title = title
	x.In, x.Of, _ = strings.Cut(title, "/")
	if strings.HasPrefix(fold(title), "d/source/") { // the page of a citation speaks for the work that it names
		x.In, x.Of = "", ""
		if m := workOf.FindStringSubmatch(head); m != nil {
			x.In, x.Of = m[1], m[1]
		}
	}
	for _, m := range sourceField.FindAllStringSubmatch(head+"\n", -1) {
		v := strings.Trim(m[2], `"`)
		switch m[1] {
		case "of":
			x.Of = v
		case "in":
			x.In = v
		case "short", "label":
			x.Short = v
		}
	}
	if m := saysRe.FindStringSubmatch(head + "\n"); m != nil {
		for _, l := range strings.Split(strings.TrimSpace(m[1]), "\n") {
			x.Says = append(x.Says, strings.TrimSuffix(strings.Trim(strings.TrimPrefix(strings.TrimSpace(l), "- "), `"`), "."))
		}
	}
	return
}

var sourceCache sync.Map // *sql.DB to *keptSources

type keptSources struct {
	key string
	l   []Source
}

// sources reads the pages about imports, again only when one of them has changed.
func (s *Store) sources() ([]Source, error) {
	const which = ` from editions e cross join pages p on p.id=e.page cross join names n on n.id=p.name cross join revisions r on r.id=p.rev where p.deleted=0 and r.hidden=0 order by n.name`
	rows, err := s.r.Query(`select p.title, p.rev` + which)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var key strings.Builder
	for rows.Next() {
		var t string
		var rev int64
		if err = rows.Scan(&t, &rev); err != nil {
			return nil, err
		}
		fmt.Fprintf(&key, "%d %s\n", rev, t)
	}
	if err = rows.Err(); err != nil || key.Len() == 0 {
		return nil, err
	}
	rows.Close()
	if x, ok := sourceCache.Load(s.r); ok && x.(*keptSources).key == key.String() {
		return x.(*keptSources).l, nil
	}
	var l []Source
	if rows, err = s.r.Query(`select p.title, r.text` + which); err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var t string
		var b []byte
		if err = rows.Scan(&t, &b); err != nil {
			return nil, err
		}
		text, err := unpack(b)
		if err != nil {
			return nil, err
		}
		if x := readSource(t, text); x.Of != "" {
			l = append(l, x)
		}
	}
	if err = rows.Err(); err == nil {
		sourceCache.Store(s.r, &keptSources{key.String(), l})
	}
	return l, err
}

// sourceOf finds the page about a work, and the short name of the work.
func sourceOf(all []Source, work string) (x *Source, short string) {
	for i, y := range all {
		rest, ok := strings.CutPrefix(work, y.Of)
		if ok && (rest == "" || strings.HasPrefix(rest, ", ")) && (x == nil || len(y.Of) > len(x.Of)) {
			x, short = &all[i], y.Short
			if short == "" {
				short = strings.TrimPrefix(rest, ", ")
			}
		}
	}
	return
}

// ---- Showing them

// place writes a work, year and pages in Markdown, as in "[[Work|3rd Ed.]] (1797), vol. 17, p. [791](URL)".
// in is the name of the subwiki whose page this is for.
func (r Ref) place(x *Source, short, in, year string) string {
	var b strings.Builder
	if x.In != "" && !strings.EqualFold(x.In, in) {
		b.WriteString(x.In)
		if short != "" {
			b.WriteString(", ")
		}
	}
	if short != "" {
		b.WriteString("[[" + r.Work + "|" + short + "]]")
	}
	if year != "" {
		b.WriteString(" (" + year + ")")
	}
	if len(r.Parents) > 0 {
		b.WriteString(", in " + strings.Join(r.Parents, ", "))
	}
	if m := volumeRe.FindStringSubmatch(r.Place); m != nil && !strings.Contains(r.Place, "vol. ") {
		b.WriteString(", vol. " + m[1])
	}
	b.WriteString(", " + r.Place + ".")
	return b.String()
}

// sourceLine is the line above the title. in is the subwiki of the page, or nil.
func (s *Server) sourceLine(h Head, x *Source, short string, in *Subwiki) (template.HTML, error) {
	name, before := "", ""
	if in != nil { // written out, because [[Britannica]] in the Britannica leads to its article on the plant
		name = in.Name
		before = `<a href="` + template.HTMLEscapeString(pageURL(in.Charter())) + `">` + template.HTMLEscapeString(in.Shown()) + `</a>`
		if short != "" || !strings.EqualFold(x.In, name) {
			before += ", "
		}
	}
	line, err := s.oneLine(h.place(x, short, name, h.Year()))
	return template.HTML(before) + line + template.HTML(` [<a href="`+template.HTMLEscapeString(pageURL(x.Title))+`"><i>source</i></a>]`), err
}

// oneLine lays out a line of Markdown without a paragraph around it.
func (s *Server) oneLine(t string) (template.HTML, error) {
	h, err := s.render(t)
	x := strings.TrimSpace(string(h))
	if in, ok := strings.CutPrefix(x, "<p>"); ok && strings.Count(x, "<p>") == 1 {
		x = strings.TrimSuffix(in, "</p>")
	}
	return template.HTML(x), err
}

// remarks are the things an article says about its own text that the page about the import does not.
func (h Head) remarks(x *Source) string {
	var l []string
	for _, n := range h.Notes {
		if n = strings.TrimSpace(copiedRe.ReplaceAllString(n, "")); n != "" {
			l = append(l, n)
		}
	}
	for _, t := range h.Rest {
		if strings.HasPrefix(t, "Published ") || t == "Published" {
			continue
		}
		for _, c := range x.Says {
			if rest, ok := strings.CutPrefix(t, c); ok && (rest == "" || strings.HasPrefix(rest, "; ")) {
				if t = strings.TrimPrefix(rest, "; "); t != "" {
					t = strings.ToUpper(t[:1]) + t[1:]
				}
				break
			}
		}
		if t = spanRe.ReplaceAllString(t, ""); t != "" {
			l = append(l, t+".")
		}
	}
	return strings.Join(l, " ")
}

// shortHead gives the text of a page without the lines that stand above the title or below the text now.
func shortHead(s *Server, p *Page) string {
	if !strings.Contains(p.Text, "]], ") && !strings.Contains(p.Text, "[@") {
		return p.Text
	}
	all, err := s.sources()
	if err != nil || len(all) == 0 {
		return p.Text
	}
	h, body, ok := parseHead(longNotes(s.Store, p.Text))
	if ok {
		if x, _ := sourceOf(all, h.Work); x == nil {
			return p.Text
		}
	}
	// Texts from other works below their own headings get a short line each.
	subs, err := s.subwikis()
	if err != nil {
		return p.Text
	}
	in, _ := within(subs, p.Title)
	name, short := "", false
	if in != nil {
		name = in.Name
	}
	lines := strings.Split(body, "\n")
	for i, l := range lines {
		if r, isRef := parseRef(l); isRef {
			if x, word := sourceOf(all, r.Work); x != nil {
				lines[i], short = "*"+r.place(x, word, name, r.Year())+"*", true
			}
		}
	}
	if !ok && !short {
		return p.Text
	}
	if body = strings.Join(lines, "\n"); h.Title != "" {
		body = "# " + h.Title + "\n\n" + body
	}
	return body
}

type otherIn struct {
	*otherLanguage
	N    int
	Only *otherPage
}

// sourceData puts the line together for a view, and what else stood above the title.
func sourceData(s *Server, _ *http.Request, _ *User, page string, d map[string]any) error {
	p, _ := d["P"].(*Page)
	if p == nil || page != "view" || d["Missing"] == true {
		return nil
	}
	long := longNotes(s.Store, p.Text)
	h, _, ok := parseHead(long)
	if !ok {
		return nil
	}
	all, err := s.sources()
	if err != nil {
		return err
	}
	x, short := sourceOf(all, h.Work)
	if x == nil {
		return nil
	}
	subs, err := s.subwikis()
	if err != nil {
		return err
	}
	in, _ := within(subs, p.Title)
	on := s.on(p.Title)
	if d["Source"], err = on.sourceLine(h, x, short, in); err != nil {
		return err
	}
	if t := h.remarks(x); t != "" {
		if d["Remarks"], err = on.oneLine(t); err != nil {
			return err
		}
	}
	// Comments and corrections find their words by counting them in the stored text, so the page keeps
	// the lines that are not shown, out of sight.
	if body, ok := d["Body"].(template.HTML); ok {
		line := h.Line
		if long != p.Text && !strings.Contains(p.Text, line) { // a citation, of which these words are in the stored text
			line = strings.Join(append(slices.Clone(h.Parents), h.Rest[1:]...), ". ")
		}
		gone, err := on.render(strings.Join(append(slices.Clone(h.Notes), line), "\n\n"))
		if err != nil {
			return err
		}
		title, rest, found := strings.Cut(string(body), "</h1>")
		if found && strings.HasPrefix(title, "<h1") {
			title += "</h1>"
		} else {
			title, rest = "", string(body)
		}
		d["Body"] = template.HTML(title + "<p hidden>" + strings.Join(strings.Fields(tagRe.ReplaceAllString(string(gone), "")), " ") + "</p>" + rest)
	}
	if d["Old"] == true { // it is said on the same line
		d["Old"], d["Older"] = false, true
	}
	var l []otherIn
	langs, _ := d["Languages"].([]*otherLanguage)
	for _, x := range langs {
		o := otherIn{otherLanguage: x}
		for _, w := range x.Works {
			if o.N += len(w.Pages) + len(w.More); o.Only == nil && len(w.Pages) > 0 {
				o.Only = &w.Pages[0]
			}
		}
		l = append(l, o)
	}
	d["Others"] = l
	return nil
}

// ---- Older wikis

// moveSources puts what the pages source:NAME said onto the pages of the works.
func moveSources(tx *sql.Tx) error {
	rows, err := tx.Query(`select p.id, p.title, r.text from names n join pages p on p.name=n.id join revisions r on r.id=p.rev where n.name>'source:' and n.name<'source;' and p.deleted=0`)
	if err != nil {
		return err
	}
	var l []*Page
	for rows.Next() {
		p := &Page{}
		var b []byte
		if err = rows.Scan(&p.ID, &p.Title, &b); err != nil {
			return err
		}
		if p.Text, err = unpack(b); err != nil {
			return err
		}
		l = append(l, p)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, p := range l {
		head, body := split(p.Text)
		if !strings.Contains("\n"+head, "\nof:") {
			continue // moved already, or never one
		}
		x := readSource(p.Title, p.Text)
		keys := ""
		if x.Short != "" {
			keys = "label: " + x.Short + "\n"
		}
		if keys += "hide:\n"; len(x.Says) > 0 {
			for _, t := range x.Says {
				keys += "  - " + yamlLine(t) + "\n"
			}
		}
		title := x.Of
		if x.In != "" {
			title = x.In + "/" + x.Of
		}
		work, err := findIn(tx, title)
		if err == sql.ErrNoRows {
			if work.Name, err = nameID(tx, fold(title)); err != nil {
				return err
			}
			r, err := tx.Exec(`insert into pages(title,name,rev) values(?,?,0)`, title, work.Name)
			if err != nil {
				return err
			}
			work.ID, _ = r.LastInsertId()
			work.Title, work.Text = title, "# "+x.Of+"\n"
		} else if err != nil {
			return err
		} else {
			var b []byte
			if err = tx.QueryRow(`select text from revisions where id=?`, work.Rev).Scan(&b); err != nil {
				return err
			}
			if work.Text, err = unpack(b); err != nil {
				return err
			}
		}
		if _, err = tx.Exec(`update pages set deleted=0 where id=?`, work.ID); err != nil {
			return err
		}
		if err = rewrite(tx, work, mergeEdition(work.Text, keys, body), "With what was on "+p.Title); err != nil {
			return err
		}
		if err = rewrite(tx, p, "---\ntags: redirect\n---\nSee [["+work.Title+"]].\n", "Now on "+work.Title); err != nil {
			return err
		}
	}
	return nil
}

func yamlLine(t string) string {
	if strings.ContainsAny(t, `:#"'`) {
		return `"` + strings.ReplaceAll(t, `"`, `'`) + `"`
	}
	return t
}

// mergeEdition adds the keys to the top of a work's page, and the words about the import after its first paragraph.
func mergeEdition(text, keys, more string) string {
	head, body := split(text)
	body = strings.TrimLeft(body, "\n")
	title := ""
	if strings.HasPrefix(body, "# ") {
		title, body, _ = strings.Cut(body, "\n")
		title += "\n\n"
	}
	more = strings.TrimSpace(more)
	if strings.HasPrefix(more, "# ") {
		_, more, _ = strings.Cut(more, "\n")
	}
	first, rest, _ := strings.Cut(strings.TrimSpace(body), "\n\n")
	if strings.HasPrefix(first, "#") || strings.HasPrefix(first, "- ") || strings.HasPrefix(first, "|") {
		first, rest = "", strings.TrimSpace(body)
	}
	out := "---\n" + keys
	if head = strings.TrimSpace(head); head != "" {
		out += head + "\n"
	}
	out += "---\n" + title
	for _, p := range []string{first, strings.TrimSpace(more), rest} {
		if p = strings.TrimSpace(p); p != "" {
			out += p + "\n\n"
		}
	}
	return strings.TrimRight(out, "\n") + "\n"
}

// rewrite adds a version of a page that keeps the date of the one before.
func rewrite(tx *sql.Tx, p *Page, text, comment string) error {
	r, err := tx.Exec(`insert into revisions(page,time,author,comment,size,text) values(?,?,'import',?,?,?)`, p.ID, time.Now().Unix(), comment, len(text), pack(text))
	if err != nil {
		return err
	}
	was := p.Rev
	p.Rev, _ = r.LastInsertId()
	if _, err = tx.Exec(`update pages set rev=? where id=?`, p.Rev, p.ID); err != nil {
		return err
	}
	if err = unindex(tx, p.ID); err != nil {
		return err
	}
	if err = index(tx, p.ID, p.Title, text); err != nil || was == 0 {
		return err
	}
	return keepDate(tx, p.Rev, was)
}
