//go:build !no_uploads

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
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

	// Re-uploading a SHA-256 whose file page was deleted returns 409 Conflict.
	w, body = do("POST", "/s/uploads", ann, `{"size":`+strconv.Itoa(len(img))+`,"filename":"Again.jpg"}`)
	var again struct{ ID string }
	_ = json.Unmarshal([]byte(body), &again)
	do("PATCH", "/s/uploads/"+again.ID, ann, string(img), "Upload-Offset", "0")
	if w, _ := do("POST", "/s/uploads/"+again.ID+"/finish", ann, ""); w.StatusCode != 409 {
		t.Errorf("re-uploading deleted SHA-256: got %d, want 409", w.StatusCode)
	}
}

func TestUploadsAbortQuotaHeadersRaceAndText(t *testing.T) {
	if !hasModule("images") {
		t.Skip("images module disabled")
	}
	s, do := setup(t)
	ann := account(t, s, "ann", false)
	bob := account(t, s, "bob", false)

	// Without -files configured, /s/uploads returns 501.
	if w, _ := do("POST", "/s/uploads", ann, `{"size":10,"filename":"a.txt"}`); w.StatusCode != 501 {
		t.Fatalf("no files dir: got %d, want 501", w.StatusCode)
	}
	s.files = t.TempDir()

	// Tus-style Upload-Length headers work, and DELETE aborts (403 for others, 204 for owner) freeing the slot.
	ids := make([]string, 0, uploadPerUserMax)
	for range uploadPerUserMax {
		w, body := do("POST", "/s/uploads", ann, "", "Upload-Length", "16", "Upload-Filename", "note.txt")
		if w.StatusCode != 201 {
			t.Fatalf("header create failed: %d %s", w.StatusCode, body)
		}
		var c struct{ ID string }
		_ = json.Unmarshal([]byte(body), &c)
		ids = append(ids, c.ID)
	}
	// Exceeding uploadPerUserMax returns 429 for ann, while bob is unaffected.
	if w, _ := do("POST", "/s/uploads", ann, "", "Upload-Length", "16", "Upload-Filename", "extra.txt"); w.StatusCode != 429 {
		t.Fatalf("over per-user cap: got %d, want 429", w.StatusCode)
	}
	if w, body := do("POST", "/s/uploads", bob, "", "Upload-Length", "16", "Upload-Filename", "bob.txt"); w.StatusCode != 201 {
		t.Fatalf("bob blocked by ann cap: %d %s", w.StatusCode, body)
	}
	// Bob cannot abort Ann's upload; Ann can, which frees her slot immediately.
	if w, _ := do("DELETE", "/s/uploads/"+ids[0], bob, ""); w.StatusCode != 403 {
		t.Errorf("bob DELETE ann upload: got %d, want 403", w.StatusCode)
	}
	if w, _ := do("DELETE", "/s/uploads/"+ids[0], ann, ""); w.StatusCode != 204 {
		t.Fatalf("ann DELETE own upload: got %d, want 204", w.StatusCode)
	}
	for _, id := range ids[1:] {
		_, _ = do("DELETE", "/s/uploads/"+id, ann, "")
	}

	// Valid UTF-8 .txt upload succeeds; binary disguised as .txt fails with 415.
	txt := "Scotland in 1790.\n"
	w, body := do("POST", "/s/uploads", ann, "", "Upload-Length", strconv.Itoa(len(txt)), "Upload-Filename", "Notes.txt", "Upload-Source", "Archive")
	if w.StatusCode != 201 {
		t.Fatalf("txt create: %d %s", w.StatusCode, body)
	}
	var ts struct{ ID string }
	_ = json.Unmarshal([]byte(body), &ts)
	do("PATCH", "/s/uploads/"+ts.ID, ann, txt, "Upload-Offset", "0")
	if w, out := do("POST", "/s/uploads/"+ts.ID+"/finish", ann, ""); w.StatusCode != 201 || !strings.Contains(out, `"Notes.txt"`) {
		t.Fatalf("txt upload failed: %d %s", w.StatusCode, out)
	}
	bin := "\x00\x01\x02\x03not text"
	w, body = do("POST", "/s/uploads", ann, "", "Upload-Length", strconv.Itoa(len(bin)), "Upload-Filename", "Bad.txt")
	if w.StatusCode != 201 {
		t.Fatalf("bin create: %d %s", w.StatusCode, body)
	}
	var bs struct{ ID string }
	_ = json.Unmarshal([]byte(body), &bs)
	do("PATCH", "/s/uploads/"+bs.ID, ann, bin, "Upload-Offset", "0")
	if w, _ := do("POST", "/s/uploads/"+bs.ID+"/finish", ann, ""); w.StatusCode != 415 {
		t.Errorf("binary .txt: got %d, want 415", w.StatusCode)
	}

	// Concurrent finishes with the same filename and different bytes must get distinct titles
	// without overwriting each other's blob_files entry.
	imgA := uploadTestJPEG(64, 64)
	imgB := uploadTestJPEG(80, 48)
	prep := func(data []byte) string {
		w, body := do("POST", "/s/uploads", ann, `{"size":`+strconv.Itoa(len(data))+`,"filename":"same.jpg"}`)
		if w.StatusCode != 201 {
			t.Fatalf("prep create: %d %s", w.StatusCode, body)
		}
		var c struct{ ID string }
		_ = json.Unmarshal([]byte(body), &c)
		if w, out := do("PATCH", "/s/uploads/"+c.ID, ann, string(data), "Upload-Offset", "0"); w.StatusCode != 204 {
			t.Fatalf("prep patch: %d %s", w.StatusCode, out)
		}
		return c.ID
	}
	idA, idB := prep(imgA), prep(imgB)
	type finRes struct {
		code  int
		title string
	}
	ch := make(chan finRes, 2)
	for _, id := range []string{idA, idB} {
		go func(uid string) {
			w, out := do("POST", "/s/uploads/"+uid+"/finish", ann, "")
			var r struct{ Title string }
			_ = json.Unmarshal([]byte(out), &r)
			ch <- finRes{w.StatusCode, r.Title}
		}(id)
	}
	r1, r2 := <-ch, <-ch
	if r1.code != 201 || r2.code != 201 || r1.title == "" || r2.title == "" || r1.title == r2.title {
		t.Fatalf("concurrent same-name finishes collided: %+v %+v", r1, r2)
	}
}

