// Package blobstore implements Naiad Spring Shared Seam 2:
// resumable chunked disk-streaming uploads (64 KB constant buffer, tus-compatible
// POST/HEAD/PATCH/DELETE + /finish) backed by a 2-level SHA-256 sharded CAS store.
//
// Zero external dependencies; decoupled from page prefixes and wiki naming rules.
package blobstore

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrNotFound       = errors.New("blobstore: not found")
	ErrOffsetMismatch = errors.New("blobstore: upload offset mismatch")
	ErrTooLarge       = errors.New("blobstore: upload exceeds size limit")
	ErrQuotaExceeded  = errors.New("blobstore: staging disk quota exceeded")
	ErrTooManyUploads = errors.New("blobstore: too many open uploads for visitor")
	ErrIncomplete     = errors.New("blobstore: upload incomplete")
	ErrDisallowedMIME = errors.New("blobstore: disallowed media type")
	ErrInvalidHash    = errors.New("blobstore: invalid sha256 hash")
)

const copyBufSize = 64 * 1024

var bufPool = sync.Pool{
	New: func() any {
		b := make([]byte, copyBufSize)
		return &b
	},
}

// Config configures a Store instance.
type Config struct {
	RootDir         string
	MaxUploadBytes  int64
	MaxChunkBytes   int64
	MaxStagingBytes int64
	StagingTTL      time.Duration
	EmptyTTL        time.Duration              // lifetime for uploads with 0 bytes received (default 5m)
	MaxPerVisitor   int                        // max concurrent open uploads per visitor (default 16)
	Visitor         func(*http.Request) string // optional HTTP visitor identifier (defaults to remote IP)
	AllowedMIMEs    []string                   // optional prefix/exact allowlist (e.g. "image/", "video/webm")
}

const (
	maxPendingSessions    = 1024
	defaultMaxPerVisitor  = 16
	defaultEmptyTTL       = 5 * time.Minute
)

// Session tracks an in-flight resumable upload.
type Session struct {
	ID       string `json:"id"`
	Size     int64  `json:"size"`
	Offset   int64  `json:"offset"`
	Declared string `json:"declared_mime,omitempty"`
	Owner    string `json:"owner,omitempty"`
	Created  int64  `json:"created"`
	Updated  int64  `json:"updated,omitempty"`
}

func (s Session) lastActive() int64 {
	if s.Updated > s.Created {
		return s.Updated
	}
	return s.Created
}

// BlobMeta describes a committed content-addressed blob.
type BlobMeta struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	MIME   string `json:"mime"`
	Reused bool   `json:"reused"`
}

type lockEntry struct {
	mu   sync.Mutex
	refs int
}

// Store manages staging uploads and immutable SHA-256 sharded blobs.
type Store struct {
	cfg        Config
	stagingDir string
	blobsDir   string

	mu             sync.Mutex
	locks          map[string]*lockEntry
	owners         map[string]string    // session ID -> visitor key
	byOwner        map[string]int       // visitor key -> open session count
	lastOwnerSweep map[string]time.Time // visitor key -> last lazy sweep
	lastSweep      time.Time
	inFlight       int64
}

// Open initializes or opens a blobstore rooted at cfg.RootDir.
func Open(cfg Config) (*Store, error) {
	if cfg.RootDir == "" {
		return nil, errors.New("blobstore: RootDir required")
	}
	if cfg.MaxUploadBytes <= 0 {
		cfg.MaxUploadBytes = 512 << 20 // 512 MiB
	}
	if cfg.MaxChunkBytes <= 0 {
		cfg.MaxChunkBytes = 8 << 20 // 8 MiB
	}
	if cfg.MaxStagingBytes <= 0 {
		cfg.MaxStagingBytes = 2 << 30 // 2 GiB
	}
	if cfg.StagingTTL <= 0 {
		cfg.StagingTTL = 24 * time.Hour
	}
	if cfg.EmptyTTL <= 0 {
		cfg.EmptyTTL = defaultEmptyTTL
	}
	if cfg.EmptyTTL > cfg.StagingTTL {
		cfg.EmptyTTL = cfg.StagingTTL
	}
	if cfg.MaxPerVisitor <= 0 {
		cfg.MaxPerVisitor = defaultMaxPerVisitor
	}
	s := &Store{
		cfg:            cfg,
		stagingDir:     filepath.Join(cfg.RootDir, ".staging"),
		blobsDir:       filepath.Join(cfg.RootDir, "blobs"),
		locks:          make(map[string]*lockEntry),
		owners:         make(map[string]string),
		byOwner:        make(map[string]int),
		lastOwnerSweep: make(map[string]time.Time),
	}
	if err := os.MkdirAll(s.stagingDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.blobsDir, 0o755); err != nil {
		return nil, err
	}
	if entries, err := os.ReadDir(s.stagingDir); err == nil {
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			id := strings.TrimSuffix(e.Name(), ".json")
			if sess, err := s.readMeta(id); err == nil {
				s.trackSessionLocked(id, sess.Owner)
			}
		}
	}
	return s, nil
}

