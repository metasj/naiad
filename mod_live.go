//go:build !no_live

package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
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
// and on server shutdown, and saved into normal page history via the same
// 3-way merge and module Take/Wrote path as ordinary wiki saves.

const (
	liveSchema = `
create table if not exists live_rooms(
  key         text primary key,
  page        text not null,
  section     text not null default '',
  section_idx integer not null default 0,
  creator     text not null default '',
  text        text not null,
  base_text   text not null default '',
  version     integer not null,
  base_rev    integer not null,
  authors     text not null default '',
  updated     integer not null
);`
	liveMaxDocBytes       = 512 << 10        // 512 KB UTF-8 per live room (same limit on start and push)
	liveMaxStepLog        = 2000             // max step count kept per room
	liveMaxRoomStepBytes  = 2 << 20          // 2 MB kept steps per room
	liveMaxHubStepBytes   = 32 << 20         // 32 MB kept steps across all rooms
	liveMaxRooms          = 200              // server-wide ceiling on open brainstorming rooms
	liveMaxRoomsPerUser   = 5                // max open rooms created by one non-moderator account
	liveMaxClientIDLen    = 32               // max clientID length
	liveMaxCursorsPerRoom = 50               // max simultaneous active cursors per room
	liveMaxStreamsPerRoom = 50               // max concurrent SSE streams per room
	liveMaxStreamsPerUser = 10               // max concurrent SSE streams per account
	liveMaxSeenSeq        = 512              // recent idempotent push seqs remembered per room
	liveCursorTTL         = 30 * time.Second // inactive cursor expiry
	liveFlushDelay        = 2 * time.Second
	liveIdleActiveTTL     = 30 * time.Minute // runtime prune of untouched idle rooms (text == baseText)
	liveIdleRoomTTL       = 24 * time.Hour   // startup prune of untouched rooms
	liveEventBufSize      = 64
)

var livePalette = []string{
	"#1a5fb4", "#c01c28", "#26a269", "#a51d2d", "#813d9c", "#c64600", "#1c71d8", "#2ec27e",
}