func TestUploadsDiskLimitsAndBackupLayout(t *testing.T) {
	s, do := setup(t)
	s.files = t.TempDir()
	ann := account(t, s, "ann", false)
	mod := account(t, s, "mod", true)

	// 1. Default max single file is 40 MB: 40 MB + 1 is rejected with 413.
	if w, _ := do("POST", "/s/uploads", ann, `{"size":`+strconv.Itoa(40<<20+1)+`,"filename":"big.webm"}`); w.StatusCode != 413 {
		t.Fatalf("over default 40 MB: got %d, want 413", w.StatusCode)
	}

	// 2. Setting uploadMax < 0 (-upload-max 0) disables chunked uploads with 403.
	s.uploadMax = -1
	if w, _ := do("POST", "/s/uploads", ann, `{"size":100,"filename":"a.jpg"}`); w.StatusCode != 403 {
		t.Fatalf("disabled uploads: got %d, want 403", w.StatusCode)
	}
	s.uploadMax = 0 // restore default 40 MB

	// 3. Free-disk safety floor (< 10% free): refused with 507 even for moderators.
	origDisk := diskSpace
	t.Cleanup(func() { diskSpace = origDisk })
	diskSpace = func(string) (uint64, uint64, error) {
		return 9 << 30, 100 << 30, nil // 9% free < 10%
	}
	if w, _ := do("POST", "/s/uploads", ann, `{"size":100,"filename":"a.jpg"}`); w.StatusCode != 507 {
		t.Fatalf("low disk regular user: got %d, want 507", w.StatusCode)
	}
	if w, _ := do("POST", "/s/uploads", mod, `{"size":100,"filename":"a.jpg"}`); w.StatusCode != 507 {
		t.Fatalf("low disk moderator: got %d, want 507", w.StatusCode)
	}
	diskSpace = func(string) (uint64, uint64, error) {
		return 50 << 30, 100 << 30, nil // 50% free
	}

	// 4. Per-account daily quota: committed + in-flight enforced; abort frees quota; dedup costs 0; moderators exempt.
	if hasModule("images") {
		img1 := uploadTestJPEG(64, 64)
		img2 := uploadTestJPEG(80, 64)
		s.uploadDaily = int64(len(img1) + len(img2) - 1) // room for img1, not img1+img2

		// Upload img1 -> succeeds and commits into files/blobs/<h[:2]>/<h[2:4]>/<sha256> (not .blobs/).
		w, body := do("POST", "/s/uploads", ann, `{"size":`+strconv.Itoa(len(img1))+`,"filename":"one.jpg"}`)
		if w.StatusCode != 201 {
			t.Fatalf("img1 create: %d %s", w.StatusCode, body)
		}
		var c1 struct{ ID string }
		_ = json.Unmarshal([]byte(body), &c1)
		// Unfinished session sits in files/.staging/ (excluded by Borg files/.*).
		if _, err := os.Stat(filepath.Join(s.files, ".staging", c1.ID+".json")); err != nil {
			t.Errorf("expected staging file under files/.staging: %v", err)
		}
		do("PATCH", "/s/uploads/"+c1.ID, ann, string(img1), "Upload-Offset", "0")
		w, body = do("POST", "/s/uploads/"+c1.ID+"/finish", ann, "")
		if w.StatusCode != 201 {
			t.Fatalf("img1 finish: %d %s", w.StatusCode, body)
		}
		var f1 struct{ SHA256 string }
		_ = json.Unmarshal([]byte(body), &f1)
		blobFile := filepath.Join(s.files, "blobs", f1.SHA256[:2], f1.SHA256[2:4], f1.SHA256)
		if _, err := os.Stat(blobFile); err != nil {
			t.Errorf("committed blob missing at backup-visible files/blobs/: %v", err)
		}

		// Ann now cannot start img2 (would exceed daily quota -> 429).
		if w, out := do("POST", "/s/uploads", ann, `{"size":`+strconv.Itoa(len(img2))+`,"filename":"two.jpg"}`); w.StatusCode != 429 {
			t.Fatalf("daily quota exceeded: got %d %s, want 429", w.StatusCode, out)
		}

		// Moderator bypasses daily account quota.
		if w, body := do("POST", "/s/uploads", mod, `{"size":`+strconv.Itoa(len(img2))+`,"filename":"mod.jpg"}`); w.StatusCode != 201 {
			t.Fatalf("moderator should bypass daily quota: got %d %s", w.StatusCode, body)
		} else {
			var cm struct{ ID string }
			_ = json.Unmarshal([]byte(body), &cm)
			do("DELETE", "/s/uploads/"+cm.ID, mod, "")
		}

		// In-flight reservation counts toward daily quota, and DELETE frees it immediately.
		s.uploadDaily = int64(len(img1) + len(img2) + 10)
		w, body = do("POST", "/s/uploads", ann, `{"size":`+strconv.Itoa(len(img2))+`,"filename":"hold.jpg"}`)
		if w.StatusCode != 201 {
			t.Fatalf("hold create: %d %s", w.StatusCode, body)
		}
		var ch struct{ ID string }
		_ = json.Unmarshal([]byte(body), &ch)
		if w, _ := do("POST", "/s/uploads", ann, `{"size":100,"filename":"extra.jpg"}`); w.StatusCode != 429 {
			t.Fatalf("in-flight should reserve daily quota: got %d, want 429", w.StatusCode)
		}
		do("DELETE", "/s/uploads/"+ch.ID, ann, "")
		if w, body := do("POST", "/s/uploads", ann, `{"size":100,"filename":"after-abort.jpg"}`); w.StatusCode != 201 {
			t.Fatalf("abort should release daily quota: got %d %s", w.StatusCode, body)
		} else {
			var ca struct{ ID string }
			_ = json.Unmarshal([]byte(body), &ca)
			do("DELETE", "/s/uploads/"+ca.ID, ann, "")
		}

		// Raster image validator enforces 30 MB cap even if uploadMax is higher.
		tmpImg := filepath.Join(t.TempDir(), "fake.jpg")
		os.WriteFile(tmpImg, img1, 0o600)
		f, _ := os.Open(tmpImg)
		defer f.Close()
		var gotTooLarge bool
		for _, v := range uploadValidators {
			f.Seek(0, 0)
			_, matched, err := v(f, "huge.jpg", 31<<20)
			if matched && errors.Is(err, errUploadTooLarge) {
				gotTooLarge = true
			}
		}
		if !gotTooLarge {
			t.Error("validateImageUpload did not reject 31 MB raster image with errUploadTooLarge")
		}
	}

	// 5. Newcomer account (mod_join): gets 50 MB/day cap and can PATCH chunks > 300 KB (newBytes).
	if hasModule("join") {
		s.uploadDaily = 0 // default 250 MB regular, 50 MB new account
		newTok := account(t, s, "newbie", false)
		_, _ = s.w.Exec(`insert or replace into joined(name, made, state) values(?,?,?)`, "newbie", time.Now().Unix(), "")
		if got := s.effectiveDailyQuota(&User{Name: "newbie"}); got != defaultUploadNewDailyBytes {
			t.Fatalf("newcomer daily quota: got %d, want %d", got, defaultUploadNewDailyBytes)
		}
		// Newcomer uploading a 400 KB chunk (> newBytes 300 KB) must not be blocked by joinGuard.
		bigChunk := bytes.Repeat([]byte("a"), 400<<10)
		w, body := do("POST", "/s/uploads", newTok, `{"size":`+strconv.Itoa(len(bigChunk))+`,"filename":"big.txt"}`)
		if w.StatusCode != 201 {
			t.Fatalf("newcomer create 400 KB: %d %s", w.StatusCode, body)
		}
		var cn struct{ ID string }
		_ = json.Unmarshal([]byte(body), &cn)
		if w, out := do("PATCH", "/s/uploads/"+cn.ID, newTok, string(bigChunk), "Upload-Offset", "0"); w.StatusCode != 204 {
			t.Fatalf("newcomer PATCH 400 KB chunk blocked: %d %s", w.StatusCode, out)
		}
		do("DELETE", "/s/uploads/"+cn.ID, newTok, "")
	}
}

