//go:build !no_short

package main

import (
	"cmp"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ---- Short entries
//
// Many entries of an old encyclopedia are definitions of a line or two, lost on a page of their own.
// A subwiki whose charter says "definitions under: 200 words" shows them in the company they have in
// print: the address of an entry opens a page with its neighbours, and marks the one asked for.
// Only the view changes. Each entry stays a page with its own text, address and history, and
// ?alone shows it by itself, with its comments.

const (
	shortPage = 1000 // words on a page; the printed page that reaches it is still finished
	shortAge  = time.Hour
)

var shortLine = regexp.MustCompile(`(?m)^definitions under:[ \t]*(\d+)`)

func init() {
	register(Module{Name: "short", View: showShort,
		Routes: func(s *Server, m *http.ServeMux) {
			go func() {
				time.Sleep(20 * time.Second) // after the maps
				all, _ := s.subwikis()
				for _, w := range all {
					s.shortOf(w.Name)
				}
			}()
		}})
}

// shortEntry is an entry in the order of print. Words is 0 for one that is too long to join in.
type shortEntry struct {
	page         int64
	vol, leaf    int32
	words, sheet int32 // sheet numbers the pages of definitions
}

type shortBook struct {
	name, at string // the edition as sources name it, and its last year
	list     []shortEntry
	of       map[int64]int32 // page to its place in the list, short ones only
}

type keptShort struct {
	mu    sync.Mutex
	books atomic.Pointer[[]shortBook]
	state [3]int64
	made  atomic.Int64
}

var keptShorts sync.Map // the wiki and the subwiki, to *keptShort

// shortLimit reads from the charter how short a definition is; 0 leaves every entry on its own.
func (s *Server) shortLimit(sub string) (rev, limit int64) {
	p, err := s.load("subwiki:" + sub)
	if err != nil || p.Deleted {
		return
	}
	head, _ := split(p.Text)
	if m := shortLine.FindStringSubmatch(head); m != nil {
		limit, _ = strconv.ParseInt(m[1], 10, 64)
	}
	return p.Rev, limit
}

// shortOf gives the editions of a subwiki, or nil while they are not ready: a reader never waits for them.
func (s *Server) shortOf(sub string) []shortBook {
	x, _ := keptShorts.LoadOrStore(shortKey(s, sub), &keptShort{})
	k := x.(*keptShort)
	if time.Since(time.Unix(k.made.Load(), 0)) > shortAge && k.mu.TryLock() {
		go func() {
			defer k.mu.Unlock()
			if err := k.make(s, sub); err != nil {
				log.Print("definitions of ", sub, ": ", err)
			}
		}()
	}
	if b := k.books.Load(); b != nil {
		return *b
	}
	return nil
}

func shortKey(s *Server, sub string) string { return fmt.Sprintf("%p %s", s.r, fold(sub)) }

func (k *keptShort) make(s *Server, sub string) error {
	making.Lock()
	defer making.Unlock()
	rev, limit := s.shortLimit(sub)
	now := [3]int64{rev}
	if limit > 0 {
		if err := s.r.QueryRow(`select coalesce(max(id),0), count(*) from revisions`).Scan(&now[1], &now[2]); err != nil {
			return err
		}
	}
	if k.books.Load() == nil || now != k.state {
		var out []shortBook
		if limit > 0 {
			defer sparing()()
			books, err := readBooks(s.r, sub, "")
			if err != nil {
				return err
			}
			for _, b := range books {
				if len(b.list) > 0 && b.At != "" {
					out = append(out, shortPages(b, int(limit)))
				}
			}
		}
		k.books.Store(&out)
		k.state = now
	}
	k.made.Store(time.Now().Unix())
	return nil
}

// shortPages puts the entries of an edition in the order of print, and cuts the short ones into pages.
// A page of them ends where a printed page does, so that it can say which printed pages it holds.
func shortPages(b book, limit int) shortBook {
	l := slices.DeleteFunc(slices.Clone(b.list), func(p *placed) bool { return p.parent != "" }) // a part of a treatise
	for _, p := range l {
		if p.head != "" {
			p.key = unaccent.Replace(fold(p.head))
		}
	}
	slices.SortStableFunc(l, func(a, b *placed) int {
		return cmp.Or(cmp.Compare(a.vol, b.vol), cmp.Compare(a.leaf, b.leaf), cmp.Compare(a.key, b.key))
	})
	out := shortBook{name: b.list[0].edition, at: b.At, of: map[int64]int32{}, list: make([]shortEntry, len(l))}
	n, words := int32(0), 0
	var last *placed
	for i, p := range l {
		e := shortEntry{page: p.page, vol: int32(p.vol), leaf: int32(p.leaf)}
		if p.words > 0 && p.words < limit {
			if last != nil && (p.vol != last.vol || words >= shortPage && (p.leaf != last.leaf || p.leaf == 0)) {
				n++
				words = 0
			}
			last = p
			words += p.words
			e.words, e.sheet = int32(p.words), n
			out.of[p.page] = int32(i)
		}
		out.list[i] = e
	}
	return out
}

var (
	headingId = regexp.MustCompile(`(<h[1-6]) id="[^"]*"`)
	firstPara = regexp.MustCompile(`<p>`)
)

type shortRow struct {
	Title, Name, At string
	Leaf            template.HTML // where it is in print, on the first entry of a printed page
	Body            template.HTML
	Remarks         template.HTML // what the lines above the text say about this one alone
	Hit             bool
	Longer          []shortLink // longer articles that stand here in print
}

type shortLink struct {
	Title, Name, At string
	Words           int
}

func showShort(s *Server, w http.ResponseWriter, r *http.Request, p *Page, rev int64) bool {
	q := r.URL.Query()
	for k := range q {
		if k != "at" && k != "redirect" {
			return false
		}
	}
	all, err := s.subwikis()
	if err != nil || p.Deleted {
		return false
	}
	in, _ := within(all, p.Title)
	if in == nil || !in.Source {
		return false
	}
	books := s.shortOf(in.Name)
	if len(books) == 0 {
		return false
	}
	edition, _ := editionOf(s.version(rev).Source)
	n := slices.IndexFunc(books, func(b shortBook) bool { return b.name == edition })
	if n < 0 {
		return false
	}
	b := books[n]
	at, ok := b.of[p.ID]
	if !ok {
		return false
	}
	d, err := s.shortData(in.Name, b, int(at), p, rev)
	if err != nil {
		fail(w, err)
		return true
	}
	if d == nil {
		return false
	}
	// What the modules say about a page counts for the entry that was asked for.
	u := s.user(r)
	for _, m := range modules {
		if m.Data != nil {
			if err := m.Data(s, r, u, "view", d); err != nil {
				fail(w, err)
				return true
			}
		}
	}
	if err := s.shortHit(d, all); err != nil {
		fail(w, err)
		return true
	}
	if err := s.shortSource(d, in); err != nil {
		fail(w, err)
		return true
	}
	s.html(w, r, "short", p.Title, d)
	return true
}

// shortData reads the page of definitions with the entry at place at. It gives nil where the text has changed so much since
// the list was made that the entry should stand alone.
func (s *Server) shortData(sub string, b shortBook, at int, p *Page, rev int64) (map[string]any, error) {
	page := b.list[at].sheet
	from, to := at, at
	for i := at; i >= 0 && (b.list[i].words == 0 || b.list[i].sheet == page); i-- {
		if b.list[i].words > 0 {
			from = i
		}
	}
	for i := at; i < len(b.list) && (b.list[i].words == 0 || b.list[i].sheet == page); i++ {
		if b.list[i].words > 0 {
			to = i
		}
	}
	ids := make([]int64, 0, to-from+3)
	for _, e := range b.list[from : to+1] {
		ids = append(ids, e.page)
	}
	// The first and last entry of the pages before and after.
	turn := func(i, step int) (a, z int) {
		for i += step; i >= 0 && i < len(b.list) && b.list[i].words == 0; i += step {
		}
		if i < 0 || i >= len(b.list) {
			return -1, -1
		}
		a, z = i, i
		for g := b.list[i].sheet; i >= 0 && i < len(b.list) && (b.list[i].words == 0 || b.list[i].sheet == g); i += step {
			if b.list[i].words > 0 {
				z = i
			}
		}
		return min(a, z), max(a, z)
	}
	pa, pz := turn(from, -1)
	na, nz := turn(to, 1)
	for _, i := range []int{pa, pz, na, nz} {
		if i >= 0 {
			ids = append(ids, b.list[i].page)
		}
	}
	texts, err := s.shortTexts(ids, b.name)
	if err != nil {
		return nil, err
	}
	me := texts[p.ID]
	if me == nil || me.rev != rev {
		return nil, nil // an older version of the text was asked for
	}
	link := func(x *shortText) shortLink {
		l := shortLink{Title: x.title, Name: x.title[len(sub)+1:], Words: x.words}
		if !x.now {
			l.At = b.at
		}
		return l
	}
	if texts[b.list[from].page] == nil || texts[b.list[to].page] == nil {
		return nil, nil // deleted since the list was made
	}
	sources, err := s.sources()
	if err != nil {
		return nil, err
	}
	var rows []shortRow
	var longer []shortLink
	leaf := int32(-1)
	for i := from; i <= to; i++ {
		e, x := b.list[i], texts[b.list[i].page]
		if x == nil {
			continue
		}
		if e.words == 0 {
			x.words = len(strings.Fields(plain(x.body)))
			longer = append(longer, link(x))
			continue
		}
		if len(longer) > 0 {
			rows = append(rows, shortRow{Longer: longer})
			longer = nil
		}
		l := link(x)
		row := shortRow{Title: l.Title, Name: l.Name, At: l.At, Hit: i == at}
		if !row.Hit { // that one waits for what the modules say about it
			if row.Body, err = s.shortBody(x, row); err != nil {
				return nil, err
			}
		}
		if y, _ := sourceOf(sources, x.head.Work); y != nil {
			if t := x.head.remarks(y); t != "" {
				if row.Remarks, err = s.on(x.title).oneLine(t); err != nil {
					return nil, err
				}
			}
		}
		if e.leaf != leaf || row.Hit {
			if row.Leaf, err = s.on(x.title).renderInside(x.leaf); err != nil {
				return nil, err
			}
			row.Leaf = template.HTML(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(string(row.Leaf)), "<p>"), "</p>"))
		}
		leaf = e.leaf
		rows = append(rows, row)
	}
	d := map[string]any{"P": p, "Body": template.HTML(""), "Tags": tagsOf(p.Text), "Missing": false, "Old": false, "Rev": rev, "Key": s.version(rev).Key, "Rows": rows, "Hit": me, "Work": b.name, "Name": shortName(b.name), "Year": b.at,
		"First": texts[b.list[from].page], "Last": texts[b.list[to].page], "WorkTitle": sub + "/" + b.name, "Vol": int(b.list[from].vol), "From": int(b.list[from].leaf), "To": int(b.list[to].leaf), "At": ""}
	if !me.now {
		d["At"] = b.at
	}
	type turned struct{ Go, End shortLink }
	if pa >= 0 && texts[b.list[pa].page] != nil && texts[b.list[pz].page] != nil {
		d["Before"] = turned{link(texts[b.list[pa].page]), link(texts[b.list[pz].page])}
	}
	if na >= 0 && texts[b.list[na].page] != nil && texts[b.list[nz].page] != nil {
		d["After"] = turned{link(texts[b.list[na].page]), link(texts[b.list[nz].page])}
	}
	years, err := s.years(p.ID)
	if err != nil {
		return nil, err
	}
	d["Years"] = slices.DeleteFunc(years, func(y string) bool { return y == b.at })
	return d, nil
}

