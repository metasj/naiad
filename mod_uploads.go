//go:build !no_uploads

package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"naiad/blobstore"
)

// ---- Large files, sent in pieces
//
// Provides resumable, constant-RAM (64 KB buffer) chunked uploads backed by the
// 2-level SHA-256 sharded CAS store in package blobstore. Media modules (images,
// video, audio, etc.) plug format validators in via registerUploadValidator and
// resolve committed blobs via blobDiskPath without duplicating upload protocol
// or disk-streaming logic.

const (
	// Default max single chunked upload: 40 MB (revisit after first testing;
	// intentionally below the 50 MB/day new-account quota to avoid confusion).
	defaultUploadMaxMB      = 40
	defaultUploadDailyMB    = 250
	defaultUploadMinFreePct = 10

	defaultUploadMaxBytes      = defaultUploadMaxMB << 20
	defaultUploadDailyBytes    = defaultUploadDailyMB << 20
	defaultUploadNewDailyBytes = 50 << 20 // 50 MB / 24h for new accounts (under mod_join)
	uploadMinFreeFloor         = 1 << 30  // always keep at least 1 GB free for SQLite WAL & backups
	uploadChunkMax             = 8 << 20  // 8 MiB per PATCH chunk (well inside pace() 1 min window)
	uploadChunkDefault         = 4 << 20  // 4 MiB suggested client chunk size
	uploadMinStagingBytes      = 1 << 30  // for all unfinished uploads: more than one account can hold in a day
	uploadPerUserMax           = 8        // max concurrent in-flight upload sessions per user
	uploadTTL                  = 24 * time.Hour
	uploadEmptyTTL             = 5 * time.Minute
)

var (
	// Limits from the command line, in MB and percent. 0 lifts one.
	cliUploadMax     = defaultUploadMaxMB
	cliUploadDaily   = defaultUploadDailyMB
	cliUploadMinFree = defaultUploadMinFreePct

	diskSpace = statDiskSpace // tests replace it
)

func (s *Server) effectiveUploadMax() int64 {
	if s.uploadMax < 0 {
		return -1
	}
	if s.uploadMax > 0 {
		return s.uploadMax
	}
	if cliUploadMax <= 0 {
		return -1
	}
	return int64(cliUploadMax) << 20
}

func (s *Server) effectiveDailyQuota(u *User) int64 {
	if u == nil || u.Moderator || s.uploadDaily < 0 {
		return 0
	}
	daily := s.uploadDaily
	if daily == 0 {
		if cliUploadDaily <= 0 {
			return 0
		}
		daily = int64(cliUploadDaily) << 20
	}
	if freshAccount != nil && freshAccount(s.r, u.Name) && defaultUploadNewDailyBytes < daily {
		return defaultUploadNewDailyBytes
	}
	return daily
}

func (s *Server) effectiveMinFreePct() int {
	if s.uploadMinFree < 0 {
		return 0
	}
	if s.uploadMinFree > 0 {
		return s.uploadMinFree
	}
	return max(cliUploadMinFree, 0)
}

const uploadSchema = `
create table if not exists blob_files(
  file    text primary key,
  fold    text not null,
  sha256  text not null,
  mime    text not null,
  size    integer not null,
  meta    text not null default '',
  author  text not null default '',
  created integer not null default 0
);
create index if not exists blob_files_fold on blob_files(fold);
create index if not exists blob_files_sha on blob_files(sha256);

create table if not exists upload_sessions(
  id       text primary key,
  author   text not null,
  filename text not null,
  caption  text not null default '',
  source   text not null default '',
  size     integer not null default 0,
  created  integer not null
);
create index if not exists upload_sessions_author on upload_sessions(author);
`

func startUploads(st *Store) error {
	// Bring wiki files from before the daily limits up to date (duplicate column errors are expected and ignored).
	for _, q := range []string{
		`alter table blob_files add column author text not null default ''`,
		`alter table blob_files add column created integer not null default 0`,
		`alter table upload_sessions add column size integer not null default 0`,
	} {
		if _, err := st.w.Exec(q); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			return err
		}
	}
	_, err := st.w.Exec(`create index if not exists blob_files_author_time on blob_files(author, created)`)
	return err
}

