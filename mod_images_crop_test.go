//go:build !no_images

package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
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

// makeQuadrantImage builds a 4-quadrant color image (TL=Red, TR=Green, BL=Blue, BR=Yellow)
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

	// 8. Multi-frame animated GIF is detected once in dims.animated, omits ?s= in HTML, and falls back on ?s=.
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
	_, _, gd, gok := s.original("anim.gif")
	if !gok || !gd.animated {
		t.Fatalf("multi-frame GIF not detected in dims.animated: ok=%v d=%+v", gok, gd)
	}
	if h, err := s.render("![[anim.gif|turn=90]]\n"); err != nil || strings.Contains(string(h), "?s=") {
		t.Errorf("animated GIF embed should omit ?s= transform: err=%v html=%s", err, h)
	}
	if w, body := do("GET", "/f/anim.gif?s="+parseImageSpec("turn=90").hash("anim.gif"), "", ""); w.StatusCode != 200 || !bytes.Equal([]byte(body), gbuf.Bytes()) {
		t.Errorf("animated GIF ?s= should fall back to original bytes: status=%d len=%d", w.StatusCode, len(body))
	}

	// /s/static/imgedit.js is served on demand via asset() with JS content-type and HEAD support.
	if w, js := do("GET", "/s/static/imgedit.js", "", ""); w.StatusCode != 200 || !strings.Contains(w.Header.Get("Content-Type"), "javascript") || len(js) == 0 {
		t.Errorf("unexpected imgedit.js response: %d %q len=%d", w.StatusCode, w.Header.Get("Content-Type"), len(js))
	}
	if w, _ := do("HEAD", "/s/static/imgedit.js", "", ""); w.StatusCode != 200 {
		t.Errorf("HEAD /s/static/imgedit.js: got %d, want 200", w.StatusCode)
	}
}

