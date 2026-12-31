//go:build !no_subwikis

package main

import (
	"database/sql"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// ---- What pages say about the pages under them
//
// A block in the text of a page is made anew from the wiki, with settings that editors can change:
//
//	> [!contents]
//	> of: Britannica
//	> show: 60
//
// lists the pages under Britannica, and [!map] of the module map draws them. Without "of" it is about the page it
// stands on, and on X/Contents about X. On a page that has other pages under it and none of these blocks, the
// standard one follows the text. X/Contents has the standard text until someone writes it. The standard
// texts are wiki pages too, in d:template.

const templates = "d:template/"

// standardTexts are used where the wiki has no such page in d:template.
var standardTexts = map[string]string{
	"Contents":             "# Contents\n\n> [!contents]\n",
	"Overview":             "## Pages\n\n> [!contents]\n> show: 60\n",
	"Overview (published)": "> [!map]\n",
	"Overview (view)":      "> [!map]\n",
}

// liveBlocks write a block about the pages under of, or about the whole wiki where of is empty.
var liveBlocks = map[string]func(s *Server, w util.BufWriter, of string, set map[string]string) error{"contents": contentsBlock}

var (
	liveOpen = regexp.MustCompile(`^ {0,3}> ?\[!(?i:(contents|map))\]`)
	liveAny  = regexp.MustCompile(`(?m)^ {0,3}> ?\[!(?i:contents|map)\]`)
	liveKind = ast.NewNodeKind("Live")
)

type liveBlock struct {
	ast.BaseBlock
	kind string
	set  map[string]string
}

func (*liveBlock) Kind() ast.NodeKind                                { return liveKind }
func (b *liveBlock) Dump(src []byte, level int)                      { ast.DumpHelper(b, src, level, nil, nil) }
func (*liveBlock) Trigger() []byte                                   { return []byte{'>'} }
func (*liveBlock) CanInterruptParagraph() bool                       { return true }
func (*liveBlock) CanAcceptIndentedLine() bool                       { return false }
func (*liveBlock) RegisterFuncs(renderer.NodeRendererFuncRegisterer) {}
func (*liveBlock) Open(_ ast.Node, r text.Reader, _ parser.Context) (ast.Node, parser.State) {
	line, _ := r.PeekLine()
	m := liveOpen.FindSubmatch(line)
	if m == nil || liveBlocks[strings.ToLower(string(m[1]))] == nil {
		return nil, parser.NoChildren
	}
	return &liveBlock{kind: strings.ToLower(string(m[1])), set: map[string]string{}}, parser.NoChildren
}
func (*liveBlock) Continue(n ast.Node, r text.Reader, _ parser.Context) parser.State {
	line, _ := r.PeekLine()
	m := calloutLine.FindStringSubmatch(strings.TrimRight(string(line), "\r\n"))
	if m == nil {
		return parser.Close
	}
	if k, v, ok := strings.Cut(m[1], ":"); ok {
		n.(*liveBlock).set[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
	}
	return parser.Continue | parser.NoChildren
}
func (*liveBlock) Close(ast.Node, text.Reader, parser.Context) {}

var calloutLine = regexp.MustCompile(`^ {0,3}> ?(.*)$`)

type liveRenderer struct{ s *Server }

func (l liveRenderer) RegisterFuncs(r renderer.NodeRendererFuncRegisterer) {
	seen := map[string]bool{} // a page shows one of each kind; the picture is large, and "from" is for one list
	r.Register(liveKind, func(w util.BufWriter, _ []byte, n ast.Node, enter bool) (ast.WalkStatus, error) {
		b := n.(*liveBlock)
		if !enter {
			return ast.WalkContinue, nil
		}
		of, err := l.s.about(b.set["of"])
		if err != nil {
			return ast.WalkStop, err
		}
		if key := b.kind; seen[key] && key == "map" || len(seen) > 20 {
			fmt.Fprintf(w, "<p><a href=\"%s\">%s</a></p>\n", util.EscapeHTML([]byte(pageURL(contentsOf(of)))), util.EscapeHTML([]byte(contentsOf(of))))
			return ast.WalkSkipChildren, nil
		}
		seen[b.kind], seen[b.kind+of] = true, true
		return ast.WalkSkipChildren, liveBlocks[b.kind](l.s, w, of, b.set)
	})
}

func liveMarkdown(s *Server, _ map[string]bool) []goldmark.Option {
	return []goldmark.Option{goldmark.WithParserOptions(parser.WithBlockParsers(util.Prioritized(&liveBlock{}, 640))),
		goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(liveRenderer{s}, 199)))}
}

