package blobstore

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Announcing many uploads, without sending a byte, must not shut out everyone else.
// If the limit becomes one for each visitor, create the last upload as another visitor.
func TestReviewManyAnnouncements(t *testing.T) {
	s, _ := Open(Config{RootDir: t.TempDir()})
	for range maxPendingSessions {
		s.CreateFor("visitor-a", 1, "")
	}
	if _, err := s.CreateFor("visitor-b", 1000, ""); err != nil {
		t.Errorf("refused after %d empty announcements: %v", maxPendingSessions, err)
	}
}

// An upload that has received nothing is dropped after a few minutes,
// while one that has received data stays until StagingTTL.
func TestReviewEmptyUploadExpiresQuickly(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(Config{RootDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	empty, err := s.CreateFor("alice", 100, "")
	if err != nil {
		t.Fatal(err)
	}
	started, err := s.CreateFor("alice", 100, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.WriteChunk(started.ID, 0, strings.NewReader("hello")); err != nil {
		t.Fatal(err)
	}

	// After EmptyTTL (5m) + 1m, the 0-byte upload is swept while the active one remains.
	removed, _ := s.Sweep(time.Now().Add(defaultEmptyTTL + time.Minute))
	if removed != 1 {
		t.Fatalf("Sweep removed=%d, want 1", removed)
	}
	if _, err := s.Stat(empty.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("empty upload should be gone after EmptyTTL, got err=%v", err)
	}
	if _, err := s.Stat(started.ID); err != nil {
		t.Errorf("upload with data should still exist before StagingTTL, got err=%v", err)
	}

	// Verify per-visitor counts reload accurately across Open(), and that CreateFor
	// lazily sweeps expired empty uploads without needing an external Sweep call.
	s2, err := Open(Config{RootDir: dir, MaxPerVisitor: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s2.CreateFor("alice", 10, ""); !errors.Is(err, ErrTooManyUploads) {
		t.Errorf("reopened store should enforce MaxPerVisitor for alice, got err=%v", err)
	}
	bobSess, err := s2.CreateFor("bob", 10, "")
	if err != nil {
		t.Fatalf("bob should not be blocked by alice, got err=%v", err)
	}
	// Backdate bob's empty upload past EmptyTTL; next CreateFor should lazily drop it and succeed.
	m, err := s2.readMeta(bobSess.ID)
	if err != nil {
		t.Fatal(err)
	}
	m.Created = time.Now().Add(-(defaultEmptyTTL + time.Minute)).Unix()
	if err := s2.writeMeta(m); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.CreateFor("bob", 10, ""); err != nil {
		t.Errorf("bob's expired empty upload should be lazily swept on CreateFor, got err=%v", err)
	}
	if _, err := s2.Stat(bobSess.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("expired empty upload should be deleted after lazy sweep, got err=%v", err)
	}
}

// Over HTTP, one visitor flooding POST / hits 429 Too Many Requests without blocking others.
func TestReviewHTTPPerVisitorCap(t *testing.T) {
	s, err := Open(Config{RootDir: t.TempDir(), MaxPerVisitor: 2})
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	post := func(addr string) int {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.RemoteAddr = addr
		r.Header.Set("Upload-Length", "10")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if c := post("192.0.2.1:1001"); c != http.StatusCreated {
		t.Fatalf("1st upload = %d, want 201", c)
	}
	if c := post("192.0.2.1:1002"); c != http.StatusCreated {
		t.Fatalf("2nd upload = %d, want 201", c)
	}
	if c := post("192.0.2.1:1003"); c != http.StatusTooManyRequests {
		t.Fatalf("3rd upload from same IP = %d, want 429", c)
	}
	if c := post("192.0.2.2:2001"); c != http.StatusCreated {
		t.Fatalf("upload from different IP = %d, want 201", c)
	}
}
