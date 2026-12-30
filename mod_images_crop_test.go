//go:build !no_images

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// makeCornerPNG builds a 4-quadrant color image (TL=Red, TR=Green, BL=Blue, BR=Yellow)
// so any rotation, flip, or crop can be verified visually to the exact quadrant & pixel.
func makeQuadrantImage(w, h int) *image.RGBA {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			var c color.RGBA
			switch {
			case x < w/2 && y < h/2:
				c = color.RGBA{240, 20, 20, 255} // Red (TL)
			case x >= w/2 && y < h/2:
				c = color.RGBA{20, 220, 20, 255} // Green (TR)
			case x < w/2 && y >= h/2:
				c = color.RGBA{20, 20, 240, 255} // Blue (BL)
			default:
				c = color.RGBA{240, 230, 20, 255} // Yellow (BR)
			}
			m.SetRGBA(x, y, c)
		}
	}
	return m
}

// encodeWithEXIF produces a JPEG whose raw pixels are inverse-transformed for ori (1..8)
// and tagged with EXIF Orientation=ori, so when displayed upright it ALWAYS shows
// TL=Red, TR=Green, BL=Blue, BR=Yellow with visual dimensions 120x80!
func encodeWithEXIF(ori int) []byte {
	upright := makeQuadrantImage(120, 80)
	rw, rh := 120, 80
	if ori > 4 {
		rw, rh = 80, 120
	}
	raw := image.NewRGBA(image.Rect(0, 0, rw, rh))
	// Invert turned{raw, ori, 120, 80}.At(x, y): for every visual (x, y) in 120x80,
	// find which raw pixel turned.At reads and place upright(x, y) there.
	for y := range 80 {
		for x := range 120 {
			sx, sy := x, y
			W, H := 119, 79
			switch ori {
			case 2:
				sx = W - x
			case 3:
				sx, sy = W-x, H-y
			case 4:
				sy = H - y
			case 5:
				sx, sy = y, x
			case 6:
				sx, sy = y, W-x
			case 7:
				sx, sy = H-y, W-x
			case 8:
				sx, sy = H-y, x
			}
			raw.Set(sx, sy, upright.At(x, y))
		}
	}
	var jpg bytes.Buffer
	_ = jpeg.Encode(&jpg, raw, &jpeg.Options{Quality: 98})
	rawBytes := jpg.Bytes()
	if ori == 1 {
		return rawBytes
	}
	exif := []byte{
		'E', 'x', 'i', 'f', 0, 0,
		'I', 'I', '*', 0, 8, 0, 0, 0,
		1, 0,
		0x12, 0x01, 0x03, 0x00, 1, 0, 0, 0, byte(ori), 0, 0, 0,
		0, 0, 0, 0,
	}
	hdr := append([]byte{0xFF, 0xD8, 0xFF, 0xE1, 0, byte(len(exif) + 2)}, exif...)
	return append(hdr, rawBytes[2:]...)
}

func dominantColor(c color.Color) string {
	r, g, b, _ := c.RGBA()
	r8, g8, b8 := r>>8, g>>8, b>>8
	switch {
	case r8 > 180 && g8 > 180 && b8 < 80:
		return "Y" // Yellow
	case r8 > 180 && g8 < 80 && b8 < 80:
		return "R" // Red
	case g8 > 160 && r8 < 80 && b8 < 80:
		return "G" // Green
	case b8 > 180 && r8 < 80 && g8 < 80:
		return "B" // Blue
	default:
		return fmt.Sprintf("?(%d,%d,%d)", r8, g8, b8)
	}
}

