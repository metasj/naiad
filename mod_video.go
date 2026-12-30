//go:build !no_video

package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
	"go.abhg.dev/goldmark/wikilink"
)

// ---- Video & Timed Text module (Task 4 first design: native preload="none" + thin JS)
//
// Embeds:   ![[talk.webm]] | ![[talk.webm|640]] | ![[talk.webm#t=95,120|480|right]]
// Captions: ordinary wiki pages named <file>.<lang>.vtt beside the file (FORMAT.md),
//           e.g. talk.webm.en.vtt, talk.webm.fr.vtt (WebVTT or SRT normalized to WebVTT).
// Uploads:  reuses the shared /s/uploads resumable disk-streaming seam (uploads.go)
//           with pure-Go WebM / MP4 (box walker + stsd codec check) / Ogg validation.

var (
	videoRe    = regexp.MustCompile(`(?i)\.(webm|mp4|ogv|ogg)$`)
	vttPageRe  = regexp.MustCompile(`(?i)^(.+\.(?:webm|mp4|ogv|ogg))\.([a-z]{2,3}(?:-[a-z0-9]{2,8})?)\.vtt$`)
	vttTimeRe  = regexp.MustCompile(`^((?:\d{1,2}:)?\d{2}:\d{2}[.,]\d{3})\s+-->\s+((?:\d{1,2}:)?\d{2}:\d{2}[.,]\d{3})(.*)$`)
	vttTagRe   = regexp.MustCompile(`<[^>]*>`)
	mediaFragT = regexp.MustCompile(`(?i)(?:^|&)t=(\d+(?:\.\d+)?)(?:,(\d+(?:\.\d+)?))?`)
)

func init() {
	registerUploadValidator(validateVideoUpload)
	register(Module{
		Name: "video",
		CSP:  map[string]string{"media-src": "'self'"},
		Markdown: func(s *Server, exist map[string]bool) []goldmark.Option {
			return []goldmark.Option{
				goldmark.WithParserOptions(parser.WithASTTransformers(util.Prioritized(videoEmbeds{}, 350))),
				goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(videoRenderer{s: s, exist: exist}, 190))),
			}
		},
		Routes: func(s *Server, m *http.ServeMux) {
			m.HandleFunc("GET /s/vtt/{file}/{lang}", s.serveVTT)
		},
	})
}

// ---- Pure-Go video container validation (no ffmpeg dependency, <1ms on 1 GB files)

var mp4AllowedBrands = map[string]bool{
	"isom": true, "iso2": true, "iso3": true, "iso4": true, "iso5": true, "iso6": true,
	"mp41": true, "mp42": true, "avc1": true, "av01": true, "M4V ": true, "M4A ": true,
	"qt  ": true, "dash": true, "mp71": true,
}

type mp4Probe struct {
	hasFtyp  bool
	hasMoov  bool
	hasHEVC  bool
	codecs   []string
	badBrand bool
}

// probeMP4 walks top-level ISO BMFF boxes via Seek (O(box count), never reads mdat)
// and scans the moov box (capped at 4 MB) for known video/audio sample-entry fourCCs.
func probeMP4(f *os.File, fileSize int64) (mp4Probe, error) {
	var p mp4Probe
	var off int64
	var hdr [16]byte
	for off+8 <= fileSize {
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			return p, err
		}
		if _, err := io.ReadFull(f, hdr[:8]); err != nil {
			break
		}
		size := int64(binary.BigEndian.Uint32(hdr[0:4]))
		kind := string(hdr[4:8])
		hdrLen := int64(8)
		if size == 1 {
			if _, err := io.ReadFull(f, hdr[8:16]); err != nil {
				break
			}
			size = int64(binary.BigEndian.Uint64(hdr[8:16]))
			hdrLen = 16
		} else if size == 0 {
			size = fileSize - off
		}
		if size < hdrLen || off+size > fileSize {
			break
		}
		switch kind {
		case "ftyp":
			p.hasFtyp = true
			n := min(size-hdrLen, 64)
			buf := make([]byte, n)
			if _, err := io.ReadFull(f, buf); err == nil && len(buf) >= 4 {
				ok := false
				if mp4AllowedBrands[string(buf[0:4])] {
					ok = true
				}
				for i := 8; i+4 <= len(buf); i += 4 {
					if mp4AllowedBrands[string(buf[i:i+4])] {
						ok = true
					}
				}
				p.badBrand = !ok
			}
		case "moov":
			p.hasMoov = true
			scanLen := min(size-hdrLen, 4<<20)
			buf := make([]byte, scanLen)
			if _, err := io.ReadFull(f, buf); err == nil {
				for _, cc := range []string{"avc1", "av01", "vp09", "mp4a", "Opus", "hvc1", "hev1"} {
					if bytes.Contains(buf, []byte(cc)) {
						p.codecs = append(p.codecs, cc)
						if cc == "hvc1" || cc == "hev1" {
							p.hasHEVC = true
						}
					}
				}
			}
		}
		off += size
	}
	return p, nil
}

