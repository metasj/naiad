package blobstore

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"
)

func makeFakeWebM(n int) []byte {
	b := make([]byte, n)
	copy(b, []byte{0x1A, 0x45, 0xDF, 0xA3}) // EBML/WebM magic header
	for i := 4; i < n; i++ {
		b[i] = byte((i*31 + 7) & 0xff)
	}
	return b
}

func TestResumableUploadDedupAndRangeServe(t *testing.T) {
	st, err := Open(Config{
		RootDir:        t.TempDir(),
		MaxUploadBytes: 10 << 20,
		MaxChunkBytes:  64 << 10,
		AllowedMIMEs:   []string{"video/webm", "image/"},
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(st.Handler())
	defer ts.Close()

	payload := makeFakeWebM(150 * 1024) // 150 KB across 3 chunks
	wantHashBytes := sha256.Sum256(payload)
	wantHash := hex.EncodeToString(wantHashBytes[:])

	// 1. Create upload
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/", nil)
	req.Header.Set("Upload-Length", strconv.Itoa(len(payload)))
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("create failed: %v status=%v", err, resp)
	}
	var sess Session
	_ = json.NewDecoder(resp.Body).Decode(&sess)
	resp.Body.Close()

	// 2. Upload chunk 1 (60 KB), then simulate reconnect via HEAD.
	patch := func(off int, chunk []byte) *http.Response {
		r, _ := http.NewRequest(http.MethodPatch, ts.URL+"/"+sess.ID, bytes.NewReader(chunk))
		r.Header.Set("Upload-Offset", strconv.Itoa(off))
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	r1 := patch(0, payload[:60*1024])
	if r1.StatusCode != http.StatusNoContent {
		t.Fatalf("chunk 1 status=%d", r1.StatusCode)
	}
	r1.Body.Close()

	// Client checks HEAD after network drop.
	hr, err := http.Head(ts.URL + "/" + sess.ID)
	if err != nil || hr.Header.Get("Upload-Offset") != strconv.Itoa(60*1024) {
		t.Fatalf("HEAD offset=%q err=%v", hr.Header.Get("Upload-Offset"), err)
	}
	hr.Body.Close()

	// Wrong offset returns 409 Conflict with true offset.
	bad := patch(0, payload[:1024])
	if bad.StatusCode != http.StatusConflict || bad.Header.Get("Upload-Offset") != strconv.Itoa(60*1024) {
		t.Fatalf("bad offset status=%d hdr=%q", bad.StatusCode, bad.Header.Get("Upload-Offset"))
	}
	bad.Body.Close()

	// Finish remaining chunks.
	r2 := patch(60*1024, payload[60*1024:120*1024])
	r2.Body.Close()
	r3 := patch(120*1024, payload[120*1024:])
	r3.Body.Close()

	fin, err := http.Post(ts.URL+"/"+sess.ID+"/finish", "", nil)
	if err != nil || fin.StatusCode != http.StatusOK {
		t.Fatalf("finish failed: %v status=%d", err, fin.StatusCode)
	}
	var meta BlobMeta
	_ = json.NewDecoder(fin.Body).Decode(&meta)
	fin.Body.Close()
	if meta.SHA256 != wantHash || meta.MIME != "video/webm" || meta.Reused {
		t.Fatalf("unexpected meta: %+v", meta)
	}

	// 3. Re-uploading identical bytes deduplicates (Reused == true).
	s2, err := st.Create(int64(len(payload)), "video/webm")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.WriteChunk(s2.ID, 0, bytes.NewReader(payload[:60*1024])); err != nil {
		t.Fatal(err)
	}
	if _, err := st.WriteChunk(s2.ID, 60*1024, bytes.NewReader(payload[60*1024:120*1024])); err != nil {
		t.Fatal(err)
	}
	if _, err := st.WriteChunk(s2.ID, 120*1024, bytes.NewReader(payload[120*1024:])); err != nil {
		t.Fatal(err)
	}
	meta2, err := st.Finish(s2.ID)
	if err != nil || !meta2.Reused || meta2.SHA256 != wantHash {
		t.Fatalf("dedup failed: meta=%+v err=%v", meta2, err)
	}

	// 4. Range request serving (206 Partial Content).
	rr := httptest.NewRecorder()
	reqRange := httptest.NewRequest(http.MethodGet, "/blob", nil)
	reqRange.Header.Set("Range", "bytes=100-199")
	if err := st.ServeBlob(rr, reqRange, wantHash, "video/webm", true); err != nil {
		t.Fatal(err)
	}
	if rr.Code != http.StatusPartialContent || rr.Body.Len() != 100 || !bytes.Equal(rr.Body.Bytes(), payload[100:200]) {
		t.Fatalf("range serve failed: code=%d len=%d", rr.Code, rr.Body.Len())
	}

	// 5. Hard delete purges blob.
	if err := st.DeleteBlob(wantHash); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.OpenBlob(wantHash); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

func TestConcurrentChunkRaceQuotaAndSweep(t *testing.T) {
	st, err := Open(Config{
		RootDir:         t.TempDir(),
		MaxUploadBytes:  1 << 20,
		MaxChunkBytes:   256 << 10,
		MaxStagingBytes: 128 << 10, // 128 KB staging cap
		StagingTTL:      time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := st.Create(100*1024, "")
	if err != nil {
		t.Fatal(err)
	}

	// Two concurrent PATCH calls at offset 0: exactly one succeeds, one gets ErrOffsetMismatch.
	var wg sync.WaitGroup
	errs := make([]error, 2)
	chunk := makeFakeWebM(50 * 1024)
	for i := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = st.WriteChunk(sess.ID, 0, bytes.NewReader(chunk))
		}(i)
	}
	wg.Wait()
	okCount, conflictCount := 0, 0
	for _, e := range errs {
		if e == nil {
			okCount++
		} else if e == ErrOffsetMismatch {
			conflictCount++
		}
	}
	if okCount != 1 || conflictCount != 1 {
		t.Fatalf("concurrent race: errs=%v (want 1 nil, 1 ErrOffsetMismatch)", errs)
	}

	// With 50 KB actually on disk in a 128 KB staging cap, creating a 100 KB upload exceeds quota.
	if _, err := st.Create(100*1024, ""); err != ErrQuotaExceeded {
		t.Fatalf("expected ErrQuotaExceeded, got %v", err)
	}

	// Sweeper clears abandoned session after TTL.
	removed, freed := st.Sweep(time.Now().Add(2 * time.Hour))
	if removed != 1 || freed != 50*1024 {
		t.Fatalf("sweep removed=%d freed=%d, want 1 and 51200", removed, freed)
	}
}

type patternReader struct {
	remaining int64
	pos       int64
}

func (p *patternReader) Read(buf []byte) (int, error) {
	if p.remaining <= 0 {
		return 0, io.EOF
	}
	n := int64(len(buf))
	if n > p.remaining {
		n = p.remaining
	}
	for i := range int(n) {
		if p.pos+int64(i) < 4 {
			buf[i] = []byte{0x1A, 0x45, 0xDF, 0xA3}[p.pos+int64(i)]
		} else {
			buf[i] = byte((p.pos + int64(i)) & 0xff)
		}
	}
	p.pos += n
	p.remaining -= n
	return int(n), nil
}

// TestStreaming32MBConstantRAM verifies uploading and hashing a 32 MB stream uses
// O(1) heap (64 KB buffer), never buffering the upload in RAM.
func TestStreaming32MBConstantRAM(t *testing.T) {
	const total = 32 << 20 // 32 MiB
	const chunk = 8 << 20  // 8 MiB chunks
	st, err := Open(Config{
		RootDir:         t.TempDir(),
		MaxUploadBytes:  total,
		MaxChunkBytes:   chunk,
		MaxStagingBytes: total * 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := st.Create(total, "video/webm")
	if err != nil {
		t.Fatal(err)
	}

	runtime.GC()
	var mBefore, mAfter runtime.MemStats
	runtime.ReadMemStats(&mBefore)

	pr := &patternReader{remaining: total}
	var off int64
	for off < total {
		n, err := st.WriteChunk(sess.ID, off, io.LimitReader(pr, chunk))
		if err != nil {
			t.Fatalf("chunk at %d: %v", off, err)
		}
		off = n
	}
	meta, err := st.Finish(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&mAfter)
	totalAllocDelta := mAfter.TotalAlloc - mBefore.TotalAlloc
	t.Logf("32 MiB stream upload + SHA-256 commit: hash=%s..%s totalAllocDelta=%d KB",
		meta.SHA256[:8], meta.SHA256[56:], totalAllocDelta/1024)
	if totalAllocDelta > 4<<20 {
		t.Errorf("32 MiB stream allocated %d bytes (> 4 MiB ceiling)", totalAllocDelta)
	}
}
