//go:build !no_images

package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---- T3A: Non-destructive per-page image crop, turn, and flip
//
// Canonical FORMAT.md order:
//   EXIF orientation -> turn= (90/180/270 cw) -> flip= (h/v) -> crop=x,y,w,h
//
// All 8 EXIF orientations x 4 turns x 3 flips compose into a single D4 orientation
// code (1..8) handled zero-copy by turned{}, followed by zero-copy cropped{} and
// row-streaming shrink(). Allowed derivatives are indexed from saved pages into
// image_crops so arbitrary query parameters cannot fill the disk.

const imageCropSchema = `
create table if not exists image_crops(
  hash text not null,
  file text not null,
  spec text not null,
  page integer not null,
  primary key (hash, page)
);
create index if not exists image_crops_lookup on image_crops(hash, file);
create index if not exists image_crops_page on image_crops(page);
`

// imageSpec holds parsed embed options for an image.
type imageSpec struct {
	Px   int
	Side string // "", "left", "right"
	Turn int    // 0, 90, 180, 270
	Flip string // "", "h", "v"
	Crop [4]int // x, y, w, h (w>0 && h>0 means active)
}

func (sp imageSpec) hasCrop() bool {
	return sp.Crop[2] > 0 && sp.Crop[3] > 0
}

func (sp imageSpec) hasTransform() bool {
	return sp.Turn != 0 || sp.Flip != "" || sp.hasCrop()
}

// canonical returns the normalized transform string (omitting display width/side).
func (sp imageSpec) canonical() string {
	var parts []string
	if sp.Turn == 90 || sp.Turn == 180 || sp.Turn == 270 {
		parts = append(parts, "turn="+strconv.Itoa(sp.Turn))
	}
	if sp.Flip == "h" || sp.Flip == "v" {
		parts = append(parts, "flip="+sp.Flip)
	}
	if sp.hasCrop() {
		parts = append(parts, fmt.Sprintf("crop=%d,%d,%d,%d", sp.Crop[0], sp.Crop[1], sp.Crop[2], sp.Crop[3]))
	}
	return strings.Join(parts, "|")
}

// hash returns the 16-hex allowlist key for (file, canonical transform).
func (sp imageSpec) hash(file string) string {
	c := sp.canonical()
	if c == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(fold(file) + "|" + c))
	return hex.EncodeToString(sum[:8])
}

