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
	"errors"
	"fmt"
	"image"
	"image/color"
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

// ---- Pictures cropped, turned and flipped on a page; the file stays as it is
//
// Canonical FORMAT.md order:
//   EXIF orientation -> turn= (90/180/270 cw) -> flip= (h/v) -> crop=x,y,w,h
//
// All 8 EXIF orientations x 4 turns x 3 flips compose into a single D4 orientation
// code (1..8) handled zero-copy by turned{}, followed by zero-copy cropped{} and
// row-streaming shrink(). Allowed derivatives are indexed from saved pages into
// image_crops (and joined with pages.deleted=0 at read time) so arbitrary query
// parameters cannot fill the disk.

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

// parseImageSpec reads positional width/side and named turn=/flip=/crop= options
// via the shared parseEmbedOptions parser.
func parseImageSpec(label string) imageSpec {
	px, side, named, _ := parseEmbedOptions(label, 4000)
	sp := imageSpec{Px: px, Side: side}
	for _, kv := range named {
		switch kv[0] {
		case "turn":
			if deg, err := strconv.Atoi(kv[1]); err == nil && (deg == 90 || deg == 180 || deg == 270) {
				sp.Turn = deg
			}
		case "flip":
			if f := strings.ToLower(kv[1]); f == "h" || f == "v" {
				sp.Flip = f
			}
		case "crop":
			if c, ok := parseCropRect(kv[1]); ok {
				sp.Crop = c
			}
		}
	}
	return sp
}

// ---- Exact D4 Dihedral Composition Table
//
// Maps [exif 1..8][turn/90 0..3][flip 0="",1="h",2="v"] -> composed EXIF orientation 1..8
// in FORMAT.md order (EXIF -> turn CW -> flip h/v). Verified exhaustively across all
// 96 combinations in TestT3AAll96D4OrientationsAndCrops.
var d4Table = [9][4][3]int{
	1: {{1, 2, 4}, {6, 5, 7}, {3, 4, 2}, {8, 7, 5}},
	2: {{2, 1, 3}, {7, 8, 6}, {4, 3, 1}, {5, 6, 8}},
	3: {{3, 4, 2}, {8, 7, 5}, {1, 2, 4}, {6, 5, 7}},
	4: {{4, 3, 1}, {5, 6, 8}, {2, 1, 3}, {7, 8, 6}},
	5: {{5, 6, 8}, {2, 1, 3}, {7, 8, 6}, {4, 3, 1}},
	6: {{6, 5, 7}, {3, 4, 2}, {8, 7, 5}, {1, 2, 4}},
	7: {{7, 8, 6}, {4, 3, 1}, {5, 6, 8}, {2, 1, 3}},
	8: {{8, 7, 5}, {1, 2, 4}, {6, 5, 7}, {3, 4, 2}},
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

// ---- Derived file pages (non-destructive reusable crops/turns with frontmatter from:)
//
// A derived file page is a regular wiki page named like an image (e.g. "Plough detail.jpg")
// whose YAML frontmatter specifies `from: Original.jpg` plus `turn:`, `flip:`, and/or `crop:`.
// Depth is capped at 1 (from: must point to a real file) so cycles are impossible, and cached
// renders reuse files/crop/<hash>/<w> and sweepCrops() automatically.

type derivedImage struct {
	title    string
	rev      int64
	deleted  bool
	srcPath  string
	srcCanon string
	srcDims  dims
	sp       imageSpec
}

func (d derivedImage) hash() string { return d.sp.hash(d.srcCanon) }

func (d derivedImage) extraOptions() []string {
	var out []string
	if d.sp.Turn > 0 {
		out = append(out, "turn="+strconv.Itoa(d.sp.Turn))
	}
	if d.sp.Flip != "" {
		out = append(out, "flip="+d.sp.Flip)
	}
	if d.sp.hasCrop() {
		out = append(out, fmt.Sprintf("crop=%d,%d,%d,%d", d.sp.Crop[0], d.sp.Crop[1], d.sp.Crop[2], d.sp.Crop[3]))
	}
	return out
}

func parseDerivedImage(text string) (from string, sp imageSpec, ok bool) {
	head, _ := split(text)
	if head == "" {
		return "", imageSpec{}, false
	}
	var opts []string
	for line := range strings.SplitSeq(head, "\n") {
		k, v, has := strings.Cut(line, ":")
		if !has {
			continue
		}
		val := strings.Trim(strings.TrimSpace(v), `"'`)
		if val == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "from":
			from = val
		case "turn":
			opts = append(opts, "turn="+val)
		case "flip":
			opts = append(opts, "flip="+val)
		case "crop":
			opts = append(opts, "crop="+val)
		case "steps":
			opts = append(opts, val)
		}
	}
	if _, valid := fileName(from); !valid {
		return "", imageSpec{}, false
	}
	sp = parseImageSpec(strings.Join(opts, "|"))
	if !sp.hasTransform() {
		return "", imageSpec{}, false
	}
	return from, sp, true
}

