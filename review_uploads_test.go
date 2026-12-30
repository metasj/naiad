//go:build !no_images && !no_join

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func countFiles(dir string) (n int) {
	filepath.Walk(dir, func(_ string, i os.FileInfo, _ error) error {
		if i != nil && !i.IsDir() {
			n++
		}
		return nil
	})
	return
}

func TestReviewUploadWithRefusedPageLeavesNoFile(t *testing.T) {
	s, do := setup(t)
	s.files = t.TempDir()
	ann := account(t, s, "ann", false)
	if _, err := s.w.Exec(`insert or replace into joined values('ann',?,'')`, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		do("PUT", fmt.Sprintf("/w/Mine%d", i), ann, "Hello\n")
	}
	stored, code, b := 0, 0, ""
	for i := range newFiles { // together with the two pages, one page too many
		img := string(uploadTestJPEG(40, 40)) + strings.Repeat("z", i)
		_, b = do("POST", "/s/uploads", ann, fmt.Sprintf(`{"size":%d,"filename":"x.jpg"}`, len(img)), "Content-Type", "application/json")
		var c struct{ ID string }
		if json.Unmarshal([]byte(b), &c); c.ID == "" {
			t.Fatal(b)
		}
		do("PATCH", "/s/uploads/"+c.ID, ann, img, "Upload-Offset", "0", "Content-Type", "application/octet-stream")
		var w *http.Response
		w, b = do("POST", "/s/uploads/"+c.ID+"/finish", ann, "", "Content-Type", "application/json")
		if code = w.StatusCode; code != http.StatusCreated {
			break
		}
		stored++
	}
	if code != http.StatusForbidden || !strings.Contains(b, "pages an hour") {
		t.Errorf("the reason is not shown: %d %s", code, b)
	}
	var rows int
	s.r.QueryRow(`select count(*) from blob_files`).Scan(&rows)
	if n := countFiles(filepath.Join(s.files, "blobs")); rows != stored || n != stored {
		t.Errorf("%d files have a page, but %d names and %d files are stored", stored, rows, n)
	}
}

func TestReviewOneAccountLeavesRoomForUnfinishedUploads(t *testing.T) {
	if defaultUploadDailyBytes*3 > uploadMinStagingBytes {
		t.Error("a few accounts can keep all others from uploading for a day")
	}
}

func TestReviewUploadsNeedAModuleAndDiskSpace(t *testing.T) {
	s, do := setup(t)
	s.files = t.TempDir()
	ann := account(t, s, "ann", false)
	start := func() int {
		w, _ := do("POST", "/s/uploads", ann, `{"size":100,"filename":"x.jpg"}`, "Content-Type", "application/json")
		return w.StatusCode
	}
	was := uploadValidators
	uploadValidators = nil
	if c := start(); c != http.StatusForbidden {
		t.Errorf("no module takes files: %d", c)
	}
	uploadValidators = was
	diskSpace = func(string) (uint64, uint64, error) { return 1 << 20, 100 << 30, nil }
	defer func() { diskSpace = statDiskSpace }()
	if c := start(); c != http.StatusInsufficientStorage {
		t.Errorf("/s/uploads on a full disk: %d", c)
	}
	if w, _ := do("POST", "/s/upload", ann, "x", "Content-Type", "multipart/form-data; boundary=b"); w.StatusCode != http.StatusInsufficientStorage {
		t.Errorf("/s/upload on a full disk: %d", w.StatusCode)
	}
}
