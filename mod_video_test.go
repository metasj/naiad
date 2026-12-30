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
	for _, want := range []string{
		`<figure class="naiad-video right" style="width:480px"`,
		`<video controls preload="none" playsinline loading="lazy" width="640" height="360"`,
		`data-start="95.000" data-end="120.000"`,
		`poster="/f/talk.webm.poster.jpg"`,
		`<source src="/f/talk.webm" type="video/webm">`,
		`<track kind="captions" srclang="en" label="English" src="/s/vtt/talk.webm/en?rev=` + strconv.FormatInt(enPage.Rev, 10) + `" default>`,
		`srclang="fr"`,
		`srclang="ar"`,
		`Français (draft)`,
		`<details class="nv-trans">`,
		`In 1763, James Small alert(1)redesigned the plough.`,
		`<figcaption>Demonstration of the Scottish swing plough.</figcaption>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rendered video page missing %q\n%s", want, html)
		}
	}
	for _, bad := range []string{"<script>", "javascript:", "STYLE", "ignore this note"} {
		if strings.Contains(html, bad) {
			t.Errorf("sanitization leaked %q into HTML", bad)
		}
	}

	// GET /s/vtt/talk.webm/en?rev=<rev> returns clean WebVTT with immutable caching and SRT normalized.
	w, vtt := do("GET", "/s/vtt/talk.webm/en?rev="+strconv.FormatInt(enPage.Rev, 10), "", "")
	if w.StatusCode != 200 || !strings.HasPrefix(w.Header.Get("Content-Type"), "text/vtt") || !strings.Contains(w.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("vtt headers wrong: %d %+v", w.StatusCode, w.Header)
	}
	if !strings.Contains(vtt, "00:00:01.000 --> 00:00:04.500") || strings.Contains(vtt, "<script>") || strings.Contains(vtt, "STYLE") {
		t.Fatalf("vtt body not cleanly normalized/sanitized:\n%s", vtt)
	}

	// GET /s/vtt/talk.webm/ar?format=json returns RTL metadata and cues.
	w, jbody := do("GET", "/s/vtt/talk.webm/ar?format=json", "", "")
	if w.StatusCode != 200 || !strings.Contains(jbody, `"dir":"rtl"`) {
		t.Fatalf("arabic json failed: %d %s", w.StatusCode, jbody)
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
