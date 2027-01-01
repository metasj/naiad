//go:build !no_boxes

package main

import (
	"bytes"
	"database/sql"
	"fmt"
	"html/template"
	"net/http"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
	"go.abhg.dev/goldmark/wikilink"
)

func init() {
	plainBoxes = false
	register(Module{Name: "boxes",
		Markdown: func(s *Server, exist map[string]bool) []goldmark.Option {
			return []goldmark.Option{goldmark.WithParserOptions(parser.WithBlockParsers(util.Prioritized(boxParser{}, 650)), parser.WithASTTransformers(util.Prioritized(navBoxes{}, 400))),
				goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(boxRenderer{s, exist}, 199)))}
		},
		Data: func(_ *Server, _ *http.Request, _ *User, page string, d map[string]any) error {
			if page == "view" {
				d["Body"] = template.HTML(markSelf([]byte(d["Body"].(template.HTML)), d["P"].(*Page).Title))
			}
			return nil
		}})
}

// ---- Infoboxes and navigation boxes
//
// A box is data in the page's text, one "Label: value" on each line:
//
//	> [!infobox] Plough
//	> image: ![[plough.jpg]]
//	> caption: A swing plough
//	> ## Use
//	> Used for: [[Tillage]]
//
// This is Obsidian's notation for callouts.
//
// All infoboxes share one layout, and so do all navigation boxes. A navigation
// box stands on an ordinary page, such as Crops of Europe, and ![[Crops of Europe]] shows it elsewhere.

var (
	boxTop = regexp.MustCompile(`^ {0,3}> ?\[!(?i:(infobox|navbox))\][+-]?[ \t]*`)
	// Themes for Obsidian put headings and tables into [!infobox]. Such a box is no data, so it stays a quotation.
	boxOther       = regexp.MustCompile(`^(?: {0,3}>.*\n)*? {0,3}> ?(?:\||#{3,6} |# )`)
	boxMark        = regexp.MustCompile(`^ {0,3}> ?`)
	boxLinkedField = regexp.MustCompile(`^[ \t]*\[\[[^\[\]\r\n|]+(?:\|[^\[\]\r\n]+)?\]\][ \t]*:`)
	boxKind        = ast.NewNodeKind("Box")
	rowKind        = ast.NewNodeKind("BoxRow")
	labelKind      = ast.NewNodeKind("BoxLabel")
	navKind        = ast.NewNodeKind("NavBox")
)

type box struct {
	ast.BaseBlock
	class string
}
type boxRow struct {
	ast.BaseBlock
	label string
	role  string // title, image, caption, section, field, or wide: a line without a label
}
type boxLabel struct{ ast.BaseBlock }
type navBox struct {
	ast.BaseBlock
	title string
}

func (*box) Kind() ast.NodeKind                { return boxKind }
func (b *box) Dump(src []byte, level int)      { ast.DumpHelper(b, src, level, nil, nil) }
func (*boxRow) Kind() ast.NodeKind             { return rowKind }
func (b *boxRow) Dump(src []byte, level int)   { ast.DumpHelper(b, src, level, nil, nil) }
func (*boxLabel) Kind() ast.NodeKind           { return labelKind }
func (b *boxLabel) Dump(src []byte, level int) { ast.DumpHelper(b, src, level, nil, nil) }
func (*navBox) Kind() ast.NodeKind             { return navKind }
func (b *navBox) Dump(src []byte, level int)   { ast.DumpHelper(b, src, level, nil, nil) }

type boxParser struct{}

func (boxParser) Trigger() []byte { return []byte{'>'} }
func (boxParser) Open(_ ast.Node, r text.Reader, _ parser.Context) (ast.Node, parser.State) {
	line, seg := r.PeekLine()
	m := boxTop.FindSubmatch(line)
	if m == nil || boxOther.Match(r.Source()[seg.Stop:]) {
		return nil, parser.NoChildren
	}
	b := &box{class: strings.ToLower(string(m[1]))}
	b.add(r, "", "title", text.NewSegment(seg.Start+len(m[0]), seg.Stop))
	return b, parser.NoChildren
}
func (boxParser) Continue(n ast.Node, r text.Reader, _ parser.Context) parser.State {
	line, seg := r.PeekLine()
	skip := len(boxMark.Find(line))
	if skip == 0 {
		return parser.Close
	}
	label, role, from := rowOf(string(line[skip:]))
	row := n.(*box).add(r, label, role, text.NewSegment(seg.Start+skip+from, seg.Stop))
	if row != nil && role == "field" && strings.HasPrefix(label, "[[") {
		l := &boxLabel{}
		v := text.NewSegment(seg.Start+skip, seg.Start+skip+from-1)
		v = v.TrimLeftSpace(r.Source())
		l.Lines().Append(v.TrimRightSpace(r.Source()))
		row.AppendChild(row, l)
	}
	return parser.Continue | parser.NoChildren
}