// uploadCheck describes a validated staged upload accepted by a media module.
type uploadCheck struct {
	Ext     string // canonical extension including leading dot, e.g. ".jpg", ".webm"
	MIME    string // canonical MIME type, e.g. "image/jpeg", "video/webm"
	Tag     string // default file page tag, e.g. "image", "video"
	Details string // extra markdown lines appended to the generated file page
	Meta    string // optional JSON metadata saved in blob_files.meta
	Warning string // optional non-fatal warning returned to the uploader
	// CustomPage optionally builds the complete wiki page markdown for title.
	CustomPage func(title, sha256 string, size int64, caption, source string) string
}

// uploadValidator inspects a staged file (already sought to offset 0).
// Return (check, true, nil) to accept, (zero, false, nil) to pass to the next
// validator, or (zero, true, err) to reject (use errUploadTooLarge for 413,
// Refused("...") for 415 user-facing rejections, or another error for 500).
type uploadValidator func(f *os.File, filename string, size int64) (uploadCheck, bool, error)

var (
	errUploadTooLarge    = errors.New("upload exceeds format limits")
	errUploadUnsupported = errors.New("Unsupported file type.")
	uploadValidators     []uploadValidator
)

func registerUploadValidator(v uploadValidator) {
	uploadValidators = append(uploadValidators, v)
}

func init() {
	sendStored = (*Server).serveBlobFile
	register(Module{
		Name:   "uploads",
		Schema: uploadSchema,
		Sends:  map[string]Sent{"/s/uploads": File, "/s/uploads/": Piece},
		Flags: func(f *flag.FlagSet) {
			f.IntVar(&cliUploadMax, "upload-max", cliUploadMax, "largest chunked upload in MB (0 disables)")
			f.IntVar(&cliUploadDaily, "upload-daily", cliUploadDaily, "daily upload limit per account in MB (0 disables)")
			f.IntVar(&cliUploadMinFree, "upload-min-free", cliUploadMinFree, "keep at least this percent of the disk free on uploads (0 disables)")
		},
		Start: startUploads,
		Usage: "  gc-files [-dry-run] [-age 24h]  sweep unreferenced blobs and orphan crop cache directories\n",
		Commands: map[string]func(s *Server, args []string) error{
			"gc-files": (*Server).cmdGCFiles,
		},
		Routes: func(s *Server, m *http.ServeMux) {
			m.HandleFunc("POST /s/uploads", s.uploadCreate)
			m.HandleFunc("HEAD /s/uploads/{id}", s.uploadStat)
			m.HandleFunc("PATCH /s/uploads/{id}", s.uploadPatch)
			m.HandleFunc("POST /s/uploads/{id}/finish", s.uploadFinish)
			m.HandleFunc("DELETE /s/uploads/{id}", s.uploadAbort)
		},
	})
}

type blobHub struct {
	store     *blobstore.Store
	commitMu  sync.Mutex // serializes filename dedup/insert into blob_files
	sweepMu   sync.Mutex
	lastSweep time.Time
}

type blobHubKey struct {
	dir      string
	maxBytes int64
}

var blobHubs sync.Map // blobHubKey -> *blobHub

func (s *Server) blobHub() (*blobHub, error) {
	if s.files == "" {
		return nil, errors.New("This wiki has no folder for files.")
	}
	maxBytes := s.effectiveUploadMax()
	if maxBytes < 0 {
		maxBytes = defaultUploadMaxBytes
	}
	key := blobHubKey{dir: filepath.Clean(s.files), maxBytes: maxBytes}
	if v, ok := blobHubs.Load(key); ok {
		return v.(*blobHub), nil
	}
	stagingMax := max(4*maxBytes, int64(uploadMinStagingBytes))
	// RootDir is s.files directly so committed files live in files/blobs/ (backed up
	// by Borg) while unfinished uploads live in files/.staging/ (excluded by files/.*).
	bs, err := blobstore.Open(blobstore.Config{
		RootDir:         key.dir,
		MaxUploadBytes:  maxBytes,
		MaxChunkBytes:   uploadChunkMax,
		MaxStagingBytes: stagingMax,
		StagingTTL:      uploadTTL,
		EmptyTTL:        uploadEmptyTTL,
		MaxPerVisitor:   uploadPerUserMax,
	})
	if err != nil {
		return nil, err
	}
	h := &blobHub{store: bs}
	actual, _ := blobHubs.LoadOrStore(key, h)
	return actual.(*blobHub), nil
}