// shortOther is a language with its pages on the subject of the entry that was asked for.
type shortOther struct {
	Code, Name string
	Links      []template.HTML
}

// shortHit lays out the entry that was asked for. The pages in other languages that its text links to
// move to the line below it, which lists them too. A link to a section stays one.
func (s *Server) shortHit(d map[string]any, all []Subwiki) error {
	x := *d["Hit"].(*shortText)
	l, _ := d["Languages"].([]*otherLanguage)
	shown := map[string]bool{}
	for _, o := range l {
		for _, w := range o.Works {
			for _, p := range w.Pages {
				_, bare := within(all, p.Title)
				shown[fold(bare)] = true
			}
		}
	}
	var moved map[string][]string
	x.body, moved = withoutLinks(x.body, shown)
	var others []shortOther
	for _, o := range l {
		to := shortOther{Code: o.Code, Name: o.Name}
		for _, w := range o.Works {
			for _, p := range w.Pages {
				_, bare := within(all, p.Title)
				links := moved[fold(bare)]
				delete(moved, fold(bare))
				if len(links) == 0 {
					to.Links = append(to.Links, template.HTML(`<a href="`+template.HTMLEscapeString(pageURL(p.Title))+`">`+template.HTMLEscapeString(p.Label)+`</a>`))
				}
				for _, t := range links {
					h, err := s.on(x.title).oneLine(t)
					if err != nil {
						return err
					}
					to.Links = append(to.Links, h)
				}
			}
		}
		if len(to.Links) > 0 {
			others = append(others, to)
		}
	}
	d["Others"] = others
	rows := d["Rows"].([]shortRow)
	i := slices.IndexFunc(rows, func(r shortRow) bool { return r.Hit })
	var err error
	rows[i].Body, err = s.shortBody(&x, rows[i])
	return err
}