func validateVideoUpload(f *os.File, filename string, size int64) (uploadCheck, bool, error) {
	head := make([]byte, 4096)
	n, _ := io.ReadFull(f, head)
	b := head[:n]

	// 1. WebM (EBML magic 1A 45 DF A3 + "webm" DocType)
	if len(b) >= 4 && bytes.Equal(b[:4], []byte{0x1A, 0x45, 0xDF, 0xA3}) {
		if !bytes.Contains(b, []byte("webm")) {
			return uploadCheck{}, true, errors.New("Matroska file is not WebM; upload browser-ready WebM, MP4, or Ogg.")
		}
		meta, _ := json.Marshal(map[string]any{"container": "webm"})
		return uploadCheck{
			Ext:     ".webm",
			MIME:    "video/webm",
			Tag:     "video",
			Details: fmt.Sprintf("- **Format:** WebM video, %s\n", formatBytes(size)),
			Meta:    string(meta),
		}, true, nil
	}

	// 2. MP4 (ftyp at byte 4, verify moov box exists and scan codec fourCCs)
	if len(b) >= 12 && string(b[4:8]) == "ftyp" {
		pr, err := probeMP4(f, size)
		if err != nil {
			return uploadCheck{}, true, err
		}
		if !pr.hasFtyp || pr.badBrand {
			return uploadCheck{}, true, errors.New("Unsupported MP4 brand; upload standard browser-ready MP4 (H.264/AV1 + AAC/Opus).")
		}
		if !pr.hasMoov {
			return uploadCheck{}, true, errors.New("Truncated or invalid MP4 (missing moov metadata box).")
		}
		warn := ""
		if pr.hasHEVC {
			warn = "This MP4 uses HEVC (H.265), which may not play in all browsers. H.264, VP9, or AV1 is recommended."
		}
		meta, _ := json.Marshal(map[string]any{"container": "mp4", "codecs": pr.codecs})
		codecStr := ""
		if len(pr.codecs) > 0 {
			codecStr = " (" + strings.Join(pr.codecs, ", ") + ")"
		}
		return uploadCheck{
			Ext:     ".mp4",
			MIME:    "video/mp4",
			Tag:     "video",
			Details: fmt.Sprintf("- **Format:** MP4 video%s, %s\n", codecStr, formatBytes(size)),
			Meta:    string(meta),
			Warning: warn,
		}, true, nil
	}

	// 3. Ogg (OggS magic)
	if len(b) >= 4 && string(b[:4]) == "OggS" {
		ext, mime, kind := ".ogv", "video/ogg", "Ogg video"
		if strings.HasSuffix(strings.ToLower(filename), ".ogg") && !bytes.Contains(b, []byte("theora")) {
			ext, mime, kind = ".ogg", "audio/ogg", "Ogg audio"
		}
		meta, _ := json.Marshal(map[string]any{"container": "ogg"})
		return uploadCheck{
			Ext:     ext,
			MIME:    mime,
			Tag:     "video",
			Details: fmt.Sprintf("- **Format:** %s, %s\n", kind, formatBytes(size)),
			Meta:    string(meta),
		}, true, nil
	}

	return uploadCheck{}, false, nil
}