func (s *Store) trackSessionLocked(id, owner string) {
	if prev, ok := s.owners[id]; ok {
		if prev == owner {
			return
		}
		if s.byOwner[prev]--; s.byOwner[prev] <= 0 {
			delete(s.byOwner, prev)
			delete(s.lastOwnerSweep, prev)
		}
	}
	s.owners[id] = owner
	s.byOwner[owner]++
	delete(s.lastOwnerSweep, owner)
}

func (s *Store) untrackSession(id string) {
	s.mu.Lock()
	if owner, ok := s.owners[id]; ok {
		delete(s.owners, id)
		if s.byOwner[owner]--; s.byOwner[owner] <= 0 {
			delete(s.byOwner, owner)
			delete(s.lastOwnerSweep, owner)
		}
	}
	s.mu.Unlock()
}

func (s *Store) sweepOwner(owner string, now time.Time) {
	s.mu.Lock()
	var ids []string
	for id, o := range s.owners {
		if o == owner {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()
	cutoff := now.Add(-s.cfg.StagingTTL).Unix()
	emptyCutoff := now.Add(-s.cfg.EmptyTTL).Unix()
	for _, id := range ids {
		lk := s.acquireLock(id)
		sess, err := s.readMeta(id)
		if err != nil {
			s.untrackSession(id)
			s.releaseLock(id, lk)
			continue
		}
		limit := cutoff
		if sess.Offset == 0 {
			limit = emptyCutoff
		}
		if sess.lastActive() <= limit {
			_ = os.Remove(s.partPath(id))
			_ = os.Remove(s.metaPath(id))
			s.untrackSession(id)
		}
		s.releaseLock(id, lk)
	}
}

func (s *Store) visitorOf(r *http.Request) string {
	if s.cfg.Visitor != nil {
		return s.cfg.Visitor(r)
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

func (s *Store) acquireLock(id string) *lockEntry {
	s.mu.Lock()
	e, ok := s.locks[id]
	if !ok {
		e = &lockEntry{}
		s.locks[id] = e
	}
	e.refs++
	s.mu.Unlock()
	e.mu.Lock()
	return e
}

func (s *Store) releaseLock(id string, e *lockEntry) {
	e.mu.Unlock()
	s.mu.Lock()
	e.refs--
	if e.refs == 0 && s.locks[id] == e {
		delete(s.locks, id)
	}
	s.mu.Unlock()
}

func validHex(s string, wantLen int) bool {
	if len(s) != wantLen {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func (s *Store) metaPath(id string) string { return filepath.Join(s.stagingDir, id+".json") }
func (s *Store) partPath(id string) string { return filepath.Join(s.stagingDir, id+".part") }

func (s *Store) blobPath(hash string) (string, error) {
	if !validHex(hash, 64) {
		return "", ErrInvalidHash
	}
	return filepath.Join(s.blobsDir, hash[0:2], hash[2:4], hash), nil
}

// stagingUsage returns the actual bytes currently stored in .part files
// (including any orphaned .part files) and the count of active .json sessions.
func (s *Store) stagingUsage() (bytesOnDisk int64, sessions int) {
	entries, err := os.ReadDir(s.stagingDir)
	if err != nil {
		return 0, 0
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasSuffix(name, ".json") {
			sessions++
			continue
		}
		if strings.HasSuffix(name, ".part") {
			if fi, err := e.Info(); err == nil {
				bytesOnDisk += fi.Size()
			}
		}
	}
	return bytesOnDisk, sessions
}

func (s *Store) writeMeta(sess Session) error {
	b, err := json.Marshal(sess)
	if err != nil {
		return err
	}
	tmp := s.metaPath(sess.ID) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.metaPath(sess.ID))
}

func (s *Store) readMeta(id string) (Session, error) {
	if !validHex(id, 32) {
		return Session{}, ErrNotFound
	}
	b, err := os.ReadFile(s.metaPath(id))
	if err != nil {
		if os.IsNotExist(err) {
			return Session{}, ErrNotFound
		}
		return Session{}, err
	}
	var sess Session
	if err := json.Unmarshal(b, &sess); err != nil {
		return Session{}, err
	}
	return sess, nil
}

// Create opens a new resumable upload session for a file of declared byte size.
func (s *Store) Create(size int64, declaredMIME string) (Session, error) {
	return s.CreateFor("", size, declaredMIME)
}

// CreateFor opens a new resumable upload session attributed to owner (visitor key).
// Each visitor may hold at most Config.MaxPerVisitor concurrent open uploads, and
// expired empty/stale sessions are swept before rejecting a new upload.
func (s *Store) CreateFor(owner string, size int64, declaredMIME string) (Session, error) {
	if size < 0 || size > s.cfg.MaxUploadBytes {
		return Session{}, ErrTooLarge
	}
	s.mu.Lock()
	if s.byOwner[owner] >= s.cfg.MaxPerVisitor {
		now := time.Now()
		if now.Sub(s.lastOwnerSweep[owner]) >= time.Second {
			s.lastOwnerSweep[owner] = now
			s.mu.Unlock()
			s.sweepOwner(owner, now)
			s.mu.Lock()
		}
	}
	if s.byOwner[owner] >= s.cfg.MaxPerVisitor {
		s.mu.Unlock()
		return Session{}, ErrTooManyUploads
	}
	used, sessions := s.stagingUsage()
	if sessions >= maxPendingSessions || used+size > s.cfg.MaxStagingBytes {
		now := time.Now()
		if now.Sub(s.lastSweep) >= time.Second {
			s.lastSweep = now
			s.mu.Unlock()
			s.Sweep(now)
			s.mu.Lock()
			used, sessions = s.stagingUsage()
		}
	}
	if sessions >= maxPendingSessions || used+size > s.cfg.MaxStagingBytes {
		s.mu.Unlock()
		return Session{}, ErrQuotaExceeded
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		s.mu.Unlock()
		return Session{}, err
	}
	id := hex.EncodeToString(raw[:])
	sess := Session{
		ID:       id,
		Size:     size,
		Offset:   0,
		Declared: declaredMIME,
		Owner:    owner,
		Created:  time.Now().Unix(),
	}
	if err := os.WriteFile(s.partPath(id), nil, 0o600); err != nil {
		s.mu.Unlock()
		return Session{}, err
	}
	if err := s.writeMeta(sess); err != nil {
		_ = os.Remove(s.partPath(id))
		s.mu.Unlock()
		return Session{}, err
	}
	s.trackSessionLocked(id, owner)
	s.mu.Unlock()
	return sess, nil
}

// Stat returns the current offset and metadata for an active upload session.
func (s *Store) Stat(id string) (Session, error) {
	return s.readMeta(id)
}

// WriteChunk streams a chunk from r to disk at expectedOffset using a 64 KB buffer.
// Returns the new upload offset.
func (s *Store) WriteChunk(id string, expectedOffset int64, r io.Reader) (int64, error) {
	if !validHex(id, 32) {
		return 0, ErrNotFound
	}
	lk := s.acquireLock(id)
	defer s.releaseLock(id, lk)

	sess, err := s.readMeta(id)
	if err != nil {
		return 0, err
	}
	if expectedOffset != sess.Offset {
		return sess.Offset, ErrOffsetMismatch
	}
	remain := sess.Size - sess.Offset
	maxRead := min(remain, s.cfg.MaxChunkBytes)

	s.mu.Lock()
	used, _ := s.stagingUsage()
	avail := s.cfg.MaxStagingBytes - used - s.inFlight
	if remain > 0 && avail <= 0 {
		s.mu.Unlock()
		return sess.Offset, ErrQuotaExceeded
	}
	readLimit := min(maxRead, avail)
	s.inFlight += readLimit
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.inFlight -= readLimit
		s.mu.Unlock()
	}()

	f, err := os.OpenFile(s.partPath(id), os.O_WRONLY, 0o600)
	if err != nil {
		return sess.Offset, err
	}
	defer f.Close()
	if _, err := f.Seek(sess.Offset, io.SeekStart); err != nil {
		return sess.Offset, err
	}

	bp := bufPool.Get().(*[]byte)
	defer bufPool.Put(bp)

	// Read up to readLimit+1 to detect oversized chunks or quota overrun without buffering in RAM.
	lr := io.LimitReader(r, readLimit+1)
	n, err := io.CopyBuffer(f, lr, *bp)
	if err != nil {
		// Truncate back to last clean offset so client can safely retry from sess.Offset.
		_ = f.Truncate(sess.Offset)
		return sess.Offset, err
	}
	if n > maxRead {
		_ = f.Truncate(sess.Offset)
		return sess.Offset, ErrTooLarge
	}
	if n > avail {
		_ = f.Truncate(sess.Offset)
		return sess.Offset, ErrQuotaExceeded
	}
	if err := f.Sync(); err != nil {
		return sess.Offset, err
	}
	sess.Offset += n
	sess.Updated = time.Now().Unix()
	if err := s.writeMeta(sess); err != nil {
		return sess.Offset - n, err
	}
	return sess.Offset, nil
}

func sniffMIME(head []byte) string {
	if len(head) >= 4 && bytes.Equal(head[:4], []byte{0x1A, 0x45, 0xDF, 0xA3}) {
		return "video/webm"
	}
	if len(head) >= 12 && bytes.Equal(head[4:8], []byte("ftyp")) {
		return "video/mp4"
	}
	return http.DetectContentType(head)
}

func (s *Store) mimeAllowed(mime string) bool {
	if len(s.cfg.AllowedMIMEs) == 0 {
		return true
	}
	for _, pat := range s.cfg.AllowedMIMEs {
		if strings.HasSuffix(pat, "/") {
			if strings.HasPrefix(mime, pat) {
				return true
			}
		} else if mime == pat {
			return true
		}
	}
	return false
}

// BlobPath returns the on-disk path of a committed blob for the given 64-hex SHA-256 hash.
func (s *Store) BlobPath(hash string) (string, error) {
	return s.blobPath(hash)
}

// Finish verifies completeness, computes SHA-256 while streaming from disk,
// sniffs magic bytes, and atomically commits the blob to the 2-level CAS store.
func (s *Store) Finish(id string) (BlobMeta, error) {
	return s.FinishValidate(id, nil)
}

// FinishValidate behaves like Finish, running an optional validator against the
// staged file (sought to offset 0) before committing it into CAS. If validate
// returns a non-empty MIME, it overrides the default sniffed MIME; if validate
// returns an error, the staging files are removed and nothing enters CAS.
func (s *Store) FinishValidate(id string, validate func(f *os.File) (mime string, err error)) (BlobMeta, error) {
	if !validHex(id, 32) {
		return BlobMeta{}, ErrNotFound
	}
	lk := s.acquireLock(id)
	defer s.releaseLock(id, lk)

	sess, err := s.readMeta(id)
	if err != nil {
		return BlobMeta{}, err
	}
	if sess.Offset != sess.Size {
		return BlobMeta{}, ErrIncomplete
	}

	part := s.partPath(id)
	f, err := os.Open(part)
	if err != nil {
		return BlobMeta{}, err
	}
	h := sha256.New()
	var head [512]byte
	headN, _ := io.ReadFull(f, head[:])
	h.Write(head[:headN])
	bp := bufPool.Get().(*[]byte)
	_, copyErr := io.CopyBuffer(h, f, *bp)
	bufPool.Put(bp)
	if copyErr != nil {
		f.Close()
		return BlobMeta{}, copyErr
	}

	mime := sniffMIME(head[:headN])
	if validate != nil {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			f.Close()
			return BlobMeta{}, err
		}
		customMIME, verr := validate(f)
		f.Close()
		if verr != nil {
			_ = os.Remove(part)
			_ = os.Remove(s.metaPath(id))
			s.untrackSession(id)
			return BlobMeta{}, verr
		}
		if customMIME != "" {
			mime = customMIME
		}
	} else {
		f.Close()
	}
	if !s.mimeAllowed(mime) {
		_ = os.Remove(part)
		_ = os.Remove(s.metaPath(id))
		s.untrackSession(id)
		return BlobMeta{}, ErrDisallowedMIME
	}

	sum := hex.EncodeToString(h.Sum(nil))
	dst, err := s.blobPath(sum)
	if err != nil {
		return BlobMeta{}, err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return BlobMeta{}, err
	}

	reused := false
	if _, err := os.Stat(dst); err == nil {
		reused = true
		_ = os.Remove(part)
	} else {
		if err := os.Rename(part, dst); err != nil {
			return BlobMeta{}, err
		}
	}
	_ = os.Remove(s.metaPath(id))
	s.untrackSession(id)
	return BlobMeta{SHA256: sum, Size: sess.Size, MIME: mime, Reused: reused}, nil
}

// Abort cancels an in-flight upload and deletes its staging files.
func (s *Store) Abort(id string) error {
	if !validHex(id, 32) {
		return ErrNotFound
	}
	lk := s.acquireLock(id)
	defer s.releaseLock(id, lk)
	if _, err := s.readMeta(id); err != nil {
		return err
	}
	_ = os.Remove(s.partPath(id))
	_ = os.Remove(s.metaPath(id))
	s.untrackSession(id)
	return nil
}

// OpenBlob opens a committed blob for reading / zero-copy Range serving.
func (s *Store) OpenBlob(hash string) (*os.File, os.FileInfo, error) {
	p, err := s.blobPath(hash)
	if err != nil {
		return nil, nil, err
	}
	f, err := os.Open(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, fi, nil
}

// DeleteBlob permanently removes a blob from disk (for redaction / zero-ref GC).
func (s *Store) DeleteBlob(hash string) error {
	p, err := s.blobPath(hash)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// ServeBlob serves a blob with HTTP Range support and safe headers.
func (s *Store) ServeBlob(w http.ResponseWriter, r *http.Request, hash, mime string, immutable bool) error {
	f, fi, err := s.OpenBlob(hash)
	if err != nil {
		return err
	}
	defer f.Close()
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if mime != "" {
		w.Header().Set("Content-Type", mime)
	}
	if immutable {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "private, no-store")
	}
	http.ServeContent(w, r, hash, fi.ModTime(), f)
	return nil
}

// Sweep removes empty staging uploads inactive for longer than EmptyTTL,
// active uploads inactive for longer than StagingTTL, and orphaned .part/.tmp files.
func (s *Store) Sweep(now time.Time) (removed int, freedBytes int64) {
	entries, err := os.ReadDir(s.stagingDir)
	if err != nil {
		return 0, 0
	}
	cutoffTime := now.Add(-s.cfg.StagingTTL)
	cutoff := cutoffTime.Unix()
	emptyCutoff := now.Add(-s.cfg.EmptyTTL).Unix()
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		id := strings.TrimSuffix(name, ".json")
		if !validHex(id, 32) {
			continue
		}
		lk := s.acquireLock(id)
		sess, err := s.readMeta(id)
		if err != nil {
			s.releaseLock(id, lk)
			continue
		}
		limit := cutoff
		if sess.Offset == 0 {
			limit = emptyCutoff
		}
		if sess.lastActive() > limit {
			s.releaseLock(id, lk)
			continue
		}
		if fi, err := os.Stat(s.partPath(id)); err == nil {
			freedBytes += fi.Size()
		}
		_ = os.Remove(s.partPath(id))
		_ = os.Remove(s.metaPath(id))
		s.untrackSession(id)
		s.releaseLock(id, lk)
		removed++
	}
	// Clean up orphaned .part files (missing .json) and stale .tmp files older than StagingTTL.
	for _, e := range entries {
		name := e.Name()
		switch {
		case strings.HasSuffix(name, ".part"):
			id := strings.TrimSuffix(name, ".part")
			p := filepath.Join(s.stagingDir, name)
			var lk *lockEntry
			if validHex(id, 32) {
				lk = s.acquireLock(id)
			}
			_, metaErr := os.Stat(s.metaPath(id))
			if os.IsNotExist(metaErr) {
				if fi, err := os.Stat(p); err == nil && !fi.ModTime().After(cutoffTime) {
					if os.Remove(p) == nil {
						freedBytes += fi.Size()
						removed++
					}
				}
			}
			if lk != nil {
				s.releaseLock(id, lk)
			}
		case strings.HasSuffix(name, ".tmp"):
			p := filepath.Join(s.stagingDir, name)
			if fi, err := os.Stat(p); err == nil && !fi.ModTime().After(cutoffTime) {
				if os.Remove(p) == nil {
					freedBytes += fi.Size()
					removed++
				}
			}
		}
	}
	return removed, freedBytes
}

// Handler returns a minimal tus-compatible HTTP handler:
//   - POST /             -> create upload (Upload-Length header or JSON {size, mime})
//   - HEAD /{id}         -> return Upload-Offset & Upload-Length
//   - PATCH /{id}        -> append chunk at Upload-Offset
//   - POST /{id}/finish  -> finalize & commit to CAS
//   - DELETE /{id}       -> abort staging upload
func (s *Store) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.Trim(r.URL.Path, "/")
		switch {
		case r.Method == http.MethodPost && path == "":
			var size int64
			var mime string
			if v := r.Header.Get("Upload-Length"); v != "" {
				n, err := strconv.ParseInt(v, 10, 64)
				if err != nil {
					http.Error(w, "invalid Upload-Length", http.StatusBadRequest)
					return
				}
				size = n
				mime = r.Header.Get("Upload-Mime")
			} else {
				var req struct {
					Size int64  `json:"size"`
					MIME string `json:"mime"`
				}
				if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
					http.Error(w, "invalid request body", http.StatusBadRequest)
					return
				}
				size, mime = req.Size, req.MIME
			}
			sess, err := s.CreateFor(s.visitorOf(r), size, mime)
			if err != nil {
				status := http.StatusInternalServerError
				switch {
				case errors.Is(err, ErrTooLarge):
					status = http.StatusRequestEntityTooLarge
				case errors.Is(err, ErrTooManyUploads):
					status = http.StatusTooManyRequests
				case errors.Is(err, ErrQuotaExceeded):
					status = http.StatusInsufficientStorage
				}
				http.Error(w, err.Error(), status)
				return
			}
			w.Header().Set("Location", "/"+sess.ID)
			w.Header().Set("Upload-Offset", "0")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(sess)

		case r.Method == http.MethodHead && path != "" && !strings.Contains(path, "/"):
			sess, err := s.Stat(path)
			if err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			w.Header().Set("Upload-Offset", strconv.FormatInt(sess.Offset, 10))
			w.Header().Set("Upload-Length", strconv.FormatInt(sess.Size, 10))
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)

		case r.Method == http.MethodPatch && path != "" && !strings.Contains(path, "/"):
			off, err := strconv.ParseInt(r.Header.Get("Upload-Offset"), 10, 64)
			if err != nil {
				http.Error(w, "missing/invalid Upload-Offset", http.StatusBadRequest)
				return
			}
			newOff, err := s.WriteChunk(path, off, r.Body)
			if err != nil {
				switch {
				case errors.Is(err, ErrNotFound):
					http.Error(w, err.Error(), http.StatusNotFound)
				case errors.Is(err, ErrOffsetMismatch):
					w.Header().Set("Upload-Offset", strconv.FormatInt(newOff, 10))
					http.Error(w, err.Error(), http.StatusConflict)
				case errors.Is(err, ErrTooLarge):
					http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
				case errors.Is(err, ErrQuotaExceeded):
					http.Error(w, err.Error(), http.StatusInsufficientStorage)
				default:
					http.Error(w, err.Error(), http.StatusInternalServerError)
				}
				return
			}
			w.Header().Set("Upload-Offset", strconv.FormatInt(newOff, 10))
			w.WriteHeader(http.StatusNoContent)

		case r.Method == http.MethodPost && strings.HasSuffix(path, "/finish"):
			id := strings.TrimSuffix(path, "/finish")
			meta, err := s.Finish(id)
			if err != nil {
				status := http.StatusInternalServerError
				switch {
				case errors.Is(err, ErrNotFound):
					status = http.StatusNotFound
				case errors.Is(err, ErrIncomplete):
					status = http.StatusConflict
				case errors.Is(err, ErrDisallowedMIME):
					status = http.StatusUnsupportedMediaType
				}
				http.Error(w, err.Error(), status)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(meta)

		case r.Method == http.MethodDelete && path != "" && !strings.Contains(path, "/"):
			if err := s.Abort(path); err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusNoContent)

		default:
			http.Error(w, fmt.Sprintf("unsupported %s %s", r.Method, r.URL.Path), http.StatusMethodNotAllowed)
		}
	})
}