func (s *Server) checkDiskSpace(needBytes int64) error {
	pct := s.effectiveMinFreePct()
	if pct <= 0 || s.files == "" {
		return nil
	}
	avail, total, err := diskSpace(s.files)
	if err != nil || total == 0 {
		return nil
	}
	pctReserve := (total / 100) * uint64(pct)
	floor := uint64(uploadMinFreeFloor)
	if floor > total/2 {
		floor = total / 2
	}
	reserve := max(pctReserve, floor)
	var need uint64
	if needBytes > 0 {
		need = uint64(needBytes)
	}
	if avail < reserve || avail-reserve < need {
		return fmt.Errorf("Not enough free disk space on the server (keeping at least %d%% free). Please try again later.", pct)
	}
	return nil
}

func (s *Server) checkDailyQuota(u *User, needBytes int64, excludeSessionID string) error {
	limit := s.effectiveDailyQuota(u)
	if limit <= 0 {
		return nil
	}
	since := time.Now().Add(-24 * time.Hour).Unix()
	var committed, inFlight int64
	_ = s.r.QueryRow(`select coalesce(sum(size),0) from blob_files where author=? and created>=?`, u.Name, since).Scan(&committed)
	if excludeSessionID != "" {
		_ = s.r.QueryRow(`select coalesce(sum(size),0) from upload_sessions where author=? and created>=? and id<>?`, u.Name, since, excludeSessionID).Scan(&inFlight)
	} else {
		_ = s.r.QueryRow(`select coalesce(sum(size),0) from upload_sessions where author=? and created>=?`, u.Name, since).Scan(&inFlight)
	}
	used := committed + inFlight
	if used+needBytes > limit {
		rem := max(int64(0), limit-used)
		return fmt.Errorf("Daily upload limit reached (%s per 24 hours; %s remaining). Please try again later.", formatBytes(limit), formatBytes(rem))
	}
	return nil
}

func (s *Server) maybeSweepUploads(h *blobHub) {
	h.sweepMu.Lock()
	if time.Since(h.lastSweep) < 10*time.Minute {
		h.sweepMu.Unlock()
		return
	}
	h.lastSweep = time.Now()
	h.sweepMu.Unlock()
	now := time.Now()
	h.store.Sweep(now)
	// Prune SQLite session rows whose backing staging record no longer exists.
	rows, err := s.r.Query(`select id from upload_sessions where created < ?`, now.Add(-uploadEmptyTTL).Unix())
	if err != nil {
		return
	}
	var stale []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			if _, err := h.store.Stat(id); errors.Is(err, blobstore.ErrNotFound) {
				stale = append(stale, id)
			}
		}
	}
	rows.Close()
	for _, id := range stale {
		_, _ = s.w.Exec(`delete from upload_sessions where id=?`, id)
	}
}

// ---- Shared media helpers (reused by uploads, mod_images, mod_images_crop, mod_video)

// fileAccess checks whether the caller may read a file or derivative associated with title.
// Deleted pages are hidden from non-moderators (ok=false) and served with no-store to moderators.
func (s *Server) fileAccess(r *http.Request, title, normalCache string) (ok bool, cache string) {
	cache = normalCache
	if p, err := s.find(title); err == nil && p.Deleted {
		if u := s.user(r); u == nil || !u.Moderator {
			return false, ""
		}
		cache = "no-store"
	}
	return true, cache
}

