//go:build !no_images

package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
	"go.abhg.dev/goldmark/wikilink"
	_ "golang.org/x/image/webp"
)

func init() {
	embedImage = func(s *Server, w util.BufWriter, target, label string, exist bool) {
		sp := parseImageSpec(label)
		s.picture(w, target, sp, exist)
	}
	sendImage = (*Server).file
	registerUploadValidator(validateImageUpload)
	register(Module{Name: "images",
		Schema: imageCropSchema,
		Start:  startImageCrops,
		Index:  indexImageCrops,
		Markdown: func(*Server, map[string]bool) []goldmark.Option {
			return []goldmark.Option{goldmark.WithParserOptions(parser.WithASTTransformers(util.Prioritized(figures{}, 500))),
				goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(figureRenderer{}, 199)))}
		},
		Missing: func(s *Server, w http.ResponseWriter, r *http.Request, title string) bool {
			// The page about a picture can be named without the ending. In a subwiki it then lies there.
			stem := imageRe.ReplaceAllString(title, "")
			if stem == title || stem == "" || r.URL.RawQuery != "" || r.Method != "GET" && r.Method != "HEAD" {
				return false
			}
			have, err := s.exist([]string{fold(stem)})
			if err != nil || !have[fold(stem)] {
				return false
			}
			http.Redirect(w, r, pageURL(stem), http.StatusFound)
			return true
		},
		Routes: func(s *Server, m *http.ServeMux) {
			m.HandleFunc("GET /f/{$}", s.filesPage)
			m.HandleFunc("GET /s/images", s.images)
			m.HandleFunc("GET /s/image-meta", s.imageMeta)
			m.HandleFunc("GET /s/static/imgedit.js", func(w http.ResponseWriter, r *http.Request) {
				b, err := static.ReadFile("mods/images/imgedit.js")
				if err != nil {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
				w.Header().Set("Cache-Control", "max-age=3600")
				w.Write(b)
			})
			m.HandleFunc("POST /s/upload", s.upload)
		}})
}

// ---- Images
//
// An uploaded image is kept as it came, in the folder given by -files, under the title of its
// file page. Smaller copies are made once, when first asked for, and kept in the folder "thumb".

const (
	uploadMost = 30 << 20
	pixelsMost = 40_000_000 // reading a larger picture could use up a small server's memory
	columnWide = 704        // width of the text on a page
)

var widths = []int{240, 480, 960, 1440}

// dims is what a page needs to know of a picture. One that is big gets no smaller copies.
type dims struct {
	w, h, turn int
	big        bool
}

var (
	known    sync.Map // path of a file -> dims
	resizing sync.Mutex
)

