package main

import (
	"html"
	"html/template"
	"regexp"
	"strconv"
	"strings"
)

// pageSection describes one editable Markdown section (## or ### heading, or index 0 for the lead).
type pageSection struct {
	Index int    // 0 = lead before first ##/###, 1..N = ordered ##/### headings
	Level int    // 0 for lead, 2 for ##, 3 for ###
	Title string // plain heading text (with Markdown stripped for display/matching)
	ID    string // Goldmark auto-heading id (matching headingIDs.Generate)
	Start int    // start byte offset in the full page text
	End   int    // end byte offset (exclusive) in the full page text
}

// listSections parses a Markdown document into editable ## and ### sections.
// YAML frontmatter and fenced code blocks (``` or ~~~) are skipped so comments
// like "#!/bin/sh" or "## note" inside code blocks are never treated as headings.
func listSections(doc string) []pageSection {
	doc = strings.ReplaceAll(doc, "\r\n", "\n")
	head, _ := split(doc)
	pos := len(head)

	type rawHead struct {
		level int
		title string
		start int
	}
	var heads []rawHead
	var fenceChar byte
	var fenceLen int

	for pos < len(doc) {
		lineStart := pos
		nl := strings.IndexByte(doc[pos:], '\n')
		var line string
		if nl < 0 {
			line = doc[pos:]
			pos = len(doc)
		} else {
			line = doc[pos : pos+nl]
			pos = pos + nl + 1
		}

		// Track CommonMark fenced code blocks (up to 3 leading spaces).
		lead := 0
		for lead < len(line) && lead < 3 && line[lead] == ' ' {
			lead++
		}
		trimmed := line[lead:]
		if fenceChar != 0 {
			if len(trimmed) >= fenceLen && trimmed[0] == fenceChar {
				k := 0
				for k < len(trimmed) && trimmed[k] == fenceChar {
					k++
				}
				if k >= fenceLen && strings.Trim(trimmed[k:], " \t") == "" {
					fenceChar, fenceLen = 0, 0
				}
			}
			continue
		}
		if len(trimmed) >= 3 && (trimmed[0] == '`' || trimmed[0] == '~') {
			ch := trimmed[0]
			k := 0
			for k < len(trimmed) && trimmed[k] == ch {
				k++
			}
			if k >= 3 && (ch == '~' || !strings.ContainsRune(trimmed[k:], '`')) {
				fenceChar, fenceLen = ch, k
				continue
			}
		}

		// Match ATX heading (#..###### followed by space/tab or EOL).
		if len(trimmed) == 0 || trimmed[0] != '#' {
			continue
		}
		lvl := 0
		for lvl < len(trimmed) && lvl < 6 && trimmed[lvl] == '#' {
			lvl++
		}
		if lvl < len(trimmed) && trimmed[lvl] != ' ' && trimmed[lvl] != '\t' {
			continue
		}
		rawTitle := strings.TrimSpace(trimmed[lvl:])
		// Strip optional closing ATX hashes (preceded by space/tab or entire title).
		if rawTitle != "" {
			end := len(rawTitle)
			for end > 0 && rawTitle[end-1] == '#' {
				end--
			}
			if end == 0 {
				rawTitle = ""
			} else if end < len(rawTitle) && (rawTitle[end-1] == ' ' || rawTitle[end-1] == '\t') {
				rawTitle = strings.TrimSpace(rawTitle[:end])
			}
		}
		heads = append(heads, rawHead{level: lvl, title: rawTitle, start: lineStart})
	}

	ids := headingIDs{seen: map[string]int{}}
	var out []pageSection
	for i, h := range heads {
		id := string(ids.Generate([]byte(h.title), 0))
		if h.level != 2 && h.level != 3 {
			continue
		}
		end := len(doc)
		for j := i + 1; j < len(heads); j++ {
			if heads[j].level <= h.level {
				end = heads[j].start
				break
			}
		}
		plain := cleanTitle(markup.ReplaceAllString(h.title, " "))
		out = append(out, pageSection{
			Index: len(out) + 1,
			Level: h.level,
			Title: plain,
			ID:    id,
			Start: h.start,
			End:   end,
		})
	}
	return out
}

