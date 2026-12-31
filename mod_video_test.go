//go:build !no_video

package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func makeBox(kind string, payload []byte) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(8+len(payload)))
	b.WriteString(kind)
	b.Write(payload)
	return b.Bytes()
}

func makeSyntheticMP4(brand string, withMoov bool, codec string) []byte {
	ftyp := makeBox("ftyp", append([]byte(brand), 0, 0, 0, 0, 'i', 's', 'o', 'm'))
	mdat := makeBox("mdat", bytes.Repeat([]byte{0x42}, 64))
	out := append(ftyp, mdat...)
	if withMoov {
		moov := makeBox("moov", []byte("stsd...."+codec+"....mp4a"))
		out = append(out, moov...)
	}
	return out
}

func makeSyntheticWebM(withDocType bool) []byte {
	b := []byte{0x1A, 0x45, 0xDF, 0xA3, 0x9F, 0x42, 0x82, 0x84}
	if withDocType {
		b = append(b, []byte("webm")...)
	} else {
		b = append(b, []byte("matroska")...)
	}
	return append(b, bytes.Repeat([]byte{0x11}, 64)...)
}

func TestVideoUploadValidationAndRangeServing(t *testing.T) {
	s, do := setup(t)
	s.files = t.TempDir()
	ed := account(t, s, "ed", false)

	upload := func(name string, payload []byte) (*http.Response, string) {
		w, body := do("POST", "/s/uploads", ed, `{"size":`+strconv.Itoa(len(payload))+`,"filename":`+strconv.Quote(name)+`}`)
		if w.StatusCode != 201 {
			t.Fatalf("create %s: %d %s", name, w.StatusCode, body)
		}
		var sess struct{ ID string }
		_ = json.Unmarshal([]byte(body), &sess)
		if w, out := do("PATCH", "/s/uploads/"+sess.ID, ed, string(payload), "Upload-Offset", "0"); w.StatusCode != 204 {
			t.Fatalf("patch %s: %d %s", name, w.StatusCode, out)
		}
		return do("POST", "/s/uploads/"+sess.ID+"/finish", ed, "")
	}

	// 1. Valid WebM succeeds and supports Range requests.
	webm := makeSyntheticWebM(true)
	w, body := upload("Plough demo.webm", webm)
	if w.StatusCode != 201 {
		t.Fatalf("webm finish: %d %s", w.StatusCode, body)
	}
	var res struct {
		Title   string `json:"title"`
		FileURL string `json:"fileURL"`
		MIME    string `json:"mime"`
		Warning string `json:"warning"`
	}
	_ = json.Unmarshal([]byte(body), &res)
	if res.Title != "Plough demo.webm" || res.MIME != "video/webm" {
		t.Fatalf("unexpected webm res: %s", body)
	}
	w, part := do("GET", res.FileURL, "", "", "Range", "bytes=0-11")
	if w.StatusCode != http.StatusPartialContent || len(part) != 12 || !bytes.Equal([]byte(part), webm[:12]) {
		t.Fatalf("video range failed: status=%d len=%d", w.StatusCode, len(part))
	}

	// 2. Non-WebM Matroska is rejected.
	if w, _ := upload("movie.mkv", makeSyntheticWebM(false)); w.StatusCode != 415 {
		t.Errorf("non-webm mkv accepted: %d", w.StatusCode)
	}

	// 3. Valid H.264 MP4 succeeds cleanly without warning.
	w, body = upload("Clip.mp4", makeSyntheticMP4("isom", true, "avc1"))
	if w.StatusCode != 201 || strings.Contains(body, `"warning"`) {
		t.Fatalf("valid mp4 failed: %d %s", w.StatusCode, body)
	}

	// 4. HEVC MP4 succeeds with browser-compatibility warning.
	w, body = upload("Phone.mp4", makeSyntheticMP4("mp42", true, "hvc1"))
	if w.StatusCode != 201 || !strings.Contains(body, "HEVC") {
		t.Fatalf("hevc mp4 warning missing: %d %s", w.StatusCode, body)
	}

	// 5. Truncated MP4 missing moov box is rejected with 415.
	if w, _ := upload("broken.mp4", makeSyntheticMP4("isom", false, "")); w.StatusCode != 415 {
		t.Errorf("truncated mp4 accepted: %d", w.StatusCode)
	}

	// 6. Ogg file is accepted.
	ogg := append([]byte("OggS\x00\x02"), bytes.Repeat([]byte{0x55}, 40)...)
	if w, body := upload("Lecture.ogv", ogg); w.StatusCode != 201 || !strings.Contains(body, `"video/ogg"`) {
		t.Fatalf("ogg upload failed: %d %s", w.StatusCode, body)
	}
}

