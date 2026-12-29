package main

import (
	"regexp"
	"strings"
)

// FrontmatterEntry holds one key/value pair inside an indented YAML block (such as columns: or totals:).
type FrontmatterEntry struct {
	Key, Val string
}

// Frontmatter is the parsed YAML top block of a page.
type Frontmatter struct {
	Fields   map[string]string             // lowercase top-level scalar key -> trimmed value
	Sections map[string][]FrontmatterEntry // lowercase top-level block key -> ordered entries
}

// Get returns the value of a top-level scalar frontmatter key (case-insensitive).
func (f Frontmatter) Get(key string) string {
	return f.Fields[strings.ToLower(key)]
}

// parseFrontmatter parses top-level "key: value" lines and 2-level indented maps
// (such as columns: or totals:) without external YAML dependencies.
func parseFrontmatter(head string) Frontmatter {
	fm := Frontmatter{
		Fields:   map[string]string{},
		Sections: map[string][]FrontmatterEntry{},
	}
	if head == "" {
		return fm
	}
	section := ""
	for _, raw := range strings.Split(head, "\n") {
		t := strings.TrimSpace(raw)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		indented := len(raw) > 0 && (raw[0] == ' ' || raw[0] == '\t')
		if !indented {
			k, v, ok := strings.Cut(t, ":")
			if !ok {
				section = ""
				continue
			}
			key := strings.ToLower(strings.TrimSpace(k))
			val := strings.TrimSpace(v)
			if val == "" {
				section = key
			} else {
				fm.Fields[key] = unquoteTag(val)
				section = ""
			}
			continue
		}
		if section == "" || strings.HasPrefix(t, "- ") {
			continue
		}
		if k, v, ok := strings.Cut(t, ":"); ok {
			key := unquoteTag(strings.TrimSpace(k))
			val := unquoteTag(strings.TrimSpace(v))
			if key != "" {
				fm.Sections[section] = append(fm.Sections[section], FrontmatterEntry{Key: key, Val: val})
			}
		}
	}
	return fm
}

// Callout represents an Obsidian-style callout block (> [!kind] Title followed by > lines).
type Callout struct {
	Kind  string   // lowercase kind, e.g. "infobox", "navbox", "map", "contents"
	Title string   // optional title text on the opening line
	Lines []string // body lines with the leading "> " removed
}

var calloutOpen = regexp.MustCompile(`^ {0,3}> ?\[!([A-Za-z][A-Za-z0-9_-]*)\][+-]?(?:[ \t]+(.*))?$`)
var calloutLine = regexp.MustCompile(`^ {0,3}> ?(.*)$`)

// transformCallouts finds Obsidian-style > [!kind] blocks outside fenced code blocks.
// Any block whose lowercase kind satisfies match is replaced by fn(callout).
func transformCallouts(s string, match func(kind string) bool, fn func(Callout) string) string {
	if !strings.Contains(s, "[!") {
		return s
	}
	lines := strings.Split(s, "\n")
	var out []string
	var f fence
	changed := false
	for i := 0; i < len(lines); i++ {
		if f.step(lines[i]) {
			if changed {
				out = append(out, lines[i])
			}
			continue
		}
		m := calloutOpen.FindStringSubmatch(lines[i])
		if m == nil || !match(strings.ToLower(m[1])) {
			if changed {
				out = append(out, lines[i])
			}
			continue
		}
		c := Callout{
			Kind:  strings.ToLower(m[1]),
			Title: strings.TrimSpace(m[2]),
		}
		j := i + 1
		for ; j < len(lines); j++ {
			lm := calloutLine.FindStringSubmatch(lines[j])
			if lm == nil {
				break
			}
			c.Lines = append(c.Lines, lm[1])
		}
		if !changed {
			out = append(out, lines[:i]...)
			changed = true
		}
		rep := fn(c)
		if rep != "" {
			out = append(out, rep)
		}
		i = j - 1
	}
	if !changed {
		return s
	}
	return strings.Join(out, "\n")
}