// ---- WebVTT parser, SRT normalizer, and XSS-safe sanitizer

type vttCue struct {
	Start float64 `json:"t"`
	End   float64 `json:"end"`
	Label string  `json:"ts"`
	Text  string  `json:"text"`
	CPS   float64 `json:"cps"`
}

func parseVTTTime(s string) (float64, bool) {
	s = strings.ReplaceAll(strings.TrimSpace(s), ",", ".")
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	var h, m int
	var sec float64
	var err error
	if len(parts) == 3 {
		h, err = strconv.Atoi(parts[0])
		if err != nil {
			return 0, false
		}
		m, err = strconv.Atoi(parts[1])
		if err != nil {
			return 0, false
		}
		sec, err = strconv.ParseFloat(parts[2], 64)
	} else {
		m, err = strconv.Atoi(parts[0])
		if err != nil {
			return 0, false
		}
		sec, err = strconv.ParseFloat(parts[1], 64)
	}
	if err != nil || h < 0 || m < 0 || sec < 0 {
		return 0, false
	}
	return float64(h*3600+m*60) + sec, true
}

func formatVTTTime(sec float64) string {
	if sec < 0 {
		sec = 0
	}
	ms := int(math.Round(sec * 1000))
	h := ms / 3600000
	ms %= 3600000
	m := ms / 60000
	ms %= 60000
	s := ms / 1000
	ms %= 1000
	return fmt.Sprintf("%02d:%02d:%02d.%03d", h, m, s, ms)
}

func formatHumanTime(sec float64) string {
	if sec < 0 {
		sec = 0
	}
	total := int(math.Floor(sec))
	h, m, s := total/3600, (total%3600)/60, total%60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}

// parseWebVTT parses a caption page (with optional YAML frontmatter, WebVTT or SRT body),
// strips STYLE/NOTE blocks and all HTML/script tags, and returns sanitized cues plus
// frontmatter metadata (dir, status, label).
func parseWebVTT(src string) (cues []vttCue, dir, status, label string) {
	head, body := split(src)
	for _, line := range strings.Split(head, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		val := strings.Trim(strings.TrimSpace(v), `"'`)
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "dir":
			if strings.EqualFold(val, "rtl") || strings.EqualFold(val, "ltr") {
				dir = strings.ToLower(val)
			}
		case "status":
			status = strings.ToLower(val)
		case "label":
			label = val
		}
	}

	body = strings.ReplaceAll(strings.TrimPrefix(body, "\uFEFF"), "\r\n", "\n")
	lines := strings.Split(body, "\n")
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		// Skip WEBVTT header, STYLE blocks, NOTE blocks, REGION blocks.
		if trimmed == "" || strings.HasPrefix(trimmed, "WEBVTT") {
			continue
		}
		if strings.HasPrefix(trimmed, "STYLE") || strings.HasPrefix(trimmed, "NOTE") || strings.HasPrefix(trimmed, "REGION") {
			for i+1 < len(lines) && strings.TrimSpace(lines[i+1]) != "" {
				i++
			}
			continue
		}
		m := vttTimeRe.FindStringSubmatch(trimmed)
		if m == nil {
			continue
		}
		st, ok1 := parseVTTTime(m[1])
		en, ok2 := parseVTTTime(m[2])
		if !ok1 || !ok2 || en < st {
			continue
		}
		var textLines []string
		for i+1 < len(lines) && strings.TrimSpace(lines[i+1]) != "" {
			i++
			// Strip all HTML/cue tags so neither /s/vtt nor HTML transcript can execute scripts/CSS.
			clean := strings.TrimSpace(vttTagRe.ReplaceAllString(lines[i], ""))
			if clean != "" {
				textLines = append(textLines, clean)
			}
		}
		if len(textLines) == 0 {
			continue
		}
		txt := strings.Join(textLines, "\n")
		dur := max(0.25, en-st)
		cps := float64(utf8.RuneCountInString(txt)) / dur
		cues = append(cues, vttCue{
			Start: st,
			End:   en,
			Label: formatHumanTime(st),
			Text:  txt,
			CPS:   math.Round(cps*10) / 10,
		})
	}
	return cues, dir, status, label
}