// findSection resolves a section spec:
//   - "0" for the lead section (between YAML frontmatter and the first ##/### heading)
//   - "1".."N" for the 1-indexed ##/### section (handles duplicate headings cleanly)
//   - heading title or heading ID fallback (case-folded)
func findSection(doc, spec string) (pageSection, bool) {
	doc = strings.ReplaceAll(doc, "\r\n", "\n")
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return pageSection{}, false
	}
	secs := listSections(doc)
	if n, err := strconv.Atoi(spec); err == nil {
		if n == 0 {
			head, _ := split(doc)
			end := len(doc)
			if len(secs) > 0 {
				end = secs[0].Start
			}
			return pageSection{Index: 0, Level: 0, Title: "Introduction", Start: len(head), End: end}, true
		}
		if n >= 1 && n <= len(secs) {
			return secs[n-1], true
		}
		return pageSection{}, false
	}
	want := fold(spec)
	wantSlug := fold(slug(spec))
	for _, s := range secs {
		if fold(s.Title) == want || fold(s.ID) == want || fold(slug(s.Title)) == wantSlug {
			return s, true
		}
	}
	return pageSection{}, false
}

// spliceSection replaces doc[sec.Start:sec.End] with replacement while preserving
// clean paragraph/heading newline boundaries and untouched surrounding sections.
func spliceSection(doc string, sec pageSection, replacement string) string {
	doc = strings.ReplaceAll(doc, "\r\n", "\n")
	replacement = strings.ReplaceAll(replacement, "\r\n", "\n")
	before := doc[:sec.Start]
	after := doc[sec.End:]
	if after != "" {
		// Ensure a blank line before the following section heading unless replacement is empty.
		if strings.TrimSpace(replacement) == "" {
			replacement = ""
		} else {
			replacement = strings.TrimRight(replacement, "\n") + "\n\n"
		}
	} else if replacement != "" && !strings.HasSuffix(replacement, "\n") {
		replacement += "\n"
	}
	return before + replacement + after
}

// headingIDAt returns the Goldmark heading id of the section starting at startOffset
// in the full spliced document (preserving duplicate _2 suffixes and heading renames).
func headingIDAt(fullDoc string, startOffset int, fallback string) string {
	for _, s := range listSections(fullDoc) {
		if s.Start == startOffset && s.ID != "" {
			return s.ID
		}
	}
	return fallback
}

var (
	renderedH23Re = regexp.MustCompile(`(?is)<h([23])\b([^>]*)>(.*?)</h[23]>`)
	htmlTagRe     = regexp.MustCompile(`<[^>]+>`)
	idAttrRe      = regexp.MustCompile(`(?i)\bid="([^"]+)"`)
)

// addSectionEditLinks injects touch-friendly zero-text-node edit anchors into rendered
// <h2> and <h3> elements matching the page's parsed sections in order.
// Using CSS ::before for the visible "edit" label keeps heading textContent, copy-paste,
// and mod/notes TreeWalker character offsets completely untouched.
func addSectionEditLinks(body template.HTML, pageHref string, sections []pageSection) template.HTML {
	if len(sections) == 0 {
		return body
	}
	s := string(body)
	cursor := 0
	out := renderedH23Re.ReplaceAllStringFunc(s, func(match string) string {
		if cursor >= len(sections) {
			return match
		}
		m := renderedH23Re.FindStringSubmatch(match)
		if m == nil {
			return match
		}
		lvl := int(m[1][0] - '0')
		attrs, inner := m[2], m[3]
		var htmlID string
		if im := idAttrRe.FindStringSubmatch(attrs); im != nil {
			htmlID = html.UnescapeString(im[1])
		}
		plain := cleanTitle(html.UnescapeString(htmlTagRe.ReplaceAllString(inner, " ")))

		found := -1
		for i := cursor; i < len(sections); i++ {
			sec := sections[i]
			if sec.Level != lvl {
				continue
			}
			if (htmlID != "" && sec.ID == htmlID) || fold(sec.Title) == fold(plain) {
				found = i
				break
			}
		}
		if found < 0 {
			return match
		}
		sec := sections[found]
		cursor = found + 1
		href := pageHref + "?edit&amp;section=" + strconv.Itoa(sec.Index)
		label := html.EscapeString("Edit section: " + sec.Title)
		link := `<a class="sec-edit" href="` + href + `" title="` + label + `" aria-label="` + label + `"></a>`
		closeTag := "</h" + m[1] + ">"
		return match[:len(match)-len(closeTag)] + link + closeTag
	})
	return template.HTML(out)
}
