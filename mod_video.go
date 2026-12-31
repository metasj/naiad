//go:build !no_video

package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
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

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"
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
//           with pure-Go WebM / MP4 (box walker + 64 KB streaming moov codec check) / Ogg validation.

var (
	videoRe       = regexp.MustCompile(`(?i)\.(webm|mp4|ogv|ogg|opus|mp3|m4a|wav)$`)
	vttPageRe     = regexp.MustCompile(`(?i)^(.+\.(?:webm|mp4|ogv|ogg|opus|mp3|m4a|wav))\.([a-z]{2,3}(?:-[a-z0-9]{2,8})?)\.vtt$`)
	vttTimeRe     = regexp.MustCompile(`^((?:\d{1,2}:)?\d{2}:\d{2}[.,]\d{3})\s+-->\s+((?:\d{1,2}:)?\d{2}:\d{2}[.,]\d{3})(.*)$`)
	vttUnsafeBlk  = regexp.MustCompile(`(?is)<(?:script|style)\b[^>]*>.*?</(?:script|style)>`)
	vttTagRe      = regexp.MustCompile(`</?[a-zA-Z!][^>]*>`)
	mediaFragT    = regexp.MustCompile(`(?i)(?:^|&)t=(\d+(?:\.\d+)?)(?:,(\d+(?:\.\d+)?))?`)
	vttCueEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "-->", "→")
)