func TestGCFilesOrphanBlobsAndCrops(t *testing.T) {
	s, do := setup(t)
	s.files = t.TempDir()
	ann := account(t, s, "ann", false)

	// Commit one live blob via uploads (or directly into blob_files + files/blobs/).
	liveHash := strings.Repeat("a", 64)
	oldOrphanHash := strings.Repeat("b", 64)
	freshOrphanHash := strings.Repeat("c", 64)
	if _, err := s.w.Exec(`insert into blob_files(file, fold, sha256, mime, size, meta, created) values(?,?,?,?,?,?,?)`,
		"live.txt", "live.txt", liveHash, "text/plain", 4, "{}", time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	mkBlob := func(h string, age time.Duration) string {
		p := filepath.Join(s.files, "blobs", h[:2], h[2:4], h)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
		if age > 0 {
			old := time.Now().Add(-age)
			_ = os.Chtimes(p, old, old)
		}
		return p
	}
	livePath := mkBlob(liveHash, 48*time.Hour)
	oldOrphanPath := mkBlob(oldOrphanHash, 48*time.Hour)
	freshOrphanPath := mkBlob(freshOrphanHash, 1*time.Hour)

	// Create one old orphan crop cache directory and one fresh crop directory.
	oldCropFile := filepath.Join(s.files, "crop", "deadbeef00000001", "480")
	freshCropFile := filepath.Join(s.files, "crop", "deadbeef00000002", "480")
	for _, p := range []string{oldCropFile, freshCropFile} {
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte("jpeg"), 0o600)
	}
	oldT := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(oldCropFile, oldT, oldT)

	// Dry run reports 1 orphan blob + 1 orphan crop dir without deleting anything.
	stDry, err := s.gcFiles(true, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if stDry.BlobsRemoved != 1 || stDry.CropsRemoved != 1 {
		t.Fatalf("dry-run stats = %+v, want 1 blob + 1 crop", stDry)
	}
	if _, err := os.Stat(oldOrphanPath); err != nil {
		t.Fatalf("dry-run deleted old orphan blob!")
	}

	// Real sweep deletes ONLY old orphan blob & old orphan crop dir; preserves live blob and fresh orphans.
	stReal, err := s.gcFiles(false, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if stReal.BlobsRemoved != 1 || stReal.CropsRemoved != 1 {
		t.Fatalf("real gc stats = %+v, want 1 blob + 1 crop", stReal)
	}
	if _, err := os.Stat(oldOrphanPath); !os.IsNotExist(err) {
		t.Errorf("old orphan blob should have been removed")
	}
	if _, err := os.Stat(oldCropFile); !os.IsNotExist(err) {
		t.Errorf("old orphan crop should have been removed")
	}
	if _, err := os.Stat(livePath); err != nil {
		t.Errorf("live referenced blob was removed: %v", err)
	}
	if _, err := os.Stat(freshOrphanPath); err != nil {
		t.Errorf("fresh (<24h) orphan blob was removed prematurely: %v", err)
	}
	if _, err := os.Stat(freshCropFile); err != nil {
		t.Errorf("fresh (<24h) orphan crop was removed prematurely: %v", err)
	}
	_ = do
	_ = ann
}

