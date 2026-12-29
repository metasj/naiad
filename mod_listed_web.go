//go:build !no_listed && !no_subwikis && !no_cites

package main

import (
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

// ---- A web page as Markdown
//
// Many archives send only web pages. textOfPage keeps headings, paragraphs, lists, tables, emphasis and notes.
// It leaves out pictures and links, and the parts that the archive marks as not belonging to the text.

var (
	unseenHTML = regexp.MustCompile(`(?is)<!--.*?-->|<(script|style|noscript|template|svg)\b.*?</(?:script|style|noscript|template|svg)\s*>|<!doctype[^>]*>`)
	bodyHTML   = regexp.MustCompile(`(?is)^.*?<body\b[^>]*>|</body\s*>.*$`)
	notText    = []string{"noprint", "ws-noexport", "mw-editsection", "navbox", "toc", "pagenum", "mw-cite-backlink", "reference-accessdate", "mw-jump-link"}
	wideGap    = regexp.MustCompile(`[ \t\r\n\x{200b}]+`)
	twoSpaces  = regexp.MustCompile(`  +`)
	manyLines  = regexp.MustCompile(`[ \t]*\n(?:[ \t]*\n)+`)
	lineSign   = regexp.MustCompile(`(?m)^( *)([#>+-]|\d+[.)])( |$)`)
	inText     = strings.NewReplacer(`\`, `\\`, `*`, `\*`, `_`, `\_`, `[`, `\[`, `]`, `\]`, `<`, `\<`, "`", "\\`")
	smallText  = regexp.MustCompile("[\x02\x03][^\x02-\x04]*\x04")
	smallSigns = map[byte][]rune{2: []rune("₀₁₂₃₄₅₆₇₈₉₊₋ₙ"), 3: []rune("⁰¹²³⁴⁵⁶⁷⁸⁹⁺⁻ⁿ")}
	emptyMark  = regexp.MustCompile(`\*{2,4}(\s*)\*{2,4}`)
)

type pageReader struct {
	b     strings.Builder
	notes map[string]int // the numbers of the notes, by their places in the page
	li    []int          // for each open list the number of its last item, -1 without numbers
	inRow bool
}

func (p *pageReader) block() { p.b.WriteString("\n\n") }

// note gives a note its number, from the place that a link to it names.
func (p *pageReader) note(id string) int {
	if p.notes[id] == 0 {
		p.notes[id] = len(p.notes) + 1
	}
	return p.notes[id]
}

func attr(e xml.StartElement, name string) string {
	for _, a := range e.Attr {
		if strings.EqualFold(a.Name.Local, name) {
			return a.Value
		}
	}
	return ""
}

func textOfPage(page string) (string, error) {
	page = unseenHTML.ReplaceAllString(page, "")
	page = bodyHTML.ReplaceAllString(page, "")
	d := xml.NewDecoder(strings.NewReader("<div>" + page + "</div>"))
	d.Strict, d.AutoClose, d.Entity = false, xml.HTMLAutoClose, xml.HTMLEntity
	p := &pageReader{notes: map[string]int{}}
	var open []string // what to write at the end of each open element
	deep := 0
	for {
		t, err := d.Token()
		if err == io.EOF {
			break
		} else if err != nil {
			return "", err
		}
		switch t := t.(type) {
		case xml.StartElement:
			if deep++; deep > 500 {
				return "", fmt.Errorf("it is nested too deep")
			}
			classes := strings.Fields(attr(t, "class"))
			if slices.ContainsFunc(classes, func(c string) bool { return slices.Contains(notText, c) }) {
				if err = d.Skip(); err != nil {
					return "", err
				}
				deep--
				continue
			}
			end, skip := p.start(t, classes)
			if skip {
				if err = d.Skip(); err != nil {
					return "", err
				}
				deep--
				p.b.WriteString(end)
				continue
			}
			open = append(open, end)
		case xml.EndElement:
			deep--
			if n := len(open); n > 0 {
				p.end(t.Name.Local, open[n-1])
				open = open[:n-1]
			}
		case xml.CharData:
			p.b.WriteString(inText.Replace(wideGap.ReplaceAllString(strings.Map(func(c rune) rune {
				if c < 32 && c != '\n' && c != '\t' {
					return -1
				}
				return c
			}, string(t)), " ")))
		}
	}
	out := smallText.ReplaceAllStringFunc(p.b.String(), func(t string) string {
		x := t[1 : len(t)-1]
		small := smallSigns[t[0]]
		var b strings.Builder
		for _, c := range x {
			i := strings.IndexRune("0123456789+-n", c)
			if i < 0 {
				return x
			}
			b.WriteRune(small[i])
		}
		return b.String()
	})
	out = emptyMark.ReplaceAllString(out, "$1")
	var l []string
	table := false
	for _, x := range strings.Split(manyLines.ReplaceAllString(out, "\n\n"), "\n") {
		x = twoSpaces.ReplaceAllString(strings.TrimSpace(x), " ")
		row := strings.HasPrefix(x, "\x01|")
		if !strings.HasPrefix(x, "\x01") { // a line of the text that only looks like a list or a heading
			x = lineSign.ReplaceAllStringFunc(x, func(m string) string {
				m = strings.TrimRight(m, " ")
				return m[:len(m)-1] + "\\" + m[len(m)-1:] + " "
			})
		}
		if row {
			x = strings.Join(strings.FieldsFunc(x, func(c rune) bool { return c == ' ' || c == '\u00a0' }), " ")
		}
		if l = append(l, x); row && !table {
			l = append(l, "|"+strings.Repeat(" --- |", max(1, strings.Count(x, " |"))))
		}
		table = row
	}
	return strings.TrimSpace(strings.ReplaceAll(strings.Join(l, "\n"), "\x01", "")), nil
}

// start writes the beginning of an element, and gives what ends it. skip leaves out what is in it.
func (p *pageReader) start(e xml.StartElement, classes []string) (end string, skip bool) {
	switch n := strings.ToLower(e.Name.Local); n {
	case "p", "div", "section", "article", "blockquote", "figure", "dl", "dt", "dd", "center", "main", "pre", "address":
		if p.inRow { // a table cell is one line
			p.b.WriteString(" ")
			return " ", false
		}
		p.block()
		return "\n\n", false
	case "h1", "h2", "h3", "h4", "h5", "h6":
		p.block()
		p.b.WriteString("\x01" + strings.Repeat("#", max(2, int(n[1]-'0'))) + " ")
		return "\n\n", false
	case "br":
		if p.inRow {
			p.b.WriteString(" ")
		} else {
			p.b.WriteString("\\\n")
		}
	case "hr":
		p.block()
		p.b.WriteString("\x01---")
		p.block()
	case "i", "em", "cite", "var":
		p.b.WriteString("*")
		return "*", false
	case "b", "strong":
		p.b.WriteString("**")
		return "**", false
	case "ul", "ol":
		p.b.WriteString("\n\n")
		if n == "ol" {
			p.li = append(p.li, 0)
		} else {
			p.li = append(p.li, -1)
		}
		return "list", false
	case "li":
		if id := attr(e, "id"); p.notes[id] > 0 {
			fmt.Fprintf(&p.b, "\n\n\x01[^%d]: ", p.notes[id])
			return "\n\n", false
		}
		p.b.WriteString("\n")
		if k := len(p.li) - 1; k >= 0 && p.li[k] >= 0 {
			p.li[k]++
			fmt.Fprintf(&p.b, "\x01%d. ", p.li[k])
		} else {
			p.b.WriteString("\x01- ")
		}
		return "", false
	case "sup":
		if slices.Contains(classes, "reference") {
			return "", false
		}
		p.b.WriteString("\x03")
		return "\x04", false
	case "sub":
		p.b.WriteString("\x02")
		return "\x04", false
	case "a":
		if to := attr(e, "href"); strings.Contains(to, "#cite_note") {
			return fmt.Sprintf("[^%d]", p.note(to[strings.LastIndexByte(to, '#')+1:])), true
		}
	case "table":
		p.block()
		return "\n\n", false
	case "tr":
		p.b.WriteString("\n\x01|")
		p.inRow = true
		return "row", false
	case "td", "th":
		p.b.WriteString(" ")
		return " |", false
	case "caption":
		return "\n\n", false
	case "math":
		return "", true
	case "img":
		if strings.Contains(attr(e, "class"), "mwe-math") {
			p.b.WriteString("`" + strings.ReplaceAll(attr(e, "alt"), "`", "'") + "`")
		}
	}
	return "", false
}

func (p *pageReader) end(name, end string) {
	switch end {
	case "list":
		p.li = p.li[:max(len(p.li)-1, 0)]
		p.b.WriteString("\n\n")
	case "row":
		p.inRow = false
	default:
		p.b.WriteString(end)
	}
}