// parseImageSpec reads positional width/side and named turn=/flip=/crop= options.
// Positional width is read only from the first non-named token after skipping
// left/right/thumb, so numbers inside a caption never become a width.
func parseImageSpec(label string) imageSpec {
	var sp imageSpec
	sawPos := false
	for _, raw := range strings.Split(label, "|") {
		o := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(raw), `\`))
		if o == "" {
			continue
		}
		if k, v, ok := strings.Cut(o, "="); ok {
			key := strings.ToLower(strings.TrimSpace(k))
			val := strings.ToLower(strings.TrimSpace(v))
			switch key {
			case "turn":
				if deg, err := strconv.Atoi(val); err == nil && (deg == 90 || deg == 180 || deg == 270) {
					sp.Turn = deg
				}
			case "flip":
				if val == "h" || val == "v" {
					sp.Flip = val
				}
			case "crop":
				nums := strings.Split(val, ",")
				if len(nums) == 4 {
					var c [4]int
					good := true
					for i := range 4 {
						n, err := strconv.Atoi(strings.TrimSpace(nums[i]))
						if err != nil || n < 0 {
							good = false
							break
						}
						c[i] = n
					}
					if good && c[2] > 0 && c[3] > 0 {
						sp.Crop = c
					}
				}
			}
			continue
		}
		low := strings.ToLower(o)
		switch low {
		case "left", "right":
			sp.Side = low
			continue
		case "thumb":
			continue
		}
		if !sawPos {
			sawPos = true
			if v, err := strconv.Atoi(strings.TrimSuffix(low, "px")); err == nil && v > 0 {
				sp.Px = min(v, 4000)
			}
		}
	}
	return sp
}

// ---- Exact D4 Dihedral Composition Table
//
// Precomputed at init() by executing the exact FORMAT.md pipeline (EXIF via turned{}
// -> turn CW -> flip h/v) on an asymmetric 3x2 grid and matching against turned{}.
// Eliminates any possibility of sign/axis inversion across all 96 combinations.

var d4Table [9][4][3]int // [exif 1..8][turn/90 0..3][flip 0="",1="h",2="v"] -> exif 1..8

func init() {
	base := image.NewRGBA(image.Rect(0, 0, 3, 2))
	for y := range 2 {
		for x := range 3 {
			base.SetRGBA(x, y, color.RGBA{R: uint8(y*3 + x + 1), G: 100, B: 200, A: 255})
		}
	}
	apply := func(src image.Image, w, h, turnIdx, flipIdx int) (*image.RGBA, int, int) {
		// Step 1: clockwise turn (0, 90, 180, 270)
		tw, th := w, h
		if turnIdx == 1 || turnIdx == 3 {
			tw, th = h, w
		}
		rot := image.NewRGBA(image.Rect(0, 0, tw, th))
		for y := range th {
			for x := range tw {
				var sx, sy int
				switch turnIdx {
				case 0:
					sx, sy = x, y
				case 1: // 90 CW
					sx, sy = y, h-1-x
				case 2: // 180
					sx, sy = w-1-x, h-1-y
				case 3: // 270 CW
					sx, sy = w-1-y, x
				}
				rot.Set(x, y, src.At(sx, sy))
			}
		}
		// Step 2: flip (0=none, 1=h, 2=v)
		out := image.NewRGBA(image.Rect(0, 0, tw, th))
		for y := range th {
			for x := range tw {
				sx, sy := x, y
				switch flipIdx {
				case 1:
					sx = tw - 1 - x
				case 2:
					sy = th - 1 - y
				}
				out.Set(x, y, rot.At(sx, sy))
			}
		}
		return out, tw, th
	}
	equalImg := func(a, b image.Image, w, h int) bool {
		for y := range h {
			for x := range w {
				if a.At(x, y) != b.At(x, y) {
					return false
				}
			}
		}
		return true
	}
	for ori := 1; ori <= 8; ori++ {
		ow, oh := 3, 2
		if ori > 4 {
			ow, oh = 2, 3
		}
		oriented := turned{base, ori, ow, oh}
		for ti := range 4 {
			for fi := range 3 {
				want, fw, fh := apply(oriented, ow, oh, ti, fi)
				found := 0
				for cand := 1; cand <= 8; cand++ {
					cw, ch := 3, 2
					if cand > 4 {
						cw, ch = 2, 3
					}
					if cw != fw || ch != fh {
						continue
					}
					if equalImg(turned{base, cand, cw, ch}, want, fw, fh) {
						found = cand
						break
					}
				}
				if found == 0 {
					panic(fmt.Sprintf("d4Table: no match for ori=%d turn=%d flip=%d", ori, ti*90, fi))
				}
				d4Table[ori][ti][fi] = found
			}
		}
	}
}

func composeD4(exifOri, turnDeg int, flip string) int {
	if exifOri < 1 || exifOri > 8 {
		exifOri = 1
	}
	ti := (turnDeg / 90) & 3
	fi := 0
	switch flip {
	case "h":
		fi = 1
	case "v":
		fi = 2
	}
	return d4Table[exifOri][ti][fi]
}

// outputDims computes the transformed (turned/flipped) dimensions and the
// clamped crop rectangle in post-EXIF, post-turn, post-flip pixel coordinates.
func (sp imageSpec) outputDims(d dims) (turnedW, turnedH int, cropRect image.Rectangle) {
	tw, th := d.w, d.h
	if sp.Turn == 90 || sp.Turn == 270 {
		tw, th = th, tw
	}
	if tw <= 0 || th <= 0 {
		return 0, 0, image.Rectangle{}
	}
	if !sp.hasCrop() {
		return tw, th, image.Rect(0, 0, tw, th)
	}
	x0 := max(0, min(sp.Crop[0], tw-1))
	y0 := max(0, min(sp.Crop[1], th-1))
	x1 := max(x0+1, min(sp.Crop[0]+sp.Crop[2], tw))
	y1 := max(y0+1, min(sp.Crop[1]+sp.Crop[3], th))
	return tw, th, image.Rect(x0, y0, x1, y1)
}

// cropped is a zero-copy sub-rectangle view over an already-oriented image.
type cropped struct {
	image.Image
	r image.Rectangle
}

func (c cropped) Bounds() image.Rectangle { return image.Rect(0, 0, c.r.Dx(), c.r.Dy()) }
func (c cropped) At(x, y int) color.Color { return c.Image.At(c.r.Min.X+x, c.r.Min.Y+y) }

// isAnimatedGIF reports whether diskPath is a multi-frame GIF.
func isAnimatedGIF(diskPath, canonName string) bool {
	if !strings.HasSuffix(strings.ToLower(canonName), ".gif") {
		return false
	}
	f, err := os.Open(diskPath)
	if err != nil {
		return false
	}
	defer f.Close()
	g, err := gif.DecodeAll(f)
	return err == nil && len(g.Image) > 1
}

// ---- Indexing allowed image crops per saved page

var embedCropRe = regexp.MustCompile(`!\[\[([^\]|\n#]+\.(?:jpe?g|png|gif|webp))(?:#[^\]|\n]*)?\|([^\]\n]+)\]\]`)

func indexImageCrops(tx *sql.Tx, page int64, _, text string) error {
	if _, err := tx.Exec(`delete from image_crops where page=?`, page); err != nil {
		return err
	}
	if !strings.Contains(text, "![[") {
		return nil
	}
	for _, m := range embedCropRe.FindAllStringSubmatch(text, -1) {
		file := strings.TrimSpace(strings.TrimSuffix(m[1], `\`))
		sp := parseImageSpec(m[2])
		if !sp.hasTransform() {
			continue
		}
		if _, err := tx.Exec(
			`insert or ignore into image_crops(hash, file, spec, page) values(?,?,?,?)`,
			sp.hash(file), fold(file), sp.canonical(), page,
		); err != nil {
			return err
		}
	}
	return nil
}

func startImageCrops(st *Store) error {
	var n int
	if err := st.r.QueryRow(`select count(*) from image_crops`).Scan(&n); err != nil || n > 0 {
		return nil
	}
	rows, err := st.r.Query(`select p.id, p.title, r.text from pages p join revisions r on r.id=p.rev where p.deleted=0`)
	if err != nil {
		return err
	}
	type item struct {
		id    int64
		title string
		text  string
	}
	var items []item
	for rows.Next() {
		var it item
		var raw []byte
		if rows.Scan(&it.id, &it.title, &raw) == nil {
			if txt, err := unpack(raw); err == nil && strings.Contains(txt, "![[") {
				it.text = txt
				items = append(items, it)
			}
		}
	}
	rows.Close()
	if len(items) == 0 {
		return nil
	}
	tx, err := st.w.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, it := range items {
		if err := indexImageCrops(tx, it.id, it.title, it.text); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ---- HMAC-signed unsaved preview URLs (in-memory LRU, never writes to disk)

var (
	previewKeyOnce sync.Once
	previewKey     [32]byte
	previewLRU     = struct {
		sync.Mutex
		order []string
		items map[string]previewEntry
	}{items: map[string]previewEntry{}}
)

type previewEntry struct {
	data []byte
	mime string
}

func getPreviewKey() []byte {
	previewKeyOnce.Do(func() { _, _ = rand.Read(previewKey[:]) })
	return previewKey[:]
}

func signPreviewCrop(file, spec string, exp int64) string {
	mac := hmac.New(sha256.New, getPreviewKey())
	fmt.Fprintf(mac, "%s|%s|%d", fold(file), spec, exp)
	return hex.EncodeToString(mac.Sum(nil)[:16])
}

func verifyPreviewCrop(file, spec, expStr, sig string) bool {
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false
	}
	want := signPreviewCrop(file, spec, exp)
	return hmac.Equal([]byte(want), []byte(sig))
}

func previewCacheGet(key string) (previewEntry, bool) {
	previewLRU.Lock()
	defer previewLRU.Unlock()
	e, ok := previewLRU.items[key]
	return e, ok
}

func previewCachePut(key string, e previewEntry) {
	if len(e.data) > 4<<20 {
		return
	}
	previewLRU.Lock()
	defer previewLRU.Unlock()
	if _, ok := previewLRU.items[key]; ok {
		return
	}
	if len(previewLRU.order) >= 32 {
		evict := previewLRU.order[0]
		previewLRU.order = previewLRU.order[1:]
		delete(previewLRU.items, evict)
	}
	previewLRU.order = append(previewLRU.order, key)
	previewLRU.items[key] = e
}

// ---- Rendering & caching transformed derivatives

// renderTransform decodes path once under resizing.Lock(), applies EXIF+turn+flip
// via composeD4 + turned{} and crop via cropped{}, scales to targetW (0 = full),
// and encodes JPEG (or PNG if source is PNG or has transparency).
func renderTransform(path, canonName string, d dims, sp imageSpec, targetW int) (data []byte, mime string, err error) {
	tw, th, rect := sp.outputDims(d)
	if tw <= 0 || th <= 0 {
		return nil, "", fmt.Errorf("invalid image dimensions")
	}
	outW, outH := rect.Dx(), rect.Dy()
	if targetW > 0 && targetW < outW {
		outH = max(1, outH*targetW/outW)
		outW = targetW
	}

	resizing.Lock()
	defer resizing.Unlock()
	defer debug.FreeOSMemory()
	defer debug.SetGCPercent(debug.SetGCPercent(10))

	f, err := os.Open(path)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	src, _, err := image.Decode(f)
	if err != nil {
		return nil, "", err
	}

	finalOri := composeD4(d.turn, sp.Turn, sp.Flip)
	var oriented image.Image = src
	if finalOri > 1 {
		oriented = turned{src, finalOri, tw, th}
	}
	var view image.Image = oriented
	if sp.hasCrop() {
		view = cropped{oriented, rect}
	}
	dst := shrink(view, outW, outH)

	var buf bytes.Buffer
	if strings.HasSuffix(strings.ToLower(canonName), ".png") || !dst.Opaque() {
		err = png.Encode(&buf, dst)
		mime = "image/png"
	} else {
		err = jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 84})
		mime = "image/jpeg"
	}
	if err != nil {
		return nil, "", err
	}
	return buf.Bytes(), mime, nil
}

// serveCrop handles /f/FILE?s=<specHash>[&w=<width>] (and signed unsaved previews).
// Returns true if the request was handled (including 404 for unallowlisted specs).
func (s *Server) serveCrop(w http.ResponseWriter, r *http.Request, diskPath, canonName string, d dims, cache string) bool {
	specHash := r.FormValue("s")
	if specHash == "" {
		return false
	}
	if d.big || isAnimatedGIF(diskPath, canonName) {
		// Fall back cleanly to original for oversized or animated GIFs.
		return false
	}

	// Check for signed unsaved preview (?s=...&spec=...&exp=...&sig=...) — never written to disk!
	if specParam := r.FormValue("spec"); specParam != "" {
		if !verifyPreviewCrop(canonName, specParam, r.FormValue("exp"), r.FormValue("sig")) {
			http.NotFound(w, r)
			return true
		}
		sp := parseImageSpec(specParam)
		if !sp.hasTransform() || sp.hash(canonName) != specHash {
			http.NotFound(w, r)
			return true
		}
		wantW := fixedCropWidth(r.FormValue("w"))
		cacheKey := fmt.Sprintf("%s|%s|%d", fold(canonName), sp.canonical(), wantW)
		e, ok := previewCacheGet(cacheKey)
		if !ok {
			data, mime, err := renderTransform(diskPath, canonName, d, sp, wantW)
			if err != nil {
				fail(w, err)
				return true
			}
			e = previewEntry{data: data, mime: mime}
			previewCachePut(cacheKey, e)
		}
		w.Header().Set("Content-Type", e.mime)
		w.Header().Set("Cache-Control", "private, no-store")
		w.Write(e.data)
		return true
	}

	// Saved page crop: must be allowlisted in image_crops!
	var specStr string
	if err := s.r.QueryRow(`select spec from image_crops where hash=? and file=? limit 1`, specHash, fold(canonName)).Scan(&specStr); err != nil {
		http.NotFound(w, r)
		return true
	}
	sp := parseImageSpec(specStr)
	if !sp.hasTransform() {
		http.NotFound(w, r)
		return true
	}
	wantW := fixedCropWidth(r.FormValue("w"))
	_, _, rect := sp.outputDims(d)
	if wantW >= rect.Dx() {
		wantW = 0
	}

	// Serve from disk cache under s.files/crop/<specHash>/<w>.bin
	cachePath := filepath.Join(s.files, "crop", specHash, strconv.Itoa(wantW))
	if f, err := os.Open(cachePath); err == nil {
		defer f.Close()
		head := make([]byte, 512)
		n, _ := io.ReadFull(f, head)
		_, _ = f.Seek(0, io.SeekStart)
		if fi, err := f.Stat(); err == nil {
			w.Header().Set("Content-Type", http.DetectContentType(head[:n]))
			w.Header().Set("Cache-Control", cache)
			http.ServeContent(w, r, "", fi.ModTime(), f)
			return true
		}
	}

	data, mime, err := renderTransform(diskPath, canonName, d, sp, wantW)
	if err != nil {
		fail(w, err)
		return true
	}
	_ = writeNew(cachePath, data)
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", cache)
	w.Write(data)
	return true
}

func fixedCropWidth(raw string) int {
	want, _ := strconv.Atoi(raw)
	for _, x := range widths {
		if x == want {
			return want
		}
	}
	return 0
}

// cropQuery builds the query string suffix for a transformed embed (either saved ?s=
// or signed unsaved preview parameters during POST /s/preview).
func (s *Server) cropQuery(canonName string, sp imageSpec, w int) string {
	q := url.Values{}
	if w > 0 {
		q.Set("w", strconv.Itoa(w))
	}
	if sp.hasTransform() {
		h := sp.hash(canonName)
		q.Set("s", h)
		if s.previewing {
			spec := sp.canonical()
			exp := time.Now().Add(5 * time.Minute).Unix()
			q.Set("spec", spec)
			q.Set("exp", strconv.FormatInt(exp, 10))
			q.Set("sig", signPreviewCrop(canonName, spec, exp))
		}
	}
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}

// imageMeta answers GET /s/image-meta?file=... for the lazy inline cropper modal.
func (s *Server) imageMeta(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.FormValue("file"))
	diskPath, canonName, d, ok := s.original(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if p, err := s.find(canonName); err == nil && p.Deleted {
		if u := s.user(r); u == nil || !u.Moderator {
			http.NotFound(w, r)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"file":     canonName,
		"w":        d.w,
		"h":        d.h,
		"turn":     d.turn,
		"big":      d.big,
		"animated": isAnimatedGIF(diskPath, canonName),
	})
}

// validateImageUpload plugs JPEG/PNG/GIF/WebP and UTF-8 .txt files into the shared /s/uploads seam.
func validateImageUpload(f *os.File, filename string, size int64) (uploadCheck, bool, error) {
	if textRe.MatchString(filename) {
		if size == 0 || size > uploadMost {
			return uploadCheck{}, true, errUploadTooLarge
		}
		b, err := io.ReadAll(io.LimitReader(f, uploadMost+1))
		if err != nil {
			return uploadCheck{}, true, err
		}
		if !isText(b) {
			return uploadCheck{}, true, errText
		}
		return uploadCheck{
			Ext:  ".txt",
			MIME: "text/plain; charset=utf-8",
			Tag:  "source text",
			CustomPage: func(title, _ string, _ int64, _, source string) string {
				srcField := ""
				if source != "" {
					srcField = "- **Source:** " + source + "\n"
				}
				return textPage(title, b, srcField)
			},
		}, true, nil
	}

	c, kind, err := image.DecodeConfig(f)
	if err != nil || kinds[kind] == "" {
		return uploadCheck{}, false, nil // not a raster image; let video/other validators inspect
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return uploadCheck{}, true, err
	}
	head := make([]byte, 128<<10)
	n, _ := io.ReadFull(f, head)
	if tooBig(c, head[:n]) {
		return uploadCheck{}, true, fmt.Errorf("%w: The image has too many pixels (max 40M, 20M 16-bit, 13M progressive JPEG).", errUploadTooLarge)
	}
	ori := orientation(head[:n])
	w, h := c.Width, c.Height
	if ori > 4 {
		w, h = h, w
	}
	mime := map[string]string{
		"jpeg": "image/jpeg",
		"png":  "image/png",
		"gif":  "image/gif",
		"webp": "image/webp",
	}[kind]
	metaJSON, _ := json.Marshal(map[string]any{"w": w, "h": h, "turn": ori})
	return uploadCheck{
		Ext:     kinds[kind],
		MIME:    mime,
		Tag:     "image",
		Details: fmt.Sprintf("- **Size:** %d × %d pixels, %s\n", w, h, formatBytes(size)),
		Meta:    string(metaJSON),
	}, true, nil
}
