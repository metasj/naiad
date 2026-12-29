//go:build !no_cites

package main

import (
	"bytes"
	"database/sql"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	fn "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// ---- Citations
//
// [@eb3, 4:308] cites page 308 of volume 4 of the source eb3, which is described once, on the page
// d:source/eb3. Its first paragraph is what readers see in the list of references. A table can say for each
// volume when it was published and where its page images are:
//
//	| Volume | Published | Page images |
//	| --- | --- | --- |
//	| 4 | 1797 | https://digital.nls.uk/{1=189156734+12 97=189157910} |
//
// {} stands for the number of the page. {1=100 97=300} says that page 1 is image 100, page 2 is 101, and so
// on until page 97, which is 300; with +12 the images count in steps of 12.
//
// In a text, all places in one source stand below it in the list, as 1.1 and 1.2. As the first line of an
// article, the citation says where the article comes from: "work:" at the top of the source's page names the
// page about the work, and the module sources makes its line above the title. The notation is Pandoc's.

func init() {
	longNotes = expandNotes
	register(Module{Name: "cites", Markdown: citations,
		Index: func(tx *sql.Tx, page int64, title, text string) error { // so that a source's page knows who cites it
			for _, k := range citedIn(text) {
				n, err := nameID(tx, fold(sourcePages+k))
				if err != nil {
					return err
				}
				if _, err = tx.Exec(`insert or ignore into links values(?,?)`, n, page); err != nil {
					return err
				}
			}
			return nil
		}})
}

const (
	sourcePages = "d:source/"
	mostSources = 500 // in one text; more stay as they are written
)

var (
	citeRe     = regexp.MustCompile(`^\[@[\pL\pN_][^\]\[\n]*\]`)
	citeKey    = regexp.MustCompile(`^@([\pL\pN_](?:[\pL\pN_:.#$%&+?<>~/-]*[\pL\pN_])?)(?:,?\s+(.*))?$`)
	anyCite    = regexp.MustCompile(`\[@[\pL\pN_][^\]\[\n]*\]`)
	wholeNote  = regexp.MustCompile(`(?m)^((?:\[\[[^\]\n]+\]\]\. )*)(\[@[\pL\pN_][^\]\[;\n]*\])\.?(?: (\S.*))?$`)
	volumeWord = regexp.MustCompile(`^vols?\. ?(\S+?)[,:] ?`)
	pageWord   = regexp.MustCompile(`^pp?\. ?`)
	placeRe    = regexp.MustCompile(`^(?:(\d+|\pL[^:]*):)?(\d+|[ivxlc]+)(?:[-–](\d+|[ivxlc]+))?$`)
	runsRe     = regexp.MustCompile(`\{([^{}]*)\}`)
)

type cited struct{ Key, Place string }

// citesOf reads "[@eb3, 4:308; @eb1, 2:45]".
func citesOf(t string) (l []cited) {
	for _, x := range strings.Split(strings.Trim(t, "[]"), ";") {
		m := citeKey.FindStringSubmatch(strings.TrimSpace(x))
		if m == nil {
			return nil
		}
		l = append(l, cited{m[1], strings.Join(strings.Fields(m[2]), " ")})
	}
	return
}

func citedIn(t string) (l []string) {
	if !strings.Contains(t, "[@") {
		return
	}
	for _, m := range anyCite.FindAllString(t, -1) {
		for _, c := range citesOf(m) {
			if !slices.Contains(l, c.Key) && len(l) < mostSources {
				l = append(l, c.Key)
			}
		}
	}
	return
}

// ---- The pages about sources

type record struct {
	Title, Says string // Says is the first paragraph
	Work        string // the title of the page about the work, without its subwiki
	Volumes     map[string]*volume
	rev         int64
}

type volume struct {
	Year string
	To   string // the address of a page image, with {} for its number
	runs []run
}

type run struct{ page, image, step int }

var (
	workLine = regexp.MustCompile(`(?m)^work:[ \t]*"?(.+?)"?[ \t]*$`)
	runRe    = regexp.MustCompile(`^(\d+)=(\d+)(?:\+(\d+))?$`)
	records  sync.Map // recordKey to *record
)

type recordKey struct {
	db    *sql.DB
	title string
}

// record gives what the page about a source says, or nil if there is none.
func (s *Store) record(key string) (*record, error) {
	p, err := s.find(sourcePages + key)
	if err == sql.ErrNoRows || err == nil && p.Deleted {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	k := recordKey{s.r, p.Title}
	if x, ok := records.Load(k); ok && x.(*record).rev == p.Rev {
		return x.(*record), nil
	}
	t, hidden, err := s.text(p.Rev)
	if err != nil || hidden {
		return nil, err
	}
	x := readRecord(p.Title, t)
	x.rev = p.Rev
	records.Store(k, x)
	return x, nil
}

func readRecord(title, t string) *record {
	x := &record{Title: title, Volumes: map[string]*volume{}}
	head, body := split(t)
	if m := workLine.FindStringSubmatch(head); m != nil {
		x.Work = m[1]
		if _, w, ok := strings.Cut(m[1], "/"); ok {
			x.Work = w
		}
	}
	name := ""
	for _, p := range strings.Split(body, "\n\n") {
		p = strings.TrimSpace(p)
		if h, ok := strings.CutPrefix(p, "# "); ok {
			name, p, _ = strings.Cut(h, "\n")
			p = strings.TrimSpace(p)
		}
		if p != "" && x.Says == "" && p[0] != '|' && p[0] != '#' {
			x.Says = strings.Join(strings.Fields(p), " ")
		}
	}
	if x.Says == "" {
		if x.Says = name; name == "" {
			x.Says = strings.TrimPrefix(title, sourcePages)
		}
	}
	var cols []string
	for _, l := range strings.Split(body, "\n") {
		if l = strings.TrimSpace(l); !strings.HasPrefix(l, "|") {
			cols = nil
			continue
		}
		cells := strings.Split(strings.Trim(l, "|"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		if cols == nil {
			if cols = cells; strings.ToLower(cells[0]) != "volume" {
				cols = []string{""}
			}
			continue
		}
		if cols[0] == "" || strings.HasPrefix(cells[0], "-") && len(cells) > 1 && strings.HasPrefix(cells[1], "-") {
			continue
		}
		v := &volume{}
		for i, c := range cells[1:] {
			if i+1 >= len(cols) {
				break
			}
			switch strings.ToLower(cols[i+1]) {
			case "published":
				v.Year = c
			case "page images":
				v.To = c
				if m := runsRe.FindStringSubmatch(c); m != nil && m[1] != "" {
					v.To = strings.Replace(c, m[0], "{}", 1)
					for _, r := range strings.Fields(strings.ReplaceAll(m[1], ",", " ")) {
						if n := runRe.FindStringSubmatch(r); n != nil {
							y := run{toInt(n[1]), toInt(n[2]), 1}
							if n[3] != "" {
								y.step = toInt(n[3])
							}
							v.runs = append(v.runs, y)
						}
					}
				}
			}
		}
		x.Volumes[cells[0]] = v
	}
	return x
}

// image gives the address of a page's image, or the title of a page of this wiki.
func (v *volume) image(page string) string {
	if v == nil || !strings.Contains(v.To, "{}") {
		return ""
	}
	if len(v.runs) > 0 {
		n, err := strconv.Atoi(page)
		i := len(v.runs) - 1
		for i >= 0 && v.runs[i].page > n {
			i--
		}
		if err != nil || i < 0 {
			return ""
		}
		page = strconv.Itoa(v.runs[i].image + (n-v.runs[i].page)*v.runs[i].step)
	}
	return strings.Replace(v.To, "{}", page, 1)
}

// place writes "4:308-310, 5:2" in Markdown: "vol. 4, pp. [308](URL)-[310](URL); vol. 5, p. [2](URL)". year is
// that of the last volume. What it can't read stays as it is.
func (x *record) place(t string) (out, year string) {
	if m := volumeWord.FindStringSubmatch(t); m != nil {
		t = m[1] + ":" + t[len(m[0]):]
		if i := strings.IndexByte(t, ':') + 1; pageWord.MatchString(t[i:]) {
			t = t[:i] + pageWord.ReplaceAllString(t[i:], "")
		}
	} else {
		t = pageWord.ReplaceAllString(t, "")
	}
	link := func(v *volume, p string) string {
		to := v.image(p)
		switch {
		case to == "":
			return p
		case strings.Contains(to, "://"):
			return "[" + p + "](" + to + ")"
		}
		return "[[" + to + "|" + p + "]]"
	}
	type part struct {
		vol   string
		pages []string
		many  bool
	}
	var l []part
	for _, one := range strings.Split(t, ",") {
		m := placeRe.FindStringSubmatch(strings.TrimSpace(one))
		if m == nil {
			return t, ""
		}
		if m[1] != "" || len(l) == 0 {
			l = append(l, part{vol: m[1]})
		}
		y := &l[len(l)-1]
		v := x.Volumes[y.vol]
		if v != nil && v.Year != "" {
			year = v.Year
		}
		p := link(v, m[2])
		if m[3] != "" {
			p += "-" + link(v, m[3])
			y.many = true
		}
		y.pages = append(y.pages, p)
	}
	var parts []string
	for _, y := range l {
		p := "p. "
		if y.many || len(y.pages) > 1 {
			p = "pp. "
		}
		if p += strings.Join(y.pages, ", "); y.vol != "" {
			if p = y.vol + ", " + p; toInt(y.vol) > 0 { // others say what they are, such as "Supplement"
				p = "vol. " + p
			}
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, "; "), year
}

// ---- Above articles

// expandNotes writes lines such as "[@eb3, 4:308]" as the longer ones that the module sources reads:
// "[[Encyclopædia Britannica, third edition]], vol. 4, p. [308](URL). Published 1797."
func expandNotes(s *Store, t string) string {
	if !strings.Contains(t, "[@") {
		return t
	}
	return wholeNote.ReplaceAllStringFunc(t, func(l string) string {
		m := wholeNote.FindStringSubmatch(l)
		c := citesOf(m[2])
		if len(c) != 1 || c[0].Place == "" {
			return l
		}
		x, err := s.record(c[0].Key)
		if err != nil || x == nil || x.Work == "" {
			return l
		}
		place, year := x.place(c[0].Place)
		if !strings.Contains(place, "p. ") && !strings.Contains(place, "pp. ") {
			return l
		}
		out := m[1] + "[[" + x.Work + "]], " + place + "."
		out += strings.TrimRight(" Published "+year, " ") + "."
		if m[3] != "" {
			out += " " + m[3]
		}
		return out
	})
}

// ---- In texts

var (
	citeNode   = ast.NewNodeKind("Cite")
	sourceNode = ast.NewNodeKind("CiteSource")
	citesKey   = parser.NewContextKey()
)

type cite struct {
	ast.BaseInline
	l []*use
}

// use is one place of a source at one point of the text.
type use struct {
	x     *citeSource
	place int // in x.places, or -1
	n     int // which use of x this is
}

type citeSource struct {
	ast.BaseBlock
	key    string
	rec    *record
	n      int // its number in the list
	places []string
	uses   []*use
	says   string
	html   []string // the places
}

func (*cite) Kind() ast.NodeKind                 { return citeNode }
func (n *cite) Dump(src []byte, level int)       { ast.DumpHelper(n, src, level, nil, nil) }
func (*citeSource) Kind() ast.NodeKind           { return sourceNode }
func (n *citeSource) Dump(src []byte, level int) { ast.DumpHelper(n, src, level, nil, nil) }

type citeParser struct{ s *Server }

func citations(s *Server, _ map[string]bool) []goldmark.Option {
	if strings.HasPrefix(s.page, sourcePages) { // a source's own words don't cite
		return nil
	}
	return []goldmark.Option{
		goldmark.WithParserOptions(parser.WithInlineParsers(util.Prioritized(citeParser{s}, 90)), parser.WithASTTransformers(util.Prioritized(citeLists{s}, 1000))),
		goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(citeRenderer{}, 198)))}
}

func (citeParser) Trigger() []byte { return []byte{'['} }
func (p citeParser) Parse(_ ast.Node, block text.Reader, pc parser.Context) ast.Node {
	line, _ := block.PeekLine()
	m := citeRe.Find(line)
	if m == nil {
		return nil
	}
	all, _ := pc.Get(citesKey).(map[string]*citeSource)
	if all == nil {
		all = map[string]*citeSource{}
		pc.Set(citesKey, all)
	}
	n := &cite{}
	l := citesOf(string(m))
	for _, c := range l { // all of them, or it stays as it is written
		if all[c.Key] == nil {
			if len(all) >= mostSources {
				return nil
			}
			x := &citeSource{key: c.Key}
			x.rec, _ = p.s.record(c.Key)
			all[c.Key] = x
		}
		if all[c.Key].rec == nil {
			return nil
		}
	}
	if len(l) == 0 {
		return nil
	}
	for _, c := range l {
		x := all[c.Key]
		u := &use{x: x, place: -1, n: len(x.uses) + 1}
		if c.Place != "" {
			if u.place = slices.Index(x.places, c.Place); u.place < 0 {
				u.place = len(x.places)
				x.places = append(x.places, c.Place)
			}
		}
		x.uses = append(x.uses, u)
		n.l = append(n.l, u)
	}
	block.Advance(len(m))
	return n
}

// citeLists puts the sources into the list of footnotes, and numbers both in the order of the text.
type citeLists struct{ s *Server }

func (c citeLists) Transform(doc *ast.Document, _ text.Reader, pc parser.Context) {
	if pc.Get(citesKey) == nil {
		return
	}
	var list *fn.FootnoteList
	for n := doc.LastChild(); n != nil && list == nil; n = n.PreviousSibling() {
		list, _ = n.(*fn.FootnoteList)
	}
	if list == nil {
		list = fn.NewFootnoteList()
		doc.AppendChild(doc, list)
	}
	var order []ast.Node
	notes, seen := map[int]*fn.Footnote{}, map[int]int{}
	for n := list.FirstChild(); n != nil; n = n.NextSibling() {
		if f, ok := n.(*fn.Footnote); ok {
			notes[f.Index] = f
		}
	}
	number := func(from ast.Node) {
		ast.Walk(from, func(n ast.Node, in bool) (ast.WalkStatus, error) {
			if !in {
				return ast.WalkContinue, nil
			}
			switch n := n.(type) {
			case *fn.FootnoteList:
				return ast.WalkSkipChildren, nil
			case *fn.FootnoteLink:
				if f := notes[n.Index]; f != nil && seen[n.Index] == 0 {
					order = append(order, f)
					seen[n.Index] = len(order)
				}
			case *cite:
				for _, u := range n.l {
					if u.x.n == 0 {
						order = append(order, u.x)
						u.x.n = len(order)
					}
				}
			}
			return ast.WalkContinue, nil
		})
	}
	number(doc)
	for i := 0; i < len(order); i++ { // what the notes cite comes after them
		if f, ok := order[i].(*fn.Footnote); ok {
			number(f)
		}
	}
	if len(order) == 0 { // the only ones were in something that is not shown
		if list.ChildCount() == 0 {
			doc.RemoveChild(doc, list)
		}
		return
	}
	ast.Walk(doc, func(n ast.Node, in bool) (ast.WalkStatus, error) {
		if in {
			switch n := n.(type) {
			case *fn.FootnoteLink:
				n.Index = seen[n.Index]
			case *fn.FootnoteBacklink:
				n.Index = seen[n.Index]
			case *fn.Footnote:
				n.Index = seen[n.Index]
			}
		}
		return ast.WalkContinue, nil
	})
	list.RemoveChildren(list)
	for _, n := range order {
		list.AppendChild(list, n)
		if x, ok := n.(*citeSource); ok {
			on := *c.s
			on.page = x.rec.Title
			x.says = on.inLine(x.rec.Says)
			for _, p := range x.places {
				t, _ := x.rec.place(p)
				x.html = append(x.html, on.inLine(t))
			}
		}
	}
}

// inLine lays out one line inside a text that is being laid out.
func (s *Server) inLine(t string) string {
	h, err := s.renderInside(t)
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(string(h)), "<p>"), "</p>")
}

type citeRenderer struct{}

func (r citeRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(citeNode, r.cite)
	reg.Register(sourceNode, r.source)
}

func (x *citeSource) id(place int) string {
	if place < 0 || len(x.places) < 2 {
		return fmt.Sprintf("cite:%d", x.n)
	}
	return fmt.Sprintf("cite:%d.%d", x.n, place+1)
}

func (citeRenderer) cite(w util.BufWriter, _ []byte, n ast.Node, in bool) (ast.WalkStatus, error) {
	if in {
		for _, u := range n.(*cite).l {
			id := u.x.id(u.place)
			fmt.Fprintf(w, `<sup id="citeref:%d-%d"><a href="#%s" class="footnote-ref" role="doc-noteref">%s</a></sup>`, u.x.n, u.n, id, id[5:])
		}
	}
	return ast.WalkContinue, nil
}

func (citeRenderer) source(w util.BufWriter, _ []byte, n ast.Node, in bool) (ast.WalkStatus, error) {
	if !in {
		return ast.WalkContinue, nil
	}
	x := n.(*citeSource)
	back := func(place int) string {
		var b bytes.Buffer
		for _, u := range x.uses {
			if u.place == place || len(x.places) == 1 {
				fmt.Fprintf(&b, ` <a href="#citeref:%d-%d" class="footnote-backref" role="doc-backlink">&#x21a9;&#xfe0e;</a>`, x.n, u.n)
			}
		}
		return b.String()
	}
	fmt.Fprintf(w, `<li id="cite:%d"><p>%s`, x.n, x.says)
	if len(x.places) == 1 {
		fmt.Fprintf(w, " %s.%s</p></li>\n", strings.ToUpper(x.html[0][:min(1, len(x.html[0]))])+x.html[0][min(1, len(x.html[0])):], back(0))
		return ast.WalkContinue, nil
	}
	fmt.Fprintf(w, "%s</p>", back(-1))
	if len(x.places) > 1 {
		fmt.Fprint(w, `<ul class="places">`)
		for i, h := range x.html {
			fmt.Fprintf(w, `<li id="%s"><span class="dim">%d.%d</span> %s.%s</li>`, x.id(i), x.n, i+1, h, back(i))
		}
		fmt.Fprint(w, "</ul>")
	}
	fmt.Fprintln(w, "</li>")
	return ast.WalkContinue, nil
}

func toInt(t string) int { n, _ := strconv.Atoi(t); return n }