func init() {
	registerUploadValidator(validateVideoUpload)
	register(Module{
		Name: "video",
		CSP:  map[string]string{"media-src": "'self' blob:"},
		Markdown: func(s *Server, exist map[string]bool) []goldmark.Option {
			return []goldmark.Option{
				// Priority 80: ahead of mod_embed (90) and mod_boxes (400) so ![[talk.webm]]
				// always renders as a video player even when talk.webm has a file page.
				goldmark.WithParserOptions(parser.WithASTTransformers(util.Prioritized(videoEmbeds{}, 80))),
				goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(videoRenderer{s: s, exist: exist, seen: map[string][]captionTrack{}, room: newRoom()}, 190))),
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

// scanMP4Codecs scans up to limit bytes from r using a constant 64 KB rolling buffer
// (preserving 3-byte overlap across chunks) so large moov boxes never spike heap RAM.
func scanMP4Codecs(r io.Reader, limit int64) (codecs []string, hasHEVC bool) {
	known := []string{"avc1", "av01", "vp09", "mp4a", "Opus", "hvc1", "hev1"}
	seen := make([]bool, len(known))
	buf := make([]byte, 64<<10+3)
	overlap := 0
	rem := limit
	for rem > 0 {
		want := int(min(rem, int64(len(buf)-overlap)))
		n, err := r.Read(buf[overlap : overlap+want])
		if n > 0 {
			window := buf[:overlap+n]
			for i, cc := range known {
				if !seen[i] && bytes.Contains(window, []byte(cc)) {
					seen[i] = true
					codecs = append(codecs, cc)
					if cc == "hvc1" || cc == "hev1" {
						hasHEVC = true
					}
				}
			}
			rem -= int64(n)
			if len(window) >= 3 {
				copy(buf[:3], window[len(window)-3:])
				overlap = 3
			} else {
				overlap = len(window)
			}
		}
		if err != nil {
			break
		}
	}
	return codecs, hasHEVC
}

// probeMP4 walks top-level ISO BMFF boxes via Seek (O(box count), never reads mdat)
// and streams the moov box (capped at 4 MB) in 64 KB chunks for known codec fourCCs.
func probeMP4(f *os.File, fileSize int64) (mp4Probe, error) {
	var p mp4Probe
	var off int64
	var hdr [16]byte
	for n := 0; off+8 <= fileSize && n < 100000; n++ { // a real file has far fewer boxes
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
			u64 := binary.BigEndian.Uint64(hdr[8:16])
			if u64 > math.MaxInt64 {
				break
			}
			size = int64(u64)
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
				ok := mp4AllowedBrands[string(buf[0:4])]
				for i := 8; !ok && i+4 <= len(buf); i += 4 {
					ok = mp4AllowedBrands[string(buf[i:i+4])]
				}
				p.badBrand = !ok
			}
		case "moov":
			p.hasMoov = true
			p.codecs, p.hasHEVC = scanMP4Codecs(f, min(size-hdrLen, 4<<20))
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
			return uploadCheck{}, true, Refused("Matroska file is not WebM; upload browser-ready WebM, MP4, or Ogg.")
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
			return uploadCheck{}, true, Refused("Unsupported MP4 brand; upload standard browser-ready MP4 (H.264/AV1 + AAC/Opus).")
		}
		if !pr.hasMoov {
			return uploadCheck{}, true, Refused("Truncated or invalid MP4 (missing moov metadata box).")
		}
		warn := ""
		if pr.hasHEVC {
			warn = "This MP4 uses HEVC (H.265), which may not play in all browsers. H.264, VP9, or AV1 is recommended."
		} else if len(pr.codecs) == 0 {
			warn = "No standard browser video/audio codec (H.264/AV1/VP9/AAC/Opus) was detected in this MP4; playback may fail in some browsers."
		}
		meta, _ := json.Marshal(map[string]any{"container": "mp4", "codecs": pr.codecs})
		codecStr := ""
		if len(pr.codecs) > 0 {
			codecStr = " (" + strings.Join(pr.codecs, ", ") + ")"
		}
		ext, mime, tag, kind := ".mp4", "video/mp4", "video", "MP4 video"
		if strings.HasSuffix(strings.ToLower(filename), ".m4a") {
			ext, mime, tag, kind = ".m4a", "audio/mp4", "audio", "M4A audio"
		}
		return uploadCheck{
			Ext:     ext,
			MIME:    mime,
			Tag:     tag,
			Details: fmt.Sprintf("- **Format:** %s%s, %s\n", kind, codecStr, formatBytes(size)),
			Meta:    string(meta),
			Warning: warn,
		}, true, nil
	}

	// 3. Ogg / Opus (OggS magic)
	if len(b) >= 4 && string(b[:4]) == "OggS" {
		low := strings.ToLower(filename)
		ext, mime, tag, kind := ".ogv", "video/ogg", "video", "Ogg video"
		if !bytes.Contains(b, []byte("theora")) && (bytes.Contains(b, []byte("OpusHead")) || strings.HasSuffix(low, ".opus")) {
			ext, mime, tag, kind = ".opus", "audio/ogg", "audio", "Opus audio"
		} else if strings.HasSuffix(low, ".ogg") && !bytes.Contains(b, []byte("theora")) {
			ext, mime, tag, kind = ".ogg", "audio/ogg", "audio", "Ogg audio"
		}
		meta, _ := json.Marshal(map[string]any{"container": "ogg"})
		return uploadCheck{
			Ext:     ext,
			MIME:    mime,
			Tag:     tag,
			Details: fmt.Sprintf("- **Format:** %s, %s\n", kind, formatBytes(size)),
			Meta:    string(meta),
		}, true, nil
	}

	// 4. MP3 (ID3 tag or valid MPEG audio frame sync with .mp3 extension)
	if len(b) >= 3 && (string(b[:3]) == "ID3" || (strings.HasSuffix(strings.ToLower(filename), ".mp3") && b[0] == 0xFF && (b[1]&0xE0) == 0xE0 && (b[1]&0x18) != 0x08 && (b[1]&0x06) != 0x00)) {
		meta, _ := json.Marshal(map[string]any{"container": "mp3"})
		return uploadCheck{
			Ext:     ".mp3",
			MIME:    "audio/mpeg",
			Tag:     "audio",
			Details: fmt.Sprintf("- **Format:** MP3 audio, %s\n", formatBytes(size)),
			Meta:    string(meta),
		}, true, nil
	}

	// 5. WAV (RIFF....WAVE)
	if len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WAVE" {
		meta, _ := json.Marshal(map[string]any{"container": "wav"})
		return uploadCheck{
			Ext:     ".wav",
			MIME:    "audio/wav",
			Tag:     "audio",
			Details: fmt.Sprintf("- **Format:** WAV audio, %s\n", formatBytes(size)),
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

func sanitizeCueLine(line string) string {
	s := vttUnsafeBlk.ReplaceAllString(line, "")
	s = vttTagRe.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

// parseWebVTT parses a caption page (with optional YAML frontmatter, WebVTT or SRT body),
// strips STYLE/NOTE/REGION blocks and HTML/script tags, and returns sanitized cues plus
// frontmatter metadata (dir, status, label).
func parseWebVTT(src string) (cues []vttCue, dir, status, label string) {
	head, body := split(src)
	for line := range strings.SplitSeq(head, "\n") {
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
			if clean := sanitizeCueLine(lines[i]); clean != "" {
				textLines = append(textLines, clean)
			}
		}
		if len(textLines) == 0 {
			continue
		}
		cues = append(cues, vttCue{
			Start: st,
			End:   en,
			Label: formatHumanTime(st),
			Text:  strings.Join(textLines, "\n"),
		})
	}
	return cues, dir, status, label
}

func renderCleanVTT(cues []vttCue) string {
	var sb strings.Builder
	sb.WriteString("WEBVTT\n\n")
	for _, c := range cues {
		fmt.Fprintf(&sb, "%s --> %s\n%s\n\n", formatVTTTime(c.Start), formatVTTTime(c.End), vttCueEscaper.Replace(c.Text))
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

// Fallback names for builds with -tags no_languages or languages beyond mod_languages.
var fallbackLangNames = map[string]string{
	"en": "English", "fr": "Français", "de": "Deutsch", "es": "Español",
	"it": "Italiano", "pt": "Português", "nl": "Nederlands", "pl": "Polski",
	"ru": "Русский", "uk": "Українська", "ar": "العربية", "he": "עברית",
	"fa": "فارسی", "ur": "اردو", "zh": "中文", "ja": "日本語", "ko": "한국어",
	"hi": "हिन्दी", "sv": "Svenska", "tr": "Türkçe", "vi": "Tiếng Việt", "id": "Bahasa Indonesia",
}

func isRTLLang(code string) bool {
	base, _, _ := strings.Cut(strings.ToLower(code), "-")
	return base == "ar" || base == "he" || base == "fa" || base == "ur"
}

func langLabel(code, override string) string {
	if override != "" {
		return override
	}
	low := strings.ToLower(code)
	if n := languageNamed(low); n != "" {
		return n
	}
	if n, ok := fallbackLangNames[low]; ok {
		return n
	}
	if base, _, ok := strings.Cut(low, "-"); ok {
		if n := languageNamed(base); n != "" {
			return n + " (" + code + ")"
		}
		if n, ok := fallbackLangNames[base]; ok {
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
		if dir == "" && isRTLLang(lang) {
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
	allowed, cache := s.fileAccess(r, file, "max-age=300")
	if !allowed {
		http.NotFound(w, r)
		return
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
	} else if cache != "no-store" && r.FormValue("rev") == strconv.FormatInt(p.Rev, 10) {
		cache = "public, max-age=86400, immutable"
	}

	cues, dir, status, lbl := parseWebVTT(p.Text)
	if dir == "" && isRTLLang(lang) {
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
	poster   string
	px       int
	side     string
	start    float64
	end      float64
	loop     bool
	muted    bool
	crop     [4]int // x, y, w, h (w>0 && h>0 means consistent frame crop across all frames)
}

func (v *videoNode) hasCrop() bool              { return v.crop[2] > 0 && v.crop[3] > 0 }
func (*videoNode) Kind() ast.NodeKind           { return videoNodeKind }
func (v *videoNode) Dump(src []byte, level int) { ast.DumpHelper(v, src, level, nil, nil) }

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

func (s *Server) videoChapters(canonName string) ([]vttCue, int64) {
	if s.r == nil {
		return nil, 0
	}
	p, err := s.load(canonName + ".chapters.vtt")
	if err != nil || p.Deleted {
		return nil, 0
	}
	cues, _, _, _ := parseWebVTT(p.Text)
	if len(cues) == 0 {
		return nil, 0
	}
	return cues, p.Rev
}

type videoEmbeds struct{}

func (videoEmbeds) Transform(doc *ast.Document, r text.Reader, _ parser.Context) {
	src := r.Source()
	// Transform standalone video paragraphs inside document, blockquotes, and list items
	// (skipping table cells where block-level <figure> HTML is invalid).
	var walk func(parent ast.Node)
	walk = func(parent ast.Node) {
		var next ast.Node
		for n := parent.FirstChild(); n != nil; n = next {
			next = n.NextSibling()
			if _, inTable := n.(*extast.TableCell); inTable {
				continue
			}
			_, isPara := n.(*ast.Paragraph)
			_, isTextBlk := n.(*ast.TextBlock)
			if !isPara && !isTextBlk {
				if n.HasChildren() {
					walk(n)
				}
				continue
			}
			if n.ChildCount() != 1 {
				continue
			}
			wl, ok := n.FirstChild().(*wikilink.Node)
			if !ok || !wl.Embed || !videoRe.Match(wl.Target) {
				continue
			}
			target := string(bytes.TrimSuffix(wl.Target, []byte(`\`)))
			frag := string(bytes.TrimSuffix(wl.Fragment, []byte(`\`)))
			lbl := string(wl.Text(src))
			if lbl == target {
				lbl = ""
			}
			px, side, named, flags := parseEmbedOptions(lbl, 1920, "loop", "muted")
			vn := &videoNode{
				target:   target,
				fragment: frag,
				px:       px,
				side:     side,
				loop:     flags["loop"],
				muted:    flags["muted"],
			}
			for _, kv := range named {
				switch kv[0] {
				case "poster", "thumb":
					vn.poster = kv[1]
				case "crop":
					if c, ok := parseCropRect(kv[1]); ok {
						vn.crop = c
					}
				case "loop":
					vn.loop = kv[1] != "0" && !strings.EqualFold(kv[1], "false")
				case "muted":
					vn.muted = kv[1] != "0" && !strings.EqualFold(kv[1], "false")
				}
			}
			vn.start, vn.end = parseTimeFragment(frag)
			parent.ReplaceChild(parent, n, vn)

			// Attach optional *italic caption* paragraph directly below, matching figure conventions.
			if c, ok := next.(*ast.Paragraph); ok && c.ChildCount() == 1 {
				if e, ok := c.FirstChild().(*ast.Emphasis); ok && e.Level == 1 {
					next = next.NextSibling()
					parent.RemoveChild(parent, c)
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
	walk(doc)
}

var videoCaptionKind = ast.NewNodeKind("VideoCaption")

type videoCaption struct{ ast.Emphasis }

func (*videoCaption) Kind() ast.NodeKind { return videoCaptionKind }

type videoRenderer struct {
	s     *Server
	exist map[string]bool
	seen  map[string][]captionTrack // captions already read for this page
	room  *int                      // bytes of transcript that the page can still get
}

// mostTranscript is how much transcript one page shows, in bytes of its text.
const mostTranscript = 2 << 20

// transcript says whether the page still has room for these lines, and takes it.
func (vr videoRenderer) transcript(cues []vttCue) bool {
	n := 0
	for _, c := range cues {
		n += len(c.Text) + 100
	}
	if n > *vr.room {
		return false
	}
	*vr.room -= n
	return true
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
				mime = map[string]string{
					".webm": "video/webm", ".mp4": "video/mp4", ".ogv": "video/ogg",
					".ogg": "audio/ogg", ".opus": "audio/ogg", ".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".wav": "audio/wav",
				}[ext]
				return n, mime, true
			}
		}
	}
	return "", "", false
}

// posterWidth picks the smallest standard thumbnail width >= showW so large photos
// used as video thumbnails don't ship multi-megabyte originals as poster="...".
func posterWidth(showW int) int {
	for _, w := range []int{480, 960, 1440} {
		if w >= showW {
			return w
		}
	}
	return 1440
}

func (vr videoRenderer) resolvePosterImage(name string, showW int) string {
	name = strings.TrimSpace(name)
	if name == "" || !imageRe.MatchString(name) || strings.ContainsAny(name, `/\`) || strings.HasPrefix(name, ".") {
		return ""
	}
	canon := ""
	if _, rec, found := vr.s.blobDiskPath(name); found {
		canon = rec.File
	} else if vr.s.files != "" {
		for _, n := range []string{name, cleanTitle(name)} {
			if _, err := os.Stat(filepath.Join(vr.s.files, n)); err == nil {
				canon = n
				break
			}
		}
	}
	if canon == "" {
		return ""
	}
	if pg, err := vr.s.find(canon); err == nil && pg.Deleted {
		return ""
	}
	u := "/f/" + url.PathEscape(canon)
	if hasModule("images") && !strings.HasSuffix(strings.ToLower(canon), ".gif") {
		u += "?w=" + strconv.Itoa(posterWidth(showW))
	}
	return u
}

func (vr videoRenderer) frontmatterPoster(canonName string) string {
	if vr.s.r == nil {
		return ""
	}
	p, err := vr.s.load(canonName)
	if err != nil || p.Deleted {
		return ""
	}
	head, _ := split(p.Text)
	for line := range strings.SplitSeq(head, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "poster", "thumbnail":
			return strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return ""
}

// findPoster resolves a thumbnail image in precedence order:
// 1) explicit poster=/thumb= embed option, 2) video file page frontmatter poster:,
// 3) sidecar <video>.poster.{jpg,png,webp}.
func (vr videoRenderer) findPoster(canonName, explicit string, showW int) string {
	if explicit != "" {
		if u := vr.resolvePosterImage(explicit, showW); u != "" {
			return u
		}
	}
	if fm := vr.frontmatterPoster(canonName); fm != "" {
		if u := vr.resolvePosterImage(fm, showW); u != "" {
			return u
		}
	}
	for _, ext := range []string{".poster.jpg", ".poster.png", ".poster.webp"} {
		if u := vr.resolvePosterImage(canonName+ext, showW); u != "" {
			return u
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

	chapters, chapRev := vr.s.videoChapters(canon)
	start, end := v.start, v.end
	clipLabel := ""
	// Named chapter embed (![[talk.webm#Draught Comparison]]) resolves [start, end]
	// directly from <file>.chapters.vtt so pages can reuse one segment without duplicating files.
	if v.fragment != "" && start == 0 && end == 0 && len(chapters) > 0 {
		wantFold := fold(v.fragment)
		wantSlug := slug(v.fragment)
		for _, ch := range chapters {
			if fold(ch.Text) == wantFold || slug(ch.Text) == wantSlug {
				start, end = ch.Start, ch.End
				clipLabel = ch.Text
				break
			}
		}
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
	if v.hasCrop() {
		showH = max(1, showW*v.crop[3]/v.crop[2])
	}

	w.WriteString(`<figure class="naiad-video`)
	if v.side != "" {
		w.WriteString(" " + v.side)
	}
	if v.hasCrop() {
		w.WriteString(" nv-cropped")
	}
	fmt.Fprintf(w, `" style="width:%dpx" data-file="%s">`, showW, esc(canon))

	fileURL := "/f/" + url.PathEscape(canon)
	isAudio := strings.HasPrefix(mime, "audio/")
	flagsAttr := ""
	if v.loop {
		flagsAttr += " loop"
	}
	if v.muted {
		flagsAttr += " muted"
	}
	if isAudio {
		fmt.Fprintf(w, `<audio controls preload="none"%s data-file="%s"`, flagsAttr, esc(canon))
		if start > 0 {
			fmt.Fprintf(w, ` data-start="%.3f"`, start)
		}
		if end > 0 {
			fmt.Fprintf(w, ` data-end="%.3f"`, end)
		}
		fmt.Fprintf(w, `><source src="%s" type="%s">`, esc(fileURL), esc(mime))
	} else {
		if v.hasCrop() {
			fmt.Fprintf(w, `<div class="nv-frame" style="aspect-ratio:%d/%d">`, v.crop[2], v.crop[3])
		}
		fmt.Fprintf(w, `<video controls preload="none" playsinline%s width="%d" height="%d" data-file="%s"`,
			flagsAttr, showW, showH, esc(canon))
		if start > 0 {
			fmt.Fprintf(w, ` data-start="%.3f"`, start)
		}
		if end > 0 {
			fmt.Fprintf(w, ` data-end="%.3f"`, end)
		}
		if v.hasCrop() {
			fmt.Fprintf(w, ` data-crop="%d,%d,%d,%d"`, v.crop[0], v.crop[1], v.crop[2], v.crop[3])
		}
		if poster := vr.findPoster(canon, v.poster, showW); poster != "" {
			fmt.Fprintf(w, ` poster="%s"`, esc(poster))
		}
		fmt.Fprintf(w, `><source src="%s" type="%s">`, esc(fileURL), esc(mime))
	}

	tracks, again := vr.seen[canon]
	if !again {
		tracks = vr.s.videoCaptions(canon)
		vr.seen[canon] = tracks
	}
	for i, tr := range tracks {
		vttURL := fmt.Sprintf("/s/vtt/%s/%s?rev=%d", url.PathEscape(canon), url.PathEscape(tr.Lang), tr.Rev)
		def := ""
		if i == 0 {
			def = " default"
		}
		fmt.Fprintf(w, `<track kind="captions" srclang="%s" label="%s" src="%s"%s>`,
			esc(tr.Lang), esc(tr.Label), esc(vttURL), def)
	}
	if len(chapters) > 0 {
		chURL := fmt.Sprintf("/s/vtt/%s/chapters?rev=%d", url.PathEscape(canon), chapRev)
		fmt.Fprintf(w, `<track kind="chapters" label="Chapters" src="%s">`, esc(chURL))
	}
	fmt.Fprintf(w, `<p><a href="%s">Download %s</a></p>`, esc(fileURL), esc(canon))
	if isAudio {
		w.WriteString(`</audio>`)
	} else {
		w.WriteString(`</video>`)
		if v.hasCrop() {
			w.WriteString(`</div><div class="nv-ctrl" hidden><button type="button" class="nv-play" aria-label="Play or pause">▶</button><input type="range" class="nv-seek" min="0" max="1000" value="0" aria-label="Seek"><span class="nv-time">0:00</span><button type="button" class="nv-mute" aria-label="Mute or unmute">🔊</button><button type="button" class="nv-fs" aria-label="Fullscreen">⛶</button></div>`)
		}
	}

	// Compact player bar: clip badge, playback speed, caption switcher, and wiki links.
	w.WriteString(`<div class="nv-bar">`)
	if start > 0 || end > 0 {
		rangeTxt := formatHumanTime(start)
		if end > 0 {
			rangeTxt += "–" + formatHumanTime(end)
		} else {
			rangeTxt += "+"
		}
		fullLabel := "Full video"
		if isAudio {
			fullLabel = "Full audio"
		}
		if clipLabel != "" {
			fmt.Fprintf(w, `<span class="nv-clip">Clip: %s (%s) <button type="button" class="nv-full">%s</button></span>`, esc(clipLabel), esc(rangeTxt), fullLabel)
		} else {
			fmt.Fprintf(w, `<span class="nv-clip">Clip %s <button type="button" class="nv-full">%s</button></span>`, esc(rangeTxt), fullLabel)
		}
	}
	w.WriteString(`<label class="nv-spd">Speed <select class="nv-speed" aria-label="Playback speed"><option value="0.5">0.5×</option><option value="0.75">0.75×</option><option value="1" selected>1×</option><option value="1.25">1.25×</option><option value="1.5">1.5×</option><option value="2">2×</option></select></label>`)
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

	// Interactive chapter markers strip from <file>.chapters.vtt.
	if len(chapters) > 0 {
		w.WriteString(`<div class="nv-chapters" role="group" aria-label="Chapters">`)
		for _, ch := range chapters {
			fmt.Fprintf(w, `<button type="button" class="nv-ch" data-t="%.3f" data-end="%.3f"><span class="nv-cht">%s</span> %s</button>`,
				ch.Start, ch.End, esc(ch.Label), esc(ch.Text))
		}
		w.WriteString(`</div>`)
	}

	// Server-rendered accessible HTML transcript (readable with JS disabled & without playing video!).
	if len(tracks) > 0 && (again || !vr.transcript(tracks[0].Cues)) { // once for each file
		fmt.Fprintf(w, `<p class="nv-trans"><a href="%s">Transcript (%s)</a></p>`, esc(pageURL(tracks[0].Title)), esc(tracks[0].Label))
	} else if len(tracks) > 0 {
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

func newRoom() *int { n := mostTranscript; return &n }