func renderCleanVTT(cues []vttCue) string {
	var sb strings.Builder
	sb.WriteString("WEBVTT\n\n")
	for _, c := range cues {
		fmt.Fprintf(&sb, "%s --> %s\n%s\n\n", formatVTTTime(c.Start), formatVTTTime(c.End), c.Text)
	}
	return sb.String()
}

// ---- Caption track discovery (<file>.<lang>.vtt wiki pages)

type captionTrack struct {
	Lang   string
	Label  string
	Title  string
	Rev    int64
	Dir    string
	Status string
	Cues   []vttCue
}

var commonLangNames = map[string]string{
	"en": "English", "fr": "Français", "de": "Deutsch", "es": "Español",
	"it": "Italiano", "pt": "Português", "nl": "Nederlands", "pl": "Polski",
	"ru": "Русский", "uk": "Українська", "ar": "العربية", "he": "עברית",
	"fa": "فارسی", "zh": "中文", "ja": "日本語", "ko": "한국어", "hi": "हिन्दी",
	"sv": "Svenska", "tr": "Türkçe", "vi": "Tiếng Việt", "id": "Bahasa Indonesia",
}

func langLabel(code, override string) string {
	if override != "" {
		return override
	}
	low := strings.ToLower(code)
	if n := languageNamed(low); n != "" {
		return n
	}
	if n, ok := commonLangNames[low]; ok {
		return n
	}
	if base, _, ok := strings.Cut(low, "-"); ok {
		if n, ok := commonLangNames[base]; ok {
			return n + " (" + code + ")"
		}
	}
	return strings.ToUpper(code)
}

func (s *Server) videoCaptions(file string) []captionTrack {
	if s.r == nil {
		return nil
	}
	prefix := fold(file) + "."
	rows, err := s.r.Query(
		`select p.title, p.rev, r.text from names n join pages p on p.name=n.id join revisions r on r.id=p.rev where p.deleted=0 and n.name>=? and n.name<?`,
		prefix, prefix+"\uffff",
	)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var tracks []captionTrack
	for rows.Next() {
		var title string
		var rev int64
		var raw []byte
		if rows.Scan(&title, &rev, &raw) != nil {
			continue
		}
		m := vttPageRe.FindStringSubmatch(title)
		if m == nil || fold(m[1]) != fold(file) {
			continue
		}
		txt, err := unpack(raw)
		if err != nil {
			continue
		}
		lang := strings.ToLower(m[2])
		cues, dir, status, lbl := parseWebVTT(txt)
		if len(cues) == 0 {
			continue
		}
		if dir == "" && (lang == "ar" || lang == "he" || lang == "fa" || lang == "ur") {
			dir = "rtl"
		}
		tracks = append(tracks, captionTrack{
			Lang:   lang,
			Label:  langLabel(lang, lbl),
			Title:  title,
			Rev:    rev,
			Dir:    dir,
			Status: status,
			Cues:   cues,
		})
	}
	slices.SortFunc(tracks, func(a, b captionTrack) int {
		if a.Lang == "en" && b.Lang != "en" {
			return -1
		}
		if b.Lang == "en" && a.Lang != "en" {
			return 1
		}
		return strings.Compare(a.Lang, b.Lang)
	})
	return tracks
}

