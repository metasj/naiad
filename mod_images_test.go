//go:build !no_images

package main

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"mime/multipart"
	"net/http"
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
		w, out := do("POST", "/s/upload", who, body.String(), "Content-Type", m.FormDataContentType())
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
	if _, b := do("GET", "/s/images?q=plough", "", ""); b != "[\"My plough.jpg\",\"My plough 2.jpg\"]\n" && b != "[\"My plough 2.jpg\",\"My plough.jpg\"]\n" {
		t.Error(b)
	}
	for _, f := range []string{"/f/wiki.db", "/f/..%2fwiki.jpg", "/f/thumb%2f480%2fMy%20plough.jpg"} {
		if w, _ := do("GET", f, "", ""); w.StatusCode != 404 {
			t.Error(f, w.StatusCode)
		}
	}
	form := "title=My+plough.jpg&do=delete"
	do("POST", "/s/deleted", ad, form, "Content-Type", "application/x-www-form-urlencoded")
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

func TestSourceTexts(t *testing.T) {
	s, do := setup(t)
	s.files = t.TempDir()
	ed, ad := account(t, s, "ed", false), account(t, s, "ad", true)
	send := func(name, text string, more ...string) (*http.Response, string) {
		var body bytes.Buffer
		m := multipart.NewWriter(&body)
		f, _ := m.CreateFormFile("file", name)
		f.Write([]byte(text))
		m.WriteField("source", "Zenodo")
		m.Close()
		return do("POST", "/s/upload", ed, body.String(), append(more, "Content-Type", m.FormDataContentType())...)
	}
	if w, title := send("Vol 1.TXT", "ABACUS, <script>é</script>\n"); w.StatusCode != 201 || title != "Vol 1.txt" {
		t.Fatal(w.StatusCode, title)
	}
	for _, x := range []string{"\xff\xfe", "a\x00b", ""} {
		if w, _ := send("b.txt", x); w.StatusCode != 415 {
			t.Errorf("%q: %d", x, w.StatusCode)
		}
	}
	if w, _ := send("Vol 1.txt", "Another", "Accept", "text/html"); w.StatusCode != 303 || w.Header.Get("Location") != "/w/Vol_1_2.txt" {
		t.Error(w.StatusCode, w.Header)
	}
	w, b := do("GET", "/f/Vol_1.txt", "", "")
	if b != "ABACUS, <script>é</script>\n" || w.Header.Get("Content-Type") != "text/plain; charset=utf-8" || w.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Error(b, w.Header)
	}
	if _, b := do("GET", "/w/Vol_1.txt", "", ""); !strings.Contains(b, `<a href="/f/Vol%201.txt"`) || !strings.Contains(b, "Zenodo") || !strings.Contains(b, "2 words") {
		t.Error(b)
	}
	for _, f := range []string{"/f/..%2fa.txt", "/f/.a.txt", "/f/none.txt"} {
		if w, _ := do("GET", f, "", ""); w.StatusCode != 404 {
			t.Error(f, w.StatusCode)
		}
	}
	do("POST", "/s/deleted", ad, "title=Vol+1.txt&do=delete", "Content-Type", "application/x-www-form-urlencoded")
	if w, _ := do("GET", "/f/Vol_1.txt", "", ""); w.StatusCode != 404 {
		t.Error("the file of a deleted page", w.StatusCode)
	}
	if _, b := do("GET", "/f/", ed, ""); !strings.Contains(b, "Add a file") {
		t.Error(b)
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
	raw := picture(600, 300, "jpeg")
	exif := []byte("Exif\x00\x00II*\x00\x08\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00\x06\x00\x00\x00\x00\x00\x00\x00")
	b := append([]byte{0xFF, 0xD8, 0xFF, 0xE1, 0, byte(len(exif) + 2)}, exif...)
	os.WriteFile(filepath.Join(s.files, "t.jpg"), append(b, raw[2:]...), 0o600)
	p, canon, d, ok := s.original("t.jpg")
	if !ok || canon != "t.jpg" || d != (dims{w: 300, h: 600, turn: 6}) {
		t.Fatal(d, canon, ok)
	}
	out, err := s.thumb(p, canon, d, 240)
	if err != nil {
		t.Fatal(err)
	}
	f, _ := os.Open(out)
	m, _, _ := image.Decode(f)
	// Turned clockwise: what was the left bottom (green) is now the left top.
	r, g, _, _ := m.At(3, 3).RGBA()
	r2, g2, _, _ := m.At(236, 476).RGBA()
	if m.Bounds().Dx() != 240 || m.Bounds().Dy() != 480 || r>>8 > 40 || g>>8 < 210 || r2>>8 < 210 || g2>>8 > 40 {
		t.Error(m.Bounds(), r>>8, g>>8, r2>>8, g2>>8)
	}
}