// isContents tells whether a title is X/Contents or Contents. Such a page is about the wiki, also inside a published work.
func isContents(title string) bool {
	return fold(title[strings.LastIndexByte(title, '/')+1:]) == "contents"
}

func contentsOf(title string) string {
	if title == "" {
		return "Contents"
	}
	return title + "/Contents"
}

// about gives the title of the page whose pages a block is about.
func (s *Server) about(of string) (string, error) {
	of = strings.TrimSuffix(strings.TrimPrefix(cleanTitle(of), "[["), "]]")
	if of == "" {
		if of = s.page; isContents(of) {
			of = of[:max(strings.LastIndexByte(of, '/'), 0)]
		}
		return of, nil
	}
	all, err := s.subwikis()
	if err != nil {
		return "", err
	}
	tries := []string{renamed(all, of)}
	if s.inside != "" {
		tries = append([]string{s.inside + of}, tries...)
	}
	for _, t := range tries {
		if some, err := pagesUnder(s.r, t); err != nil {
			return "", err
		} else if some {
			if p, err := s.find(t); err == nil {
				t = p.Title
			}
			return t, nil
		}
	}
	return tries[len(tries)-1], nil
}

// under gives the names between which all pages under a title stand.
func under(title string) (from, to string) { return fold(title) + "/", fold(title) + "0" }

// pagesUnder tells whether a title has pages under it.
func pagesUnder(q queryer, title string) (some bool, err error) {
	if title == "" {
		return true, nil
	}
	from, to := under(title)
	rows, err := q.Query(`select 1 from names n join pages p on p.name=n.id where n.name>? and n.name<? and p.deleted=0 limit 1`, from, to)
	if err != nil {
		return false, err
	}
	some = rows.Next()
	rows.Close()
	if s, ok := q.(*sql.DB); ok && !some {
		l, err := listedIn(&Store{r: s}, from, to, 1)
		return len(l) > 0, err
	}
	return some, nil
}

// parents gives the titles above a title: a and a/b for a/b/c.
func parents(title string) (l []string) {
	for i, c := range title {
		if c == '/' && i > 0 {
			l = append(l, title[:i])
		}
	}
	return
}

// ---- The list

const (
	contentsShown = 300
	countKept     = 10 * time.Minute // for more than countLive pages
	countLive     = 2000
)

type keptCount struct {
	n  int
	at time.Time
}

var counts sync.Map // the wiki and the title, to keptCount

// countUnder counts the pages under a title. A large number may be some minutes old.
func (s *Store) countUnder(title string) (int, error) {
	key := fmt.Sprintf("%p %s", s.r, fold(title))
	if x, ok := counts.Load(key); ok && time.Since(x.(keptCount).at) < countKept {
		return x.(keptCount).n, nil
	}
	from, to := under(title)
	n := 0
	err := s.r.QueryRow(`select count(*) from names n join pages p on p.name=n.id where n.name>? and n.name<? and p.deleted=0 and n.name<>?`, from, to, from+"contents").Scan(&n)
	if n > countLive && err == nil {
		counts.Store(key, keptCount{n, time.Now()})
	} else {
		counts.Delete(key)
	}
	return n, err
}

// countAway counts the titles under one that are only on a list.
func (s *Store) countAway(title string) (n int, err error) {
	key := fmt.Sprintf("%p away %s", s.r, fold(title))
	if x, ok := counts.Load(key); ok && time.Since(x.(keptCount).at) < countKept {
		return x.(keptCount).n, nil
	}
	from, to := under(title)
	l, err := listedIn(s, from, to, 1<<30)
	if n = len(l); n > countLive && err == nil {
		counts.Store(key, keptCount{n, time.Now()})
	}
	return n, err
}

