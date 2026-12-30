package main

import (
	"database/sql"
	"encoding/json"
	"errors"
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

// ---- Shared Uploads Seam
//
// Provides resumable, constant-RAM (64 KB buffer) chunked uploads backed by the
// 2-level SHA-256 sharded CAS store in package blobstore. Media modules (images,
// video, audio, etc.) plug format validators in via registerUploadValidator and
// resolve committed blobs via blobRecord / blobDiskPath without duplicating upload
// protocol or disk-streaming logic.

const (
	uploadMaxBytes     = 1 << 30 // 1 GiB per file
	uploadChunkMax     = 8 << 20 // 8 MiB per PATCH chunk (well inside pace() 1 min window)
	uploadChunkDefault = 4 << 20 // 4 MiB suggested client chunk size
	uploadStagingMax   = 4 << 30 // 4 GiB total uncommitted bytes on disk
	uploadPerUserMax   = 8       // max concurrent in-flight upload sessions per user
	uploadTTL          = 24 * time.Hour
)

const uploadSchema = `
create table if not exists blob_files(
  file   text primary key,
  fold   text not null,
  sha256 text not null,
  mime   text not null,
  size   integer not null,
  meta   text not null default ''
);
create index if not exists blob_files_fold on blob_files(fold);
create index if not exists blob_files_sha on blob_files(sha256);

create table if not exists upload_sessions(
  id       text primary key,
  author   text not null,
  filename text not null,
  caption  text not null default '',
  source   text not null default '',
  created  integer not null
);
create index if not exists upload_sessions_author on upload_sessions(author);
`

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
// validator, or (zero, true, err) to reject with HTTP 415/413 (use errUploadTooLarge
// for 413).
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
	register(Module{
		Name:   "uploads",
		Schema: uploadSchema,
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
	sweepMu   sync.Mutex
	lastSweep time.Time
}

var blobHubs sync.Map // clean(s.files) -> *blobHub

func (s *Server) blobHub() (*blobHub, error) {
	if s.files == "" {
		return nil, errors.New("This wiki has no folder for files.")
	}
	key := filepath.Clean(s.files)
	if v, ok := blobHubs.Load(key); ok {
		return v.(*blobHub), nil
	}
	bs, err := blobstore.Open(blobstore.Config{
		RootDir:         filepath.Join(key, ".blobs"),
		MaxUploadBytes:  uploadMaxBytes,
		MaxChunkBytes:   uploadChunkMax,
		MaxStagingBytes: uploadStagingMax,
		StagingTTL:      uploadTTL,
	})
	if err != nil {
		return nil, err
	}
	h := &blobHub{store: bs}
	actual, _ := blobHubs.LoadOrStore(key, h)
	return actual.(*blobHub), nil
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
	rows, err := s.r.Query(`select id from upload_sessions where created < ?`, now.Add(-uploadTTL).Unix())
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
	p, rec, ok := s.blobDiskPath(name)
	if !ok {
		return false
	}
	cache := "max-age=86400"
	if pg, err := s.find(rec.File); err == nil && pg.Deleted {
		if u := s.user(r); u == nil || !u.Moderator {
			http.NotFound(w, r)
			return true
		}
		cache = "no-store"
	}
	f, err := os.Open(p)
	if err != nil {
		http.NotFound(w, r)
		return true
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		fail(w, err)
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

func sanitizeUploadStem(raw string) string {
	// Strip any path prefix and trailing extension (e.g. .webm, .jpg, .mp4, .txt).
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
		name = "file"
	}
	return name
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

func (s *Server) uploadCreate(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == nil {
		http.Error(w, "Sign in first.", http.StatusUnauthorized)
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

	// Cap concurrent pending uploads per user (prune finished/missing rows lazily).
	var active int
	if err := s.r.QueryRow(`select count(*) from upload_sessions where author=?`, u.Name).Scan(&active); err == nil && active >= uploadPerUserMax {
		http.Error(w, "Too many uploads in progress. Finish or cancel an existing upload first.", http.StatusTooManyRequests)
		return
	}

	sess, err := h.store.Create(req.Size, req.MIME)
	if err != nil {
		switch {
		case errors.Is(err, blobstore.ErrTooLarge):
			http.Error(w, "The file exceeds the 1 GB upload limit.", http.StatusRequestEntityTooLarge)
		case errors.Is(err, blobstore.ErrQuotaExceeded):
			http.Error(w, "Upload staging quota exceeded. Try again later.", http.StatusInsufficientStorage)
		default:
			fail(w, err)
		}
		return
	}
	if _, err := s.w.Exec(
		`insert into upload_sessions(id, author, filename, caption, source, created) values(?,?,?,?,?,?)`,
		sess.ID, u.Name, strings.TrimSpace(req.Filename), strings.TrimSpace(req.Caption), strings.TrimSpace(req.Source), sess.Created,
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
		http.NotFound(w, r)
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
		if !errors.Is(err, blobstore.ErrIncomplete) {
			_, _ = s.w.Exec(`delete from upload_sessions where id=?`, id)
		}
		switch {
		case errors.Is(err, blobstore.ErrNotFound):
			http.NotFound(w, r)
		case errors.Is(err, blobstore.ErrIncomplete):
			http.Error(w, "Upload is incomplete.", http.StatusConflict)
		case errors.Is(err, errUploadTooLarge):
			http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
		case errors.Is(err, errUploadUnsupported) || errors.Is(err, blobstore.ErrDisallowedMIME):
			http.Error(w, err.Error(), http.StatusUnsupportedMediaType)
		default:
			// Validator rejected with a user-facing reason (e.g. corrupt container).
			http.Error(w, err.Error(), http.StatusUnsupportedMediaType)
		}
		return
	}
	_, _ = s.w.Exec(`delete from upload_sessions where id=?`, id)

	// Deduplicate by SHA-256 against existing files.
	var existingTitle string
	if err := s.r.QueryRow(`select file from blob_files where sha256=? limit 1`, meta.SHA256).Scan(&existingTitle); err == nil && existingTitle != "" {
		if pg, err := s.find(existingTitle); err == nil && pg.Deleted {
			http.Error(w, "This file was deleted from the wiki.", http.StatusConflict)
			return
		}
		s.writeUploadResult(w, existingTitle, meta, true, chosen.Warning)
		return
	}

	stem := sanitizeUploadStem(row.filename)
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
		`insert or replace into blob_files(file, fold, sha256, mime, size, meta) values(?,?,?,?,?,?)`,
		title, fold(title), meta.SHA256, meta.MIME, meta.Size, chosen.Meta,
	); err != nil {
		fail(w, err)
		return
	}

	if _, err := s.find(title); err != nil {
		cleanField := func(v string) string {
			return strings.Join(strings.Fields(strings.ToValidUTF8(v, "")), " ")
		}
		capText := cleanField(row.caption)
		srcText := cleanField(row.source)
		var body string
		if chosen.CustomPage != nil {
			body = chosen.CustomPage(title, meta.SHA256, meta.Size, capText, srcText)
		} else {
			tag := chosen.Tag
			if tag == "" {
				tag = "file"
			}
			var sb strings.Builder
			fmt.Fprintf(&sb, "---\ntype: file\nfile: %q\nsha256: %q\ntags: [%s]\n---\n\n# %s\n\n![[%s]]\n\n",
				strings.ReplaceAll(title, `"`, "'"), meta.SHA256, tag, title, title)
			if capText != "" {
				fmt.Fprintf(&sb, "- **Caption:** %s\n", capText)
			}
			if srcText != "" {
				fmt.Fprintf(&sb, "- **Source:** %s\n", srcText)
			}
			if chosen.Details != "" {
				sb.WriteString(chosen.Details)
			} else {
				fmt.Fprintf(&sb, "- **Size:** %s\n", formatBytes(meta.Size))
			}
			body = sb.String()
		}
		if _, _, err := s.save(title, body, u.Name, "Uploaded", 0); err != nil {
			fail(w, err)
			return
		}
	}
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