// add puts a line below the others, unless it has no value.
func (b *box) add(r text.Reader, label, role string, v text.Segment) *boxRow {
	v = v.TrimLeftSpace(r.Source())
	v = v.TrimRightSpace(r.Source())
	if v.IsEmpty() {
		return nil
	}
	row := &boxRow{label: label, role: role}
	row.Lines().Append(v)
	b.AppendChild(b, row)
	return row
}
func (boxParser) Close(ast.Node, text.Reader, parser.Context) {}
func (boxParser) CanInterruptParagraph() bool                 { return true }
func (boxParser) CanAcceptIndentedLine() bool                 { return false }

// rowOf reads one line of a box: its label, its role and where its value starts.
func rowOf(line string) (label, role string, from int) {
	if t := strings.TrimLeft(line, " \t"); strings.HasPrefix(t, "## ") {
		return "", "section", len(line) - len(t) + 3
	}
	i := strings.IndexByte(line, ':')
	if end := boxLinkedField.FindStringIndex(line); end != nil {
		i = end[1] - 1
	} else if i < 1 || strings.Contains(line[:i], "[") {
		return "", "wide", 0
	}
	if i+1 < len(line) && !strings.ContainsRune(" \t\r\n", rune(line[i+1])) {
		return "", "wide", 0
	}
	label = strings.TrimSpace(line[:i])
	switch label {
	case "title", "image", "caption":
		return "", label, i + 1
	}
	return label, "field", i + 1
}

// boxOf cuts the first navigation box out of the text of a page.
func boxOf(src string) string {
	_, body := split(src)
	var out []string
	for _, l := range strings.SplitAfter(body, "\n") {
		if len(out) == 0 {
			if m := boxTop.FindStringSubmatch(l); m != nil && strings.EqualFold(m[1], "navbox") {
				out = append(out, l)
			}
			continue
		}
		if !boxMark.MatchString(l) {
			break
		}
		out = append(out, l)
	}
	return strings.Join(out, "")
}

// navOf gives the title in ![[TITLE]] when it stands alone in a paragraph.
func navOf(p *ast.Paragraph) (string, bool) {
	if p.ChildCount() != 1 {
		return "", false
	}
	l, ok := p.FirstChild().(*wikilink.Node)
	if !ok || !l.Embed || len(l.Fragment) > 0 || len(l.Target) == 0 || imageRe.Match(l.Target) {
		return "", false
	}
	return cleanTitle(string(l.Target)), true
}

type navBoxes struct{}

func (navBoxes) Transform(doc *ast.Document, _ text.Reader, _ parser.Context) {
	for n := doc.FirstChild(); n != nil; {
		next := n.NextSibling()
		if p, ok := n.(*ast.Paragraph); ok {
			if t, ok := navOf(p); ok {
				doc.ReplaceChild(doc, n, &navBox{title: t})
			}
		}
		n = next
	}
}

type boxRenderer struct {
	s     *Server
	exist map[string]bool
}

func (b boxRenderer) RegisterFuncs(r renderer.NodeRendererFuncRegisterer) {
	r.Register(boxKind, func(w util.BufWriter, _ []byte, n ast.Node, enter bool) (ast.WalkStatus, error) {
		if enter {
			fmt.Fprintf(w, "<div class=\"%s\"><table>\n", n.(*box).class)
		} else {
			w.WriteString("</table></div>\n")
		}
		return ast.WalkContinue, nil
	})
	r.Register(rowKind, b.row)
	r.Register(labelKind, func(w util.BufWriter, _ []byte, _ ast.Node, enter bool) (ast.WalkStatus, error) {
		if enter {
			w.WriteString(`<th scope="row">`)
		} else {
			w.WriteString(`</th><td>`)
		}
		return ast.WalkContinue, nil
	})
	r.Register(navKind, func(w util.BufWriter, _ []byte, n ast.Node, enter bool) (ast.WalkStatus, error) {
		if enter {
			return ast.WalkSkipChildren, b.s.navigation(w, n.(*navBox).title)
		}
		return ast.WalkContinue, nil
	})
}

