//go:build !no_live

package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

// ---- Task 1 (10% Spring version): Shared Brainstorming / Live Scratchpad
//
// A lightweight toggle that turns a page or Markdown section into a real-time
// shared-cursor scratchpad using CodeMirror 6's canonical ChangeSet JSON format
// over plain HTTP (SSE + POST, zero third-party Go or npm dependencies).
//
// Edits are serialized in UTF-16 code units (matching CodeMirror), broadcast to
// all connected editors without edit conflicts, checkpointed to SQLite every 2s
// so restarts lose almost nothing, and saved into normal page history whenever
// someone clicks "Save this version" or "End live session".

const (
	liveSchema = `
create table if not exists live_rooms(
  key       text primary key,
  page      text not null,
  section   text not null default '',
  text      text not null,
  base_text text not null default '',
  version   integer not null,
  base_rev  integer not null,
  authors   text not null default '',
  updated   integer not null
);`
	liveMaxDocBytes   = 512 << 10 // 512 KB per live room (100 open rooms << 100 MB RAM)
	liveMaxStepLog    = 2000      // recent steps kept in memory for OT rebase
	liveMaxRooms      = 200       // soft server-wide ceiling on open brainstorming rooms
	liveCursorTTL     = 30 * time.Second
	liveFlushDelay    = 2 * time.Second
	liveIdleRoomTTL   = 24 * time.Hour // only prunes untouched rooms (text == baseText); unsaved drafts are never auto-discarded
	liveEventBufSize  = 64
)

var livePalette = []string{
	"#1a5fb4", "#c01c28", "#26a269", "#a51d2d", "#813d9c", "#c64600", "#1c71d8", "#2ec27e",
}

func init() {
	register(Module{
		Name:    "live",
		Schema:  liveSchema,
		Start:   startLive,
		Data:    liveData,
		Renamed: liveRenamed,
		Routes: func(s *Server, m *http.ServeMux) {
			m.HandleFunc("GET /s/live", s.liveList)
			m.HandleFunc("POST /s/live/start", s.liveStart)
			m.HandleFunc("GET /s/live/state", s.liveState)
			m.HandleFunc("GET /s/live/diff", s.liveDiff)
			m.HandleFunc("GET /s/live/events", s.liveEvents)
			m.HandleFunc("POST /s/live/push", s.livePush)
			m.HandleFunc("POST /s/live/cursor", s.liveCursor)
			m.HandleFunc("POST /s/live/save", s.liveSave)
			m.HandleFunc("POST /s/live/discard", s.liveDiscard)
		},
	})
}

// ---- UTF-16 CodeMirror ChangeSet application (pure Go, zero dependencies)
//
// CodeMirror ChangeSet.toJSON() encodes a full document sweep in UTF-16 code units:
//   - positive integer N: retain N UTF-16 units unchanged
//   - array [delLen, ...insertedLines]: delete delLen UTF-16 units and insert
//     strings.Join(insertedLines, "\n") (if len == 1, pure deletion)

func applyChangeSet(doc string, ops []json.RawMessage) (string, error) {
	src := utf16.Encode([]rune(doc))
	var out []uint16
	pos := 0
	for _, raw := range ops {
		raw = bytesTrimSpace(raw)
		if len(raw) == 0 {
			return "", errors.New("empty changeset entry")
		}
		if raw[0] == '[' {
			var parts []json.RawMessage
			if err := json.Unmarshal(raw, &parts); err != nil || len(parts) == 0 {
				return "", errors.New("invalid replacement op")
			}
			var del int
			if err := json.Unmarshal(parts[0], &del); err != nil || del < 0 {
				return "", errors.New("invalid delete length")
			}
			if pos+del > len(src) {
				return "", errors.New("delete past end of document")
			}
			pos += del
			if len(parts) > 1 {
				var lines []string
				for _, p := range parts[1:] {
					var s string
					if err := json.Unmarshal(p, &s); err != nil {
						return "", errors.New("invalid inserted line")
					}
					lines = append(lines, s)
				}
				ins := strings.Join(lines, "\n")
				out = append(out, utf16.Encode([]rune(ins))...)
			}
		} else {
			var keep int
			if err := json.Unmarshal(raw, &keep); err != nil || keep < 0 {
				return "", errors.New("invalid retain length")
			}
			if pos+keep > len(src) {
				return "", errors.New("retain past end of document")
			}
			out = append(out, src[pos:pos+keep]...)
			pos += keep
		}
		if len(out)*2 > liveMaxDocBytes {
			return "", errors.New("live document exceeds 512 KB limit")
		}
	}
	if pos != len(src) {
		return "", fmt.Errorf("changeset length mismatch: consumed %d of %d UTF-16 units", pos, len(src))
	}
	res := string(utf16.Decode(out))
	if len(res) > liveMaxDocBytes {
		return "", errors.New("live document exceeds 512 KB limit")
	}
	return res, nil
}