func init() {
	register(Module{
		Name:    "live",
		Schema:  liveSchema,
		Start:   startLive,
		Stop:    stopLive,
		Deleted: liveDeleted,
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

// ---- UTF-16 CodeMirror ChangeSet application & minimal diff (pure Go, zero dependencies)
//
// CodeMirror ChangeSet.toJSON() encodes a full document sweep in UTF-16 code units:
//   - positive integer N: retain N UTF-16 units unchanged
//   - array [delLen, ...insertedLines]: delete delLen UTF-16 units and insert
//     strings.Join(insertedLines, "\n") (if len == 1, pure deletion; inserted line
//     elements must not contain embedded line breaks).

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
					if strings.ContainsAny(s, "\n\r") {
						return "", errors.New("inserted line must not contain line break")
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
		// Each UTF-16 code unit encodes at least 1 UTF-8 byte (BMP/ASCII) and at most 3
		// (or 4 per surrogate pair), so len(out) > liveMaxDocBytes guarantees >512 KB UTF-8
		// without halving the limit for ASCII documents.
		if len(out) > liveMaxDocBytes {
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

// diffChangeSet computes a canonical CodeMirror ChangeSet JSON transforming before into after
// in UTF-16 code units (used when a server-side 3-way merge updates a live room's text).
func diffChangeSet(before, after string) []json.RawMessage {
	a := utf16.Encode([]rune(before))
	b := utf16.Encode([]rune(after))
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	delLen := len(a) - pre - suf
	insUnits := b[pre : len(b)-suf]
	if delLen == 0 && len(insUnits) == 0 {
		if len(a) == 0 {
			return []json.RawMessage{}
		}
		return []json.RawMessage{json.RawMessage(strconv.Itoa(len(a)))}
	}
	var ops []json.RawMessage
	if pre > 0 {
		ops = append(ops, json.RawMessage(strconv.Itoa(pre)))
	}
	if len(insUnits) == 0 {
		ops = append(ops, json.RawMessage("["+strconv.Itoa(delLen)+"]"))
	} else {
		insStr := strings.ReplaceAll(string(utf16.Decode(insUnits)), "\r\n", "\n")
		insStr = strings.ReplaceAll(insStr, "\r", "\n")
		lines := strings.Split(insStr, "\n")
		arr := make([]any, 0, 1+len(lines))
		arr = append(arr, delLen)
		for _, ln := range lines {
			arr = append(arr, ln)
		}
		raw, _ := json.Marshal(arr)
		ops = append(ops, json.RawMessage(raw))
	}
	if suf > 0 {
		ops = append(ops, json.RawMessage(strconv.Itoa(suf)))
	}
	return ops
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
//
// Skips YAML frontmatter and CommonMark fenced code blocks (``` / ~~~) so lines
// starting with '#' inside code blocks are never mistaken for headings, and tracks
// 1-based heading indices so duplicate headings and renamed headings stay unambiguous.

type liveSection struct {
	Index int // 1-based ordinal among all ATX headings in the document
	Level int // 1..6
	Title string
	Start int // start byte offset in doc
	End   int // end byte offset (exclusive) in doc
}

func listLiveSections(doc string) []liveSection {
	head, _ := split(doc)
	pos := len(head)

	type rawHead struct {
		level int
		title string
		start int
	}
	var heads []rawHead
	var fenceChar byte
	var fenceLen int

	for pos < len(doc) {
		lineStart := pos
		nl := strings.IndexByte(doc[pos:], '\n')
		var line string
		if nl < 0 {
			line = doc[pos:]
			pos = len(doc)
		} else {
			line = doc[pos : pos+nl]
			pos = pos + nl + 1
		}
		line = strings.TrimRight(line, "\r")

		lead := 0
		for lead < len(line) && lead < 3 && line[lead] == ' ' {
			lead++
		}
		trimmed := line[lead:]
		if fenceChar != 0 {
			if len(trimmed) >= fenceLen && trimmed[0] == fenceChar {
				k := 0
				for k < len(trimmed) && trimmed[k] == fenceChar {
					k++
				}
				if k >= fenceLen && strings.Trim(trimmed[k:], " \t") == "" {
					fenceChar, fenceLen = 0, 0
				}
			}
			continue
		}
		if len(trimmed) >= 3 && (trimmed[0] == '`' || trimmed[0] == '~') {
			ch := trimmed[0]
			k := 0
			for k < len(trimmed) && trimmed[k] == ch {
				k++
			}
			if k >= 3 && (ch == '~' || !strings.ContainsRune(trimmed[k:], '`')) {
				fenceChar, fenceLen = ch, k
				continue
			}
		}

		if len(trimmed) == 0 || trimmed[0] != '#' {
			continue
		}
		lvl := 0
		for lvl < len(trimmed) && lvl < 6 && trimmed[lvl] == '#' {
			lvl++
		}
		if lvl < len(trimmed) && trimmed[lvl] != ' ' && trimmed[lvl] != '\t' {
			continue
		}
		rawTitle := strings.TrimSpace(trimmed[lvl:])
		if rawTitle != "" {
			end := len(rawTitle)
			for end > 0 && rawTitle[end-1] == '#' {
				end--
			}
			if end == 0 {
				rawTitle = ""
			} else if end < len(rawTitle) && (rawTitle[end-1] == ' ' || rawTitle[end-1] == '\t') {
				rawTitle = strings.TrimSpace(rawTitle[:end])
			}
		}
		if rawTitle != "" {
			heads = append(heads, rawHead{level: lvl, title: rawTitle, start: lineStart})
		}
	}

	out := make([]liveSection, 0, len(heads))
	for i, h := range heads {
		end := len(doc)
		for j := i + 1; j < len(heads); j++ {
			if heads[j].level <= h.level {
				end = heads[j].start
				break
			}
		}
		out = append(out, liveSection{
			Index: i + 1,
			Level: h.level,
			Title: h.title,
			Start: h.start,
			End:   end,
		})
	}
	return out
}

// findSectionRange locates the byte range [start, end) of the first Markdown section
// whose heading matches want (case-folded), skipping frontmatter and code fences.
func findSectionRange(doc, want string) (start, end int, ok bool) {
	sec, found := findLiveSection(doc, 0, want)
	if !found {
		return 0, 0, false
	}
	return sec.Start, sec.End, true
}

// findLiveSection locates a section by 1-based index (preferred when >0 so duplicate
// headings and renamed headings resolve deterministically) or by heading title fallback.
func findLiveSection(doc string, idx int, want string) (liveSection, bool) {
	secs := listLiveSections(doc)
	if idx >= 1 && idx <= len(secs) {
		if want == "" || fold(secs[idx-1].Title) == fold(want) || slug(secs[idx-1].Title) == slug(want) {
			return secs[idx-1], true
		}
	}
	if wantFold := fold(want); wantFold != "" {
		wantSlug := slug(want)
		for _, s := range secs {
			if fold(s.Title) == wantFold || slug(s.Title) == wantSlug {
				return s, true
			}
		}
	}
	if idx >= 1 && idx <= len(secs) {
		return secs[idx-1], true
	}
	return liveSection{}, false
}

// firstLiveHeading returns the first ATX heading title inside a section fragment (skipping fences).
func firstLiveHeading(fragment string) string {
	secs := listLiveSections(fragment)
	if len(secs) > 0 {
		return secs[0].Title
	}
	return ""
}

// spliceSectionAt replaces section (idx, want) in fullDoc with replacement while preserving
// surrounding blank-line boundaries cleanly.
func spliceSectionAt(fullDoc string, idx int, want, replacement string) (spliced string, replaced bool) {
	rep := strings.TrimRight(replacement, "\n") + "\n"
	if sec, ok := findLiveSection(fullDoc, idx, want); ok {
		tail := fullDoc[sec.End:]
		if tail != "" && !strings.HasSuffix(rep, "\n\n") {
			rep += "\n"
		}
		return fullDoc[:sec.Start] + rep + tail, true
	}
	base := strings.TrimRight(fullDoc, "\n")
	if base == "" {
		return rep, false
	}
	return base + "\n\n" + rep, false
}

func spliceSection(fullDoc, want, replacement string) string {
	out, _ := spliceSectionAt(fullDoc, 0, want, replacement)
	return out
}

// ---- In-memory room hub (keyed by *sql.DB writer so open()/Start() and Server share one hub)

type liveStep struct {
	Version  int               `json:"v"`
	ClientID string            `json:"clientID"`
	Seq      int               `json:"seq,omitempty"`
	Author   string            `json:"author"`
	Changes  []json.RawMessage `json:"changes"`
	bytes    int
}

func stepSizeBytes(ops []json.RawMessage) int {
	n := 64
	for _, raw := range ops {
		n += len(raw) + 16
	}
	return n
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
	mu         sync.Mutex
	key        string
	page       string
	section    string
	sectionIdx int
	creator    string
	text       string
	baseText   string
	version    int
	baseRev    int64
	baseOff    int // version of steps[0] - 1
	steps      []liveStep
	stepBytes  int
	seenSeq    map[string]int
	seenOrder  []string
	authors    map[string]bool
	cursors    map[string]*liveCursorState
	subs       map[chan liveSSEMsg]string // ch -> username
	updated    time.Time
	dirty      bool
	flusher    *time.Timer
}

func (r *liveRoom) hasChangesLocked() bool {
	return r.text != r.baseText
}

type liveHub struct {
	mu             sync.Mutex
	rooms          map[string]*liveRoom
	userStreams    map[string]int
	totalStepBytes int64
	loaded         bool
}

var liveHubs sync.Map // *sql.DB (st.w) -> *liveHub

func hubFor(st *Store) *liveHub {
	if st == nil || st.w == nil {
		return &liveHub{rooms: map[string]*liveRoom{}, userStreams: map[string]int{}}
	}
	if v, ok := liveHubs.Load(st.w); ok {
		return v.(*liveHub)
	}
	h := &liveHub{rooms: map[string]*liveRoom{}, userStreams: map[string]int{}}
	actual, _ := liveHubs.LoadOrStore(st.w, h)
	return actual.(*liveHub)
}

func liveRoomKey(page, section string) string {
	return liveRoomKeyAt(page, section, 0)
}

func liveRoomKeyAt(page, section string, sectionIdx int) string {
	k := fold(cleanTitle(page))
	if s := strings.TrimSpace(section); s != "" {
		k += "#" + fold(s)
		if sectionIdx > 1 {
			k += "#" + strconv.Itoa(sectionIdx)
		}
	} else if sectionIdx > 0 {
		k += "#" + strconv.Itoa(sectionIdx)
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
			// Slow reader: close the channel so EventSource reconnects and fetches
			// missing steps from /s/live/state?since=... instead of silently skipping.
			delete(r.subs, ch)
			close(ch)
		}
	}
}

func (r *liveRoom) closeSubsLocked() {
	for ch := range r.subs {
		delete(r.subs, ch)
		close(ch)
	}
}

func (r *liveRoom) recordSeqLocked(clientID string, seq, ver int) {
	if clientID == "" || seq <= 0 {
		return
	}
	if r.seenSeq == nil {
		r.seenSeq = map[string]int{}
	}
	k := clientID + ":" + strconv.Itoa(seq)
	if _, exists := r.seenSeq[k]; exists {
		return
	}
	r.seenSeq[k] = ver
	r.seenOrder = append(r.seenOrder, k)
	for len(r.seenOrder) > liveMaxSeenSeq {
		drop := r.seenOrder[0]
		r.seenOrder = r.seenOrder[1:]
		delete(r.seenSeq, drop)
	}
}

// appendStepLocked appends a step to r and enforces per-room step count and byte caps.
// Returns the net delta in stepBytes so the hub can update totalStepBytes.
func (r *liveRoom) appendStepLocked(st liveStep) int {
	st.bytes = stepSizeBytes(st.Changes)
	r.steps = append(r.steps, st)
	r.stepBytes += st.bytes
	delta := st.bytes
	for len(r.steps) > liveMaxStepLog || (r.stepBytes > liveMaxRoomStepBytes && len(r.steps) > 1) {
		evicted := r.steps[0].bytes
		r.steps = r.steps[1:]
		r.baseOff++
		r.stepBytes -= evicted
		delta -= evicted
	}
	// If even a single kept step exceeds liveMaxRoomStepBytes, drop it so clients resync via 410.
	if r.stepBytes > liveMaxRoomStepBytes && len(r.steps) == 1 {
		evicted := r.steps[0].bytes
		r.steps = nil
		r.baseOff++
		r.stepBytes = 0
		delta -= evicted
	}
	if len(r.steps) > 0 && cap(r.steps) > len(r.steps)*2+32 {
		r.steps = append([]liveStep(nil), r.steps...)
	}
	return delta
}

// enforceHubStepCap trims oldest steps from the heaviest rooms when totalStepBytes > liveMaxHubStepBytes.
func (h *liveHub) enforceHubStepCap(delta int) {
	h.mu.Lock()
	h.totalStepBytes += int64(delta)
	if h.totalStepBytes < 0 {
		h.totalStepBytes = 0
	}
	if h.totalStepBytes <= liveMaxHubStepBytes {
		h.mu.Unlock()
		return
	}
	rooms := make([]*liveRoom, 0, len(h.rooms))
	for _, rm := range h.rooms {
		rooms = append(rooms, rm)
	}
	h.mu.Unlock()

	var freed int64
	for _, rm := range rooms {
		rm.mu.Lock()
		for len(rm.steps) > 0 && rm.stepBytes > liveMaxRoomStepBytes/4 {
			ev := rm.steps[0].bytes
			rm.steps = rm.steps[1:]
			rm.baseOff++
			rm.stepBytes -= ev
			freed += int64(ev)
		}
		if len(rm.steps) == 0 {
			rm.steps = nil
		}
		rm.mu.Unlock()
	}
	h.mu.Lock()
	h.totalStepBytes -= freed
	if h.totalStepBytes < 0 {
		h.totalStepBytes = 0
	}
	// If still above cap, trim all remaining step logs cleanly (clients fall back to 410 full resync).
	if h.totalStepBytes > liveMaxHubStepBytes {
		var more int64
		for _, rm := range h.rooms {
			rm.mu.Lock()
			more += int64(rm.stepBytes)
			rm.baseOff = rm.version
			rm.steps = nil
			rm.stepBytes = 0
			rm.mu.Unlock()
		}
		h.totalStepBytes -= more
		if h.totalStepBytes < 0 {
			h.totalStepBytes = 0
		}
	}
	h.mu.Unlock()
}

func persistLiveRoom(st *Store, r *liveRoom) {
	r.mu.Lock()
	if !r.dirty {
		r.mu.Unlock()
		return
	}
	key, page, section, secIdx, creator := r.key, r.page, r.section, r.sectionIdx, r.creator
	txt, baseTxt, ver, baseRev := r.text, r.baseText, r.version, r.baseRev
	authors := strings.Join(r.authorListLocked(), ",")
	upd := r.updated.Unix()
	r.dirty = false
	r.mu.Unlock()

	_, _ = st.w.Exec(
		`insert into live_rooms(key, page, section, section_idx, creator, text, base_text, version, base_rev, authors, updated)
		 values(?,?,?,?,?,?,?,?,?,?,?)
		 on conflict(key) do update set
		   page=excluded.page, section=excluded.section, section_idx=excluded.section_idx,
		   creator=excluded.creator, text=excluded.text, base_text=excluded.base_text,
		   version=excluded.version, base_rev=excluded.base_rev, authors=excluded.authors, updated=excluded.updated`,
		key, page, section, secIdx, creator, txt, baseTxt, ver, baseRev, authors, upd,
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

// pruneIdleLocked closes untouched rooms (text == baseText) that have been idle with no active editors.
func (h *liveHub) pruneIdleLocked(st *Store, now time.Time, ttl time.Duration) {
	for k, rm := range h.rooms {
		rm.mu.Lock()
		active := max(len(rm.activeCursorsLocked(now)), len(rm.subs))
		idle := active == 0 && !rm.hasChangesLocked() && now.Sub(rm.updated) > ttl
		if idle {
			if rm.flusher != nil {
				rm.flusher.Stop()
				rm.flusher = nil
			}
			h.totalStepBytes -= int64(rm.stepBytes)
			if h.totalStepBytes < 0 {
				h.totalStepBytes = 0
			}
			rm.closeSubsLocked()
			delete(h.rooms, k)
			rm.mu.Unlock()
			if st != nil && st.w != nil {
				_, _ = st.w.Exec(`delete from live_rooms where key=?`, k)
			}
			continue
		}
		rm.mu.Unlock()
	}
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
	rows, err := tx.Query(`select key from live_rooms where key=? or key like ?`, oldFold, oldFold+"#%")
	if err != nil {
		return err
	}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			rows.Close()
			return err
		}
		if key == oldFold || strings.HasPrefix(key, oldFold+"#") {
			pairs = append(pairs, pair{oldKey: key, newKey: newFold + strings.TrimPrefix(key, oldFold)})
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
			r.key = newFold + strings.TrimPrefix(r.key, oldFold)
			h.rooms[r.key] = r
			r.mu.Unlock()
		}
		h.mu.Unlock()
		return true
	})
	return nil
}

// liveDeleted closes and removes any open live rooms when their page is deleted.
func liveDeleted(st *Store, p *Page) {
	if st == nil || p == nil || p.Title == "" {
		return
	}
	want := fold(cleanTitle(p.Title))
	h := hubFor(st)
	var doomed []*liveRoom
	h.mu.Lock()
	for k, rm := range h.rooms {
		if k == want || strings.HasPrefix(k, want+"#") {
			doomed = append(doomed, rm)
			delete(h.rooms, k)
		}
	}
	h.mu.Unlock()
	for _, rm := range doomed {
		rm.mu.Lock()
		if rm.flusher != nil {
			rm.flusher.Stop()
			rm.flusher = nil
		}
		rm.dirty = false
		stepB := int64(rm.stepBytes)
		rm.stepBytes = 0
		rm.steps = nil
		rm.broadcastLocked("closed", map[string]any{"rev": p.Rev, "by": "moderator", "deleted": true})
		rm.closeSubsLocked()
		rm.mu.Unlock()
		h.mu.Lock()
		h.totalStepBytes -= stepB
		if h.totalStepBytes < 0 {
			h.totalStepBytes = 0
		}
		h.mu.Unlock()
	}
	_, _ = st.w.Exec(`delete from live_rooms where key=? or key like ?`, want, want+"#%")
}

// stopLive flushes all dirty rooms to SQLite and closes open SSE streams immediately
// so server Shutdown never loses the last 2s of edits or blocks for 10s on SSE connections.
func stopLive(st *Store) {
	if st == nil || st.w == nil {
		return
	}
	h := hubFor(st)
	h.mu.Lock()
	rooms := make([]*liveRoom, 0, len(h.rooms))
	for _, rm := range h.rooms {
		rooms = append(rooms, rm)
	}
	h.mu.Unlock()
	for _, rm := range rooms {
		rm.mu.Lock()
		if rm.flusher != nil {
			rm.flusher.Stop()
			rm.flusher = nil
		}
		rm.closeSubsLocked()
		rm.mu.Unlock()
		persistLiveRoom(st, rm)
	}
}

func startLive(st *Store) error {
	// Migrate existing databases that predate newer live_rooms columns.
	_, _ = st.w.Exec(`alter table live_rooms add column base_text text not null default ''`)
	_, _ = st.w.Exec(`alter table live_rooms add column section_idx integer not null default 0`)
	_, _ = st.w.Exec(`alter table live_rooms add column creator text not null default ''`)

	h := hubFor(st)
	rows, err := st.r.Query(`select key, page, section, section_idx, creator, text, base_text, version, base_rev, authors, updated from live_rooms`)
	if err != nil {
		return err
	}
	defer rows.Close()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.loaded = true
	for rows.Next() {
		var key, page, section, creator, txt, baseTxt, authCSV string
		var secIdx, ver int
		var baseRev, upd int64
		if rows.Scan(&key, &page, &section, &secIdx, &creator, &txt, &baseTxt, &ver, &baseRev, &authCSV, &upd) != nil {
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
			key:        key,
			page:       page,
			section:    section,
			sectionIdx: secIdx,
			creator:    creator,
			text:       txt,
			baseText:   baseTxt,
			version:    ver,
			baseRev:    baseRev,
			baseOff:    ver,
			seenSeq:    map[string]int{},
			authors:    authors,
			cursors:    map[string]*liveCursorState{},
			subs:       map[chan liveSSEMsg]string{},
			updated:    time.Unix(upd, 0),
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

// livePageVisible returns false if the page does not exist or is deleted (unless u is a moderator).
func (s *Server) livePageVisible(page string, u *User) bool {
	if u == nil {
		return false
	}
	p, err := s.find(page)
	if err != nil {
		return false
	}
	return !p.Deleted || u.Moderator
}

func (s *Server) checkLivePush(u *User, page, baseText, nextText string) error {
	for _, fn := range livePushChecks {
		if err := fn(s, u, page, baseText, nextText); err != nil {
			return err
		}
	}
	return nil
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

func liveData(s *Server, _ *http.Request, u *User, name string, d map[string]any) error {
	// Show live rooms & unsaved drafts only to signed-in editors (13.11).
	if name != "view" || u == nil {
		return nil
	}
	p, ok := d["P"].(*Page)
	if !ok || p == nil || p.Title == "" || (p.Deleted && !u.Moderator) {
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
	SectionIdx int      `json:"sectionIndex,omitempty"`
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
	if u == nil {
		if r.FormValue("format") == "json" || strings.Contains(r.Header.Get("Accept"), "application/json") {
			http.Error(w, "Sign in first.", http.StatusUnauthorized)
			return
		}
		http.Redirect(w, r, "/s/login?next=/s/live", http.StatusSeeOther)
		return
	}
	h := hubFor(s.Store)
	wantPage := fold(cleanTitle(r.FormValue("page")))
	now := time.Now()

	h.mu.Lock()
	h.pruneIdleLocked(s.Store, now, liveIdleActiveTTL)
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
			SectionIdx: rm.sectionIdx,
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
			if rm.HasChanges {
				fmt.Fprintf(&sb, `<form class=in method=post action="/s/live/save"><input type=hidden name=key value="%s"><input type=hidden name=close value="1"><button>Approve &amp; save</button></form>`, esc(rm.Key))
			}
			fmt.Fprintf(&sb, `<form class=in method=post action="/s/live/discard"><input type=hidden name=key value="%s"><button>Discard</button></form>`, esc(rm.Key))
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
		Page         string `json:"page"`
		Section      string `json:"section"`
		SectionIndex int    `json:"sectionIndex"`
		Key          string `json:"key"`
		Text         string `json:"text"`
		Base         int64  `json:"base"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, liveMaxDocBytes+8192)).Decode(&req); err != nil {
		http.Error(w, "Invalid request.", http.StatusBadRequest)
		return
	}
	// Allow joining an existing room directly by key (e.g. after heading rename).
	h := hubFor(s.Store)
	if req.Key != "" {
		if existing := s.getLiveRoom(req.Key); existing != nil {
			if !s.livePageVisible(existing.page, u) {
				http.NotFound(w, r)
				return
			}
			if err := s.checkLivePush(u, existing.page, existing.baseText, existing.text); err != nil {
				var refused Refused
				if errors.As(err, &refused) {
					http.Error(w, err.Error(), http.StatusForbidden)
					return
				}
				fail(w, err)
				return
			}
			existing.mu.Lock()
			existing.authors[u.Name] = true
			resp := liveStartPayloadLocked(existing, u.Name, false)
			existing.mu.Unlock()
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
	}

	page := cleanTitle(req.Page)
	if page == "" {
		http.Error(w, "Page title is required.", http.StatusBadRequest)
		return
	}
	// Require an existing, visible page (13.12: refuse titles without a page).
	p, err := s.load(page)
	if err != nil || (p.Deleted && !u.Moderator) {
		http.Error(w, "Save this page once before starting a live session.", http.StatusNotFound)
		return
	}
	if p.Deleted {
		http.Error(w, "Restore this page before starting a live session.", http.StatusBadRequest)
		return
	}
	page = p.Title

	section := strings.TrimSpace(req.Section)
	secIdx := req.SectionIndex
	savedText := p.Text
	initText := p.Text
	baseRev := p.Rev
	if req.Text != "" && req.Base == p.Rev {
		initText = req.Text
	}
	if section != "" || secIdx > 0 {
		sec, ok := findLiveSection(initText, secIdx, section)
		if !ok {
			http.Error(w, "Section heading not found on this page.", http.StatusNotFound)
			return
		}
		section = sec.Title
		secIdx = sec.Index
		initText = initText[sec.Start:sec.End]
		if ssec, sok := findLiveSection(savedText, secIdx, section); sok {
			savedText = savedText[ssec.Start:ssec.End]
		} else {
			savedText = initText
		}
	}
	if len(initText) > liveMaxDocBytes {
		http.Error(w, "Page is too large for a live session (max 512 KB).", http.StatusRequestEntityTooLarge)
		return
	}

	// Compute key: distinguish duplicate headings by 1-based index when not the first occurrence.
	keyIdx := 0
	if secIdx > 0 {
		secs := listLiveSections(p.Text)
		occ := 0
		for i := 0; i < secIdx && i < len(secs); i++ {
			if fold(secs[i].Title) == fold(section) {
				occ++
			}
		}
		if occ > 1 {
			keyIdx = secIdx
		}
	}
	key := liveRoomKeyAt(page, section, keyIdx)

	// Enforce account push/moderation checks before opening or joining a room (13.11).
	if err := s.checkLivePush(u, page, savedText, initText); err != nil {
		var refused Refused
		if errors.As(err, &refused) {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		fail(w, err)
		return
	}

	now := time.Now()
	h.mu.Lock()
	h.pruneIdleLocked(s.Store, now, liveIdleActiveTTL)
	rm, exists := h.rooms[key]
	created := false
	if !exists {
		if len(h.rooms) >= liveMaxRooms {
			h.mu.Unlock()
			http.Error(w, "Too many live sessions open right now.", http.StatusTooManyRequests)
			return
		}
		if !u.Moderator {
			owned := 0
			for _, other := range h.rooms {
				other.mu.Lock()
				if other.creator == u.Name {
					owned++
				}
				other.mu.Unlock()
			}
			if owned >= liveMaxRoomsPerUser {
				h.mu.Unlock()
				http.Error(w, fmt.Sprintf("You already have %d live sessions open. Save or close one before starting another.", liveMaxRoomsPerUser), http.StatusTooManyRequests)
				return
			}
		}
		rm = &liveRoom{
			key:        key,
			page:       page,
			section:    section,
			sectionIdx: secIdx,
			creator:    u.Name,
			text:       initText,
			baseText:   savedText,
			version:    0,
			baseRev:    baseRev,
			baseOff:    0,
			seenSeq:    map[string]int{},
			authors:    map[string]bool{u.Name: true},
			cursors:    map[string]*liveCursorState{},
			subs:       map[chan liveSSEMsg]string{},
			updated:    now,
			dirty:      true,
		}
		h.rooms[key] = rm
		created = true
		h.mu.Unlock()
		persistLiveRoom(s.Store, rm)
	} else {
		h.mu.Unlock()
		rm.mu.Lock()
		rm.authors[u.Name] = true
		rm.mu.Unlock()
	}

	rm.mu.Lock()
	resp := liveStartPayloadLocked(rm, u.Name, created)
	rm.mu.Unlock()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(resp)
}

func liveStartPayloadLocked(rm *liveRoom, me string, created bool) map[string]any {
	return map[string]any{
		"key":          rm.key,
		"page":         rm.page,
		"section":      rm.section,
		"sectionIndex": rm.sectionIdx,
		"version":      rm.version,
		"text":         rm.text,
		"baseRev":      rm.baseRev,
		"created":      created,
		"hasChanges":   rm.hasChangesLocked(),
		"authors":      rm.authorListLocked(),
		"cursors":      rm.activeCursorsLocked(time.Now()),
		"me":           me,
		"color":        colorForUser(me),
	}
}

func (s *Server) getLiveRoom(key string) *liveRoom {
	h := hubFor(s.Store)
	h.mu.Lock()
	rm := h.rooms[key]
	h.mu.Unlock()
	return rm
}

func (s *Server) liveDiff(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == nil {
		http.Error(w, "Sign in first.", http.StatusUnauthorized)
		return
	}
	key := r.FormValue("key")
	rm := s.getLiveRoom(key)
	if rm == nil || !s.livePageVisible(rm.page, u) {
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
	u := s.user(r)
	if u == nil {
		http.Error(w, "Sign in first.", http.StatusUnauthorized)
		return
	}
	key := r.FormValue("key")
	rm := s.getLiveRoom(key)
	if rm == nil || !s.livePageVisible(rm.page, u) {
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
		"key":          rm.key,
		"page":         rm.page,
		"section":      rm.section,
		"sectionIndex": rm.sectionIdx,
		"version":      rm.version,
		"text":         rm.text,
		"baseRev":      rm.baseRev,
		"authors":      rm.authorListLocked(),
		"cursors":      rm.activeCursorsLocked(time.Now()),
	})
}

func (s *Server) liveEvents(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == nil {
		http.Error(w, "Sign in first.", http.StatusUnauthorized)
		return
	}
	key := r.FormValue("key")
	rm := s.getLiveRoom(key)
	if rm == nil || !s.livePageVisible(rm.page, u) {
		http.NotFound(w, r)
		return
	}

	h := hubFor(s.Store)
	h.mu.Lock()
	if h.userStreams[u.Name] >= liveMaxStreamsPerUser {
		h.mu.Unlock()
		http.Error(w, "Too many live event streams open for this account.", http.StatusTooManyRequests)
		return
	}
	h.userStreams[u.Name]++
	h.mu.Unlock()
	releaseUserStream := func() {
		h.mu.Lock()
		h.userStreams[u.Name]--
		if h.userStreams[u.Name] <= 0 {
			delete(h.userStreams, u.Name)
		}
		h.mu.Unlock()
	}

	ch := make(chan liveSSEMsg, liveEventBufSize)
	rm.mu.Lock()
	if len(rm.subs) >= liveMaxStreamsPerRoom {
		rm.mu.Unlock()
		releaseUserStream()
		http.Error(w, "Too many live event streams open in this room.", http.StatusTooManyRequests)
		return
	}
	rm.subs[ch] = u.Name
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
		releaseUserStream()
	}()

	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("X-Accel-Buffering", "no")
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
		Seq      int               `json:"seq"`
		Changes  []json.RawMessage `json:"changes"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, liveMaxDocBytes+16384)).Decode(&req); err != nil {
		http.Error(w, "Invalid push payload.", http.StatusBadRequest)
		return
	}
	if req.ClientID == "" || len(req.ClientID) > liveMaxClientIDLen {
		http.Error(w, "Invalid clientID.", http.StatusBadRequest)
		return
	}
	rm := s.getLiveRoom(req.Key)
	if rm == nil || !s.livePageVisible(rm.page, u) {
		http.NotFound(w, r)
		return
	}

	rm.mu.Lock()
	// Idempotent repeat recognition (13.10): if this exact (clientID, seq) was already
	// applied (e.g. HTTP ACK was lost), return its assigned version without re-applying.
	if req.Seq > 0 && rm.seenSeq != nil {
		if prevVer, dup := rm.seenSeq[req.ClientID+":"+strconv.Itoa(req.Seq)]; dup {
			rm.mu.Unlock()
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_ = json.NewEncoder(w).Encode(map[string]any{"version": prevVer, "seq": req.Seq, "duplicate": true})
			return
		}
	}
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
	// Check new-account / held-account protections before accepting the push (13.11).
	if err := s.checkLivePush(u, rm.page, rm.baseText, nextText); err != nil {
		rm.mu.Unlock()
		var refused Refused
		if errors.As(err, &refused) {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		fail(w, err)
		return
	}

	rm.text = nextText
	rm.version++
	rm.updated = time.Now()
	rm.authors[u.Name] = true
	rm.recordSeqLocked(req.ClientID, req.Seq, rm.version)
	step := liveStep{
		Version:  rm.version,
		ClientID: req.ClientID,
		Seq:      req.Seq,
		Author:   u.Name,
		Changes:  req.Changes,
	}
	deltaBytes := rm.appendStepLocked(step)
	rm.broadcastLocked("step", step)
	rm.scheduleFlushLocked(s.Store)
	ver := rm.version
	rm.mu.Unlock()

	hubFor(s.Store).enforceHubStepCap(deltaBytes)

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"version": ver, "seq": req.Seq})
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
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil || req.ClientID == "" || len(req.ClientID) > liveMaxClientIDLen {
		http.Error(w, "Invalid cursor payload.", http.StatusBadRequest)
		return
	}
	rm := s.getLiveRoom(req.Key)
	if rm == nil || !s.livePageVisible(rm.page, u) {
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
		// Prune expired cursors first, then enforce per-room cursor cap (13.12).
		rm.activeCursorsLocked(now)
		if _, exists := rm.cursors[req.ClientID]; !exists && len(rm.cursors) >= liveMaxCursorsPerRoom {
			rm.mu.Unlock()
			http.Error(w, "Too many active cursors in this room.", http.StatusTooManyRequests)
			return
		}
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
	page, section, secIdx, txt, baseRev := rm.page, rm.section, rm.sectionIdx, rm.text, rm.baseRev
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
	if section != "" || secIdx > 0 {
		// 13.3 + 13.4: Splice the room's section into the BASE revision (not latest!) so
		// s.save runs a true 3-way merge against external edits to the same or other sections,
		// and never overwrites Bob's concurrent paragraph without merging or raising 409.
		cur, err := s.find(page)
		if err != nil || cur.Deleted {
			http.Error(w, "This page no longer exists.", http.StatusNotFound)
			return
		}
		baseFull, err := s.baseText(cur.ID, cur.Rev, baseRev)
		if err != nil {
			http.Error(w, ErrConflict.Error(), http.StatusConflict)
			return
		}
		saveText, _ = spliceSectionAt(baseFull, secIdx, section, txt)
		saveBase = baseRev
	} else if cur, err := s.find(page); err == nil && !cur.Deleted && saveBase == 0 {
		saveBase = cur.Rev
	}

	// 13.11: Follow the exact same Take -> save -> error-translation -> Wrote path as write() in web.go.
	var p *Page
	var held bool
	var err error
	for _, m := range modules {
		if m.Take == nil {
			continue
		}
		if kept, e := m.Take(s, u, page, saveText, comment, saveBase); kept || e != nil {
			held = kept
			p, err = &Page{Title: cleanTitle(page), Rev: saveBase}, e
			break
		}
	}
	if p == nil {
		p, _, err = s.save(page, saveText, u.Name, comment, saveBase)
	}
	switch {
	case errors.Is(err, ErrConflict):
		if h, ok := err.(http.Handler); ok && r.Header.Get("X-Editor") != "" {
			h.ServeHTTP(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusConflict)
		return
	case err == ErrTitle || err == ErrDeleted:
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	case errors.As(err, new(Refused)):
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	case err != nil:
		fail(w, err)
		return
	}

	if held {
		if isForm {
			http.Redirect(w, r, pageURL(page), http.StatusSeeOther)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{"held": true, "page": page, "url": pageURL(page)})
		return
	}

	for _, m := range modules {
		if m.Wrote != nil {
			if werr := m.Wrote(s, r, u, p); werr != nil {
				log.Print(werr)
			}
		}
	}

	// 13.1 + 13.4: Read back the actual saved (possibly 3-way merged) text and track any
	// renamed heading so a second save never undoes external edits or duplicates a section!
	mergedFull, _, _ := s.text(p.Rev)
	mergedRoomText := mergedFull
	newSection := section
	newSecIdx := secIdx
	if section != "" || secIdx > 0 {
		renamed := firstLiveHeading(txt)
		wantHeading := section
		if renamed != "" {
			wantHeading = renamed
		}
		if sec, ok := findLiveSection(mergedFull, secIdx, wantHeading); ok {
			mergedRoomText = mergedFull[sec.Start:sec.End]
			newSection = sec.Title
			newSecIdx = sec.Index
		} else {
			mergedRoomText = txt
			if renamed != "" {
				newSection = renamed
			}
		}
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
		stepB := int64(rm.stepBytes)
		rm.stepBytes = 0
		rm.steps = nil
		rm.baseRev = p.Rev
		rm.baseText = mergedRoomText
		rm.section = newSection
		rm.sectionIdx = newSecIdx
		rm.dirty = false
		rm.broadcastLocked("closed", map[string]any{"rev": p.Rev, "by": u.Name, "url": pageURL(page)})
		rm.closeSubsLocked()
		rm.mu.Unlock()
		h.mu.Lock()
		h.totalStepBytes -= stepB
		if h.totalStepBytes < 0 {
			h.totalStepBytes = 0
		}
		h.mu.Unlock()
		_, _ = s.w.Exec(`delete from live_rooms where key=?`, req.Key)
	} else {
		var deltaBytes int
		rm.mu.Lock()
		rm.baseRev = p.Rev
		rm.baseText = mergedRoomText
		rm.section = newSection
		rm.sectionIdx = newSecIdx
		// If 3-way merge brought in external edits, push them into the room as an ordinary OT step
		// while preserving any concurrent live keystrokes made while s.save was running.
		target := rm.text
		if mergedRoomText != txt {
			if rm.text == txt {
				target = mergedRoomText
			} else if m, merr := merge(p.Rev, txt, mergedRoomText, rm.text); merr == nil {
				target = m
			} else {
				target = mergedRoomText
			}
		}
		if target != rm.text && len(target) <= liveMaxDocBytes {
			cs := diffChangeSet(rm.text, target)
			rm.text = target
			rm.version++
			rm.updated = time.Now()
			step := liveStep{
				Version:  rm.version,
				ClientID: "",
				Author:   u.Name,
				Changes:  cs,
			}
			deltaBytes = rm.appendStepLocked(step)
			rm.broadcastLocked("step", step)
		}
		rm.dirty = true
		rm.broadcastLocked("saved", map[string]any{
			"rev":          p.Rev,
			"by":           u.Name,
			"url":          pageURL(page),
			"section":      rm.section,
			"sectionIndex": rm.sectionIdx,
			"version":      rm.version,
		})
		rm.mu.Unlock()
		if deltaBytes != 0 {
			hubFor(s.Store).enforceHubStepCap(deltaBytes)
		}
		persistLiveRoom(s.Store, rm)
	}

	if isForm {
		http.Redirect(w, r, pageURL(page), http.StatusSeeOther)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"rev":          p.Rev,
		"page":         page,
		"url":          pageURL(page),
		"section":      newSection,
		"sectionIndex": newSecIdx,
		"closed":       req.Close,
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
	rm := s.getLiveRoom(req.Key)
	if rm == nil || !s.livePageVisible(rm.page, u) {
		if isForm {
			http.Redirect(w, r, "/s/live", http.StatusSeeOther)
			return
		}
		http.NotFound(w, r)
		return
	}
	h := hubFor(s.Store)
	h.mu.Lock()
	delete(h.rooms, req.Key)
	h.mu.Unlock()

	rm.mu.Lock()
	page := rm.page
	if rm.flusher != nil {
		rm.flusher.Stop()
		rm.flusher = nil
	}
	stepB := int64(rm.stepBytes)
	rm.stepBytes = 0
	rm.steps = nil
	rm.dirty = false
	rm.broadcastLocked("discarded", map[string]any{"by": u.Name})
	rm.closeSubsLocked()
	rm.mu.Unlock()

	h.mu.Lock()
	h.totalStepBytes -= stepB
	if h.totalStepBytes < 0 {
		h.totalStepBytes = 0
	}
	h.mu.Unlock()

	_, _ = s.w.Exec(`delete from live_rooms where key=?`, req.Key)
	if isForm {
		http.Redirect(w, r, pageURL(page), http.StatusSeeOther)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"discarded": true, "page": page})
}