var (
	otherLine = regexp.MustCompile(`(?m)^[-* \t]*\p{Lu}\p{L}+:[ \t]*(\[\[([^\]|#\n]+)(?:#[^\]|\n]*)?(?:\|[^\]\n]*)?\]\])[ \t]*(?:\n|$)`)
	emptySee  = regexp.MustCompile(`\n#+ See also\s*$`)
)

// withoutLinks takes out the lines like "French: [[fr/Curule|Curule]]" whose page is shown already, and
// the heading above them when nothing is left under it. It gives the links that it took out, by page.
func withoutLinks(body string, shown map[string]bool) (string, map[string][]string) {
	moved := map[string][]string{}
	t := otherLine.ReplaceAllStringFunc(body, func(l string) string {
		m := otherLine.FindStringSubmatch(l)
		page := fold(strings.TrimSpace(m[2]))
		if !shown[page] {
			return l
		}
		moved[page] = append(moved[page], m[1])
		return ""
	})
	if len(moved) == 0 {
		return body, nil
	}
	return strings.TrimSpace(emptySee.ReplaceAllString(t, "")), moved
}

// shortSource puts the line about the source together, for all printed pages that are shown.
func (s *Server) shortSource(d map[string]any, in *Subwiki) error {
	delete(d, "Source") // that of the one entry
	all, err := s.sources()
	if err != nil {
		return err
	}
	first, last := d["First"].(*shortText), d["Last"].(*shortText)
	x, short := sourceOf(all, first.head.Work)
	a, z := first.head.Leaves(), last.head.Leaves()
	if x == nil || len(a) == 0 || len(z) == 0 {
		return nil
	}
	link := func(l Leaf) string {
		if strings.HasPrefix(l.To, "http") {
			return "[" + l.Label + "](" + l.To + ")"
		}
		return "[[" + l.To + "|" + l.Label + "]]"
	}
	h := first.head
	h.Parents, h.Place = nil, "p. "+link(a[0])
	if a[0].Label != z[0].Label {
		h.Place = "pp. " + link(a[0]) + "-" + link(z[0])
	}
	if v, _ := d["Vol"].(int); v > 0 {
		h.Place = "vol. " + strconv.Itoa(v) + ", " + h.Place
	}
	d["Source"], err = s.on(d["P"].(*Page).Title).sourceLine(h, x, short, in)
	return err
}