func bytesTrimSpace(b []byte) []byte {
	i, j := 0, len(b)
	for i < j && (b[i] == ' ' || b[i] == '\t' || b[i] == '\n' || b[i] == '\r') {
		i++
	}
	for j > i && (b[j-1] == ' ' || b[j-1] == '\t' || b[j-1] == '\n' || b[j-1] == '\r') {
		j--
	}
	return b[i:j]
}

// ---- Section slicing & splicing for section-scoped live scratchpads

var liveHeadingRe = regexp.MustCompile(`^(#{1,6})\s+(.+?)\s*#*\s*$`)

// findSectionRange locates the byte range [start, end) of the Markdown section
// whose heading matches want (case-folded). Returns ok=false if not found.
func findSectionRange(doc, want string) (start, end int, ok bool) {
	wantFold := fold(want)
	if wantFold == "" {
		return 0, 0, false
	}
	lines := strings.SplitAfter(doc, "\n")
	off := 0
	foundLevel := 0
	for _, ln := range lines {
		trimmed := strings.TrimRight(ln, "\r\n")
		if m := liveHeadingRe.FindStringSubmatch(trimmed); m != nil {
			lvl := len(m[1])
			title := strings.TrimSpace(m[2])
			if foundLevel == 0 {
				if fold(title) == wantFold || slug(title) == slug(want) {
					foundLevel = lvl
					start = off
				}
			} else if lvl <= foundLevel {
				return start, off, true
			}
		}
		off += len(ln)
	}
	if foundLevel > 0 {
		return start, len(doc), true
	}
	return 0, 0, false
}

// spliceSection replaces section want in fullDoc with replacement (or appends cleanly if removed).
func spliceSection(fullDoc, want, replacement string) string {
	rep := strings.TrimRight(replacement, "\n") + "\n"
	if st, en, ok := findSectionRange(fullDoc, want); ok {
		tail := fullDoc[en:]
		if tail != "" && !strings.HasSuffix(rep, "\n\n") {
			rep += "\n"
		}
		return fullDoc[:st] + rep + tail
	}
	base := strings.TrimRight(fullDoc, "\n")
	if base == "" {
		return rep
	}
	return base + "\n\n" + rep
}

// ---- In-memory room hub (keyed per *Store so parallel tests never share state)

type liveStep struct {
	Version  int               `json:"v"`
	ClientID string            `json:"clientID"`
	Author   string            `json:"author"`
	Changes  []json.RawMessage `json:"changes"`
}

type liveCursorState struct {
	ClientID string `json:"clientID"`
	User     string `json:"user"`
	Color    string `json:"color"`
	From     int    `json:"from"`
	To       int    `json:"to"`
	seen     time.Time
}

type liveSSEMsg struct {
	event string
	data  string
}

type liveRoom struct {
	mu       sync.Mutex
	key      string
	page     string
	section  string
	text     string
	baseText string
	version  int
	baseRev  int64
	baseOff  int // version of steps[0] - 1
	steps    []liveStep
	authors  map[string]bool
	cursors  map[string]*liveCursorState
	subs     map[chan liveSSEMsg]struct{}
	updated  time.Time
	dirty    bool
	flusher  *time.Timer
}

func (r *liveRoom) hasChangesLocked() bool {
	return r.text != r.baseText
}

type liveHub struct {
	mu    sync.Mutex
	rooms map[string]*liveRoom
}

var liveHubs sync.Map // *Store -> *liveHub

func hubFor(st *Store) *liveHub {
	if v, ok := liveHubs.Load(st); ok {
		return v.(*liveHub)
	}
	h := &liveHub{rooms: map[string]*liveRoom{}}
	actual, _ := liveHubs.LoadOrStore(st, h)
	return actual.(*liveHub)
}

func liveRoomKey(page, section string) string {
	k := fold(cleanTitle(page))
	if s := strings.TrimSpace(section); s != "" {
		k += "#" + fold(s)
	}
	return k
}

func colorForUser(name string) string {
	h := 0
	for i := 0; i < len(name); i++ {
		h = h*31 + int(name[i])
	}
	if h < 0 {
		h = -h
	}
	return livePalette[h%len(livePalette)]
}

func (r *liveRoom) authorListLocked() []string {
	out := make([]string, 0, len(r.authors))
	for a := range r.authors {
		if a != "" {
			out = append(out, a)
		}
	}
	slices.Sort(out)
	return out
}