func TestT3AUppercaseDeletedPageScalingAndBackfill(t *testing.T) {
	s, do := setup(t)
	s.files = t.TempDir()
	ad := account(t, s, "ad", true)

	// Larger 400x200 JPEG with UPPERCASE .JPG extension.
	var jbuf bytes.Buffer
	_ = jpeg.Encode(&jbuf, makeQuadrantImage(400, 200), &jpeg.Options{Quality: 95})
	os.WriteFile(filepath.Join(s.files, "Scan.JPG"), jbuf.Bytes(), 0o600)

	// 1. Uppercase extension is indexed into image_crops (regression for missing (?i)).
	sp := parseImageSpec("300|crop=0,0,360,180")
	h := sp.hash("Scan.JPG")
	pg, _, err := s.save("UpperPage", "![[Scan.JPG|300|crop=0,0,360,180]]\n", "ed", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	// Scaled derivative ?s=<hash>&w=240 renders at 240x120 and serves from disk cache on 2nd request.
	w, scaled := do("GET", "/f/Scan.JPG?s="+h+"&w=240", "", "")
	cfg, _, err := image.DecodeConfig(strings.NewReader(scaled))
	if w.StatusCode != 200 || err != nil || cfg.Width != 240 || cfg.Height != 120 {
		t.Fatalf("uppercase scaled crop failed: status=%d cfg=%+v err=%v", w.StatusCode, cfg, err)
	}
	if w2, scaled2 := do("GET", "/f/Scan.JPG?s="+h+"&w=240", "", ""); w2.StatusCode != 200 || scaled2 != scaled {
		t.Fatalf("cached scaled crop mismatch: status=%d len=%d vs %d", w2.StatusCode, len(scaled2), len(scaled))
	}

	// 2. Deleting the referencing page immediately revokes crop access (404); restoring re-allows it (200).
	do("POST", "/s/deleted", ad, "title=UpperPage&do=delete", "Content-Type", "application/x-www-form-urlencoded")
	if w, _ := do("GET", "/f/Scan.JPG?s="+h, "", ""); w.StatusCode != 404 {
		t.Errorf("crop of deleted referencing page leaked: got %d, want 404", w.StatusCode)
	}
	do("POST", "/s/deleted", ad, "title=UpperPage&do=restore", "Content-Type", "application/x-www-form-urlencoded")
	if w, _ := do("GET", "/f/Scan.JPG?s="+h, "", ""); w.StatusCode != 200 {
		t.Errorf("restored referencing page crop failed: got %d, want 200", w.StatusCode)
	}
	_ = pg

	// 3. Expired HMAC preview signature is rejected with 404.
	exp := int64(1000)
	sig := signPreviewCrop("Scan.JPG", sp.canonical(), exp)
	expiredURL := fmt.Sprintf("/f/Scan.JPG?s=%s&spec=%s&exp=%d&sig=%s", h, url.QueryEscape(sp.canonical()), exp, sig)
	if w, _ := do("GET", expiredURL, "", ""); w.StatusCode != 404 {
		t.Errorf("expired preview signature accepted: %d", w.StatusCode)
	}

	// 4. Out-of-bounds crop clamps cleanly without panicking.
	_, _, rect := parseImageSpec("crop=9999,9999,50,50").outputDims(dims{w: 400, h: 200})
	if rect.Min.X != 399 || rect.Min.Y != 199 || rect.Dx() != 1 || rect.Dy() != 1 {
		t.Errorf("out-of-bounds crop clamp wrong: %v", rect)
	}

	// 5. startImageCrops backfills empty image_crops table from existing live pages.
	if _, err := s.w.Exec(`delete from image_crops`); err != nil {
		t.Fatal(err)
	}
	if err := startImageCrops(s.Store); err != nil {
		t.Fatal(err)
	}
	if w, _ := do("GET", "/f/Scan.JPG?s="+h, "", ""); w.StatusCode != 200 {
		t.Errorf("startImageCrops backfill missed crop: got %d, want 200", w.StatusCode)
	}
}

func TestT3DerivedFilePages(t *testing.T) {
	s, do := setup(t)
	s.files = t.TempDir()
	ed := account(t, s, "ed", false)
	ad := account(t, s, "ad", true)

	// Base 120x80 quadrant JPEG: TL=R, TR=G, BL=B, BR=Y.
	os.WriteFile(filepath.Join(s.files, "Plate.jpg"), encodeWithEXIF(1), 0o600)
	s.save("Plate.jpg", "---\ntype: file\n---\n# Plate.jpg\n", "ed", "", 0)

	// 1. Create a derived file page via PUT /w/ (same request agents and editor use).
	// Cropping the bottom-right quadrant (60,40,60,40) produces a 60x40 Yellow image.
	derBody := "---\ntype: file\nfrom: Plate.jpg\ncrop: 60,40,60,40\n---\n# Plate detail.jpg\n\n![[Plate detail.jpg]]\n\n- **Derived from:** [[Plate.jpg]]\n"
	if w, out := do("PUT", "/w/Plate_detail.jpg?comment=Derived", ed, derBody); w.StatusCode != 200 && w.StatusCode != 201 && w.StatusCode != 204 {
		t.Fatalf("PUT derived page failed: %d %s", w.StatusCode, out)
	}

	// 2. Article embedding ![[Plate detail.jpg|320]] renders cache-busted /f/ URL with 60x40 data-size.
	h, err := s.on("Article").render("![[Plate detail.jpg|320]]\n")
	if err != nil {
		t.Fatal(err)
	}
	hs := string(h)
	if !strings.Contains(hs, `data-size="60,40"`) || !strings.Contains(hs, `/f/Plate%20detail.jpg?v=`) {
		t.Fatalf("derived embed mismatch:\n%s", hs)
	}

	// 3. GET /f/Plate detail.jpg serves pixel-exact 60x40 Yellow crop + ETag 304.
	w, body := do("GET", "/f/Plate%20detail.jpg", "", "")
	if w.StatusCode != 200 {
		t.Fatalf("GET derived file failed: %d %s", w.StatusCode, body)
	}
	img, _, err := image.Decode(strings.NewReader(body))
	if err != nil {
		t.Fatalf("decode derived image: %v", err)
	}
	if img.Bounds().Dx() != 60 || img.Bounds().Dy() != 40 {
		t.Errorf("derived dims = %dx%d, want 60x40", img.Bounds().Dx(), img.Bounds().Dy())
	}
	if got := dominantColor(img.At(30, 20)); got != "Y" {
		t.Errorf("derived pixel = %s, want Y (BR quadrant)", got)
	}
	etag := w.Header.Get("ETag")
	if etag == "" {
		t.Fatal("missing ETag on derived image")
	}
	if w304, _ := do("GET", "/f/Plate%20detail.jpg", "", "", "If-None-Match", etag); w304.StatusCode != 304 {
		t.Errorf("ETag conditional GET: got %d, want 304", w304.StatusCode)
	}

	// 4. /s/image-meta returns derived metadata pointing at the full original (120x80) and current steps.
	w, metaBody := do("GET", "/s/image-meta?file=Plate+detail.jpg", "", "")
	if w.StatusCode != 200 {
		t.Fatalf("image-meta derived: %d %s", w.StatusCode, metaBody)
	}
	var meta struct {
		File    string   `json:"file"`
		Derived bool     `json:"derived"`
		From    string   `json:"from"`
		Rev     int64    `json:"rev"`
		W       int      `json:"w"`
		H       int      `json:"h"`
		Extra   []string `json:"extra"`
	}
	if err := json.Unmarshal([]byte(metaBody), &meta); err != nil {
		t.Fatal(err)
	}
	if !meta.Derived || meta.From != "Plate.jpg" || meta.W != 120 || meta.H != 80 || meta.Rev == 0 || strings.Join(meta.Extra, "|") != "crop=60,40,60,40" {
		t.Fatalf("unexpected derived meta: %+v", meta)
	}

	// 5. /s/images?q=Plate+detail finds the derived file page for editor search.
	if w, body := do("GET", "/s/images?q=detail", "", ""); w.StatusCode != 200 || !strings.Contains(body, "Plate detail.jpg") {
		t.Errorf("/s/images missed derived file: %d %s", w.StatusCode, body)
	}

	// 6. Depth-1 cycle guard: derived page pointing at another derived page is rejected (404).
	s.save("Chain.jpg", "---\ntype: file\nfrom: Plate detail.jpg\nturn: 90\n---\n# Chain.jpg\n", "ed", "", 0)
	if w, _ := do("GET", "/f/Chain.jpg", "", ""); w.StatusCode != 404 {
		t.Errorf("chained derived image should 404, got %d", w.StatusCode)
	}

	// 7. Privacy: deleting the source original hides the derived image from readers (404)
	// and serves no-store to admins; restoring brings it back.
	do("POST", "/s/deleted", ad, "title=Plate.jpg&do=delete", "Content-Type", "application/x-www-form-urlencoded")
	if w, _ := do("GET", "/f/Plate%20detail.jpg", "", ""); w.StatusCode != 404 {
		t.Errorf("derived image leaked after source deleted: %d", w.StatusCode)
	}
	if w, _ := do("GET", "/s/image-meta?file=Plate+detail.jpg", "", ""); w.StatusCode != 404 {
		t.Errorf("derived image-meta leaked after source deleted: %d", w.StatusCode)
	}
	if w, _ := do("GET", "/f/Plate%20detail.jpg", ad, ""); w.StatusCode != 200 || w.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("admin access to deleted-source derived image: %d %q", w.StatusCode, w.Header.Get("Cache-Control"))
	}
	do("POST", "/s/deleted", ad, "title=Plate.jpg&do=restore", "Content-Type", "application/x-www-form-urlencoded")

	// Deleting the derived page itself hides it from readers.
	do("POST", "/s/deleted", ad, "title=Plate+detail.jpg&do=delete", "Content-Type", "application/x-www-form-urlencoded")
	if w, _ := do("GET", "/f/Plate%20detail.jpg", "", ""); w.StatusCode != 404 {
		t.Errorf("deleted derived page leaked: %d", w.StatusCode)
	}
}