func (s *Server) serveVTT(w http.ResponseWriter, r *http.Request) {
	file := cleanTitle(r.PathValue("file"))
	lang := strings.ToLower(strings.TrimSpace(r.PathValue("lang")))
	if !videoRe.MatchString(file) || lang == "" || strings.ContainsAny(lang, `/\.`) {
		http.NotFound(w, r)
		return
	}
	// If the video itself is deleted, hide its captions from non-admins too.
	cache := "max-age=300"
	if vp, err := s.find(file); err == nil && vp.Deleted {
		if u := s.user(r); u == nil || !u.Moderator {
			http.NotFound(w, r)
			return
		}
		cache = "no-store"
	}
	capTitle := file + "." + lang + ".vtt"
	p, err := s.load(capTitle)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if p.Deleted {
		if u := s.user(r); u == nil || !u.Moderator {
			http.NotFound(w, r)
			return
		}
		cache = "no-store"
	} else if r.FormValue("rev") == strconv.FormatInt(p.Rev, 10) {
		cache = "public, max-age=86400, immutable"
	}

	cues, dir, status, lbl := parseWebVTT(p.Text)
	if dir == "" && (lang == "ar" || lang == "he" || lang == "fa" || lang == "ur") {
		dir = "rtl"
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", cache)
	if r.FormValue("format") == "json" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"lang":   lang,
			"label":  langLabel(lang, lbl),
			"dir":    dir,
			"status": status,
			"title":  p.Title,
			"rev":    p.Rev,
			"cues":   cues,
		})
		return
	}
	w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
	io.WriteString(w, renderCleanVTT(cues))
}

// ---- Goldmark AST transformer & renderer for ![[talk.webm#t=95,120|640|right]]

var videoNodeKind = ast.NewNodeKind("VideoEmbed")

type videoNode struct {
	ast.BaseBlock
	target   string
	fragment string
	label    string
	px       int
	side     string
	start    float64
	end      float64
	inline   bool
}

func (*videoNode) Kind() ast.NodeKind           { return videoNodeKind }
func (v *videoNode) Dump(src []byte, level int) { ast.DumpHelper(v, src, level, nil, nil) }