func (r *liveRoom) activeCursorsLocked(now time.Time) []liveCursorState {
	out := make([]liveCursorState, 0, len(r.cursors))
	for cid, c := range r.cursors {
		if now.Sub(c.seen) > liveCursorTTL {
			delete(r.cursors, cid)
			continue
		}
		out = append(out, *c)
	}
	slices.SortFunc(out, func(a, b liveCursorState) int { return strings.Compare(a.ClientID, b.ClientID) })
	return out
}

func (r *liveRoom) broadcastLocked(event string, payload any) {
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	msg := liveSSEMsg{event: event, data: string(b)}
	for ch := range r.subs {
		select {
		case ch <- msg:
		default:
			// Slow subscriber: drop ephemeral cursor or let step listener resync on next push.
		}
	}
}

func persistLiveRoom(st *Store, r *liveRoom) {
	r.mu.Lock()
	if !r.dirty {
		r.mu.Unlock()
		return
	}
	key, page, section, txt, baseTxt, ver, baseRev := r.key, r.page, r.section, r.text, r.baseText, r.version, r.baseRev
	authors := strings.Join(r.authorListLocked(), ",")
	upd := r.updated.Unix()
	r.dirty = false
	r.mu.Unlock()

	_, _ = st.w.Exec(
		`insert into live_rooms(key, page, section, text, base_text, version, base_rev, authors, updated) values(?,?,?,?,?,?,?,?,?)
		 on conflict(key) do update set text=excluded.text, base_text=excluded.base_text, version=excluded.version, base_rev=excluded.base_rev, authors=excluded.authors, updated=excluded.updated`,
		key, page, section, txt, baseTxt, ver, baseRev, authors, upd,
	)
}

func (r *liveRoom) scheduleFlushLocked(st *Store) {
	r.dirty = true
	if r.flusher != nil {
		return
	}
	r.flusher = time.AfterFunc(liveFlushDelay, func() {
		r.mu.Lock()
		r.flusher = nil
		r.mu.Unlock()
		persistLiveRoom(st, r)
	})
}