// shortName makes "3rd Ed" of "Encyclopædia Britannica, third edition".
func shortName(work string) string {
	_, l, ok := strings.Cut(work, ", ")
	if !ok {
		return work
	}
	of := map[string]string{"first": "1st", "second": "2nd", "third": "3rd", "ninth": "9th", "eleventh": "11th", "fourteenth": "14th"}
	if n := of[strings.TrimSuffix(l, " edition")]; n != "" {
		return n + " Ed"
	}
	return l
}

type shortText struct {
	title, body, leaf string
	head              Head
	rev               int64
	words             int
	now               bool // the page shows this text by itself, without ?at=
}

// shortTexts reads the newest text that each page has from an edition.
func (s *Store) shortTexts(ids []int64, edition string) (map[int64]*shortText, error) {
	args := make([]any, len(ids), len(ids)+2)
	for i, id := range ids {
		args[i] = id
	}
	args = append(args, edition, edition+", ")
	rows, err := s.r.Query(`select p.id, p.title, r.id, r.text, r.id=p.rev from pages p join revisions r on r.page=p.id
		where p.id in (?`+strings.Repeat(",?", len(ids)-1)+`) and p.deleted=0 and r.hidden=0 and (r.source=? or instr(r.source,?)=1) order by p.id, r.asof, r.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]*shortText{}
	packed := map[int64][]byte{}
	for rows.Next() {
		var id int64
		x := &shortText{}
		var b []byte
		if err = rows.Scan(&id, &x.title, &x.rev, &b, &x.now); err != nil {
			return nil, err
		}
		out[id], packed[id] = x, b
	}
	for id, x := range out {
		t, err := unpack(packed[id])
		if err != nil {
			return nil, err
		}
		x.body, x.leaf = afterPlace(t)
		if h, body, ok := parseHead(t); ok {
			x.head, x.body = h, strings.TrimSpace(body)
		}
	}
	return out, rows.Err()
}

var leafLink = regexp.MustCompile(`\b(?:pp?\.|pages?)\s+(\[\[[^\]]*\]\]|\[[^\]]*\]\([^)\s]*\)|\d+)`)

// afterPlace gives a text without the lines that say where it comes from, and the link to its printed page.
func afterPlace(text string) (body, leaf string) {
	_, body = split(text)
	lines := strings.Split(body, "\n")
	for i, l := range lines[:min(24, len(lines))] {
		if !strings.HasPrefix(l, "[[") || mapLeaf.FindString(l) == "" && mapVolume.FindString(l) == "" {
			continue
		}
		if m := leafLink.FindStringSubmatch(l); m != nil {
			leaf = m[1]
		}
		return strings.TrimSpace(strings.Join(lines[i+1:], "\n")), leaf
	}
	return strings.TrimSpace(body), ""
}

var capitals = regexp.MustCompile(`^(?:\p{Lu}[\p{Lu}'’\-]+|\p{Lu}\.?)(?:[ -]+\p{Lu}[\p{Lu}'’\-]+)*`)

// opening finds the capitals at the start of the first paragraph, below any headings: its headword in print.
func opening(body string) string {
	for strings.HasPrefix(body, "#") {
		_, body, _ = strings.Cut(body, "\n")
		body = strings.TrimSpace(body)
	}
	m := capitals.FindString(body)
	if rest := body[len(m):]; len(m) < 2 || rest != "" && rest[0] >= 'a' && rest[0] <= 'z' { // STERN-Mast
		if i := strings.LastIndexAny(m, " -"); i > 1 {
			return m[:i]
		}
		return ""
	}
	return m
}

func shortWords(text string) (int, string) {
	body, _ := afterPlace(text)
	return len(strings.Fields(plain(body))), opening(body)
}

// shortBody lays out one entry, with its headword as the link to its own address.
func (s *Server) shortBody(x *shortText, row shortRow) (template.HTML, error) {
	h, err := s.on(x.title).render(x.body)
	if err != nil {
		return "", err
	}
	t := headingId.ReplaceAllString(string(h), "$1")
	to := pageURL(x.title)
	if row.At != "" {
		to += "?at=" + url.QueryEscape(row.At)
	}
	name := opening(x.body)
	link := func(n string) string {
		return `<a class="hw" href="` + template.HTMLEscapeString(to) + `">` + template.HTMLEscapeString(n) + `</a>`
	}
	at := firstPara.FindStringIndex(t)
	if at == nil {
		return template.HTML("<p>" + link(row.Name) + "</p>" + t), nil
	}
	rest := t[at[1]:]
	if e := template.HTMLEscapeString(name); name != "" && strings.HasPrefix(rest, e) {
		return template.HTML(t[:at[1]] + link(name) + rest[len(e):]), nil
	}
	return template.HTML(t[:at[1]] + link(row.Name) + ". " + rest), nil
}
