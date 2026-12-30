//go:build !no_video && !no_images

package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

func allocated() uint64 { var m runtime.MemStats; runtime.ReadMemStats(&m); return m.TotalAlloc >> 20 }

func TestReviewGIFIsNotDecodedToShowIt(t *testing.T) {
	s, do := setup(t)
	s.files = t.TempDir()
	m := image.NewPaletted(image.Rect(0, 0, 1500, 1500), color.Palette{color.Black, color.White})
	for name, n := range map[string]int{"still.gif": 1, "moving.gif": 60} {
		g := &gif.GIF{}
		for range n {
			g.Image, g.Delay = append(g.Image, m), append(g.Delay, 1)
		}
		var b bytes.Buffer
		gif.EncodeAll(&b, g)
		os.WriteFile(filepath.Join(s.files, name), b.Bytes(), 0o644)
		before := allocated()
		do("GET", "/f/"+name, "", "")
		if used := allocated() - before; used > 20 {
			t.Errorf("%s: %d MB to show a file of %d KB", name, used, b.Len()>>10)
		}
		if _, _, d, _ := s.original(name); d.animated != (n > 1) {
			t.Errorf("%s: animated %v", name, d.animated)
		}
	}
}

func TestReviewTranscriptOnceForEachFile(t *testing.T) {
	s, _ := setup(t)
	s.files = t.TempDir()
	os.WriteFile(filepath.Join(s.files, "talk.webm"), []byte("x"), 0o644)
	var v strings.Builder
	v.WriteString("WEBVTT\n\n")
	for i := range 2000 {
		fmt.Fprintf(&v, "%02d:%02d.000 --> %02d:%02d.900\nSome words said here\n\n", i/60, i%60, i/60, i%60)
	}
	if _, _, err := s.save("talk.webm.en.vtt", v.String(), "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	h, err := s.on("A").render(strings.Repeat("![[talk.webm]]\n\n", 50))
	if err != nil || strings.Count(string(h), "<video") != 50 || strings.Count(string(h), `<ol class="nv-cues"`) != 1 {
		t.Errorf("%d players, %d transcripts, %d KB, %v", strings.Count(string(h), "<video"), strings.Count(string(h), `<ol class="nv-cues"`), len(h)>>10, err)
	}
}

func TestReviewCropInPreviewOfLongPage(t *testing.T) {
	s, do := setup(t)
	s.files = t.TempDir()
	ann := account(t, s, "ann", false)
	os.WriteFile(filepath.Join(s.files, "a.jpg"), uploadTestJPEG(400, 200), 0o644)
	txt := "![[a.jpg|crop=10,10,100,50]]\n" + strings.Repeat("Words and words and words.\n\n", 9000)
	_, h := do("POST", "/s/preview", ann, url.Values{"text": {txt}, "in": {"A"}}.Encode(), "Content-Type", "application/x-www-form-urlencoded")
	m := regexp.MustCompile(`src="([^"]+)"`).FindStringSubmatch(h)
	if m == nil {
		t.Fatalf("no picture: %.200s", h)
	}
	if w, _ := do("GET", strings.ReplaceAll(m[1], "&amp;", "&"), ann, ""); w.StatusCode != 200 {
		t.Errorf("%s: %d", m[1], w.StatusCode)
	}
}

func TestReviewCropsAreLimitedAndRemoved(t *testing.T) {
	s, do := setup(t)
	s.files = t.TempDir()
	os.WriteFile(filepath.Join(s.files, "a.jpg"), uploadTestJPEG(400, 200), 0o644)
	var b strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&b, "![[a.jpg|crop=%d,%d,50,50]]\n", i%300, i/300)
	}
	if _, _, err := s.save("Many", b.String(), "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	var n int
	s.r.QueryRow(`select count(*) from image_crops where page>0`).Scan(&n)
	if n != mostCrops {
		t.Errorf("%d crops allowed", n)
	}
	old := filepath.Join(s.files, "crop", "0123456789abcdef")
	os.MkdirAll(old, 0o755)
	hash := parseImageSpec("crop=0,0,50,50").hash("a.jpg")
	if w, _ := do("GET", "/f/a.jpg?s="+hash, "", ""); w.StatusCode != 200 {
		t.Fatal(w.StatusCode)
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("the files of a crop that no page has are still there")
	}
	if _, err := os.Stat(filepath.Join(s.files, "crop", hash)); err != nil {
		t.Error("the files of a crop in use are gone")
	}
	if startImageCrops(s.Store) != nil {
		t.Error("second start")
	}
}

func TestReviewMP4OfEmptyBoxes(t *testing.T) {
	var b bytes.Buffer
	b.WriteString("\x00\x00\x00\x14ftypisom\x00\x00\x00\x00isom")
	for range 1 << 20 {
		binary.Write(&b, binary.BigEndian, uint32(8))
		b.WriteString("free")
	}
	f, err := os.Create(filepath.Join(t.TempDir(), "x"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.Write(b.Bytes())
	f.Seek(0, 0)
	t0 := time.Now()
	validateVideoUpload(f, "x.mp4", int64(b.Len()))
	if d := time.Since(t0); d > 300*time.Millisecond {
		t.Errorf("%v for 8 MB", d)
	}
}