// parseEmbedOptions parses pipe-separated media embed options following FORMAT.md:
// positional width is read only from the first non-named token after skipping
// left/right/thumb (and any caller-specified bare flag words such as loop/muted),
// so numbers inside a caption never become a width.
func parseEmbedOptions(label string, maxPx int, flagWords ...string) (px int, side string, named [][2]string, flags map[string]bool) {
	sawPos := false
	for raw := range strings.SplitSeq(label, "|") {
		o := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(raw), `\`))
		if o == "" {
			continue
		}
		if k, v, ok := strings.Cut(o, "="); ok {
			named = append(named, [2]string{strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)})
			continue
		}
		low := strings.ToLower(o)
		switch low {
		case "left", "right":
			side = low
			continue
		case "thumb":
			continue
		}
		isFlag := false
		for _, fw := range flagWords {
			if low == fw {
				if flags == nil {
					flags = map[string]bool{}
				}
				flags[low] = true
				isFlag = true
				break
			}
		}
		if isFlag {
			continue
		}
		if !sawPos {
			sawPos = true
			if v, err := strconv.Atoi(strings.TrimSuffix(low, "px")); err == nil && v > 0 {
				px = min(v, maxPx)
			}
		}
	}
	return px, side, named, flags
}

// parseCropRect parses "x,y,w,h" pixel crop coordinates (for images and video).
func parseCropRect(val string) ([4]int, bool) {
	nums := strings.Split(val, ",")
	if len(nums) != 4 {
		return [4]int{}, false
	}
	var c [4]int
	for i := range 4 {
		n, err := strconv.Atoi(strings.TrimSpace(nums[i]))
		if err != nil || n < 0 {
			return [4]int{}, false
		}
		c[i] = n
	}
	if c[2] <= 0 || c[3] <= 0 {
		return [4]int{}, false
	}
	return c, true
}

// cleanUploadStem turns a client filename into a safe wiki page stem (without extension).
func cleanUploadStem(raw, fallback string) string {
	base := raw
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	if dot := strings.LastIndexByte(base, '.'); dot > 0 {
		base = base[:dot]
	}
	name := cleanTitle(strings.Map(func(c rune) rune {
		if strings.ContainsRune(`/\[]|#<>:`, c) || c < ' ' {
			return ' '
		}
		return c
	}, base))
	name = strings.TrimLeft(name, ". ")
	for len(name) > 120 {
		r := []rune(name)
		name = strings.TrimSpace(string(r[:len(r)-1]))
	}
	if name == "" {
		return fallback
	}
	return name
}

func cleanSingleLine(v string) string {
	return strings.Join(strings.Fields(strings.ToValidUTF8(v, "")), " ")
}

func formatBytes(n int64) string {
	switch {
	case n < 1<<20:
		return fmt.Sprintf("%d KB", (n+1023)/1024)
	case n < 1<<30:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	default:
		return fmt.Sprintf("%.2f GB", float64(n)/(1<<30))
	}
}

func filePageMarkdown(title, sha256Hex, tag, caption, source, details string, size int64) string {
	if tag == "" {
		tag = "file"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "---\ntype: file\nfile: %q\n", strings.ReplaceAll(title, `"`, "'"))
	if sha256Hex != "" {
		fmt.Fprintf(&sb, "sha256: %q\n", sha256Hex)
	}
	fmt.Fprintf(&sb, "tags: [%s]\n---\n\n# %s\n\n![[%s]]\n\n", tag, title, title)
	if caption != "" {
		fmt.Fprintf(&sb, "- **Caption:** %s\n", caption)
	}
	if source != "" {
		fmt.Fprintf(&sb, "- **Source:** %s\n", source)
	}
	if details != "" {
		sb.WriteString(details)
	} else {
		fmt.Fprintf(&sb, "- **Size:** %s\n", formatBytes(size))
	}
	return sb.String()
}

// blobRecord describes a file stored in CAS via the uploads seam.
type blobRecord struct {
	File   string
	SHA256 string
	MIME   string
	Size   int64
	Meta   string
}