// Every pixel of a copy is the average of its area, so nothing is lost or counted twice.
func TestShrink(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 7, 5))
	total := 0
	for i := range src.Pix {
		src.Pix[i] = uint8(i * 37)
		total += int(src.Pix[i])
	}
	for _, n := range [][2]int{{1, 1}, {3, 2}, {6, 4}, {7, 5}, {7, 1}, {1, 5}} {
		dst, sum := shrink(src, n[0], n[1]), 0
		for _, v := range dst.Pix {
			sum += int(v)
		}
		if a, b := float64(total)/float64(len(src.Pix)), float64(sum)/float64(len(dst.Pix)); a-b > 0.6 || b-a > 0.6 {
			t.Error(n, "average", a, "became", b)
		}
	}
	if !bytes.Equal(shrink(src, 7, 5).Pix, src.Pix) {
		t.Error("the same size gives the same picture")
	}
}

func TestTooBig(t *testing.T) {
	c := func(w, h int, m color.Model) image.Config { return image.Config{ColorModel: m, Width: w, Height: h} }
	sof := func(k byte) []byte { return []byte{0xFF, 0xD8, 0xFF, 0xE0, 0, 4, 1, 2, 0xFF, k, 0, 2} }
	for i, x := range []struct {
		c    image.Config
		head []byte
		want bool
	}{{c(5000, 8000, color.YCbCrModel), sof(0xC0), false}, {c(5000, 8001, color.YCbCrModel), sof(0xC0), true},
		{c(4000, 3333, color.YCbCrModel), sof(0xC2), false}, {c(4000, 3334, color.YCbCrModel), sof(0xC2), true},
		{c(5000, 8000, color.NRGBAModel), nil, false}, {c(5000, 4001, color.NRGBA64Model), nil, true}} {
		if tooBig(x.c, x.head) != x.want {
			t.Error(i, x.c.Width, x.c.Height)
		}
	}
}

func TestPictureLinks(t *testing.T) {
	s, do := setup(t)
	s.files = t.TempDir()
	os.WriteFile(filepath.Join(s.files, "globe.jpg"), picture(300, 200, "jpeg"), 0o600)
	s.save("globe", "# globe\n\n![[globe.jpg]]", "ann", "", 0)
	s.save("Sphere", "![[globe.jpg]]", "ann", "", 0)
	if w, _ := do("GET", "/w/globe.jpg", "", ""); w.StatusCode != 302 || w.Header.Get("Location") != "/w/globe" {
		t.Error("to the page without the ending", w.StatusCode, w.Header.Get("Location"))
	}
	if w, _ := do("GET", "/w/nothing.jpg", "", ""); w.StatusCode != 404 {
		t.Error("no page at all", w.StatusCode)
	}
	if w, _ := do("GET", "/w/globe.jpg?raw", "", ""); w.StatusCode != 404 {
		t.Error("a tool asks for the page by its exact title", w.StatusCode)
	}
	if _, b := do("GET", "/w/globe", "", ""); !strings.Contains(b, `<a href="/f/globe.jpg">`) {
		t.Error("full size", b)
	}
	if _, b := do("GET", "/w/Sphere", "", ""); !strings.Contains(b, `<a href="/w/globe.jpg">`) {
		t.Error("an article leads to the page", b)
	}
}
