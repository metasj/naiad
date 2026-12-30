package blobstore

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Requests for uploads that don't exist must leave nothing behind in memory.
func TestReviewLocksGoAway(t *testing.T) {
	s, _ := Open(Config{RootDir: t.TempDir()})
	for i := range 10000 {
		s.WriteChunk(fmt.Sprintf("%032x", i), 0, strings.NewReader("x"))
	}
	if n := len(s.locks); n > 0 {
		t.Errorf("%d locks kept for uploads that don't exist", n)
	}
}

// Announcing large files, without sending a byte, must not shut out everyone else.
func TestReviewAnnouncedSpace(t *testing.T) {
	s, _ := Open(Config{RootDir: t.TempDir()})
	for range 4 {
		s.Create(512<<20, "")
	}
	if _, err := s.Create(1000, ""); err != nil {
		t.Errorf("a file of 1 KB is refused after four empty announcements: %v", err)
	}
}

// An upload that is still going must not be swept away because it began long ago.
func TestReviewSweepLeavesActive(t *testing.T) {
	s, _ := Open(Config{RootDir: t.TempDir()})
	u, _ := s.Create(10, "")
	m, _ := s.readMeta(u.ID)
	m.Created = time.Now().Add(-25 * time.Hour).Unix()
	s.writeMeta(m)
	s.WriteChunk(u.ID, 0, strings.NewReader("12345"))
	s.Sweep(time.Now())
	if _, err := s.Stat(u.ID); err != nil {
		t.Errorf("an upload that got a chunk a moment ago is gone: %v", err)
	}
}

// A part whose record is missing, as after a crash, must be cleaned up.
func TestReviewSweepOrphans(t *testing.T) {
	s, _ := Open(Config{RootDir: t.TempDir()})
	p := filepath.Join(s.stagingDir, strings.Repeat("a", 32)+".part")
	os.WriteFile(p, []byte("x"), 0o600)
	old := time.Now().Add(-48 * time.Hour)
	os.Chtimes(p, old, old)
	s.Sweep(time.Now())
	if _, err := os.Stat(p); err == nil {
		t.Error("the part stays for ever, and counts for no quota")
	}
}