func (b boxRenderer) row(w util.BufWriter, src []byte, node ast.Node, enter bool) (ast.WalkStatus, error) {
	n := node.(*boxRow)
	if n.role == "section" { // a heading needs something below it
		if next, ok := n.NextSibling().(*boxRow); !ok || next.role == "section" {
			return ast.WalkSkipChildren, nil
		}
	}
	open, end := `<td colspan="2" class="`+n.role+`">`, "</td></tr>\n"
	switch n.role {
	case "title", "section":
		open, end = `<th colspan="2" class="`+n.role+`">`, "</th></tr>\n"
	case "field":
		if _, linked := n.FirstChild().(*boxLabel); linked {
			open = ""
		} else {
			open = `<th scope="row">` + string(util.EscapeHTML([]byte(n.label))) + `</th><td>`
		}
	}
	if !enter {
		w.WriteString(end)
		return ast.WalkContinue, nil
	}
	w.WriteString("<tr>" + open)
	if n.role == "image" {
		if l, ok := n.FirstChild().(*wikilink.Node); ok && imageRe.Match(l.Target) {
			embedImage(b.s, w, string(l.Target), boxImage, b.exist[fold(string(l.Target))])
			return ast.WalkSkipChildren, nil
		}
	}
	return ast.WalkContinue, nil
}

const boxImage = "260" // pixels

// boxPage finds the page that a title in a text leads to, also when that page was renamed.
func (s *Server) boxPage(title string) (*Page, error) {
	for hops := 0; ; hops++ {
		if _, to, err := leadOn(s, []string{fold(title)}); err != nil {
			return nil, err
		} else if t, _, _ := strings.Cut(to[fold(title)], "#"); t != "" {
			title = t
		}
		p, err := s.find(title)
		if err != nil || p.Deleted {
			return p, err
		}
		var hidden bool
		if p.Text, hidden, err = s.text(p.Rev); err != nil || hidden {
			p.Text = ""
			return p, err
		}
		if t, _ := redirectOf(p.Text); t != "" && hops < 3 {
			title = t
			continue
		}
		return p, nil
	}
}

// navigation shows the box that stands on another page, or a link to that page if it has none.
func (s *Server) navigation(w util.BufWriter, title string) error {
	p, err := s.boxPage(title)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	there := err == nil && !p.Deleted
	to := title
	if there {
		to = p.Title
	}
	href := string(util.EscapeHTML([]byte(pageURL(to))))
	if there {
		if src := boxOf(p.Text); src != "" {
			h, err := s.renderInside(src)
			if err != nil {
				return err
			}
			w.WriteString(strings.Replace(string(h), "</table></div>", `</table><a class="edit" href="`+href+`">About this box</a></div>`, 1))
			return nil
		}
	}
	class := ""
	if !there {
		class = ` class="new"`
	}
	fmt.Fprintf(w, "<p><a href=\"%s\"%s>%s</a></p>\n", href, class, util.EscapeHTML([]byte(title)))
	return nil
}

// markSelf makes the link to the page being read stand out in its navigation boxes.
func markSelf(html []byte, title string) []byte {
	link := []byte(`<a href="` + string(util.EscapeHTML([]byte(pageURL(title)))) + `">`)
	for at := 0; ; {
		i := bytes.Index(html[at:], []byte(`<div class="navbox">`))
		if i < 0 {
			return html
		}
		at += i
		end := bytes.Index(html[at:], []byte("</table>"))
		if end < 0 {
			return html
		}
		part := bytes.ReplaceAll(html[at:at+end], link, bytes.Replace(link, []byte("<a "), []byte(`<a aria-current="page" `), 1))
		html = append(append(append([]byte{}, html[:at]...), part...), html[at+end:]...)
		at += len(part)
	}
}
