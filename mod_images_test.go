//go:build !no_images

package main

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"mime/multipart"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func picture(w, h int, kind string) []byte {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			m.Set(x, y, color.RGBA{uint8(255 * x / w), uint8(255 * y / h), 0, 255}) // red grows to the right, green down
		}
	}
	var b bytes.Buffer
	if kind == "png" {
		png.Encode(&b, m)
	} else {
		jpeg.Encode(&b, m, nil)
	}
	return b.Bytes()
}

func TestUpload(t *testing.T) {
	s, do := setup(t)
	s.files = t.TempDir()
	ed, ad := account(t, s, "ed", false), account(t, s, "ad", true)
	send := func(who, name string, b []byte, fields ...string) (int, string) {
		var body bytes.Buffer
		m := multipart.NewWriter(&body)
		f, _ := m.CreateFormFile("file", name)
		f.Write(b)
		for i := 0; i < len(fields); i += 2 {
			m.WriteField(fields[i], fields[i+1])
		}
		m.Close()
		w, out := do("POST", "/upload", who, body.String(), "Content-Type", m.FormDataContentType())
		return w.StatusCode, out
	}
	big := picture(1200, 600, "jpeg")
	if c, _ := send("", "x.jpg", big); c != 401 {
		t.Error("no account", c)
	}
	if c, _ := send(ed, "x.jpg", []byte("<svg onload=alert(1)>")); c != 415 {
		t.Error("not an image", c)
	}
	c, title := send(ed, "../My_[plough].PNG", big, "caption", "A plough\n\n# in use", "source", "[[Horse]]")
	if c != 201 || title != "My plough.jpg" {
		t.Fatal(c, title)
	}
	if p, err := s.load(title); err != nil || !strings.Contains(p.Text, "- **Caption:** A plough # in use\n- **Source:** [[Horse]]\n- **Size:** 1200 × 600 pixels") {
		t.Error(p.Text, err)
	}
	if c, again := send(ed, "My plough.jpg", big); c != 201 || again != title {
		t.Error("the same image again", c, again)
	}
	if c, other := send(ed, "My plough.jpg", picture(300, 300, "jpeg")); c != 201 || other != "My plough 2.jpg" {
		t.Error("another image of that name", c, other)
	}
	w, b := do("GET", "/f/My%20plough.jpg?w=480", "", "")
	m, _, err := image.DecodeConfig(strings.NewReader(b))
	if w.StatusCode != 200 || err != nil || m.Width != 480 || m.Height != 240 {
		t.Error("small copy", w.StatusCode, m, err)
	}
	made, _ := os.Stat(filepath.Join(s.files, "thumb/480/My plough.jpg"))
	do("GET", "/f/My%20plough.jpg?w=480", "", "")
	if now, _ := os.Stat(filepath.Join(s.files, "thumb/480/My plough.jpg")); made == nil || !made.ModTime().Equal(now.ModTime()) {
		t.Error("the small copy is made once")
	}
	if _, b := do("GET", "/f/My_plough.jpg?w=333", "", ""); len(b) != len(big) {
		t.Error("only fixed widths are made", len(b))
	}
	if _, b := do("GET", "/images?q=plough", "", ""); b != "[\"My plough.jpg\",\"My plough 2.jpg\"]\n" && b != "[\"My plough 2.jpg\",\"My plough.jpg\"]\n" {
		t.Error(b)
	}
	for _, f := range []string{"/f/wiki.db", "/f/..%2fwiki.jpg", "/f/thumb%2f480%2fMy%20plough.jpg"} {
		if w, _ := do("GET", f, "", ""); w.StatusCode != 404 {
			t.Error(f, w.StatusCode)
		}
	}
	form := "title=My+plough.jpg&do=delete"
	do("POST", "/admin", ad, form, "Content-Type", "application/x-www-form-urlencoded")
	if w, _ := do("GET", "/f/My%20plough.jpg?w=480", ed, ""); w.StatusCode != 404 {
		t.Error("a deleted image is shown", w.StatusCode)
	}
	if w, _ := do("GET", "/f/My%20plough.jpg", ad, ""); w.StatusCode != 200 {
		t.Error("admins can still see it", w.StatusCode)
	}
	if c, _ := send(ed, "My plough.jpg", big); c == 201 {
		t.Error("a deleted image came back")
	}
}

func TestFigures(t *testing.T) {
	s, _ := setup(t)
	s.files = t.TempDir()
	os.WriteFile(filepath.Join(s.files, "a.jpg"), picture(1200, 600, "jpeg"), 0o600)
	h, err := s.render("Text\n\n![[a.jpg|300|right]]\n\n*A plough, see [[Horse|the horse]].*\n\n*Not a caption.*\n\n![[a.jpg]]\n\nAnd ![[a.jpg|80]] here, ![[gone.png]].")
	b := string(h)
	for _, want := range []string{`<figure class="right" style="width:300px">`, `width="300" height="150"`, `<figcaption>A plough, see <a href="/w/Horse" class="new">the horse</a>.</figcaption></figure>`,
		`<p><em>Not a caption.</em></p>`, `width="704" height="352"`, `/f/a.jpg?w=960 960w`, `width="80" height="40"`, `class="new">gone.png</a>`} {
		if !strings.Contains(b, want) {
			t.Errorf("no %s in %s", want, b)
		}
	}
	if err != nil || strings.Count(b, "<figure") != 2 {
		t.Error(b, err)
	}
}

// A camera held sideways stores the picture lying down and a note on how to turn it.
func TestTurned(t *testing.T) {
	s, _ := setup(t)
	s.files = t.TempDir()
	raw := picture(400, 200, "jpeg")
	exif := []byte("Exif\x00\x00II*\x00\x08\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00\x06\x00\x00\x00\x00\x00\x00\x00")
	b := append([]byte{0xFF, 0xD8, 0xFF, 0xE1, 0, byte(len(exif) + 2)}, exif...)
	os.WriteFile(filepath.Join(s.files, "t.jpg"), append(b, raw[2:]...), 0o600)
	p, d, ok := s.original("t.jpg")
	if !ok || d != (dims{200, 400, 6}) {
		t.Fatal(d, ok)
	}
	out, err := s.thumb(p, d, 100)
	if err != nil {
		t.Fatal(err)
	}
	f, _ := os.Open(out)
	m, _, _ := image.Decode(f)
	// Turned clockwise: what was the left bottom (green) is now the left top.
	r, g, _, _ := m.At(3, 3).RGBA()
	r2, g2, _, _ := m.At(96, 196).RGBA()
	if m.Bounds().Dx() != 100 || m.Bounds().Dy() != 200 || r>>8 > 40 || g>>8 < 210 || r2>>8 < 210 || g2>>8 > 40 {
		t.Error(m.Bounds(), r>>8, g>>8, r2>>8, g2>>8)
	}
}