// liveRenamed migrates any active live room or preserved unsaved draft when a
// page is renamed so drafts follow the page to its new title.
func liveRenamed(tx *sql.Tx, p *Page, old string) error {
	oldFold := fold(cleanTitle(old))
	newTitle := cleanTitle(p.Title)
	newFold := fold(newTitle)
	if oldFold == "" || newFold == "" || oldFold == newFold {
		return nil
	}
	type pair struct{ oldKey, newKey string }
	var pairs []pair
	rows, err := tx.Query(`select key, section from live_rooms where key=? or key like ?`, oldFold, oldFold+"#%")
	if err != nil {
		return err
	}
	for rows.Next() {
		var key, sec string
		if err := rows.Scan(&key, &sec); err != nil {
			rows.Close()
			return err
		}
		if key == oldFold || strings.HasPrefix(key, oldFold+"#") {
			pairs = append(pairs, pair{oldKey: key, newKey: liveRoomKey(newTitle, sec)})
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, pr := range pairs {
		if _, err := tx.Exec(`delete from live_rooms where key=?`, pr.newKey); err != nil {
			return err
		}
		if _, err := tx.Exec(`update live_rooms set key=?, page=? where key=?`, pr.newKey, newTitle, pr.oldKey); err != nil {
			return err
		}
	}
	liveHubs.Range(func(_, v any) bool {
		h := v.(*liveHub)
		h.mu.Lock()
		var move []*liveRoom
		for k, r := range h.rooms {
			if k == oldFold || strings.HasPrefix(k, oldFold+"#") {
				move = append(move, r)
				delete(h.rooms, k)
			}
		}
		for _, r := range move {
			r.mu.Lock()
			r.page = newTitle
			r.key = liveRoomKey(newTitle, r.section)
			h.rooms[r.key] = r
			r.mu.Unlock()
		}
		h.mu.Unlock()
		return true
	})
	return nil
}

func startLive(st *Store) error {
	// Migrate existing databases that predate base_text.
	_, _ = st.w.Exec(`alter table live_rooms add column base_text text not null default ''`)

	h := hubFor(st)
	rows, err := st.r.Query(`select key, page, section, text, base_text, version, base_rev, authors, updated from live_rooms`)
	if err != nil {
		return err
	}
	defer rows.Close()
	h.mu.Lock()
	defer h.mu.Unlock()
	for rows.Next() {
		var key, page, section, txt, baseTxt, authCSV string
		var ver int
		var baseRev, upd int64
		if rows.Scan(&key, &page, &section, &txt, &baseTxt, &ver, &baseRev, &authCSV, &upd) != nil {
			continue
		}
		if baseTxt == "" && ver == 0 {
			baseTxt = txt
		}
		// Never auto-discard unsaved edits: only prune stale untouched rooms.
		if txt == baseTxt && time.Since(time.Unix(upd, 0)) > liveIdleRoomTTL {
			_, _ = st.w.Exec(`delete from live_rooms where key=?`, key)
			continue
		}
		authors := map[string]bool{}
		for a := range strings.SplitSeq(authCSV, ",") {
			if a = strings.TrimSpace(a); a != "" {
				authors[a] = true
			}
		}
		h.rooms[key] = &liveRoom{
			key:      key,
			page:     page,
			section:  section,
			text:     txt,
			baseText: baseTxt,
			version:  ver,
			baseRev:  baseRev,
			baseOff:  ver,
			authors:  authors,
			cursors:  map[string]*liveCursorState{},
			subs:     map[chan liveSSEMsg]struct{}{},
			updated:  time.Unix(upd, 0),
		}
	}
	return nil
}

// liveSimpleDiff reuses compare.go's edits() to build a bounded multi-hunk line diff
// so any editor can inspect a preserved live scratchpad draft before approving & saving.
func liveSimpleDiff(before, after string) (removed, added string) {
	a := strings.Split(strings.TrimRight(before, "\n"), "\n")
	b := strings.Split(strings.TrimRight(after, "\n"), "\n")
	const maxLines = 18
	var rem, add []string
	remMore, addMore := 0, 0
	edits(a, b, func(op byte, s []string) {
		switch op {
		case '-':
			for _, ln := range s {
				if len(rem) < maxLines {
					rem = append(rem, "- "+ln)
				} else {
					remMore++
				}
			}
		case '+':
			for _, ln := range s {
				if len(add) < maxLines {
					add = append(add, "+ "+ln)
				} else {
					addMore++
				}
			}
		}
	})
	if remMore > 0 {
		rem = append(rem, fmt.Sprintf("… (%d more lines)", remMore))
	}
	if addMore > 0 {
		add = append(add, fmt.Sprintf("… (%d more lines)", addMore))
	}
	return strings.Join(rem, "\n"), strings.Join(add, "\n")
}

// livePageVisible returns false if page is deleted and u is not a moderator.
func (s *Server) livePageVisible(page string, u *User) bool {
	p, err := s.load(page)
	if err != nil {
		return true
	}
	return !p.Deleted || (u != nil && u.Moderator)
}

type livePageNotice struct {
	Key        string
	Page       string
	Section    string
	Authors    string
	Active     int
	HasChanges bool
	Removed    string
	Added      string
}

func liveData(s *Server, _ *http.Request, _ *User, name string, d map[string]any) error {
	if name != "view" {
		return nil
	}
	p, ok := d["P"].(*Page)
	if !ok || p == nil || p.Title == "" {
		return nil
	}
	want := fold(cleanTitle(p.Title))
	h := hubFor(s.Store)
	now := time.Now()
	var notices []livePageNotice
	h.mu.Lock()
	for _, rm := range h.rooms {
		rm.mu.Lock()
		if fold(rm.page) != want {
			rm.mu.Unlock()
			continue
		}
		active := max(len(rm.activeCursorsLocked(now)), len(rm.subs))
		hasCh := rm.hasChangesLocked()
		if active == 0 && !hasCh {
			rm.mu.Unlock()
			continue
		}
		var rem, add string
		if hasCh {
			rem, add = liveSimpleDiff(rm.baseText, rm.text)
		}
		notices = append(notices, livePageNotice{
			Key:        rm.key,
			Page:       rm.page,
			Section:    rm.section,
			Authors:    strings.Join(rm.authorListLocked(), ", "),
			Active:     active,
			HasChanges: hasCh,
			Removed:    rem,
			Added:      add,
		})
		rm.mu.Unlock()
	}
	h.mu.Unlock()
	if len(notices) > 0 {
		slices.SortFunc(notices, func(a, b livePageNotice) int { return strings.Compare(a.Key, b.Key) })
		d["LiveDrafts"] = notices
	}
	return nil
}

// ---- HTTP Handlers

type liveRoomSummary struct {
	Key        string   `json:"key"`
	Page       string   `json:"page"`
	Section    string   `json:"section,omitempty"`
	Version    int      `json:"version"`
	BaseRev    int64    `json:"baseRev"`
	Authors    []string `json:"authors"`
	Active     int      `json:"active"`
	HasChanges bool     `json:"hasChanges"`
	State      string   `json:"state"`
	Updated    int64    `json:"updated"`
}

func (s *Server) liveList(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	h := hubFor(s.Store)
	wantPage := fold(cleanTitle(r.FormValue("page")))
	now := time.Now()

	h.mu.Lock()
	var list []liveRoomSummary
	for _, rm := range h.rooms {
		rm.mu.Lock()
		if wantPage != "" && fold(rm.page) != wantPage {
			rm.mu.Unlock()
			continue
		}
		cur := rm.activeCursorsLocked(now)
		active := max(len(cur), len(rm.subs))
		hasCh := rm.hasChangesLocked()
		if active == 0 && !hasCh && wantPage == "" {
			rm.mu.Unlock()
			continue
		}
		state := "active"
		if active == 0 && hasCh {
			state = "draft"
		} else if active == 0 {
			state = "idle"
		}
		list = append(list, liveRoomSummary{
			Key:        rm.key,
			Page:       rm.page,
			Section:    rm.section,
			Version:    rm.version,
			BaseRev:    rm.baseRev,
			Authors:    rm.authorListLocked(),
			Active:     active,
			HasChanges: hasCh,
			State:      state,
			Updated:    rm.updated.Unix(),
		})
		rm.mu.Unlock()
	}
	h.mu.Unlock()

	list = slices.DeleteFunc(list, func(rm liveRoomSummary) bool { return !s.livePageVisible(rm.Page, u) })

	slices.SortFunc(list, func(a, b liveRoomSummary) int { return int(b.Updated - a.Updated) })
	if list == nil {
		list = []liveRoomSummary{}
	}
	if r.FormValue("format") == "json" || strings.Contains(r.Header.Get("Accept"), "application/json") {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{"rooms": list})
		return
	}

	esc := template.HTMLEscapeString
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	var sb strings.Builder
	sb.WriteString("<!doctype html><meta charset=utf-8><title>Live scratchpads &amp; drafts</title><style>body{font:15px/1.5 system-ui,sans-serif;max-width:760px;margin:24px auto;padding:0 16px}li{margin:10px 0}.dim{color:#666;font-size:13px}form.in{display:inline;margin-left:6px}button{font:inherit;font-size:13px;padding:2px 8px;cursor:pointer}</style>")
	sb.WriteString("<h1>Live scratchpads &amp; unsaved drafts</h1><p class=dim>Active shared zones and preserved unsaved edits waiting to be approved &amp; saved or discarded.</p>")
	if len(list) == 0 {
		sb.WriteString("<p class=dim>No live sessions or unsaved drafts right now.</p>")
	} else {
		signedIn := s.user(r) != nil
		sb.WriteString("<ul>")
		for _, rm := range list {
			scope := "whole page"
			if rm.Section != "" {
				scope = "§ " + rm.Section
			}
			badge := "live"
			if rm.State == "draft" {
				badge = "unsaved draft"
			}
			fmt.Fprintf(&sb, `<li><a href="%s">%s</a> <span class=dim>(%s · %s · %s)</span> <a href="%s?edit">Reopen</a>`,
				esc(pageURL(rm.Page)), esc(rm.Page), esc(badge), esc(scope), esc(strings.Join(rm.Authors, ", ")), esc(pageURL(rm.Page)))
			if signedIn && rm.HasChanges {
				fmt.Fprintf(&sb, `<form class=in method=post action="/s/live/save"><input type=hidden name=key value="%s"><input type=hidden name=close value="1"><button>Approve &amp; save</button></form>`, esc(rm.Key))
			}
			if signedIn {
				fmt.Fprintf(&sb, `<form class=in method=post action="/s/live/discard"><input type=hidden name=key value="%s"><button>Discard</button></form>`, esc(rm.Key))
			}
			sb.WriteString("</li>")
		}
		sb.WriteString("</ul>")
	}
	io.WriteString(w, sb.String())
}

func (s *Server) liveStart(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == nil {
		http.Error(w, "Sign in first.", http.StatusUnauthorized)
		return
	}
	var req struct {
		Page    string `json:"page"`
		Section string `json:"section"`
		Text    string `json:"text"`
		Base    int64  `json:"base"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, liveMaxDocBytes+8192)).Decode(&req); err != nil {
		http.Error(w, "Invalid request.", http.StatusBadRequest)
		return
	}
	page := cleanTitle(req.Page)
	if page == "" {
		http.Error(w, "Page title is required.", http.StatusBadRequest)
		return
	}
	if !s.livePageVisible(page, u) {
		http.NotFound(w, r)
		return
	}
	section := strings.TrimSpace(req.Section)
	key := liveRoomKey(page, section)
	h := hubFor(s.Store)

	h.mu.Lock()
	rm, exists := h.rooms[key]
	if !exists {
		if len(h.rooms) >= liveMaxRooms {
			h.mu.Unlock()
			http.Error(w, "Too many live sessions open right now.", http.StatusTooManyRequests)
			return
		}
		// Seed initial text from existing saved page (or caller's current unsaved text if new/supplied).
		var savedText, initText string
		var baseRev int64
		if p, err := s.load(page); err == nil && !p.Deleted {
			savedText = p.Text
			initText = p.Text
			baseRev = p.Rev
			if req.Text != "" && req.Base == p.Rev {
				initText = req.Text
			}
		} else {
			initText = req.Text
		}
		if section != "" {
			st, en, ok := findSectionRange(initText, section)
			if !ok {
				h.mu.Unlock()
				http.Error(w, "Section heading not found on this page.", http.StatusNotFound)
				return
			}
			initText = initText[st:en]
			if sst, sen, sok := findSectionRange(savedText, section); sok {
				savedText = savedText[sst:sen]
			} else {
				savedText = initText
			}
		}
		if len(initText) > liveMaxDocBytes {
			h.mu.Unlock()
			http.Error(w, "Page is too large for a live session (max 512 KB).", http.StatusRequestEntityTooLarge)
			return
		}
		rm = &liveRoom{
			key:      key,
			page:     page,
			section:  section,
			text:     initText,
			baseText: savedText,
			version:  0,
			baseRev:  baseRev,
			baseOff:  0,
			authors:  map[string]bool{u.Name: true},
			cursors:  map[string]*liveCursorState{},
			subs:     map[chan liveSSEMsg]struct{}{},
			updated:  time.Now(),
			dirty:    true,
		}
		h.rooms[key] = rm
		h.mu.Unlock()
		persistLiveRoom(s.Store, rm)
	} else {
		h.mu.Unlock()
		rm.mu.Lock()
		rm.authors[u.Name] = true
		rm.mu.Unlock()
	}

	rm.mu.Lock()
	resp := map[string]any{
		"key":        rm.key,
		"page":       rm.page,
		"section":    rm.section,
		"version":    rm.version,
		"text":       rm.text,
		"baseRev":    rm.baseRev,
		"hasChanges": rm.hasChangesLocked(),
		"authors":    rm.authorListLocked(),
		"cursors":    rm.activeCursorsLocked(time.Now()),
		"me":         u.Name,
		"color":      colorForUser(u.Name),
	}
	rm.mu.Unlock()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *Server) getLiveRoom(key string) *liveRoom {
	h := hubFor(s.Store)
	h.mu.Lock()
	rm := h.rooms[key]
	h.mu.Unlock()
	return rm
}

func (s *Server) liveDiff(w http.ResponseWriter, r *http.Request) {
	key := r.FormValue("key")
	rm := s.getLiveRoom(key)
	if rm == nil || !s.livePageVisible(rm.page, s.user(r)) {
		http.NotFound(w, r)
		return
	}
	now := time.Now()
	rm.mu.Lock()
	rem, add := liveSimpleDiff(rm.baseText, rm.text)
	resp := map[string]any{
		"key":        rm.key,
		"page":       rm.page,
		"section":    rm.section,
		"baseText":   rm.baseText,
		"draftText":  rm.text,
		"removed":    rem,
		"added":      add,
		"hasChanges": rm.hasChangesLocked(),
		"authors":    rm.authorListLocked(),
		"active":     max(len(rm.activeCursorsLocked(now)), len(rm.subs)),
		"updated":    rm.updated.Unix(),
	}
	rm.mu.Unlock()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *Server) liveState(w http.ResponseWriter, r *http.Request) {
	key := r.FormValue("key")
	rm := s.getLiveRoom(key)
	if rm == nil || !s.livePageVisible(rm.page, s.user(r)) {
		http.NotFound(w, r)
		return
	}
	sinceStr := r.FormValue("since")
	rm.mu.Lock()
	defer rm.mu.Unlock()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if sinceStr != "" {
		since, err := strconv.Atoi(sinceStr)
		if err == nil && since >= rm.baseOff && since <= rm.version {
			delta := rm.steps[since-rm.baseOff:]
			if delta == nil {
				delta = []liveStep{}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version": rm.version,
				"steps":   delta,
				"authors": rm.authorListLocked(),
				"cursors": rm.activeCursorsLocked(time.Now()),
			})
			return
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"key":     rm.key,
		"page":    rm.page,
		"section": rm.section,
		"version": rm.version,
		"text":    rm.text,
		"baseRev": rm.baseRev,
		"authors": rm.authorListLocked(),
		"cursors": rm.activeCursorsLocked(time.Now()),
	})
}

func (s *Server) liveEvents(w http.ResponseWriter, r *http.Request) {
	key := r.FormValue("key")
	rm := s.getLiveRoom(key)
	if rm == nil || !s.livePageVisible(rm.page, s.user(r)) {
		http.NotFound(w, r)
		return
	}
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("X-Accel-Buffering", "no")

	ch := make(chan liveSSEMsg, liveEventBufSize)
	rm.mu.Lock()
	rm.subs[ch] = struct{}{}
	initData, _ := json.Marshal(map[string]any{
		"version": rm.version,
		"authors": rm.authorListLocked(),
		"cursors": rm.activeCursorsLocked(time.Now()),
	})
	rm.mu.Unlock()
	defer func() {
		rm.mu.Lock()
		delete(rm.subs, ch)
		rm.mu.Unlock()
	}()

	fmt.Fprintf(w, "event: ready\ndata: %s\n\n", initData)
	_ = rc.Flush()

	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			_ = rc.Flush()
		case msg, ok := <-ch:
			if !ok {
				return
			}
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", msg.event, msg.data); err != nil {
				return
			}
			_ = rc.Flush()
		}
	}
}

func (s *Server) livePush(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == nil {
		http.Error(w, "Sign in first.", http.StatusUnauthorized)
		return
	}
	var req struct {
		Key      string            `json:"key"`
		Version  int               `json:"version"`
		ClientID string            `json:"clientID"`
		Changes  []json.RawMessage `json:"changes"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, liveMaxDocBytes+8192)).Decode(&req); err != nil {
		http.Error(w, "Invalid push payload.", http.StatusBadRequest)
		return
	}
	rm := s.getLiveRoom(req.Key)
	if rm == nil {
		http.NotFound(w, r)
		return
	}

	rm.mu.Lock()
	if req.Version < rm.baseOff {
		ver := rm.version
		rm.mu.Unlock()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusGone)
		_ = json.NewEncoder(w).Encode(map[string]any{"version": ver, "resync": true})
		return
	}
	if req.Version != rm.version {
		var missing []liveStep
		if req.Version >= rm.baseOff && req.Version < rm.version {
			missing = append(missing, rm.steps[req.Version-rm.baseOff:]...)
		}
		ver := rm.version
		rm.mu.Unlock()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{"version": ver, "steps": missing})
		return
	}

	nextText, err := applyChangeSet(rm.text, req.Changes)
	if err != nil {
		rm.mu.Unlock()
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	rm.text = nextText
	rm.version++
	rm.updated = time.Now()
	rm.authors[u.Name] = true
	step := liveStep{
		Version:  rm.version,
		ClientID: req.ClientID,
		Author:   u.Name,
		Changes:  req.Changes,
	}
	rm.steps = append(rm.steps, step)
	if len(rm.steps) > liveMaxStepLog {
		drop := len(rm.steps) - liveMaxStepLog
		rm.steps = append([]liveStep(nil), rm.steps[drop:]...)
		rm.baseOff += drop
	}
	rm.broadcastLocked("step", step)
	rm.scheduleFlushLocked(s.Store)
	ver := rm.version
	rm.mu.Unlock()

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"version": ver})
}