func (s *Server) findBlob(name string) (blobRecord, bool) {
	if s.r == nil || name == "" || strings.ContainsAny(name, `/\`) || strings.HasPrefix(name, ".") {
		return blobRecord{}, false
	}
	var rec blobRecord
	err := s.r.QueryRow(
		`select file, sha256, mime, size, meta from blob_files where fold=? or fold=? limit 1`,
		fold(name), fold(cleanTitle(name)),
	).Scan(&rec.File, &rec.SHA256, &rec.MIME, &rec.Size, &rec.Meta)
	if err != nil {
		return blobRecord{}, false
	}
	return rec, true
}

func (s *Server) blobDiskPath(name string) (diskPath string, rec blobRecord, ok bool) {
	rec, ok = s.findBlob(name)
	if !ok {
		return "", blobRecord{}, false
	}
	h, err := s.blobHub()
	if err != nil {
		return "", blobRecord{}, false
	}
	p, err := h.store.BlobPath(rec.SHA256)
	if err != nil {
		return "", blobRecord{}, false
	}
	if _, err := os.Stat(p); err != nil {
		return "", blobRecord{}, false
	}
	return p, rec, true
}

// serveBlobFile streams a CAS-backed file with Range support and deleted-page access control.
func (s *Server) serveBlobFile(w http.ResponseWriter, r *http.Request, name string) bool {
	rec, ok := s.findBlob(name)
	if !ok {
		return false
	}
	h, err := s.blobHub()
	if err != nil {
		return false
	}
	f, fi, err := h.store.OpenBlob(rec.SHA256)
	if err != nil {
		return false
	}
	defer f.Close()
	allowed, cache := s.fileAccess(r, rec.File, "max-age=86400")
	if !allowed {
		http.NotFound(w, r)
		return true
	}
	if rec.MIME != "" {
		w.Header().Set("Content-Type", rec.MIME)
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", cache)
	http.ServeContent(w, r, rec.File, fi.ModTime(), f)
	return true
}

func (s *Server) uploadCreate(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == nil {
		http.Error(w, "Sign in first.", http.StatusUnauthorized)
		return
	}
	maxBytes := s.effectiveUploadMax()
	if maxBytes < 0 {
		http.Error(w, "Chunked uploads are disabled on this wiki.", http.StatusForbidden)
		return
	}
	h, err := s.blobHub()
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotImplemented)
		return
	}
	s.maybeSweepUploads(h)

	var req struct {
		Size     int64  `json:"size"`
		Filename string `json:"filename"`
		MIME     string `json:"mime"`
		Caption  string `json:"caption"`
		Source   string `json:"source"`
	}
	if v := r.Header.Get("Upload-Length"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			http.Error(w, "Invalid Upload-Length.", http.StatusBadRequest)
			return
		}
		req.Size = n
		req.Filename = r.Header.Get("Upload-Filename")
		req.MIME = r.Header.Get("Upload-Mime")
		req.Caption = r.Header.Get("Upload-Caption")
		req.Source = r.Header.Get("Upload-Source")
	} else {
		if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil || req.Size <= 0 {
			http.Error(w, "Invalid upload request.", http.StatusBadRequest)
			return
		}
	}

	if req.Size > maxBytes {
		http.Error(w, fmt.Sprintf("The file is larger than %s.", formatBytes(maxBytes)), http.StatusRequestEntityTooLarge)
		return
	}
	if err := s.checkDiskSpace(req.Size); err != nil {
		http.Error(w, err.Error(), http.StatusInsufficientStorage)
		return
	}
	if err := s.checkDailyQuota(u, req.Size, ""); err != nil {
		// Prune any expired staging sessions for this account before rejecting.
		h.store.Sweep(time.Now())
		if rows, qerr := s.r.Query(`select id from upload_sessions where author=?`, u.Name); qerr == nil {
			var stale []string
			for rows.Next() {
				var sid string
				if rows.Scan(&sid) == nil {
					if _, serr := h.store.Stat(sid); errors.Is(serr, blobstore.ErrNotFound) {
						stale = append(stale, sid)
					}
				}
			}
			rows.Close()
			for _, sid := range stale {
				_, _ = s.w.Exec(`delete from upload_sessions where id=?`, sid)
			}
		}
		if err = s.checkDailyQuota(u, req.Size, ""); err != nil {
			http.Error(w, err.Error(), http.StatusTooManyRequests)
			return
		}
	}

	if len(uploadValidators) == 0 { // no module here takes files
		http.Error(w, "This wiki takes no files.", http.StatusForbidden)
		return
	}

	// Per-visitor cap and lazy sweep of expired 0-byte/stale uploads live in blobstore (74bd49c).
	sess, err := h.store.CreateFor(u.Name, req.Size, req.MIME)
	if err != nil {
		switch {
		case errors.Is(err, blobstore.ErrTooLarge):
			http.Error(w, fmt.Sprintf("The file is larger than %s.", formatBytes(maxBytes)), http.StatusRequestEntityTooLarge)
		case errors.Is(err, blobstore.ErrTooManyUploads):
			http.Error(w, "Too many uploads in progress. Finish or cancel an existing upload first.", http.StatusTooManyRequests)
		case errors.Is(err, blobstore.ErrQuotaExceeded):
			http.Error(w, "Upload staging quota exceeded. Try again later.", http.StatusInsufficientStorage)
		default:
			fail(w, err)
		}
		return
	}
	if _, err := s.w.Exec(
		`insert into upload_sessions(id, author, filename, caption, source, size, created) values(?,?,?,?,?,?,?)`,
		sess.ID, u.Name, strings.TrimSpace(req.Filename), strings.TrimSpace(req.Caption), strings.TrimSpace(req.Source), sess.Size, sess.Created,
	); err != nil {
		_ = h.store.Abort(sess.ID)
		fail(w, err)
		return
	}
	w.Header().Set("Location", "/s/uploads/"+sess.ID)
	w.Header().Set("Upload-Offset", "0")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id":        sess.ID,
		"size":      sess.Size,
		"offset":    sess.Offset,
		"chunkSize": uploadChunkDefault,
	})
}

type uploadSessionRow struct {
	author, filename, caption, source string
}

func (s *Server) ownUpload(w http.ResponseWriter, r *http.Request) (id string, u *User, row uploadSessionRow, h *blobHub, ok bool) {
	u = s.user(r)
	if u == nil {
		http.Error(w, "Sign in first.", http.StatusUnauthorized)
		return "", nil, uploadSessionRow{}, nil, false
	}
	h, err := s.blobHub()
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotImplemented)
		return "", nil, uploadSessionRow{}, nil, false
	}
	id = r.PathValue("id")
	err = s.r.QueryRow(`select author, filename, caption, source from upload_sessions where id=?`, id).
		Scan(&row.author, &row.filename, &row.caption, &row.source)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return "", nil, uploadSessionRow{}, nil, false
	}
	if err != nil {
		fail(w, err)
		return "", nil, uploadSessionRow{}, nil, false
	}
	if row.author != u.Name && !u.Moderator {
		http.Error(w, "Forbidden.", http.StatusForbidden)
		return "", nil, uploadSessionRow{}, nil, false
	}
	return id, u, row, h, true
}

func (s *Server) uploadStat(w http.ResponseWriter, r *http.Request) {
	id, _, _, h, ok := s.ownUpload(w, r)
	if !ok {
		return
	}
	sess, err := h.store.Stat(id)
	if err != nil {
		_, _ = s.w.Exec(`delete from upload_sessions where id=?`, id)
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Upload-Offset", strconv.FormatInt(sess.Offset, 10))
	w.Header().Set("Upload-Length", strconv.FormatInt(sess.Size, 10))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
}

func (s *Server) uploadPatch(w http.ResponseWriter, r *http.Request) {
	id, _, _, h, ok := s.ownUpload(w, r)
	if !ok {
		return
	}
	off, err := strconv.ParseInt(r.Header.Get("Upload-Offset"), 10, 64)
	if err != nil || off < 0 {
		http.Error(w, "Missing or invalid Upload-Offset.", http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, uploadChunkMax+1024)
	newOff, err := h.store.WriteChunk(id, off, r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		switch {
		case errors.Is(err, blobstore.ErrNotFound):
			_, _ = s.w.Exec(`delete from upload_sessions where id=?`, id)
			http.NotFound(w, r)
		case errors.Is(err, blobstore.ErrOffsetMismatch):
			w.Header().Set("Upload-Offset", strconv.FormatInt(newOff, 10))
			http.Error(w, "Upload offset mismatch.", http.StatusConflict)
		case errors.Is(err, blobstore.ErrTooLarge) || errors.As(err, &maxErr):
			http.Error(w, "Chunk exceeds size limit.", http.StatusRequestEntityTooLarge)
		case errors.Is(err, blobstore.ErrQuotaExceeded):
			http.Error(w, "Staging disk quota exceeded.", http.StatusInsufficientStorage)
		default:
			fail(w, err)
		}
		return
	}
	w.Header().Set("Upload-Offset", strconv.FormatInt(newOff, 10))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) uploadFinish(w http.ResponseWriter, r *http.Request) {
	id, u, row, h, ok := s.ownUpload(w, r)
	if !ok {
		return
	}
	sess, err := h.store.Stat(id)
	if err != nil {
		_, _ = s.w.Exec(`delete from upload_sessions where id=?`, id)
		http.NotFound(w, r)
		return
	}
	if err := s.checkDiskSpace(0); err != nil {
		http.Error(w, err.Error(), http.StatusInsufficientStorage)
		return
	}
	if err := s.checkDailyQuota(u, sess.Size, id); err != nil {
		http.Error(w, err.Error(), http.StatusTooManyRequests)
		return
	}
	var chosen uploadCheck
	meta, err := h.store.FinishValidate(id, func(f *os.File) (string, error) {
		for _, v := range uploadValidators {
			if _, serr := f.Seek(0, io.SeekStart); serr != nil {
				return "", serr
			}
			chk, matched, verr := v(f, row.filename, sess.Size)
			if verr != nil {
				return "", verr
			}
			if matched {
				chosen = chk
				return chk.MIME, nil
			}
		}
		return "", errUploadUnsupported
	})
	if err != nil {
		var refused Refused
		switch {
		case errors.Is(err, blobstore.ErrNotFound):
			_, _ = s.w.Exec(`delete from upload_sessions where id=?`, id)
			http.NotFound(w, r)
		case errors.Is(err, blobstore.ErrIncomplete):
			http.Error(w, "Upload is incomplete.", http.StatusConflict)
		case errors.Is(err, errUploadTooLarge):
			_, _ = s.w.Exec(`delete from upload_sessions where id=?`, id)
			http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
		case errors.Is(err, errUploadUnsupported) || errors.Is(err, blobstore.ErrDisallowedMIME) || errors.As(err, &refused):
			_, _ = s.w.Exec(`delete from upload_sessions where id=?`, id)
			http.Error(w, err.Error(), http.StatusUnsupportedMediaType)
		default:
			// Unexpected I/O or server error: return 500 without leaking filesystem details.
			fail(w, err)
		}
		return
	}
	_, _ = s.w.Exec(`delete from upload_sessions where id=?`, id)

	// Serialize dedup lookup, unique title selection, and insert so concurrent finishes
	// for the same filename or SHA-256 never clobber an existing blob_files mapping.
	h.commitMu.Lock()
	var existingTitle string
	if err := s.r.QueryRow(`select file from blob_files where sha256=? limit 1`, meta.SHA256).Scan(&existingTitle); err == nil && existingTitle != "" {
		h.commitMu.Unlock()
		if pg, err := s.find(existingTitle); err == nil && pg.Deleted {
			http.Error(w, "This file was deleted from the wiki.", http.StatusConflict)
			return
		}
		s.writeUploadResult(w, existingTitle, meta, true, chosen.Warning)
		return
	}

	if p, err := h.store.BlobPath(meta.SHA256); err == nil {
		if _, err = os.Stat(p); err != nil { // taken back just now, with the refused page of an equal file
			h.commitMu.Unlock()
			http.Error(w, "The file could not be stored. Please upload it again.", http.StatusConflict)
			return
		}
	}

	stem := cleanUploadStem(row.filename, "file")
	title := stem + chosen.Ext
	for i := 2; ; i++ {
		_, blobExists := s.findBlob(title)
		_, diskErr := os.Stat(filepath.Join(s.files, title))
		_, pageErr := s.find(title)
		if !blobExists && diskErr != nil && pageErr != nil {
			break
		}
		title = fmt.Sprintf("%s %d%s", stem, i, chosen.Ext)
	}

	if _, err := s.w.Exec(
		`insert into blob_files(file, fold, sha256, mime, size, meta, author, created) values(?,?,?,?,?,?,?,?)`,
		title, fold(title), meta.SHA256, meta.MIME, meta.Size, chosen.Meta, u.Name, time.Now().Unix(),
	); err != nil {
		h.commitMu.Unlock()
		fail(w, err)
		return
	}
	if _, err := s.find(title); err != nil {
		capText := cleanSingleLine(row.caption)
		srcText := cleanSingleLine(row.source)
		var body string
		if chosen.CustomPage != nil {
			body = chosen.CustomPage(title, meta.SHA256, meta.Size, capText, srcText)
		} else {
			body = filePageMarkdown(title, meta.SHA256, chosen.Tag, capText, srcText, chosen.Details, meta.Size)
		}
		if _, _, err := s.save(title, body, u.Name, "Uploaded", 0); err != nil {
			// Without a page the file would be there unseen: take it back.
			_, _ = s.w.Exec(`delete from blob_files where file=?`, title)
			if p, perr := h.store.BlobPath(meta.SHA256); perr == nil {
				_ = os.Remove(p)
			}
			h.commitMu.Unlock()
			var refused Refused
			if errors.As(err, &refused) {
				http.Error(w, err.Error(), http.StatusForbidden)
				return
			}
			fail(w, err)
			return
		}
	}
	h.commitMu.Unlock()
	s.writeUploadResult(w, title, meta, meta.Reused, chosen.Warning)
}

func (s *Server) writeUploadResult(w http.ResponseWriter, title string, meta blobstore.BlobMeta, reused bool, warning string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Location", pageURL(title))
	w.WriteHeader(http.StatusCreated)
	resp := map[string]any{
		"title":   title,
		"url":     pageURL(title),
		"fileURL": "/f/" + url.PathEscape(title),
		"sha256":  meta.SHA256,
		"size":    meta.Size,
		"mime":    meta.MIME,
		"reused":  reused,
	}
	if warning != "" {
		resp["warning"] = warning
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *Server) uploadAbort(w http.ResponseWriter, r *http.Request) {
	id, _, _, h, ok := s.ownUpload(w, r)
	if !ok {
		return
	}
	_ = h.store.Abort(id)
	_, _ = s.w.Exec(`delete from upload_sessions where id=?`, id)
	w.WriteHeader(http.StatusNoContent)
}

type gcStats struct {
	BlobsRemoved int
	BlobBytes    int64
	CropsRemoved int
	CropBytes    int64
}

// gcFiles sweeps unreferenced CAS blobs in files/blobs/ and orphan crop cache directories
// in files/crop/ older than minAge. With dryRun=true nothing is deleted.
func (s *Server) gcFiles(dryRun bool, minAge time.Duration) (gcStats, error) {
	var st gcStats
	if s.files == "" {
		return st, errors.New("pass -files FOLDER to sweep unreferenced files")
	}
	cutoff := time.Now().Add(-minAge)

	// 1. Collect all referenced blob SHA-256 digests from blob_files.
	liveBlobs := map[string]bool{}
	rows, err := s.r.Query(`select distinct sha256 from blob_files`)
	if err != nil {
		return st, err
	}
	for rows.Next() {
		var h string
		if rows.Scan(&h) == nil && h != "" {
			liveBlobs[h] = true
		}
	}
	rows.Close()

	blobsDir := filepath.Join(s.files, "blobs")
	_ = filepath.WalkDir(blobsDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		name := d.Name()
		if len(name) != 64 || liveBlobs[name] {
			return nil
		}
		fi, err := d.Info()
		if err != nil || fi.ModTime().After(cutoff) {
			return nil
		}
		st.BlobsRemoved++
		st.BlobBytes += fi.Size()
		if !dryRun {
			_ = os.Remove(path)
		}
		return nil
	})

	// 2. Collect referenced crop hashes from image_crops (if mod_images is present).
	liveCrops := map[string]bool{}
	if crows, err := s.r.Query(`select distinct hash from image_crops`); err == nil {
		for crows.Next() {
			var h string
			if crows.Scan(&h) == nil && h != "" {
				liveCrops[h] = true
			}
		}
		crows.Close()
	}
	cropDir := filepath.Join(s.files, "crop")
	if entries, err := os.ReadDir(cropDir); err == nil {
		for _, ent := range entries {
			if !ent.IsDir() || liveCrops[ent.Name()] {
				continue
			}
			sub := filepath.Join(cropDir, ent.Name())
			var newest time.Time
			var bytesTotal int64
			_ = filepath.WalkDir(sub, func(p string, d os.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return nil
				}
				if fi, err := d.Info(); err == nil {
					bytesTotal += fi.Size()
					if fi.ModTime().After(newest) {
						newest = fi.ModTime()
					}
				}
				return nil
			})
			if !newest.IsZero() && newest.After(cutoff) {
				continue
			}
			st.CropsRemoved++
			st.CropBytes += bytesTotal
			if !dryRun {
				_ = os.RemoveAll(sub)
			}
		}
	}

	// 3. Sweep expired upload staging files.
	if !dryRun {
		if h, err := s.blobHub(); err == nil {
			_, _ = h.store.Sweep(time.Now())
		}
	}
	return st, nil
}

func (s *Server) cmdGCFiles(args []string) error {
	dryRun := false
	minAge := 24 * time.Hour
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-dry-run", "--dry-run":
			dryRun = true
		case "-age", "--age":
			if i+1 >= len(args) {
				return errors.New("missing value for -age (e.g. 24h)")
			}
			i++
			d, err := time.ParseDuration(args[i])
			if err != nil || d < 0 {
				return fmt.Errorf("invalid -age %q: %w", args[i], err)
			}
			minAge = d
		default:
			return fmt.Errorf("unknown gc-files flag %q (use -dry-run or -age 24h)", args[i])
		}
	}
	st, err := s.gcFiles(dryRun, minAge)
	if err != nil {
		return err
	}
	verb := "removed"
	if dryRun {
		verb = "would remove"
	}
	fmt.Printf("gc-files: %s %d orphan blobs (%s) and %d orphan crop dirs (%s)\n",
		verb, st.BlobsRemoved, formatBytes(st.BlobBytes), st.CropsRemoved, formatBytes(st.CropBytes))
	return nil
}