func fileName(t string) (string, bool) {
	return t, imageRe.MatchString(t) && !strings.ContainsAny(t, `/\`) && !strings.HasPrefix(t, ".")
}

// original finds an image on disk (either flat in -files or CAS-backed via blob_files).
// Names in links may use _ or a space. Returns (diskPath, canonicalTitle, dims, ok).
func (s *Server) original(name string) (string, string, dims, bool) {
	if name, ok := fileName(name); ok && s.files != "" {
		probe := func(p, canon string) (string, string, dims, bool) {
			if d, ok := known.Load(p); ok {
				return p, canon, d.(dims), true
			}
			f, err := os.Open(p)
			if err != nil {
				return "", "", dims{}, false
			}
			defer f.Close()
			c, _, err := image.DecodeConfig(f)
			if err != nil {
				return p, canon, dims{}, true
			}
			f.Seek(0, 0)
			head := make([]byte, 128<<10)
			n, _ := io.ReadFull(f, head)
			d := dims{c.Width, c.Height, orientation(head[:n]), tooBig(c, head[:n])}
			if d.turn > 4 {
				d.w, d.h = d.h, d.w
			}
			known.Store(p, d)
			return p, canon, d, true
		}
		for _, n := range []string{name, cleanTitle(name)} {
			if p, canon, d, ok := probe(filepath.Join(s.files, n), n); ok {
				return p, canon, d, true
			}
		}
		if p, rec, ok := s.blobDiskPath(name); ok {
			if p, canon, d, ok := probe(p, rec.File); ok {
				return p, canon, d, true
			}
		}
	}
	return "", "", dims{}, false
}

// tooBig tells whether reading a picture would take too much memory, more than about 200 MB. Two
// kinds take more for each pixel: 16 bits a color, and progressive JPEGs, which sharpen as they load.
func tooBig(c image.Config, head []byte) bool {
	n := c.Width * c.Height
	switch c.ColorModel {
	case color.RGBA64Model, color.NRGBA64Model:
		n *= 2
	default:
		if progressive(head) {
			n *= 3
		}
	}
	return n > pixelsMost
}

func progressive(b []byte) bool {
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return false
	}
	for p := 2; p+4 <= len(b) && b[p] == 0xFF; p += 2 + int(binary.BigEndian.Uint16(b[p+2:])) {
		if k := b[p+1]; k >= 0xC0 && k <= 0xC2 {
			return k == 0xC2
		}
	}
	return true // not found near the start: expect the worse
}

// orientation reads from a camera's JPEG which way up it is (1 to 8, 1 is upright).
func orientation(b []byte) int {
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return 1
	}
	for p := 2; p+4 <= len(b) && b[p] == 0xFF && b[p+1] != 0xDA; {
		n := int(binary.BigEndian.Uint16(b[p+2:]))
		if b[p+1] != 0xE1 || p+2+n > len(b) || n < 16 || string(b[p+4:p+10]) != "Exif\x00\x00" {
			p += 2 + n
			continue
		}
		t := b[p+10 : p+2+n]
		var o binary.ByteOrder = binary.BigEndian
		if t[0] == 'I' {
			o = binary.LittleEndian
		}
		at := int(o.Uint32(t[4:]))
		if at < 0 || at+2 > len(t) {
			return 1
		}
		for i, k := 0, int(o.Uint16(t[at:])); i < k && at+14+12*i <= len(t); i++ {
			e := t[at+2+12*i:]
			if v := int(o.Uint16(e[8:])); o.Uint16(e) == 0x0112 && v >= 1 && v <= 8 {
				return v
			}
		}
		return 1
	}
	return 1
}

// turned shows a picture the right way up without copying it.
type turned struct {
	image.Image
	turn, w, h int
}

func (t turned) Bounds() image.Rectangle { return image.Rect(0, 0, t.w, t.h) }
func (t turned) At(x, y int) color.Color {
	switch W, H := t.w-1, t.h-1; t.turn {
	case 2:
		x = W - x
	case 3:
		x, y = W-x, H-y
	case 4:
		y = H - y
	case 5:
		x, y = y, x
	case 6:
		x, y = y, W-x
	case 7:
		x, y = H-y, W-x
	case 8:
		x, y = H-y, x
	}
	b := t.Image.Bounds()
	return t.Image.At(b.Min.X+x, b.Min.Y+y)
}

// thumb gives the path of a copy of the wanted width. The first time, it reads the picture once
// and makes the copies of all widths, each from the one before.
func (s *Server) thumb(path, canonName string, d dims, want int) (string, error) {
	place := func(w int) string {
		return filepath.Join(s.files, "thumb", strconv.Itoa(w), canonName)
	}
	if _, err := os.Stat(place(want)); err == nil {
		return place(want), nil
	}
	resizing.Lock() // one at a time, so that a small server keeps enough memory
	defer resizing.Unlock()
	if _, err := os.Stat(place(want)); err == nil {
		return place(want), nil
	}
	defer debug.FreeOSMemory() // a large picture leaves a lot behind
	// Go lets as much waste pile up as there is in use. Next to a large picture that is too much.
	defer debug.SetGCPercent(debug.SetGCPercent(10))
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	src, _, err := image.Decode(f)
	if err != nil {
		return "", err
	}
	for i := len(widths) - 1; i >= 0; i-- {
		w := widths[i]
		if w >= d.w {
			continue
		}
		h := max(1, d.h*w/d.w)
		var dst *image.RGBA
		if d.turn > 4 {
			dst = shrink(src, h, w)
		} else {
			dst = shrink(src, w, h)
		}
		src = dst
		var out image.Image = dst
		if d.turn > 1 {
			out = turned{dst, d.turn, w, h}
		}
		var b bytes.Buffer
		if strings.HasSuffix(strings.ToLower(canonName), ".png") || !dst.Opaque() {
			err = png.Encode(&b, out)
		} else {
			err = jpeg.Encode(&b, out, &jpeg.Options{Quality: 82})
		}
		if err == nil {
			err = writeNew(place(w), b.Bytes())
		}
		if err != nil {
			return "", err
		}
	}
	return place(want), nil
}

// shrink makes a smaller copy in which each pixel is the average of the area it stands for. It
// holds one row of the picture at a time; the usual scalers hold a table many times its size.
func shrink(src image.Image, w, h int) *image.RGBA {
	b := src.Bounds()
	W, H := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	row := image.NewRGBA(image.Rect(0, 0, W, 1))
	line, sum := make([]uint64, 4*w), make([]uint64, 4*w)
	area := uint64(W) * uint64(H)
	for y, j, room := 0, 0, H; y < H; y++ {
		draw.Draw(row, row.Bounds(), src, image.Pt(b.Min.X, b.Min.Y+y), draw.Src)
		clear(line)
		for x, i, room := 0, 0, W; x < W; x++ { // room is what is left to fill of pixel i
			p, in := row.Pix[4*x:4*x+4], min(w, room)
			for k, v := range p {
				line[i+k] += uint64(v) * uint64(in)
			}
			if room -= in; room == 0 && i+4 < len(line) {
				i, room = i+4, W-(w-in)
				for k, v := range p {
					line[i+k] += uint64(v) * uint64(w-in)
				}
			}
		}
		in := min(h, room)
		for k, v := range line {
			sum[k] += v * uint64(in)
		}
		if room -= in; room == 0 {
			for k, v := range sum {
				dst.Pix[j*dst.Stride+k] = uint8((v + area/2) / area)
				sum[k] = line[k] * uint64(h-in)
			}
			j, room = j+1, H-(h-in)
		}
	}
	return dst
}

// writeNew puts a whole file in place at once, so that nobody reads half of it.
func writeNew(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// file sends an image (original, ?w= thumbnail, or ?s= cropped/turned derivative),
// a source text, or any CAS-backed blob (e.g. video/audio) with Range support.
func (s *Server) file(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	if textRe.MatchString(name) {
		if s.serveBlobFile(w, r, name) {
			return
		}
		s.textFile(w, r, name)
		return
	}
	path, canonName, d, ok := s.original(name)
	if !ok {
		if s.serveBlobFile(w, r, name) {
			return
		}
		http.NotFound(w, r)
		return
	}
	cache := "max-age=86400"
	if p, err := s.find(canonName); err == nil && p.Deleted {
		if u := s.user(r); u == nil || !u.Moderator {
			http.NotFound(w, r)
			return
		}
		cache = "no-store"
	}
	if s.serveCrop(w, r, path, canonName, d, cache) {
		return
	}
	if want, _ := strconv.Atoi(r.FormValue("w")); want > 0 && want < d.w && !d.big && !strings.HasSuffix(strings.ToLower(canonName), ".gif") {
		for _, x := range widths {
			if x == want {
				if t, err := s.thumb(path, canonName, d, want); err == nil {
					path = t
				}
			}
		}
	}
	// The kind is read from the content, because a copy of a .webp is not one.
	f, err := os.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	f.Seek(0, 0)
	i, err := f.Stat()
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Content-Type", http.DetectContentType(head[:n]))
	w.Header().Set("Cache-Control", cache)
	http.ServeContent(w, r, "", i.ModTime(), f)
}

var errImage = errors.New("This is not a JPEG, PNG, GIF or WebP image, nor a .txt file.")

var kinds = map[string]string{"jpeg": ".jpg", "png": ".png", "gif": ".gif", "webp": ".webp"}

// upload keeps an image and writes its file page. The answer is the title of that page.
func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == nil {
		http.Error(w, "Sign in first.", http.StatusUnauthorized)
		return
	}
	if s.files == "" {
		http.Error(w, "This wiki has no folder for images.", http.StatusNotImplemented)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, uploadMost)
	r.ParseMultipartForm(1 << 20) // the rest waits on disk; FormFile gives the error, if any
	in, h, err := r.FormFile("file")
	if err != nil {
		var big *http.MaxBytesError
		if errors.As(err, &big) {
			http.Error(w, "The file is larger than 30 MB.", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "Choose a file first.", http.StatusBadRequest)
		}
		return
	}
	defer in.Close()
	defer r.MultipartForm.RemoveAll()
	resizing.Lock() // one at a time, as for the smaller copies
	defer resizing.Unlock()
	defer debug.FreeOSMemory()
	b := make([]byte, h.Size)
	if _, err := io.ReadFull(in, b); err != nil {
		fail(w, err)
		return
	}
	var c image.Config
	kind, isTxt := "", textRe.MatchString(h.Filename)
	if !isTxt {
		c, kind, err = image.DecodeConfig(bytes.NewReader(b))
	}
	switch {
	case isTxt:
		if !isText(b) {
			http.Error(w, errText.Error(), http.StatusUnsupportedMediaType)
			return
		}
	case err != nil || kinds[kind] == "":
		http.Error(w, errImage.Error(), http.StatusUnsupportedMediaType)
		return
	case tooBig(c, b):
		http.Error(w, "The image has too many pixels: at most 40 million, 20 million with 16-bit colors, 13 million in a progressive JPEG. Please make it smaller first.", http.StatusRequestEntityTooLarge)
		return
	}
	name := h.Filename
	if n := r.FormValue("name"); strings.TrimSpace(n) != "" {
		name = n
	}
	name = cleanTitle(strings.Map(func(c rune) rune {
		if strings.ContainsRune(`/\[]|#<>:`, c) || c < ' ' {
			return ' '
		}
		return c
	}, textRe.ReplaceAllString(imageRe.ReplaceAllString(name, ""), "")))
	name = strings.TrimLeft(name, ". ")
	for len(name) > 120 {
		name = strings.TrimSpace(string([]rune(name)[:len([]rune(name))-1]))
	}
	if name == "" {
		name = "image"
	}
	ending := kinds[kind]
	if isTxt {
		ending = ".txt"
	}
	title := name + ending
	for i := 2; ; i++ {
		old, err := os.ReadFile(filepath.Join(s.files, title))
		if err == nil && bytes.Equal(old, b) {
			break // the same image again
		}
		if _, e := s.find(title); err != nil && e != nil {
			break
		}
		title = fmt.Sprintf("%s %d%s", name, i, ending)
	}
	if err := writeNew(filepath.Join(s.files, title), b); err != nil {
		fail(w, err)
		return
	}
	if _, err := s.find(title); err != nil {
		field := func(label, key string) string {
			if v := strings.Join(strings.Fields(strings.ToValidUTF8(r.FormValue(key), "")), " "); v != "" {
				return "- **" + label + ":** " + v + "\n"
			}
			return ""
		}
		t := "---\ntype: file\nfile: \"" + strings.ReplaceAll(title, `"`, "'") + "\"\ntags: [image]\n---\n\n# " + title + "\n\n![[" + title + "]]\n\n" +
			field("Caption", "caption") + field("Source", "source") + fmt.Sprintf("- **Size:** %d × %d pixels, %s\n", c.Width, c.Height, bytesOf(len(b)))
		if isTxt {
			t = textPage(title, b, field("Source", "source"))
		}
		if _, _, err := s.save(title, t, u.Name, "Uploaded", 0); err != nil {
			fail(w, err)
			return
		}
	} else if p, _ := s.find(title); p.Deleted {
		http.Error(w, "This image was deleted from the wiki.", http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Location", pageURL(title))
	if strings.Contains(r.Header.Get("Accept"), "text/html") { // the form at /f/
		w.WriteHeader(http.StatusSeeOther)
		return
	}
	w.WriteHeader(http.StatusCreated)
	io.WriteString(w, title)
}

func bytesOf(n int) string {
	if n < 1<<20 {
		return fmt.Sprintf("%d KB", (n+1023)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}

// ---- Images in a page: ![[name.jpg|320|right]], with a paragraph in *italics* below as the caption

var figureKind = ast.NewNodeKind("Figure")

type figure struct {
	ast.BaseBlock
	class string
	px    int
}

func (*figure) Kind() ast.NodeKind           { return figureKind }
func (f *figure) Dump(src []byte, level int) { ast.DumpHelper(f, src, level, nil, nil) }

// imageOptions reads what stands after the name: a width, and left or right.
func imageOptions(label string) (px int, side string) {
	sp := parseImageSpec(label)
	return sp.Px, sp.Side
}

type figures struct{}

// Transform joins an image that stands alone and the caption below it.
func (figures) Transform(doc *ast.Document, r text.Reader, _ parser.Context) {
	src := r.Source()
	var next ast.Node
	for n := doc.FirstChild(); n != nil; n = next {
		next = n.NextSibling()
		p, ok := n.(*ast.Paragraph)
		if !ok || p.ChildCount() != 1 {
			continue
		}
		f := &figure{}
		switch x := p.FirstChild().(type) {
		case *wikilink.Node:
			if !x.Embed || !imageRe.Match(x.Target) {
				continue
			}
			if label := string(x.Text(src)); label != string(x.Target) {
				f.px, f.class = imageOptions(label)
			}
		case *ast.Image:
		default:
			continue
		}
		doc.ReplaceChild(doc, n, f)
		img := p.FirstChild()
		f.AppendChild(f, img)
		c, ok := next.(*ast.Paragraph)
		if !ok || c.ChildCount() != 1 {
			continue
		}
		if e, ok := c.FirstChild().(*ast.Emphasis); ok && e.Level == 1 {
			next = next.NextSibling()
			doc.RemoveChild(doc, c)
			f.AppendChild(f, &caption{Emphasis: *ast.NewEmphasis(1)})
			for k := e.FirstChild(); k != nil; {
				after := k.NextSibling()
				f.LastChild().AppendChild(f.LastChild(), k)
				k = after
			}
		}
	}
}

var captionKind = ast.NewNodeKind("Caption")

type caption struct{ ast.Emphasis }

func (*caption) Kind() ast.NodeKind { return captionKind }

type figureRenderer struct{}

func (figureRenderer) RegisterFuncs(r renderer.NodeRendererFuncRegisterer) {
	r.Register(figureKind, func(w util.BufWriter, _ []byte, n ast.Node, enter bool) (ast.WalkStatus, error) {
		if !enter {
			w.WriteString("</figure>\n")
			return ast.WalkContinue, nil
		}
		f := n.(*figure)
		w.WriteString("<figure")
		if f.class != "" {
			fmt.Fprintf(w, ` class="%s"`, f.class)
		}
		if px := f.px; px > 0 || f.class != "" {
			if px == 0 {
				px = 260
			}
			fmt.Fprintf(w, ` style="width:%dpx"`, px)
		}
		w.WriteString(">")
		return ast.WalkContinue, nil
	})
	r.Register(captionKind, func(w util.BufWriter, _ []byte, _ ast.Node, enter bool) (ast.WalkStatus, error) {
		if enter {
			w.WriteString("<figcaption>")
		} else {
			w.WriteString("</figcaption>")
		}
		return ast.WalkContinue, nil
	})
}

// picture writes the image of an embed, with smaller copies and optional T3A crop/turn/flip derivatives.
func (s *Server) picture(w util.BufWriter, target string, sp imageSpec, exist bool) {
	esc := template.HTMLEscapeString
	href := esc(pageURL(cleanTitle(target)))
	diskPath, canonName, d, ok := s.original(target)
	if !ok {
		class := ""
		if !exist {
			class = ` class="new"`
		}
		fmt.Fprintf(w, `<a href="%s"%s>%s</a>`, href, class, esc(target))
		return
	}
	src := "/f/" + url.PathEscape(canonName)
	about := s.page[strings.LastIndex(s.page, "/")+1:]
	if stem := imageRe.ReplaceAllString(target, ""); fold(about) == fold(target) || fold(about) == fold(stem) {
		href = esc(src) // on the picture's own page, to the full size
	}
	px, side := sp.Px, sp.Side
	if px == 0 && side != "" {
		px = 260
	}
	fmt.Fprintf(w, `<a href="%s"><img loading="lazy" alt="%s"`, href, esc(target))
	if d.w == 0 {
		if px > 0 {
			fmt.Fprintf(w, ` width="%d"`, px)
		}
		fmt.Fprintf(w, ` src="%s"></a>`, esc(src))
		return
	}
	useXform := sp.hasTransform() && !d.big && !isAnimatedGIF(diskPath, canonName)
	outW, outH := d.w, d.h
	if useXform {
		_, _, rect := sp.outputDims(d)
		outW, outH = rect.Dx(), rect.Dy()
	}
	show := min(outW, columnWide)
	if px > 0 {
		show = px
	}
	fmt.Fprintf(w, ` width="%d" height="%d" data-size="%d,%d"`, show, max(1, outH*show/outW), outW, outH) // data-size: displayed pixel dimensions
	var set []string
	var one string
	if useXform {
		full := src + s.cropQuery(canonName, sp, 0)
		one = full
		for _, x := range widths {
			if x < outW {
				u := src + s.cropQuery(canonName, sp, x)
				set = append(set, u+" "+strconv.Itoa(x)+"w")
				if one == full && x >= show {
					one = u
				}
			}
		}
		if len(set) > 0 && outW <= 2*widths[len(widths)-1] {
			set = append(set, full+" "+strconv.Itoa(outW)+"w")
		}
	} else {
		one = src
		if !strings.HasSuffix(strings.ToLower(canonName), ".gif") && !d.big {
			for _, x := range widths {
				if x < d.w {
					u := src + "?w=" + strconv.Itoa(x)
					set = append(set, u+" "+strconv.Itoa(x)+"w")
					if one == src && x >= show {
						one = u
					}
				}
			}
			if len(set) > 0 && d.w <= 2*widths[len(widths)-1] {
				set = append(set, src+" "+strconv.Itoa(d.w)+"w")
			}
		}
	}
	if len(set) > 0 {
		fmt.Fprintf(w, ` srcset="%s" sizes="(max-width:%dpx) 100vw, %dpx"`, esc(strings.Join(set, ", ")), show, show)
	}
	fmt.Fprintf(w, ` src="%s"></a>`, esc(one))
}

// images lists file pages whose name contains the words, for the editor's image box.
func (s *Server) images(w http.ResponseWriter, r *http.Request) {
	out := []string{}
	if q := strings.TrimSpace(r.FormValue("q")); q != "" {
		seen := map[string]bool{}
		l, err := s.suggest(q, "")
		if err != nil {
			fail(w, err)
			return
		}
		hits, _, err := s.search(q, 60, "")
		if err != nil {
			hits = nil
		}
		for _, h := range hits {
			l = append(l, h.Title)
		}
		for _, t := range l {
			if _, _, _, ok := s.original(t); ok && !seen[t] && imageRe.MatchString(t) && len(out) < 8 {
				seen[t] = true
				out = append(out, t)
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}