// TestT3AAll96D4OrientationsAndCrops verifies pixel-exact parity across all
// 8 EXIF orientations x 4 turns x 3 flips (= 96 combos), plus cropping the
// resulting top-left quadrant on every EXIF orientation.
func TestT3AAll96D4OrientationsAndCrops(t *testing.T) {
	s, _ := setup(t)
	s.files = t.TempDir()

	// Precompute expected 4 corners [TL, TR, BL, BR] of upright [R, G, B, Y] after turn -> flip.
	expectedCorners := func(turn int, flip string) [4]string {
		// [TL, TR, BL, BR]
		c := [4]string{"R", "G", "B", "Y"}
		for range (turn / 90) & 3 {
			// 90 deg CW: TL<-BL, TR<-TL, BR<-TR, BL<-BR
			c = [4]string{c[2], c[0], c[3], c[1]}
		}
		switch flip {
		case "h":
			c = [4]string{c[1], c[0], c[3], c[2]}
		case "v":
			c = [4]string{c[2], c[3], c[0], c[1]}
		}
		return c
	}

	for ori := 1; ori <= 8; ori++ {
		name := fmt.Sprintf("ori%d.jpg", ori)
		p := filepath.Join(s.files, name)
		if err := os.WriteFile(p, encodeWithEXIF(ori), 0o600); err != nil {
			t.Fatal(err)
		}
		diskPath, canon, d, ok := s.original(name)
		if !ok || d.w != 120 || d.h != 80 || d.turn != ori {
			t.Fatalf("ori=%d: got dims=%+v ok=%v", ori, d, ok)
		}

		for _, turn := range []int{0, 90, 180, 270} {
			for _, flip := range []string{"", "h", "v"} {
				sp := imageSpec{Turn: turn, Flip: flip}
				want := expectedCorners(turn, flip)
				wantW, wantH := 120, 80
				if turn == 90 || turn == 270 {
					wantW, wantH = 80, 120
				}
				data, _, err := renderTransform(diskPath, canon, d, sp, 0)
				if err != nil {
					t.Fatalf("ori=%d turn=%d flip=%q: %v", ori, turn, flip, err)
				}
				img, _, err := image.Decode(bytes.NewReader(data))
				if err != nil {
					t.Fatal(err)
				}
				if img.Bounds().Dx() != wantW || img.Bounds().Dy() != wantH {
					t.Fatalf("ori=%d turn=%d flip=%q: dims=%v want %dx%d", ori, turn, flip, img.Bounds(), wantW, wantH)
				}
				got := [4]string{
					dominantColor(img.At(10, 10)),
					dominantColor(img.At(wantW-11, 10)),
					dominantColor(img.At(10, wantH-11)),
					dominantColor(img.At(wantW-11, wantH-11)),
				}
				if got != want {
					t.Fatalf("ori=%d turn=%d flip=%q: corners=%v want %v", ori, turn, flip, got, want)
				}
			}
		}

		// Crop strictly the bottom-right quadrant after turn=90|flip=h on every EXIF orientation.
		// After turn=90 (80x120): [B, R, Y, G]; after flip=h: [R, B, G, Y] -> BR is Yellow ("Y")!
		spCrop := imageSpec{Turn: 90, Flip: "h", Crop: [4]int{40, 60, 40, 60}}
		data, _, err := renderTransform(diskPath, canon, d, spCrop, 0)
		if err != nil {
			t.Fatalf("ori=%d crop: %v", ori, err)
		}
		img, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds().Dx() != 40 || img.Bounds().Dy() != 60 {
			t.Fatalf("ori=%d crop dims=%v want 40x60", ori, img.Bounds())
		}
		if c := dominantColor(img.At(20, 30)); c != "Y" {
			t.Fatalf("ori=%d crop center color=%s, want Y", ori, c)
		}
	}
}