func parseVideoOptions(label string) (px int, side string) {
	sawPos := false
	for _, raw := range strings.Split(label, "|") {
		o := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(raw), `\`))
		if o == "" || strings.Contains(o, "=") {
			continue
		}
		low := strings.ToLower(o)
		switch low {
		case "left", "right":
			side = low
			continue
		case "thumb":
			continue
		}
		if !sawPos {
			sawPos = true
			if v, err := strconv.Atoi(strings.TrimSuffix(low, "px")); err == nil && v > 0 {
				px = min(v, 1920)
			}
		}
	}
	return
}

func parseTimeFragment(frag string) (start, end float64) {
	m := mediaFragT.FindStringSubmatch(strings.TrimPrefix(frag, "#"))
	if m == nil {
		return 0, 0
	}
	start, _ = strconv.ParseFloat(m[1], 64)
	if m[2] != "" {
		end, _ = strconv.ParseFloat(m[2], 64)
	}
	return start, end
}

type videoEmbeds struct{}

func (videoEmbeds) Transform(doc *ast.Document, r text.Reader, _ parser.Context) {
	src := r.Source()
	var next ast.Node
	for n := doc.FirstChild(); n != nil; n = next {
		next = n.NextSibling()
		p, ok := n.(*ast.Paragraph)
		if !ok || p.ChildCount() != 1 {
			continue
		}
		wl, ok := p.FirstChild().(*wikilink.Node)
		if !ok || !wl.Embed || !videoRe.Match(wl.Target) {
			continue
		}
		target := string(bytes.TrimSuffix(wl.Target, []byte(`\`)))
		frag := string(bytes.TrimSuffix(wl.Fragment, []byte(`\`)))
		lbl := string(wl.Text(src))
		if lbl == target {
			lbl = ""
		}
		px, side := parseVideoOptions(lbl)
		st, en := parseTimeFragment(frag)
		vn := &videoNode{target: target, fragment: frag, label: lbl, px: px, side: side, start: st, end: en}
		doc.ReplaceChild(doc, n, vn)

		// Attach optional *italic caption* paragraph directly below, matching figure conventions.
		if c, ok := next.(*ast.Paragraph); ok && c.ChildCount() == 1 {
			if e, ok := c.FirstChild().(*ast.Emphasis); ok && e.Level == 1 {
				next = next.NextSibling()
				doc.RemoveChild(doc, c)
				capNode := &videoCaption{Emphasis: *ast.NewEmphasis(1)}
				vn.AppendChild(vn, capNode)
				for k := e.FirstChild(); k != nil; {
					after := k.NextSibling()
					capNode.AppendChild(capNode, k)
					k = after
				}
			}
		}
	}
}

var videoCaptionKind = ast.NewNodeKind("VideoCaption")

type videoCaption struct{ ast.Emphasis }

func (*videoCaption) Kind() ast.NodeKind { return videoCaptionKind }

type videoRenderer struct {
	s     *Server
	exist map[string]bool
}

func (vr videoRenderer) RegisterFuncs(r renderer.NodeRendererFuncRegisterer) {
	r.Register(videoNodeKind, vr.renderVideo)
	r.Register(videoCaptionKind, func(w util.BufWriter, _ []byte, _ ast.Node, enter bool) (ast.WalkStatus, error) {
		if enter {
			w.WriteString("<figcaption>")
		} else {
			w.WriteString("</figcaption>")
		}
		return ast.WalkContinue, nil
	})
}

func (vr videoRenderer) resolveVideo(target string) (canonName, mime string, ok bool) {
	if _, rec, found := vr.s.blobDiskPath(target); found {
		return rec.File, rec.MIME, true
	}
	if vr.s.files != "" && !strings.ContainsAny(target, `/\`) && !strings.HasPrefix(target, ".") {
		for _, n := range []string{target, cleanTitle(target)} {
			if _, err := os.Stat(filepath.Join(vr.s.files, n)); err == nil {
				ext := strings.ToLower(filepath.Ext(n))
				mime = map[string]string{".webm": "video/webm", ".mp4": "video/mp4", ".ogv": "video/ogg", ".ogg": "audio/ogg"}[ext]
				return n, mime, true
			}
		}
	}
	return "", "", false
}

func (vr videoRenderer) findPoster(canonName string) string {
	for _, ext := range []string{".poster.jpg", ".poster.png", ".poster.webp"} {
		cand := canonName + ext
		if _, _, found := vr.s.blobDiskPath(cand); found {
			return "/f/" + url.PathEscape(cand)
		}
		if vr.s.files != "" {
			if _, err := os.Stat(filepath.Join(vr.s.files, cand)); err == nil {
				return "/f/" + url.PathEscape(cand)
			}
		}
	}
	return ""
}

func (vr videoRenderer) renderVideo(w util.BufWriter, _ []byte, node ast.Node, enter bool) (ast.WalkStatus, error) {
	v := node.(*videoNode)
	esc := template.HTMLEscapeString
	if !enter {
		w.WriteString("</figure>\n")
		return ast.WalkContinue, nil
	}
	canon, mime, ok := vr.resolveVideo(v.target)
	if !ok {
		class := ""
		if !vr.exist[fold(v.target)] {
			class = ` class="new"`
		}
		href := pageURL(cleanTitle(v.target))
		if v.fragment != "" {
			href += "#" + slug(v.fragment)
		}
		fmt.Fprintf(w, `<figure class="naiad-video-missing"><a href="%s"%s>%s</a>`, esc(href), class, esc(v.target))
		return ast.WalkContinue, nil
	}

	showW := v.px
	if showW == 0 {
		if v.side != "" {
			showW = 320
		} else {
			showW = 640
		}
	}
	showH := max(1, showW*9/16)

	w.WriteString(`<figure class="naiad-video`)
	if v.side != "" {
		w.WriteString(" " + v.side)
	}
	fmt.Fprintf(w, `" style="width:%dpx" data-file="%s">`, showW, esc(canon))

	fileURL := "/f/" + url.PathEscape(canon)
	isAudio := strings.HasPrefix(mime, "audio/")
	if isAudio {
		fmt.Fprintf(w, `<audio controls preload="none" data-file="%s"`, esc(canon))
		if v.start > 0 {
			fmt.Fprintf(w, ` data-start="%.3f"`, v.start)
		}
		if v.end > 0 {
			fmt.Fprintf(w, ` data-end="%.3f"`, v.end)
		}
		fmt.Fprintf(w, `><source src="%s" type="%s">`, esc(fileURL), esc(mime))
	} else {
		fmt.Fprintf(w, `<video controls preload="none" playsinline loading="lazy" width="%d" height="%d" data-file="%s"`,
			showW, showH, esc(canon))
		if v.start > 0 {
			fmt.Fprintf(w, ` data-start="%.3f"`, v.start)
		}
		if v.end > 0 {
			fmt.Fprintf(w, ` data-end="%.3f"`, v.end)
		}
		if poster := vr.findPoster(canon); poster != "" {
			fmt.Fprintf(w, ` poster="%s"`, esc(poster))
		}
		fmt.Fprintf(w, `><source src="%s" type="%s">`, esc(fileURL), esc(mime))
	}

	tracks := vr.s.videoCaptions(canon)
	for i, tr := range tracks {
		vttURL := fmt.Sprintf("/s/vtt/%s/%s?rev=%d", url.PathEscape(canon), url.PathEscape(tr.Lang), tr.Rev)
		def := ""
		if i == 0 {
			def = " default"
		}
		fmt.Fprintf(w, `<track kind="captions" srclang="%s" label="%s" src="%s"%s>`,
			esc(tr.Lang), esc(tr.Label), esc(vttURL), def)
	}
	fmt.Fprintf(w, `<p><a href="%s">Download %s</a></p>`, esc(fileURL), esc(canon))
	if isAudio {
		w.WriteString(`</audio>`)
	} else {
		w.WriteString(`</video>`)
	}

	// Compact player bar: seamless caption language switcher + file/caption links.
	w.WriteString(`<div class="nv-bar">`)
	if len(tracks) > 0 {
		w.WriteString(`<label class="nv-cap">Captions <select class="nv-lang" aria-label="Caption language"><option value="">Off</option>`)
		for i, tr := range tracks {
			sel := ""
			if i == 0 {
				sel = " selected"
			}
			lbl := tr.Label
			if tr.Status == "draft" {
				lbl += " (draft)"
			}
			vttJSON := fmt.Sprintf("/s/vtt/%s/%s?rev=%d&format=json", url.PathEscape(canon), url.PathEscape(tr.Lang), tr.Rev)
			fmt.Fprintf(w, `<option value="%s" data-json="%s" data-page="%s"%s>%s</option>`,
				esc(tr.Lang), esc(vttJSON), esc(pageURL(tr.Title)), sel, esc(lbl))
		}
		w.WriteString(`</select></label>`)
		fmt.Fprintf(w, `<a class="nv-editcap" href="%s">Edit captions</a>`, esc(pageURL(tracks[0].Title)))
	} else {
		fmt.Fprintf(w, `<a class="nv-editcap" href="%s">Add captions</a>`, esc(pageURL(canon+".en.vtt")))
	}
	fmt.Fprintf(w, `<a class="nv-file" href="%s">File page</a></div>`, esc(pageURL(canon)))

	// Server-rendered accessible HTML transcript (readable with JS disabled & without playing video!).
	if len(tracks) > 0 {
		t0 := tracks[0]
		dirAttr := ` dir="auto"`
		if t0.Dir == "rtl" {
			dirAttr = ` dir="rtl"`
		}
		fmt.Fprintf(w, `<details class="nv-trans"><summary>Transcript (%s, %d lines)</summary><ol class="nv-cues"%s>`,
			esc(t0.Label), len(t0.Cues), dirAttr)
		for _, c := range t0.Cues {
			fmt.Fprintf(w, `<li data-t="%.3f" data-end="%.3f"><button type="button" class="nv-ts" aria-label="Jump to %s">%s</button><span class="nv-txt" dir="auto">%s</span></li>`,
				c.Start, c.End, esc(c.Label), esc(c.Label), esc(c.Text))
		}
		w.WriteString(`</ol></details>`)
	}
	return ast.WalkContinue, nil
}