func (s *Server) resolveDerived(name string) (derivedImage, bool) {
	if s.r == nil {
		return derivedImage{}, false
	}
	if _, ok := fileName(name); !ok {
		return derivedImage{}, false
	}
	p, err := s.load(cleanTitle(name))
	if err != nil {
		return derivedImage{}, false
	}
	from, sp, ok := parseDerivedImage(p.Text)
	if !ok {
		return derivedImage{}, false
	}
	// Depth 1 only: from must resolve to a real file on disk / CAS, never another derived page.
	srcPath, srcCanon, srcDims, ok := s.original(from)
	if !ok {
		return derivedImage{}, false
	}
	return derivedImage{
		title:    p.Title,
		rev:      p.Rev,
		deleted:  p.Deleted,
		srcPath:  srcPath,
		srcCanon: srcCanon,
		srcDims:  srcDims,
		sp:       sp,
	}, true
}

// ---- Indexing allowed image crops per saved page

var embedCropRe = regexp.MustCompile(`(?i)!\[\[([^\]|\n#]+\.(?:jpe?g|png|gif|webp))(?:#[^\]|\n]*)?\|([^\]\n]+)\]\]`)

// mostCrops is how many cropped or turned pictures one page can have. Each makes up to five files.
const mostCrops = 200

func indexImageCrops(tx *sql.Tx, page int64, title, text string) error {
	if _, err := tx.Exec(`delete from image_crops where page=?`, page); err != nil {
		return err
	}
	if _, ok := fileName(title); ok {
		if from, sp, ok := parseDerivedImage(text); ok {
			if _, err := tx.Exec(
				`insert or ignore into image_crops(hash, file, spec, page) values(?,?,?,?)`,
				sp.hash(from), fold(from), sp.canonical(), page,
			); err != nil {
				return err
			}
		}
	}
	if !strings.Contains(text, "![[") {
		return nil
	}
	n := 0
	for _, m := range embedCropRe.FindAllStringSubmatch(text, -1) {
		file := strings.TrimSpace(strings.TrimSuffix(m[1], `\`))
		sp := parseImageSpec(m[2])
		if !sp.hasTransform() {
			continue
		}
		if n++; n > mostCrops {
			break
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

// cropsRead is a row that says that the pages saved before this module was there have been read.
const cropsRead = `insert or ignore into image_crops(hash, file, spec, page) values('','','',0)`

func startImageCrops(st *Store) error {
	var done bool
	if err := st.r.QueryRow(`select exists(select 1 from image_crops where hash='' and page=0)`).Scan(&done); err != nil || done {
		return err
	}
	rows, err := st.r.Query(`select p.id, p.title, r.text from pages p join revisions r on r.id=p.rev`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type cropSeed struct {
		title  string
		embeds string
	}
	found := map[int64]cropSeed{} // only pages with cropped embeds or derived frontmatter
	for rows.Next() {
		var id int64
		var title string
		var raw []byte
		if err := rows.Scan(&id, &title, &raw); err != nil {
			return err
		}
		txt, err := unpack(raw)
		if err != nil {
			continue
		}
		var seed cropSeed
		if _, ok := fileName(title); ok {
			if _, _, ok := parseDerivedImage(txt); ok {
				head, _ := split(txt)
				seed.title = title
				seed.embeds = "---\n" + head + "\n---\n"
			}
		}
		if strings.Contains(txt, "![[") {
			for _, m := range embedCropRe.FindAllStringSubmatch(txt, -1) {
				if parseImageSpec(m[2]).hasTransform() {
					seed.embeds += m[0] + "\n"
				}
			}
		}
		if seed.embeds != "" {
			found[id] = seed
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	tx, err := st.w.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for id, seed := range found {
		if err := indexImageCrops(tx, id, seed.title, seed.embeds); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(cropsRead); err != nil {
		return err
	}
	return tx.Commit()
}

var cropsSwept struct {
	sync.Mutex
	at map[string]time.Time
}

// sweepCrops removes the files of crops that no page has any more, at most once an hour.
func (s *Server) sweepCrops() {
	dir := filepath.Join(s.files, "crop")
	cropsSwept.Lock()
	defer cropsSwept.Unlock()
	if time.Since(cropsSwept.at[dir]) < time.Hour {
		return
	}
	if cropsSwept.at == nil {
		cropsSwept.at = map[string]time.Time{}
	}
	cropsSwept.at[dir] = time.Now()
	l, _ := os.ReadDir(dir)
	for _, d := range l {
		var used bool
		if err := s.r.QueryRow(`select exists(select 1 from image_crops where hash=?)`, d.Name()).Scan(&used); err == nil && !used {
			os.RemoveAll(filepath.Join(dir, d.Name()))
		}
	}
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

func init() {
	previewEnv = func() string { return hex.EncodeToString(getPreviewKey()) }
	previewFrom = func(k string) {
		if b, err := hex.DecodeString(k); err == nil {
			previewKeyOnce.Do(func() { copy(previewKey[:], b) })
		}
	}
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
	if d.big {
		return nil, "", errImageTooBig
	}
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

	src, err := decodeImageBounded(path)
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
	if d.big || d.animated {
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
				if errors.Is(err, errImageTooBig) {
					http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
					return true
				}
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

	// Saved page crop: must be allowlisted by at least one live (non-deleted) page!
	var specStr string
	if err := s.r.QueryRow(
		`select c.spec from image_crops c join pages p on p.id=c.page where c.hash=? and c.file=? and p.deleted=0 limit 1`,
		specHash, fold(canonName),
	).Scan(&specStr); err != nil {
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

	// Serve from disk cache under s.files/crop/<specHash>/<w>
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
		if errors.Is(err, errImageTooBig) {
			http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
			return true
		}
		fail(w, err)
		return true
	}
	_ = writeNew(cachePath, data)
	s.sweepCrops()
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", cache)
	w.Write(data)
	return true
}

// serveDerived serves /f/<Derived.jpg>[?w=...] for a derived file page whose frontmatter
// references a real source image via `from:` plus turn/flip/crop steps.
func (s *Server) serveDerived(w http.ResponseWriter, r *http.Request, name string) bool {
	der, ok := s.resolveDerived(name)
	if !ok {
		return false
	}
	ok1, cache1 := s.fileAccess(r, der.title, "max-age=300")
	ok2, cache2 := s.fileAccess(r, der.srcCanon, "max-age=300")
	if !ok1 || !ok2 {
		http.NotFound(w, r)
		return true
	}
	if der.srcDims.big || der.srcDims.animated {
		http.NotFound(w, r)
		return true
	}
	cache := cache1
	if cache2 == "no-store" {
		cache = "no-store"
	}
	specHash := der.hash()
	if cache != "no-store" && len(specHash) >= 8 && r.FormValue("v") == specHash[:8] {
		cache = "public, max-age=86400"
	}
	wantW := fixedCropWidth(r.FormValue("w"))
	_, _, rect := der.sp.outputDims(der.srcDims)
	if wantW >= rect.Dx() {
		wantW = 0
	}
	etag := fmt.Sprintf(`"%s-%d"`, specHash, wantW)
	if r.Header.Get("If-None-Match") == etag {
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", cache)
		w.WriteHeader(http.StatusNotModified)
		return true
	}

	cachePath := filepath.Join(s.files, "crop", specHash, strconv.Itoa(wantW))
	if f, err := os.Open(cachePath); err == nil {
		defer f.Close()
		head := make([]byte, 512)
		n, _ := io.ReadFull(f, head)
		_, _ = f.Seek(0, io.SeekStart)
		if fi, err := f.Stat(); err == nil {
			w.Header().Set("Content-Type", http.DetectContentType(head[:n]))
			w.Header().Set("ETag", etag)
			w.Header().Set("Cache-Control", cache)
			http.ServeContent(w, r, "", fi.ModTime(), f)
			return true
		}
	}

	data, mime, err := renderTransform(der.srcPath, der.srcCanon, der.srcDims, der.sp, wantW)
	if err != nil {
		if errors.Is(err, errImageTooBig) {
			http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
			return true
		}
		fail(w, err)
		return true
	}
	_ = writeNew(cachePath, data)
	s.sweepCrops()
	w.Header().Set("Content-Type", mime)
	w.Header().Set("ETag", etag)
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
	if _, canonName, d, ok := s.original(name); ok {
		if allowed, _ := s.fileAccess(r, canonName, "no-store"); !allowed {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"file":     canonName,
			"w":        d.w,
			"h":        d.h,
			"turn":     d.turn,
			"big":      d.big,
			"animated": d.animated,
		})
		return
	}
	der, ok := s.resolveDerived(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	ok1, _ := s.fileAccess(r, der.title, "no-store")
	ok2, _ := s.fileAccess(r, der.srcCanon, "no-store")
	if !ok1 || !ok2 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"file":     der.title,
		"derived":  true,
		"from":     der.srcCanon,
		"rev":      der.rev,
		"w":        der.srcDims.w,
		"h":        der.srcDims.h,
		"turn":     der.srcDims.turn,
		"big":      der.srcDims.big,
		"animated": der.srcDims.animated,
		"extra":    der.extraOptions(),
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
			return uploadCheck{}, true, Refused(errText.Error())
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
	if size == 0 || size > uploadMost {
		return uploadCheck{}, true, fmt.Errorf("%w: The picture is larger than 30 MB.", errUploadTooLarge)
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
