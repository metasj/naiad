package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func uploadTestJPEG(w, h int) []byte {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := range w {
		for y := range h {
			m.Set(x, y, color.RGBA{uint8(255 * x / w), uint8(255 * y / h), 0, 255})
		}
	}
	var b bytes.Buffer
	_ = jpeg.Encode(&b, m, nil)
	return b.Bytes()
}

func TestUploadsSeamResumableAuthDedupAndRange(t *testing.T) {
	if !hasModule("images") {
		t.Skip("images module disabled")
	}
	s, do := setup(t)
	s.files = t.TempDir()
	ann := account(t, s, "ann", false)
	bob := account(t, s, "bob", false)
	ad := account(t, s, "ad", true)

	img := uploadTestJPEG(400, 200)

	// Anonymous user cannot start an upload.
	if w, _ := do("POST", "/s/uploads", "", `{"size":100,"filename":"a.jpg"}`); w.StatusCode != 401 {
		t.Fatalf("anon create: got %d, want 401", w.StatusCode)
	}

	// Start resumable upload of a JPEG image.
	w, body := do("POST", "/s/uploads", ann,
		`{"size":`+strconv.Itoa(len(img))+`,"filename":"Field Scan.JPG","caption":"Clay soil","source":"Archive"}`,
		"Content-Type", "application/json")
	if w.StatusCode != 201 {
		t.Fatalf("create failed: %d %s", w.StatusCode, body)
	}
	var created struct {
		ID        string `json:"id"`
		ChunkSize int    `json:"chunkSize"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil || created.ID == "" {
		t.Fatalf("bad create response: %s (%v)", body, err)
	}

	// Another user cannot inspect, write, finish, or abort Ann's upload.
	if w, _ := do("HEAD", "/s/uploads/"+created.ID, bob, ""); w.StatusCode != 403 {
		t.Errorf("bob HEAD: got %d, want 403", w.StatusCode)
	}
	if w, _ := do("PATCH", "/s/uploads/"+created.ID, bob, "abc", "Upload-Offset", "0"); w.StatusCode != 403 {
		t.Errorf("bob PATCH: got %d, want 403", w.StatusCode)
	}

	// Upload first half, simulate drop, verify HEAD offset, reject wrong offset (409), finish second half.
	mid := len(img) / 2
	if w, out := do("PATCH", "/s/uploads/"+created.ID, ann, string(img[:mid]), "Upload-Offset", "0"); w.StatusCode != 204 {
		t.Fatalf("chunk 1: %d %s", w.StatusCode, out)
	}
	w, _ = do("HEAD", "/s/uploads/"+created.ID, ann, "")
	if w.StatusCode != 200 || w.Header.Get("Upload-Offset") != strconv.Itoa(mid) {
		t.Fatalf("HEAD offset: status=%d hdr=%q want %d", w.StatusCode, w.Header.Get("Upload-Offset"), mid)
	}
	if w, _ := do("PATCH", "/s/uploads/"+created.ID, ann, string(img[:10]), "Upload-Offset", "0"); w.StatusCode != 409 || w.Header.Get("Upload-Offset") != strconv.Itoa(mid) {
		t.Fatalf("wrong offset: status=%d hdr=%q", w.StatusCode, w.Header.Get("Upload-Offset"))
	}
	// Finishing incomplete upload returns 409.
	if w, _ := do("POST", "/s/uploads/"+created.ID+"/finish", ann, ""); w.StatusCode != 409 {
		t.Fatalf("incomplete finish: %d, want 409", w.StatusCode)
	}
	if w, out := do("PATCH", "/s/uploads/"+created.ID, ann, string(img[mid:]), "Upload-Offset", strconv.Itoa(mid)); w.StatusCode != 204 {
		t.Fatalf("chunk 2: %d %s", w.StatusCode, out)
	}
	w, body = do("POST", "/s/uploads/"+created.ID+"/finish", ann, "")
	if w.StatusCode != 201 {
		t.Fatalf("finish failed: %d %s", w.StatusCode, body)
	}
	var fin struct {
		Title   string `json:"title"`
		FileURL string `json:"fileURL"`
		SHA256  string `json:"sha256"`
		Reused  bool   `json:"reused"`
	}
	if err := json.Unmarshal([]byte(body), &fin); err != nil || fin.Title != "Field Scan.jpg" || len(fin.SHA256) != 64 || fin.Reused {
		t.Fatalf("unexpected finish response: %s", body)
	}

	// File page was created with metadata and CAS-backed /f/ serves both full image and ?w=240 thumb.
	p, err := s.load(fin.Title)
	if err != nil || !strings.Contains(p.Text, "Clay soil") || !strings.Contains(p.Text, "400 × 200 pixels") {
		t.Fatalf("file page mismatch: %v\n%s", err, p.Text)
	}
	w, thumbBytes := do("GET", fin.FileURL+"?w=240", "", "")
	cfg, _, err := image.DecodeConfig(strings.NewReader(thumbBytes))
	if w.StatusCode != 200 || err != nil || cfg.Width != 240 || cfg.Height != 120 {
		t.Fatalf("CAS thumb failed: status=%d cfg=%+v err=%v", w.StatusCode, cfg, err)
	}

	// Range request on CAS file returns 206 Partial Content.
	w, part := do("GET", fin.FileURL, "", "", "Range", "bytes=0-15")
	if w.StatusCode != http.StatusPartialContent || len(part) != 16 || !bytes.Equal([]byte(part), img[:16]) {
		t.Fatalf("range request failed: status=%d len=%d", w.StatusCode, len(part))
	}

	// Re-uploading the exact same bytes deduplicates to the existing title.
	w, body = do("POST", "/s/uploads", ann, `{"size":`+strconv.Itoa(len(img))+`,"filename":"Duplicate.jpg"}`)
	var dup struct{ ID string }
	_ = json.Unmarshal([]byte(body), &dup)
	do("PATCH", "/s/uploads/"+dup.ID, ann, string(img), "Upload-Offset", "0")
	w, body = do("POST", "/s/uploads/"+dup.ID+"/finish", ann, "")
	var fin2 struct {
		Title  string `json:"title"`
		Reused bool   `json:"reused"`
	}
	_ = json.Unmarshal([]byte(body), &fin2)
	if w.StatusCode != 201 || fin2.Title != fin.Title || !fin2.Reused {
		t.Fatalf("dedup failed: status=%d body=%s", w.StatusCode, body)
	}

	// Unsupported file type (HTML/SVG disguised as .jpg) is rejected with 415 before CAS commit.
	bad := []byte("<svg onload=alert(1)>")
	w, body = do("POST", "/s/uploads", ann, `{"size":`+strconv.Itoa(len(bad))+`,"filename":"evil.jpg"}`)
	var badSess struct{ ID string }
	_ = json.Unmarshal([]byte(body), &badSess)
	do("PATCH", "/s/uploads/"+badSess.ID, ann, string(bad), "Upload-Offset", "0")
	if w, _ := do("POST", "/s/uploads/"+badSess.ID+"/finish", ann, ""); w.StatusCode != 415 {
		t.Fatalf("disguised svg: got %d, want 415", w.StatusCode)
	}

	// Deleted file returns 404 to non-admins and 200 (no-store) to admins.
	do("POST", "/s/deleted", ad, "title=Field+Scan.jpg&do=delete", "Content-Type", "application/x-www-form-urlencoded")
	if w, _ := do("GET", fin.FileURL, ann, ""); w.StatusCode != 404 {
		t.Errorf("deleted CAS file visible to non-admin: %d", w.StatusCode)
	}
	if w, _ := do("GET", fin.FileURL, ad, ""); w.StatusCode != 200 || w.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("deleted CAS file for admin: %d %q", w.StatusCode, w.Header.Get("Cache-Control"))
	}
}