func TestT3AAllowlistPreviewAlphaAndGIFGuard(t *testing.T) {
	s, do := setup(t)
	s.files = t.TempDir()
	ed := account(t, s, "ed", false)
	ad := account(t, s, "ad", true)

	// Write a 600x400 JPEG with EXIF=6 (upright 400x600? Wait: encodeWithEXIF produces upright 120x80).
	os.WriteFile(filepath.Join(s.files, "plough.jpg"), encodeWithEXIF(6), 0o600)

	// 1. Unreferenced crop hash must return 404 (prevents arbitrary cache-fill DoS).
	sp := parseImageSpec("300|right|turn=90|flip=h|crop=40,60,40,60")
	if sp.Px != 300 || sp.Side != "right" || sp.Turn != 90 || sp.Flip != "h" || sp.Crop != [4]int{40, 60, 40, 60} {
		t.Fatalf("parseImageSpec failed: %+v", sp)
	}
	// Caption numbers must never become width.
	if capSpec := parseImageSpec("Plate 4|1808|turn=180"); capSpec.Px != 0 || capSpec.Turn != 180 {
		t.Fatalf("caption number parsed as width: %+v", capSpec)
	}

	h := sp.hash("plough.jpg")
	if w, _ := do("GET", "/f/plough.jpg?s="+h, "", ""); w.StatusCode != 404 {
		t.Fatalf("unreferenced crop allowed: %d, want 404", w.StatusCode)
	}

	// 2. Unsaved POST /s/preview emits HMAC-signed preview URL that renders in-memory without writing to disk.
	form := url.Values{"in": {"Draft"}, "text": {"![[plough.jpg|300|turn=90|flip=h|crop=40,60,40,60]]\n"}}.Encode()
	w, previewHTML := do("POST", "/s/preview", ed, form, "Content-Type", "application/x-www-form-urlencoded")
	if w.StatusCode != 200 || !strings.Contains(previewHTML, "sig=") {
		t.Fatalf("preview missing signed crop URL: %d %s", w.StatusCode, previewHTML)
	}
	reSrc := regexp.MustCompile(`src="(/f/plough\.jpg\?[^"]+)"`)
	m := reSrc.FindStringSubmatch(previewHTML)
	if len(m) < 2 {
		t.Fatalf("could not extract signed src from: %s", previewHTML)
	}
	signedURL := strings.ReplaceAll(m[1], "&amp;", "&")
	w, prevImg := do("GET", signedURL, "", "")
	if w.StatusCode != 200 || w.Header.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("signed preview fetch failed: %d %q", w.StatusCode, w.Header.Get("Cache-Control"))
	}
	if _, err := os.Stat(filepath.Join(s.files, "crop", h)); err == nil {
		t.Error("unsaved preview must not write crop cache to disk")
	}
	im, _, err := image.Decode(strings.NewReader(prevImg))
	if err != nil || im.Bounds().Dx() != 40 || im.Bounds().Dy() != 60 || dominantColor(im.At(20, 30)) != "Y" {
		t.Fatalf("signed preview image wrong: err=%v bounds=%v", err, im.Bounds())
	}
	// Tampering with signature must fail with 404.
	if w, _ := do("GET", signedURL+"x", "", ""); w.StatusCode != 404 {
		t.Errorf("tampered signature accepted: %d", w.StatusCode)
	}

	// 3. Saving the page indexes image_crops, allowing /f/plough.jpg?s=<hash> and caching to disk.
	pg, _, err := s.save("Lothian", "![[plough.jpg|300|right|turn=90|flip=h|crop=40,60,40,60]]\n", "ed", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	w, cropBytes := do("GET", "/f/plough.jpg?s="+h, "", "")
	if w.StatusCode != 200 {
		t.Fatalf("allowlisted crop failed: %d", w.StatusCode)
	}
	im, _, err = image.Decode(strings.NewReader(cropBytes))
	if err != nil || im.Bounds().Dx() != 40 || im.Bounds().Dy() != 60 || dominantColor(im.At(20, 30)) != "Y" {
		t.Fatalf("saved crop wrong: err=%v bounds=%v", err, im.Bounds())
	}
	if _, err := os.Stat(filepath.Join(s.files, "crop", h, "0")); err != nil {
		t.Errorf("expected cached crop on disk: %v", err)
	}

	// 4. GET /s/image-meta returns post-EXIF dimensions (120x80) and animated=false.
	w, metaBody := do("GET", "/s/image-meta?file=plough.jpg", "", "")
	var meta struct {
		W        int  `json:"w"`
		H        int  `json:"h"`
		Turn     int  `json:"turn"`
		Animated bool `json:"animated"`
	}
	if err := json.Unmarshal([]byte(metaBody), &meta); w.StatusCode != 200 || err != nil || meta.W != 120 || meta.H != 80 || meta.Turn != 6 || meta.Animated {
		t.Fatalf("image-meta mismatch: %d %s (%v)", w.StatusCode, metaBody, err)
	}

	// 5. Removing the embed from the page removes it from image_crops allowlist.
	pg, _, err = s.save("Lothian", "No image anymore.\n", "ed", "", pg.Rev)
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := do("GET", "/f/plough.jpg?s="+h, "", ""); w.StatusCode != 404 {
		t.Errorf("removed crop still allowed: %d, want 404", w.StatusCode)
	}

	// 6. Deleting the image page hides its crops and metadata from non-admins.
	s.save("plough.jpg", "# plough.jpg\n", "ed", "", 0)
	if _, _, err := s.save("Lothian", "![[plough.jpg|turn=90]]\n", "ed", "", pg.Rev); err != nil {
		t.Fatal(err)
	}
	do("POST", "/s/deleted", ad, "title=plough.jpg&do=delete", "Content-Type", "application/x-www-form-urlencoded")
	sp90 := parseImageSpec("turn=90")
	if w, _ := do("GET", "/f/plough.jpg?s="+sp90.hash("plough.jpg"), ed, ""); w.StatusCode != 404 {
		t.Errorf("deleted image crop leaked to non-admin: %d", w.StatusCode)
	}
	if w, _ := do("GET", "/s/image-meta?file=plough.jpg", ed, ""); w.StatusCode != 404 {
		t.Errorf("deleted image meta leaked to non-admin: %d", w.StatusCode)
	}

	// 7. Transparent PNG preserves alpha channel when cropped/turned.
	alphaImg := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	alphaImg.SetNRGBA(5, 5, color.NRGBA{255, 0, 0, 128})
	var pbuf bytes.Buffer
	_ = png.Encode(&pbuf, alphaImg)
	os.WriteFile(filepath.Join(s.files, "alpha.png"), pbuf.Bytes(), 0o600)
	s.save("AlphaPage", "![[alpha.png|turn=90]]\n", "ed", "", 0)
	w, abytes := do("GET", "/f/alpha.png?s="+parseImageSpec("turn=90").hash("alpha.png"), "", "")
	if w.StatusCode != 200 || w.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("PNG transparency not preserved: %d %q", w.StatusCode, w.Header.Get("Content-Type"))
	}
	dec, _, err := image.Decode(strings.NewReader(abytes))
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, a := dec.At(0, 0).RGBA()
	if a != 0 {
		t.Errorf("expected transparent pixel alpha=0, got %d", a)
	}

	// 8. Multi-frame animated GIF is detected and never silently flattened.
	pal := color.Palette{color.Black, color.White}
	g := &gif.GIF{
		Image: []*image.Paletted{
			image.NewPaletted(image.Rect(0, 0, 16, 16), pal),
			image.NewPaletted(image.Rect(0, 0, 16, 16), pal),
		},
		Delay: []int{10, 10},
	}
	var gbuf bytes.Buffer
	_ = gif.EncodeAll(&gbuf, g)
	os.WriteFile(filepath.Join(s.files, "anim.gif"), gbuf.Bytes(), 0o600)
	if !isAnimatedGIF(filepath.Join(s.files, "anim.gif"), "anim.gif") {
		t.Error("multi-frame GIF not detected as animated")
	}
	// /s/static/imgedit.js is served only on demand with JS content-type.
	if w, js := do("GET", "/s/static/imgedit.js", "", ""); w.StatusCode != 404 && !strings.Contains(w.Header.Get("Content-Type"), "javascript") {
		t.Errorf("unexpected imgedit.js response: %d %q len=%d", w.StatusCode, w.Header.Get("Content-Type"), len(js))
	}
}
