//go:build !no_embed

package main

import (
	"fmt"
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

// ---- A page shown on another page
//
// ![[Omn]], alone on its line, shows the text of the page Omn there, always the current one. Its links lead where
// they lead on Omn itself. A page shown this way shows no further pages, only links to them, so nothing goes round
// in circles.

const mostEmbeds = 10 // pages shown on one page; the others are links

var embedKind = ast.NewNodeKind("Embed")

type shownPage struct {
	ast.BaseBlock
	page *Page
}

func (*shownPage) Kind() ast.NodeKind { return embedKind }
func (e *shownPage) Dump(src []byte, level int) {
	ast.DumpHelper(e, src, level, map[string]string{"Title": e.page.Title}, nil)
}

type embeds struct{ s *Server }

func init() {
	register(Module{Name: "embed", Markdown: func(s *Server, _ map[string]bool) []goldmark.Option {
		e := embeds{s}
		return []goldmark.Option{goldmark.WithParserOptions(parser.WithASTTransformers(util.Prioritized(e, 90))), // before the navigation boxes
			goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(e, 198)))}
	}})
}

// Transform finds the pages to show. In a text that is itself shown on another page, it fits the headings in below
// those of that page.
func (e embeds) Transform(doc *ast.Document, _ text.Reader, _ parser.Context) {
	n := 0
	for x := doc.FirstChild(); x != nil; {
		next := x.NextSibling()
		if h, ok := x.(*ast.Heading); ok && e.s.embedded {
			if h.Level == 1 { // the title, which stands above already
				doc.RemoveChild(doc, h)
			} else {
				h.Level = min(h.Level+1, 6)
				h.RemoveAttributes() // the page around it may have a heading with the same name
			}
		} else if p, ok := x.(*ast.Paragraph); ok && !e.s.embedded && n < mostEmbeds {
			if page := e.s.toEmbed(embedOf(p)); page != nil {
				doc.ReplaceChild(doc, x, &shownPage{page: page})
				n++
			}
		}
		x = next
	}
}

// embedOf gives the title in ![[TITLE]] when it stands alone in a paragraph.
func embedOf(p *ast.Paragraph) string {
	if p.ChildCount() != 1 {
		return ""
	}
	l, ok := p.FirstChild().(*wikilink.Node)
	if !ok || !l.Embed || len(l.Fragment) > 0 || imageRe.Match(l.Target) {
		return ""
	}
	return cleanTitle(string(l.Target))
}

// toEmbed finds the page to show for a title. It gives nil where a link serves better: there is no such page, it is
// the page being read, readers may not see it, it takes long to lay out, or its box is shown by the module boxes.
func (s *Server) toEmbed(title string) *Page {
	for hops := 0; title != "" && hops < 4; hops++ {
		_, to, err := leadOn(s, []string{fold(title)})
		if err != nil {
			return nil
		}
		if t, part, _ := strings.Cut(to[fold(title)], "#"); part != "" {
			return nil
		} else if t != "" {
			title = t
		}
		p, err := s.find(title)
		if err == nil {
			if p.Deleted || fold(p.Title) == fold(s.page) {
				return nil
			}
			var hidden bool
			if p.Text, hidden, err = s.text(p.Rev); err != nil || hidden {
				return nil
			}
		} else {
			ct, cx, ok, cerr := coldGetRaw(s.Store, title)
			if cerr != nil || !ok || fold(ct) == fold(s.page) {
				return nil
			}
			p = &Page{Title: ct, Text: cx}
		}
		if t, _ := redirectOf(p.Text); t != "" {
			title = t
			continue
		}
		if setAside(p.Text) || hasModule("boxes") && navboxRe.MatchString(p.Text) {
			return nil
		}
		return p
	}
	return nil
}

var navboxRe = regexp.MustCompile(`(?im)^ {0,3}> ?\[!navbox\]`)

func (e embeds) RegisterFuncs(r renderer.NodeRendererFuncRegisterer) {
	r.Register(embedKind, func(w util.BufWriter, _ []byte, n ast.Node, enter bool) (ast.WalkStatus, error) {
		if !enter {
			return ast.WalkContinue, nil
		}
		p := n.(*shownPage).page
		on := e.s.on(p.Title)
		on.embedded = true
		h, err := on.layOut(p.Text)
		if err != nil {
			return ast.WalkStop, err
		}
		fmt.Fprintf(w, "<section class=\"embed\"><h2><a href=\"%s\">%s</a></h2>\n%s</section>\n",
			util.EscapeHTML([]byte(pageURL(p.Title))), util.EscapeHTML([]byte(headingOf(p))), h)
		return ast.WalkSkipChildren, nil
	})
}

// headingOf is what a page calls itself: its first heading, else its title.
func headingOf(p *Page) string {
	_, b := split(p.Text)
	if m := firstHeading.FindStringSubmatch(b); m != nil {
		if t := strings.TrimSpace(plain(m[1])); t != "" {
			return t
		}
	}
	return p.Title
}

var firstHeading = regexp.MustCompile(`(?m)\A\s*# (.+)$`)
