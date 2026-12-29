package main

import (
	"bytes"
	"net/http"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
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

// DataKind classifies a page (especially under /d/) from its frontmatter before
// choosing which renderer or tool handles it.
type DataKind string

const (
	DataPlain   DataKind = ""        // ordinary Markdown or collection page
	DataTable   DataKind = "table"   // typed table with columns: frontmatter
	DataSheet   DataKind = "sheet"   // freeform A1 spreadsheet (kind: sheet)
	DataUnknown DataKind = "unknown" // declared kind: not handled by this build
)

// DataInspection summarizes a page's declared kind and parsed frontmatter.
type DataInspection struct {
	Kind     DataKind
	Declared string // lowercase kind: value from frontmatter, if set
	FM       Frontmatter
}

// inspectDataPage inspects frontmatter declarations before any /d/ renderer runs.
// An explicit kind: always overrides structural heuristics (such as columns:),
// and unknown declared kinds fail closed to DataUnknown so they are never
// silently passed to an unrelated tool.
func inspectDataPage(head string) DataInspection {
	fm := parseFrontmatter(head)
	decl := strings.ToLower(strings.TrimSpace(fm.Get("kind")))
	switch decl {
	case "":
		if len(fm.Sections["columns"]) > 0 {
			return DataInspection{Kind: DataTable, FM: fm}
		}
		return DataInspection{Kind: DataPlain, FM: fm}
	case "table":
		if len(fm.Sections["columns"]) > 0 {
			return DataInspection{Kind: DataTable, Declared: decl, FM: fm}
		}
		return DataInspection{Kind: DataPlain, Declared: decl, FM: fm}
	case "sheet":
		return DataInspection{Kind: DataSheet, Declared: decl, FM: fm}
	case "published", "view":
		return DataInspection{Kind: DataPlain, Declared: decl, FM: fm}
	default:
		return DataInspection{Kind: DataUnknown, Declared: decl, FM: fm}
	}
}

// MediaClass groups /f/ file extensions by how safely browsers can handle them.
type MediaClass string

const (
	MediaImage   MediaClass = "image"   // raster images safe to render inline
	MediaText    MediaClass = "text"    // UTF-8 source texts (.txt) and captions (.vtt)
	MediaRisky   MediaClass = "risky"   // active or archive formats (svg, html, xml, js, pdf, zip...)
	MediaUnknown MediaClass = "unknown" // anything outside the known allowlist
)

// MediaPolicy is the serving decision produced by inspectMediaFile for a /f/ file.
type MediaPolicy struct {
	Class       MediaClass
	ContentType string
	SafeInline  bool // false => must serve as sandboxed attachment (application/octet-stream)
	Disguised   bool // true when file bytes look like active markup or invalid UTF-8 for the claimed type
}

var (
	safeImageMIME = map[string]string{
		".jpg":  "image/jpeg",
		".jpeg": "image/jpeg",
		".png":  "image/png",
		".gif":  "image/gif",
		".webp": "image/webp",
		".avif": "image/avif",
	}
	safeTextMIME = map[string]string{
		".txt": "text/plain; charset=utf-8",
		".vtt": "text/vtt; charset=utf-8",
	}
	riskyMediaExt = map[string]bool{
		".svg": true, ".svgz": true, ".html": true, ".htm": true, ".xhtml": true,
		".xml": true, ".xsl": true, ".js": true, ".mjs": true, ".cjs": true,
		".pdf": true, ".swf": true, ".zip": true, ".tar": true, ".gz": true,
	}
	activeMarkupPrefixes = [][]byte{
		[]byte("<svg"), []byte("<html"), []byte("<!doctype"), []byte("<?xml"),
		[]byte("<script"), []byte("<iframe"), []byte("<object"), []byte("<embed"),
		[]byte("<body"), []byte("<head"),
	}
)

func looksLikeActiveMarkup(head []byte) bool {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(head, []byte("\xef\xbb\xbf")))
	if len(trimmed) > 0 && trimmed[0] == '<' {
		low := bytes.ToLower(trimmed[:min(len(trimmed), 64)])
		for _, p := range activeMarkupPrefixes {
			if bytes.HasPrefix(low, p) {
				return true
			}
		}
	}
	sniff := http.DetectContentType(head)
	return strings.HasPrefix(sniff, "text/html") || strings.HasPrefix(sniff, "text/xml") || strings.HasPrefix(sniff, "application/xml")
}

// inspectMediaFile inspects a /f/ filename and its leading bytes before deciding
// whether it may be rendered inline or must be quarantined as a sandboxed attachment.
func inspectMediaFile(name string, head []byte) MediaPolicy {
	ext := strings.ToLower(path.Ext(name))
	if mime, ok := safeImageMIME[ext]; ok {
		if looksLikeActiveMarkup(head) {
			return MediaPolicy{Class: MediaImage, ContentType: "application/octet-stream", SafeInline: false, Disguised: true}
		}
		return MediaPolicy{Class: MediaImage, ContentType: mime, SafeInline: true}
	}
	if mime, ok := safeTextMIME[ext]; ok {
		if !utf8.Valid(head) || bytes.IndexByte(head, 0) >= 0 {
			return MediaPolicy{Class: MediaText, ContentType: "application/octet-stream", SafeInline: false, Disguised: true}
		}
		return MediaPolicy{Class: MediaText, ContentType: mime, SafeInline: true}
	}
	if riskyMediaExt[ext] {
		return MediaPolicy{Class: MediaRisky, ContentType: "application/octet-stream", SafeInline: false}
	}
	return MediaPolicy{Class: MediaUnknown, ContentType: "application/octet-stream", SafeInline: false}
}

const mediaSandboxCSP = "default-src 'none'; sandbox"

// applyMediaHeaders writes hardened response headers for a /f/ file based on its MediaPolicy.
func applyMediaHeaders(w http.ResponseWriter, name string, pol MediaPolicy) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Type", pol.ContentType)
	if !pol.SafeInline {
		clean := strings.NewReplacer(`"`, "", `\`, "", "\r", "", "\n", "").Replace(path.Base(name))
		h.Set("Content-Disposition", `attachment; filename="`+clean+`"`)
		h.Set("Content-Security-Policy", mediaSandboxCSP)
	} else if pol.Class == MediaText {
		h.Set("Content-Security-Policy", mediaSandboxCSP)
	}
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