func TestVideoPreloadNoneCaptionsTranscriptAndSecurity(t *testing.T) {
	s, do := setup(t)
	s.files = t.TempDir()
	ed := account(t, s, "ed", false)
	ad := account(t, s, "ad", true)

	// Place video + optional poster on disk.
	os.WriteFile(filepath.Join(s.files, "talk.webm"), makeSyntheticWebM(true), 0o600)
	os.WriteFile(filepath.Join(s.files, "talk.webm.poster.jpg"), []byte{0xFF, 0xD8, 0xFF, 0xD9}, 0o600)

	// Save English (SRT commas + XSS/STYLE injection attempt!), French (draft), and Arabic (RTL) caption pages.
	enVTT := "---\nlabel: English\n---\nWEBVTT\n\nSTYLE\n::cue { background: url(javascript:alert(1)); }\n\nNOTE ignore this note\n\n1\n00:00:01,000 --> 00:00:04,500\n<b>In 1763</b>, James Small <script>alert(1)</script>redesigned the plough.\n\n2\n00:00:05,000 --> 00:00:09,000\nOnly two horses were needed.\n"
	frVTT := "---\nstatus: draft\n---\nWEBVTT\n\n00:00:01.000 --> 00:00:04.500\nEn 1763, James Small a redessiné la charrue.\n"
	arVTT := "---\ndir: rtl\n---\nWEBVTT\n\n00:00:01.000 --> 00:00:04.500\nفي عام 1763 أعاد جيمس سمول تصميم المحراث.\n"
	enPage, _, err := s.save("talk.webm.en.vtt", enVTT, "ed", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.save("talk.webm.fr.vtt", frVTT, "ed", "", 0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.save("talk.webm.ar.vtt", arVTT, "ed", "", 0); err != nil {
		t.Fatal(err)
	}

	// Render an article embedding both fragment-less ![[talk.webm|480|right]] (must beat navBoxes!)
	// and #t=95,120 with width 640 and caption.
	if _, _, err := s.save("Demo", "# Demo\n\n![[talk.webm|480|right]]\n\n![[talk.webm#t=95,120|640]]\n\n*Demonstration of the Scottish swing plough.*\n", "ed", "", 0); err != nil {
		t.Fatal(err)
	}
	w, html := do("GET", "/w/Demo", "", "")
	if w.StatusCode != 200 {
		t.Fatalf("page status: %d", w.StatusCode)
	}
	// CSP must include media-src 'self'.
	if csp := w.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "media-src 'self'") {
		t.Errorf("CSP missing media-src 'self': %q", csp)
	}
	wantPoster := `poster="/f/talk.webm.poster.jpg"`
	if hasModule("images") {
		wantPoster = `poster="/f/talk.webm.poster.jpg?w=960"`
	}
	for _, want := range []string{
		`<figure class="naiad-video right" style="width:480px"`,
		`<video controls preload="none" playsinline width="640" height="360"`,
		`data-start="95.000" data-end="120.000"`,
		wantPoster,
		`<source src="/f/talk.webm" type="video/webm">`,
		`<track kind="captions" srclang="en" label="English" src="/s/vtt/talk.webm/en?rev=` + strconv.FormatInt(enPage.Rev, 10) + `" default>`,
		`srclang="fr"`,
		`srclang="ar"`,
		`Français (draft)`,
		`<details class="nv-trans">`,
		`In 1763, James Small redesigned the plough.`,
		`<figcaption>Demonstration of the Scottish swing plough.</figcaption>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rendered video page missing %q\n%s", want, html)
		}
	}
	for _, bad := range []string{"<script>", "alert(1)", "javascript:", "STYLE", "ignore this note", `loading="lazy"`} {
		if strings.Contains(html, bad) {
			t.Errorf("sanitization/HTML leaked %q into HTML", bad)
		}
	}

	// GET /s/vtt/talk.webm/en?rev=<rev> returns clean WebVTT with immutable caching and SRT normalized.
	w, vtt := do("GET", "/s/vtt/talk.webm/en?rev="+strconv.FormatInt(enPage.Rev, 10), "", "")
	if w.StatusCode != 200 || !strings.HasPrefix(w.Header.Get("Content-Type"), "text/vtt") || !strings.Contains(w.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("vtt headers wrong: %d %+v", w.StatusCode, w.Header)
	}
	if !strings.Contains(vtt, "00:00:01.000 --> 00:00:04.500") || strings.Contains(vtt, "<script>") || strings.Contains(vtt, "alert(1)") || strings.Contains(vtt, "STYLE") {
		t.Fatalf("vtt body not cleanly normalized/sanitized:\n%s", vtt)
	}

	// GET /s/vtt/talk.webm/ar?format=json returns RTL metadata and cues.
	w, jbody := do("GET", "/s/vtt/talk.webm/ar?format=json", "", "")
	if w.StatusCode != 200 || !strings.Contains(jbody, `"dir":"rtl"`) {
		t.Fatalf("arabic json failed: %d %s", w.StatusCode, jbody)
	}

	// Deleting a caption page hides it from non-admins even while the video remains live.
	do("POST", "/s/deleted", ad, "title=talk.webm.fr.vtt&do=delete", "Content-Type", "application/x-www-form-urlencoded")
	if w, _ := do("GET", "/s/vtt/talk.webm/fr", ed, ""); w.StatusCode != 404 {
		t.Errorf("deleted caption page leaked to non-admin: %d", w.StatusCode)
	}

	// Deleting the video page hides its captions from non-admins too.
	s.save("talk.webm", "# talk.webm\n", "ed", "", 0)
	do("POST", "/s/deleted", ad, "title=talk.webm&do=delete", "Content-Type", "application/x-www-form-urlencoded")
	if w, _ := do("GET", "/s/vtt/talk.webm/en", ed, ""); w.StatusCode != 404 {
		t.Errorf("captions of deleted video leaked to non-admin: %d", w.StatusCode)
	}
	if w, _ := do("GET", "/s/vtt/talk.webm/en", ad, ""); w.StatusCode != 200 || w.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("admin caption view on deleted video: %d %q", w.StatusCode, w.Header.Get("Cache-Control"))
	}
}

func TestVideoEdgeCasesAndEmbedPrecedence(t *testing.T) {
	s, do := setup(t)
	s.files = t.TempDir()
	ed := account(t, s, "ed", false)

	// 1. Video file WITH an existing wiki file page must still render <video>, not mod_embed transclusion!
	os.WriteFile(filepath.Join(s.files, "clip.webm"), makeSyntheticWebM(true), 0o600)
	s.save("clip.webm", "---\ntype: file\n---\n# clip.webm\n\nUNIQUE_FILE_PAGE_MARKER\n", "ed", "", 0)
	os.WriteFile(filepath.Join(s.files, "voice.ogg"), append([]byte("OggS\x00\x02vorbis"), bytes.Repeat([]byte{0x22}, 32)...), 0o600)

	// 2. Nested embeds (blockquote & list item), audio .ogg, and missing video redlink.
	article := "![[clip.webm|360]]\n\n> ![[clip.webm|280]]\n\n- ![[voice.ogg]]\n\n![[missing.webm]]\n"
	h, err := s.on("Article").render(article)
	if err != nil {
		t.Fatal(err)
	}
	hs := string(h)
	if strings.Contains(hs, "UNIQUE_FILE_PAGE_MARKER") {
		t.Fatalf("mod_embed hijacked video embed instead of videoEmbeds:\n%s", hs)
	}
	for _, want := range []string{
		`style="width:360px"`,
		`<blockquote>`,
		`style="width:280px"`,
		`<audio controls preload="none" data-file="voice.ogg"`,
		`<figure class="naiad-video-missing"><a href="/w/missing.webm" class="new">missing.webm</a></figure>`,
	} {
		if !strings.Contains(hs, want) {
			t.Errorf("missing %q in:\n%s", want, hs)
		}
	}

	// 3. WebVTT escaping of math <, &, -->, REGION blocks, and reversed timestamps.
	vttSrc := "WEBVTT\n\nREGION\nid:r1\n\n00:05.000 --> 00:02.000\nreversed ignored\n\n00:01.000 --> 00:03.000\nForce a < b & c > d and A --> B\n"
	s.save("clip.webm.en.vtt", vttSrc, "ed", "", 0)
	w, outVTT := do("GET", "/s/vtt/clip.webm/en", "", "")
	if w.StatusCode != 200 || !strings.Contains(outVTT, "Force a &lt; b &amp; c &gt; d and A → B") || strings.Contains(outVTT, "reversed ignored") || strings.Contains(outVTT, "id:r1") {
		t.Fatalf("VTT escaping/filtering failed:\n%s", outVTT)
	}
	if w, _ := do("GET", "/s/vtt/clip.webm/..bad", "", ""); w.StatusCode != 404 {
		t.Errorf("invalid VTT lang should 404, got %d", w.StatusCode)
	}

	// 4. MP4 edge cases: disallowed brand (415), 64-bit extended box + unknown codec warning (201), audio .ogg upload.
	upload := func(name string, payload []byte) (*http.Response, string) {
		w, body := do("POST", "/s/uploads", ed, `{"size":`+strconv.Itoa(len(payload))+`,"filename":`+strconv.Quote(name)+`}`)
		if w.StatusCode != 201 {
			t.Fatalf("create %s: %d %s", name, w.StatusCode, body)
		}
		var sess struct{ ID string }
		_ = json.Unmarshal([]byte(body), &sess)
		do("PATCH", "/s/uploads/"+sess.ID, ed, string(payload), "Upload-Offset", "0")
		return do("POST", "/s/uploads/"+sess.ID+"/finish", ed, "")
	}
	// Disallowed MP4 brand (neither major nor compatible in allowlist).
	badBrand := append(makeBox("ftyp", []byte("xxxx\x00\x00\x00\x00yyyy")), makeBox("moov", []byte("avc1"))...)
	if w, _ := upload("badbrand.mp4", badBrand); w.StatusCode != 415 {
		t.Errorf("disallowed MP4 brand accepted: %d", w.StatusCode)
	}
	// 64-bit extended size mdat box + qt brand with unknown codec (apcn) -> accepted with codec warning.
	var extMdat bytes.Buffer
	_ = binary.Write(&extMdat, binary.BigEndian, uint32(1))
	extMdat.WriteString("mdat")
	_ = binary.Write(&extMdat, binary.BigEndian, uint64(16+32))
	extMdat.Write(bytes.Repeat([]byte{0x33}, 32))
	qtProRes := append(makeBox("ftyp", []byte("qt  \x00\x00\x00\x00qt  ")), extMdat.Bytes()...)
	qtProRes = append(qtProRes, makeBox("moov", []byte("stsd....apcn...."))...)
	if w, body := upload("camera.mov", qtProRes); w.StatusCode != 201 || !strings.Contains(body, `"warning"`) {
		t.Fatalf("qt unknown-codec MP4 should warn: status=%d body=%s", w.StatusCode, body)
	}
	// Audio Ogg upload sets audio/ogg MIME.
	if w, body := upload("Interview.ogg", append([]byte("OggS\x00\x02vorbis"), bytes.Repeat([]byte{0x11}, 32)...)); w.StatusCode != 201 || !strings.Contains(body, `"audio/ogg"`) {
		t.Fatalf("audio ogg upload failed: status=%d body=%s", w.StatusCode, body)
	}
}

func TestVideoPosterPrecedenceAndPrivacy(t *testing.T) {
	s, do := setup(t)
	s.files = t.TempDir()
	ad := account(t, s, "ad", true)

	os.WriteFile(filepath.Join(s.files, "lecture.webm"), makeSyntheticWebM(true), 0o600)
	jpg := uploadTestJPEG(320, 180)
	os.WriteFile(filepath.Join(s.files, "lecture.webm.poster.jpg"), jpg, 0o600)
	os.WriteFile(filepath.Join(s.files, "FrontPoster.jpg"), jpg, 0o600)
	os.WriteFile(filepath.Join(s.files, "CustomThumb.jpg"), jpg, 0o600)

	wantQuery := ""
	if hasModule("images") {
		wantQuery = "?w=480"
	}

	// 1. Sidecar fallback when no frontmatter or explicit poster is set (320px sidebar -> ?w=480).
	h, err := s.on("P1").render("![[lecture.webm|320|right]]\n")
	if err != nil || !strings.Contains(string(h), `poster="/f/lecture.webm.poster.jpg`+wantQuery+`"`) {
		t.Fatalf("sidecar poster mismatch: err=%v\n%s", err, h)
	}

	// 2. Video file-page frontmatter poster: overrides sidecar (640px -> ?w=960).
	if _, _, err := s.save("lecture.webm", "---\ntype: file\nposter: FrontPoster.jpg\n---\n# lecture.webm\n", "ad", "", 0); err != nil {
		t.Fatal(err)
	}
	want640 := ""
	if hasModule("images") {
		want640 = "?w=960"
	}
	h, err = s.on("P2").render("![[lecture.webm|640]]\n")
	if err != nil || !strings.Contains(string(h), `poster="/f/FrontPoster.jpg`+want640+`"`) {
		t.Fatalf("frontmatter poster mismatch: err=%v\n%s", err, h)
	}

	// 3. Explicit poster= and thumb= embed options override frontmatter poster.
	for _, opt := range []string{"poster=CustomThumb.jpg", "thumb=CustomThumb.jpg"} {
		h, err = s.on("P3").render("![[lecture.webm|640|" + opt + "]]\n")
		if err != nil || !strings.Contains(string(h), `poster="/f/CustomThumb.jpg`+want640+`"`) {
			t.Fatalf("%s mismatch: err=%v\n%s", opt, err, h)
		}
	}

	// 4. Deleting a poster's file page suppresses it and falls back cleanly (never leaks deleted image).
	s.save("CustomThumb.jpg", "# CustomThumb.jpg\n", "ad", "", 0)
	do("POST", "/s/deleted", ad, "title=CustomThumb.jpg&do=delete", "Content-Type", "application/x-www-form-urlencoded")
	h, err = s.on("P4").render("![[lecture.webm|640|poster=CustomThumb.jpg]]\n")
	if err != nil || strings.Contains(string(h), "CustomThumb.jpg") || !strings.Contains(string(h), `poster="/f/FrontPoster.jpg`+want640+`"`) {
		t.Fatalf("deleted poster should fall back to frontmatter poster: err=%v\n%s", err, h)
	}
}

func TestVideoLoopSpeedChaptersAndCrop(t *testing.T) {
	s, do := setup(t)
	s.files = t.TempDir()
	ad := account(t, s, "ad", true)
	os.WriteFile(filepath.Join(s.files, "plough.webm"), makeSyntheticWebM(true), 0o600)

	// 1. Bare loop/muted flags (in any order) + playback speed selector.
	h, err := s.on("V1").render("![[plough.webm|loop|480|muted]]\n")
	if err != nil {
		t.Fatal(err)
	}
	hs := string(h)
	for _, want := range []string{
		`style="width:480px"`,
		`preload="none" playsinline loop muted`,
		`class="nv-speed"`,
		`<option value="1.5">1.5×</option>`,
	} {
		if !strings.Contains(hs, want) {
			t.Errorf("missing %q in:\n%s", want, hs)
		}
	}
	// Key=value forms loop=1|muted=0.
	h2, err := s.on("V1b").render("![[plough.webm|480|loop=1|muted=0]]\n")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(h2), `playsinline loop `) || strings.Contains(string(h2), ` muted`) {
		t.Errorf("loop=1|muted=0 mismatch:\n%s", h2)
	}

	// 2. Chapters via <file>.chapters.vtt: track, interactive strip, JSON endpoint, and named chapter embeds.
	chVTT := "WEBVTT\n\n00:00:00.000 --> 00:00:03.000\nIntroduction\n\n00:00:03.000 --> 00:00:06.000\nMouldboard Anatomy\n\n00:00:06.000 --> 00:00:09.000\nDraught Comparison\n\n00:00:09.000 --> 00:00:12.000\nSoil & Conclusion\n"
	if _, _, err := s.save("plough.webm.chapters.vtt", chVTT, "ad", "", 0); err != nil {
		t.Fatal(err)
	}
	// /s/vtt/{file}/chapters returns clean WebVTT and ?format=json returns structured chapters.
	if w, body := do("GET", "/s/vtt/plough.webm/chapters", "", ""); w.StatusCode != 200 || !strings.HasPrefix(w.Header.Get("Content-Type"), "text/vtt") || !strings.Contains(body, "Draught Comparison") {
		t.Fatalf("chapters VTT failed: status=%d ct=%s body=%s", w.StatusCode, w.Header.Get("Content-Type"), body)
	}
	if w, body := do("GET", "/s/vtt/plough.webm/chapters?format=json", "", ""); w.StatusCode != 200 || !strings.Contains(body, `"Draught Comparison"`) {
		t.Fatalf("chapters JSON failed: status=%d body=%s", w.StatusCode, body)
	}

	// Named chapter embed resolves [start, end] from plough.webm.chapters.vtt without duplicating files.
	h3, err := s.on("V2").render("![[plough.webm#Draught Comparison|480]]\n")
	if err != nil {
		t.Fatal(err)
	}
	h3s := string(h3)
	for _, want := range []string{
		`data-start="6.000"`,
		`data-end="9.000"`,
		`<track kind="chapters" label="Chapters" src="/s/vtt/plough.webm/chapters?rev=`,
		`Clip: Draught Comparison (0:06–0:09)`,
		`class="nv-full"`,
		`class="nv-chapters"`,
		`data-t="6.000" data-end="9.000"`,
	} {
		if !strings.Contains(h3s, want) {
			t.Errorf("named chapter embed missing %q in:\n%s", want, h3s)
		}
	}

	// 3. Consistent single-frame spatial crop (crop=x,y,w,h) + custom transport bar.
	h4, err := s.on("V3").render("![[plough.webm#t=3,6|480|loop|crop=80,45,480,270]]\n")
	if err != nil {
		t.Fatal(err)
	}
	h4s := string(h4)
	for _, want := range []string{
		`class="naiad-video nv-cropped"`,
		`<div class="nv-frame" style="aspect-ratio:480/270">`,
		`width="480" height="270"`,
		`data-start="3.000" data-end="6.000" data-crop="80,45,480,270"`,
		`class="nv-ctrl" hidden`,
		`class="nv-seek"`,
	} {
		if !strings.Contains(h4s, want) {
			t.Errorf("cropped video missing %q in:\n%s", want, h4s)
		}
	}
	// Invalid crop is ignored safely.
	hBad, err := s.on("V3b").render("![[plough.webm|480|crop=-1,0,10,10]]\n")
	if err != nil || strings.Contains(string(hBad), "nv-cropped") || strings.Contains(string(hBad), "data-crop=") {
		t.Fatalf("invalid crop should be ignored: err=%v\n%s", err, hBad)
	}

	// 4. Deleting .chapters.vtt hides chapters from HTML and returns 404 to readers.
	do("POST", "/s/deleted", ad, "title=plough.webm.chapters.vtt&do=delete", "Content-Type", "application/x-www-form-urlencoded")
	if w, _ := do("GET", "/s/vtt/plough.webm/chapters", "", ""); w.StatusCode != 404 {
		t.Errorf("deleted chapters.vtt should 404, got %d", w.StatusCode)
	}
	hDel, err := s.on("V4").render("![[plough.webm#Draught Comparison|480]]\n")
	if err != nil || strings.Contains(string(hDel), "nv-chapters") || strings.Contains(string(hDel), `kind="chapters"`) {
		t.Fatalf("deleted chapters should not render: err=%v\n%s", err, hDel)
	}

	// 5. Lazy video editor script /s/static/videdit.js is served on demand (GET + HEAD).
	if w, body := do("GET", "/s/static/videdit.js", "", ""); w.StatusCode != 200 || !strings.Contains(w.Header.Get("Content-Type"), "javascript") || !strings.Contains(body, "openVideoEditor") {
		t.Fatalf("videdit.js GET failed: status=%d ct=%s", w.StatusCode, w.Header.Get("Content-Type"))
	}
	if w, _ := do("HEAD", "/s/static/videdit.js", "", ""); w.StatusCode != 200 {
		t.Errorf("videdit.js HEAD failed: status=%d", w.StatusCode)
	}
	// 6. Lazy WebVTT caption/chapter editor script /s/static/vttedit.js is served on demand (GET + HEAD).
	if w, body := do("GET", "/s/static/vttedit.js", "", ""); w.StatusCode != 200 || !strings.Contains(w.Header.Get("Content-Type"), "javascript") || !strings.Contains(body, "mountVttEditor") {
		t.Fatalf("vttedit.js GET failed: status=%d ct=%s", w.StatusCode, w.Header.Get("Content-Type"))
	}
	if w, _ := do("HEAD", "/s/static/vttedit.js", "", ""); w.StatusCode != 200 {
		t.Errorf("vttedit.js HEAD failed: status=%d", w.StatusCode)
	}
}

func TestAudioOralHistoryEmbedAndCaptions(t *testing.T) {
	s, do := setup(t)
	s.files = t.TempDir()
	ed := account(t, s, "ed", false)

	// 1. Pure-Go upload validation for Opus (.opus), MP3 (.mp3), and WAV (.wav).
	opusBytes := append([]byte("OggS\x00\x02\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x01\x13OpusHead\x01\x01"), make([]byte, 32)...)
	mp3Bytes := append([]byte("ID3\x03\x00\x00\x00\x00\x00\x0a"), make([]byte, 32)...)
	wavBytes := append([]byte("RIFF\x24\x00\x00\x00WAVEfmt "), make([]byte, 32)...)

	upload := func(name string, payload []byte) {
		t.Helper()
		w, body := do("POST", "/s/uploads", ed, `{"size":`+strconv.Itoa(len(payload))+`,"filename":"`+name+`"}`)
		if w.StatusCode != 201 {
			t.Fatalf("create %s: %d %s", name, w.StatusCode, body)
		}
		var u struct{ ID string }
		_ = json.Unmarshal([]byte(body), &u)
		if w, out := do("PATCH", "/s/uploads/"+u.ID, ed, string(payload), "Upload-Offset", "0"); w.StatusCode != 204 {
			t.Fatalf("patch %s: %d %s", name, w.StatusCode, out)
		}
		if w, out := do("POST", "/s/uploads/"+u.ID+"/finish", ed, ""); w.StatusCode != 201 {
			t.Fatalf("finish %s: %d %s", name, w.StatusCode, out)
		}
	}
	upload("oral_history.opus", opusBytes)
	upload("field_tape.mp3", mp3Bytes)
	upload("bell.wav", wavBytes)

	// 2. Attach transcript and chapters pages to oral_history.opus and render an embed with clip range.
	s.save("oral_history.opus.en.vtt", "WEBVTT\n\n00:00:01.000 --> 00:00:05.000\nWe ploughed the east ridge at dawn.\n", "ed", "", 0)
	s.save("oral_history.opus.chapters.vtt", "WEBVTT\n\n00:00:00.000 --> 00:00:10.000\nSpring Ploughing\n", "ed", "", 0)

	h, err := s.on("OralHistory").render("![[oral_history.opus#Spring Ploughing|480]]\n\n![[field_tape.mp3#t=5,20]]\n")
	if err != nil {
		t.Fatal(err)
	}
	hs := string(h)
	for _, want := range []string{
		`<audio controls preload="none" data-file="oral history.opus" data-end="10.000">`,
		`<source src="/f/oral%20history.opus" type="audio/ogg">`,
		`Full audio</button>`,
		`We ploughed the east ridge at dawn.`,
		`class="nv-chapters"`,
		`<audio controls preload="none" data-file="field tape.mp3" data-start="5.000" data-end="20.000">`,
		`<source src="/f/field%20tape.mp3" type="audio/mpeg">`,
	} {
		if !strings.Contains(hs, want) {
			t.Errorf("oral history audio render missing %q in:\n%s", want, hs)
		}
	}
}