func (s *Server) liveCursor(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == nil {
		http.Error(w, "Sign in first.", http.StatusUnauthorized)
		return
	}
	var req struct {
		Key      string `json:"key"`
		ClientID string `json:"clientID"`
		From     int    `json:"from"`
		To       int    `json:"to"`
		Leave    bool   `json:"leave"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil || req.ClientID == "" {
		http.Error(w, "Invalid cursor payload.", http.StatusBadRequest)
		return
	}
	rm := s.getLiveRoom(req.Key)
	if rm == nil {
		if req.Leave {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.NotFound(w, r)
		return
	}
	now := time.Now()
	rm.mu.Lock()
	if req.Leave {
		delete(rm.cursors, req.ClientID)
	} else {
		rm.cursors[req.ClientID] = &liveCursorState{
			ClientID: req.ClientID,
			User:     u.Name,
			Color:    colorForUser(u.Name),
			From:     max(0, req.From),
			To:       max(0, req.To),
			seen:     now,
		}
	}
	shouldFlush := req.Leave && rm.dirty
	rm.broadcastLocked("cursor", map[string]any{
		"cursors": rm.activeCursorsLocked(now),
		"authors": rm.authorListLocked(),
	})
	rm.mu.Unlock()
	if shouldFlush {
		// Immediately persist unsaved scratchpad edits when anyone leaves so nothing is lost.
		persistLiveRoom(s.Store, rm)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) liveSave(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == nil {
		http.Error(w, "Sign in first.", http.StatusUnauthorized)
		return
	}
	var req struct {
		Key     string `json:"key"`
		Close   bool   `json:"close"`
		Comment string `json:"comment"`
	}
	isForm := strings.Contains(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") ||
		strings.Contains(r.Header.Get("Content-Type"), "multipart/form-data")
	if isForm {
		req.Key = r.FormValue("key")
		req.Close = r.FormValue("close") == "1" || r.FormValue("close") == "true"
		req.Comment = r.FormValue("comment")
	} else if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, "Invalid save request.", http.StatusBadRequest)
		return
	}
	rm := s.getLiveRoom(req.Key)
	if rm == nil || !s.livePageVisible(rm.page, u) {
		http.NotFound(w, r)
		return
	}

	rm.mu.Lock()
	page, section, txt, baseRev := rm.page, rm.section, rm.text, rm.baseRev
	rm.authors[u.Name] = true
	authors := rm.authorListLocked()
	rm.mu.Unlock()

	comment := strings.TrimSpace(req.Comment)
	if comment == "" {
		if section != "" {
			comment = fmt.Sprintf("Live session (§ %s: %s)", section, strings.Join(authors, ", "))
		} else {
			comment = fmt.Sprintf("Live session (%s)", strings.Join(authors, ", "))
		}
	}

	saveText := txt
	saveBase := baseRev
	if section != "" {
		// Splice updated section back into the latest saved page so edits to other sections never collide.
		if cur, err := s.load(page); err == nil && !cur.Deleted {
			saveText = spliceSection(cur.Text, section, txt)
			saveBase = cur.Rev
		}
	} else if cur, err := s.load(page); err == nil && !cur.Deleted && saveBase == 0 {
		saveBase = cur.Rev
	}

	// Honor module Take hooks (e.g. mod_hold newcomer moderation) so live saves never bypass review.
	for _, m := range modules {
		if m.Take == nil {
			continue
		}
		if kept, e := m.Take(s, u, page, saveText, comment, saveBase); kept || e != nil {
			if e != nil {
				fail(w, e)
				return
			}
			if isForm {
				http.Redirect(w, r, pageURL(page), http.StatusSeeOther)
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_ = json.NewEncoder(w).Encode(map[string]any{"held": true, "page": page, "url": pageURL(page)})
			return
		}
	}

	p, _, err := s.save(page, saveText, u.Name, comment, saveBase)
	if errors.Is(err, ErrConflict) {
		// No-promises scratchpad fallback: if an external edit touched the exact same lines,
		// save on top of the latest revision so brainstorming work is never lost (old rev stays in history!).
		if cur, lerr := s.load(page); lerr == nil {
			p, _, err = s.save(page, saveText, u.Name, comment+" [overrode concurrent edit]", cur.Rev)
		}
	}
	if err != nil {
		fail(w, err)
		return
	}

	if req.Close {
		h := hubFor(s.Store)
		h.mu.Lock()
		delete(h.rooms, req.Key)
		h.mu.Unlock()
		rm.mu.Lock()
		if rm.flusher != nil {
			rm.flusher.Stop()
			rm.flusher = nil
		}
		rm.baseRev = p.Rev
		rm.baseText = txt
		rm.dirty = false
		rm.broadcastLocked("closed", map[string]any{"rev": p.Rev, "by": u.Name, "url": pageURL(page)})
		rm.mu.Unlock()
		_, _ = s.w.Exec(`delete from live_rooms where key=?`, req.Key)
	} else {
		rm.mu.Lock()
		rm.baseRev = p.Rev
		rm.baseText = txt
		rm.dirty = true
		rm.broadcastLocked("saved", map[string]any{"rev": p.Rev, "by": u.Name, "url": pageURL(page)})
		rm.mu.Unlock()
		persistLiveRoom(s.Store, rm)
	}

	if isForm {
		http.Redirect(w, r, pageURL(page), http.StatusSeeOther)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"rev":    p.Rev,
		"page":   page,
		"url":    pageURL(page),
		"closed": req.Close,
	})
}

func (s *Server) liveDiscard(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == nil {
		http.Error(w, "Sign in first.", http.StatusUnauthorized)
		return
	}
	var req struct {
		Key string `json:"key"`
	}
	isForm := strings.Contains(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") ||
		strings.Contains(r.Header.Get("Content-Type"), "multipart/form-data")
	if isForm {
		req.Key = r.FormValue("key")
	} else if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, "Invalid discard request.", http.StatusBadRequest)
		return
	}
	h := hubFor(s.Store)
	h.mu.Lock()
	rm := h.rooms[req.Key]
	if rm != nil {
		delete(h.rooms, req.Key)
	}
	h.mu.Unlock()
	if rm == nil {
		if isForm {
			http.Redirect(w, r, "/s/live", http.StatusSeeOther)
			return
		}
		http.NotFound(w, r)
		return
	}
	rm.mu.Lock()
	page := rm.page
	if rm.flusher != nil {
		rm.flusher.Stop()
		rm.flusher = nil
	}
	rm.dirty = false
	rm.broadcastLocked("discarded", map[string]any{"by": u.Name, "url": pageURL(page)})
	rm.mu.Unlock()
	_, _ = s.w.Exec(`delete from live_rooms where key=?`, req.Key)

	if isForm {
		http.Redirect(w, r, pageURL(page), http.StatusSeeOther)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"discarded": true, "page": page, "url": pageURL(page)})
}