func TestImageDecompressionBombGuard(t *testing.T) {
	// Construct a tiny 33-byte valid PNG header declaring 8000x6000 (48M pixels > pixelsMost).
	// decodeImageBounded and renderTransform must reject it via DecodeConfig before image.Decode.
	var hdr bytes.Buffer
	hdr.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	ihdr := []byte{
		'I', 'H', 'D', 'R',
		0, 0, 0x1f, 0x40, // width = 8000
		0, 0, 0x17, 0x70, // height = 6000
		8, 2, 0, 0, 0, // 8-bit RGB
	}
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], 13)
	hdr.Write(lenBuf[:])
	hdr.Write(ihdr)
	var crcBuf [4]byte
	binary.BigEndian.PutUint32(crcBuf[:], crc32.ChecksumIEEE(ihdr))
	hdr.Write(crcBuf[:])

	p := filepath.Join(t.TempDir(), "bomb.png")
	if err := os.WriteFile(p, hdr.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := decodeImageBounded(p); !errors.Is(err, errImageTooBig) {
		t.Fatalf("decodeImageBounded(8000x6000) = %v, want errImageTooBig", err)
	}
	// Even if dims were forged with big=false, renderTransform must still reject via decodeImageBounded!
	if _, _, err := renderTransform(p, "bomb.png", dims{w: 8000, h: 6000, big: false}, imageSpec{Turn: 90}, 480); !errors.Is(err, errImageTooBig) {
		t.Fatalf("renderTransform(8000x6000) = %v, want errImageTooBig", err)
	}
	// Overflow safety on extreme dimensions.
	if !tooBig(image.Config{Width: 1 << 30, Height: 1 << 30, ColorModel: color.NRGBAModel}, nil) {
		t.Fatal("tooBig did not catch int overflow dimensions")
	}
}