type entry struct {
	title, name string
	away        bool // it is on a list of the module listed, and its text in another archive
}

// The module listed fills these in: titles that are known but have no page.
var (
	listedIn    = func(s *Store, at, end string, limit int) ([]entry, error) { return nil, nil } // by name, those without a page
	isListed    = func(q queryer, title string) bool { return false }
	startListed = func(s *Store, title string) string { return "" }
)

type keptPages struct {
	last int64 // the newest page then
	at   time.Time
	l    []entry
}

var alone sync.Map // the wiki, to keptPages

// pagesAlone lists the pages that stand under no other and have none under them. A new page is in the list
// at once; one that was deleted or renamed may stay for some minutes.
func (s *Store) pagesAlone(all []Subwiki) ([]entry, error) {
	var last int64
	if err := s.r.QueryRow(`select coalesce(max(id),0) from pages`).Scan(&last); err != nil {
		return nil, err
	}
	if x, ok := alone.Load(s.r); ok && x.(keptPages).last == last && time.Since(x.(keptPages).at) < countKept {
		return x.(keptPages).l, nil
	}
	rows, err := s.r.Query(`select p.title, n.name from pages p join names n on n.id=p.name where p.deleted=0 and instr(p.title,'/')=0 order by n.name limit 100000`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []entry
	for rows.Next() {
		var x entry
		if err = rows.Scan(&x.title, &x.name); err != nil {
			return nil, err
		}
		if named(all, x.title) == nil && !isContents(x.title) {
			l = append(l, x)
		}
	}
	if err = rows.Err(); err == nil {
		alone.Store(s.r, keptPages{last, time.Now(), l})
	}
	return l, err
}

// firstLetters goes through the names between two others from each first letter to the next.
func (s *Store) firstLetters(from, end string) (l []string, err error) {
	page, at := "", from // page is the next one from at on
	for len(l) < 80 {
		if page < at {
			err = s.r.QueryRow(`select n.name from names n join pages p on p.name=n.id where n.name>=? and n.name<? and p.deleted=0 order by n.name limit 1`, at, end).Scan(&page)
			if err == sql.ErrNoRows {
				page = end
			} else if err != nil {
				return nil, err
			}
		}
		name := page
		away, err := listedIn(s, at, end, 1)
		if err != nil {
			return nil, err
		}
		if len(away) > 0 {
			name = min(name, away[0].name)
		}
		if name == end {
			break
		}
		r, _ := utf8.DecodeRuneInString(name[len(from):])
		l = append(l, string(r))
		at = from + string(r) + "\U0010ffff"
	}
	return l, nil
}

func contentsBlock(s *Server, w util.BufWriter, of string, set map[string]string) error {
	show, err := strconv.Atoi(set["show"])
	if err != nil || show > 2000 || show < 0 {
		show = contentsShown
	}
	from, end := under(of)
	all, err := s.subwikis()
	if err != nil {
		return err
	}
	var view *Subwiki
	if x := home(all, of); x != nil && x.View && fold(x.Name) == fold(of) {
		view = x
	}
	h := func(t string) string { return string(util.EscapeHTML([]byte(t))) }
	link := func(title, name string) { fmt.Fprintf(w, `<a href="%s">%s</a>`, h(pageURL(title)), h(name)) }
	fmt.Fprint(w, `<section class="contents">`)
	defer fmt.Fprint(w, "</section>\n")
	if view != nil {
		fmt.Fprint(w, "<ul>")
		for _, n := range view.DrawsOn {
			if x := home(all, renamed(all, n)); x != nil {
				fmt.Fprint(w, "<li>")
				link(contentsOf(x.Name), x.Shown())
				fmt.Fprint(w, "</li>")
			}
		}
		fmt.Fprint(w, "</ul>")
		return nil
	}
	var top []entry // of the whole wiki
	if of == "" {
		from = ""
		if err := s.works(w, all, link); err != nil {
			return err
		}
		if top, err = s.pagesAlone(all); err != nil {
			return err
		}
	} else {
		n, err := s.countUnder(of)
		if err != nil {
			return err
		}
		away, err := s.countAway(of)
		if err != nil {
			return err
		}
		if n+away == 0 {
			fmt.Fprintf(w, `<p class="dim">No pages under %s yet.</p>`, h(of))
			return nil
		}
		fmt.Fprint(w, `<p class="dim">`)
		if n > 0 {
			fmt.Fprint(w, number(n), " pages")
		}
		if away > 0 {
			if n > 0 {
				fmt.Fprint(w, " · ")
			}
			fmt.Fprint(w, number(away), " titles whose text is in another archive")
		}
		if fold(s.page) != fold(contentsOf(of)) {
			fmt.Fprint(w, ` · `)
			link(contentsOf(of), "all of them")
		}
		fmt.Fprint(w, "</p>")
	}
	if show == 0 {
		return nil
	}

	var letters []string
	for _, x := range top {
		if r, _ := utf8.DecodeRuneInString(x.name); len(letters) == 0 || letters[len(letters)-1] != string(r) {
			letters = append(letters, string(r))
		}
	}
	if of != "" {
		if letters, err = s.firstLetters(from, end); err != nil {
			return err
		}
	}
	start := set["from"]
	if s.from != "" {
		start = s.from
	}
	here := pageURL(contentsOf(of)) + "?from="
	if len(letters) > 4 {
		fmt.Fprint(w, `<p class="letters">`)
		for _, l := range letters {
			fmt.Fprintf(w, `<a href="%s">%s</a> `, h(here+url.QueryEscape(l)), h(strings.ToUpper(l)))
		}
		fmt.Fprint(w, "</p>")
	}

	var l []entry
	at := from + fold(start)
	if of != "" {
		rows, err := s.r.Query(`select p.title, n.name from names n join pages p on p.name=n.id where n.name>=? and n.name<? and p.deleted=0 and n.name<>? order by n.name limit ?`, at, end, from+"contents", show+1)
		if err != nil {
			return err
		}
		for rows.Next() {
			var x entry
			if err = rows.Scan(&x.title, &x.name); err != nil {
				return err
			}
			l = append(l, x)
		}
		if err = rows.Close(); err != nil {
			return err
		}
		away, err := listedIn(s.Store, at, end, show+1)
		if err != nil {
			return err
		}
		if len(away) > 0 {
			l = append(l, away...)
			slices.SortFunc(l, func(a, b entry) int { return strings.Compare(a.name, b.name) })
			l = l[:min(len(l), show+1)]
		}
	} else {
		i, _ := slices.BinarySearchFunc(top, at, func(x entry, n string) int { return strings.Compare(x.name, n) })
		l = top[i:min(len(top), i+show+1)]
	}
	more := ""
	if len(l) > show {
		more, l = l[show].name[len(from):], l[:show]
	}
	columns := ""
	if n, err := strconv.Atoi(set["columns"]); err == nil && n > 0 && n < 9 {
		columns = fmt.Sprintf(` style="columns:%d"`, n)
	}
	fmt.Fprintf(w, "<ul%s>", columns)
	for _, x := range l {
		if x.away {
			fmt.Fprint(w, `<li class="away">`)
		} else {
			fmt.Fprint(w, "<li>")
		}
		link(x.title, x.title[min(len(from), len(x.title)):])
		fmt.Fprint(w, "</li>")
	}
	fmt.Fprint(w, "</ul>")
	if more != "" {
		fmt.Fprintf(w, `<p><a href="%s">More</a></p>`, h(here+url.QueryEscape(more)))
	}
	return nil
}

// works lists the pages that have others under them: published works and views with their first paragraph.
func (s *Server) works(w util.BufWriter, all []Subwiki, link func(title, name string)) error {
	var plain []Subwiki
	for _, x := range all {
		if !x.Source && !x.View {
			plain = append(plain, x)
			continue
		}
		about, err := s.on(x.Name).renderInside(x.Rules)
		if err != nil {
			return err
		}
		fmt.Fprint(w, `<section class="topic"><h2>`)
		link(x.Name, x.Shown())
		fmt.Fprint(w, `</h2><div class="dim">`)
		if x.View {
			fmt.Fprint(w, "a view of ", string(util.EscapeHTML([]byte(strings.Join(x.DrawsOn, ", ")))))
		} else {
			n, err := s.countUnder(x.Name)
			if err != nil {
				return err
			}
			link(contentsOf(x.Name), number(n)+" pages")
			fmt.Fprint(w, " · as published")
		}
		fmt.Fprint(w, "</div>", about, "</section>")
	}
	if len(plain) > 0 {
		fmt.Fprint(w, `<h2>Pages with others under them</h2><ul>`)
		for _, x := range plain[:min(len(plain), contentsShown)] {
			n, err := s.countUnder(x.Name)
			if err != nil {
				return err
			}
			fmt.Fprint(w, "<li>")
			link(x.Name, x.Shown())
			fmt.Fprint(w, " (")
			link(contentsOf(x.Name), number(n))
			fmt.Fprint(w, ")</li>")
		}
		fmt.Fprint(w, "</ul>")
	}
	fmt.Fprint(w, "<h2>Other pages</h2>")
	return nil
}

// ---- The standard texts

// standard gives the standard text of that name, and the title of the wiki page for it.
func (s *Store) standard(name, kind string) (text, title string, err error) {
	if kind != "" {
		if _, ok := standardTexts[name+" ("+kind+")"]; ok {
			name += " (" + kind + ")"
		}
	}
	title = templates + name
	p, err := s.find(title)
	if err == nil && !p.Deleted {
		text, _, err = s.text(p.Rev)
	} else if err == nil || err == sql.ErrNoRows {
		text, err = standardTexts[name], nil
	}
	if liveBlocks["map"] == nil && strings.Contains(text, "[!map]") {
		text = standardTexts["Overview"]
	}
	return
}

// kindOf says which standard overview a page has.
func (s *Store) kindOf(all []Subwiki, title string) string {
	switch x := named(all, title); {
	case x != nil && x.View:
		return "view"
	case x != nil && x.Source:
		return "published"
	}
	return ""
}

// startStandard is what the editor begins with on a page that is not there yet.
func startStandard(s *Store, title string) string {
	if t := startListed(s, title); t != "" {
		return t
	}
	if name, ok := strings.CutPrefix(title, templates); ok && standardTexts[name] != "" {
		return standardTexts[name]
	}
	if isContents(title) {
		if t, _, err := s.standard("Contents", ""); err == nil {
			return t
		}
	}
	return basicStart(s, title)
}

// standardData puts the standard text on X/Contents while nobody has written it, and the standard overview
// below the article of a page that has others under it.
func standardData(s *Server, r *http.Request, all []Subwiki, p *Page, d map[string]any) error {
	on := s.on(p.Title)
	on.from = r.URL.Query().Get("from")
	missing := d["Missing"] == true
	if isContents(p.Title) {
		of := p.Title[:max(strings.LastIndexByte(p.Title, '/'), 0)]
		if !missing {
			if on.from == "" {
				return nil
			}
			h, err := on.render(laidOut(s, p))
			d["Body"] = h
			return err
		}
		if some, err := pagesUnder(s.r, of); err != nil || !some {
			return err
		}
		text, title, err := s.standard("Contents", "")
		if err != nil {
			return err
		}
		if d["Body"], err = on.render(text); err != nil {
			return err
		}
		d["Missing"], d["Heading"], d["Standard"] = false, !strings.Contains("\n"+text, "\n# "), title
		return nil
	}
	if missing || d["Old"] == true || hasShort(p.Title) || liveAny.MatchString(p.Text) || fold(p.Title) == "index" {
		return nil
	}
	kind := s.kindOf(all, p.Title)
	if kind != "view" {
		if some, err := pagesUnder(s.r, p.Title); err != nil || !some {
			return err
		}
	}
	text, title, err := s.standard("Overview", kind)
	if err != nil {
		return err
	}
	on.asStandard = true
	h, err := on.render(text)
	if body, ok := d["Body"].(template.HTML); ok && err == nil {
		d["Body"], d["Standard"] = body+h, title
	}
	return err
}
