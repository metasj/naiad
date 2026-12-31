//go:build !no_live

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"
)

func TestLiveApplyChangeSetUTF16(t *testing.T) {
	// "Hello 😀 world" has 14 UTF-16 code units (emoji 😀 = 2 code units).
	doc := "Hello 😀 world"
	var ops []json.RawMessage
	if err := json.Unmarshal([]byte(`[9,[5,"Naiad"]]`), &ops); err != nil {
		t.Fatal(err)
	}
	got, err := applyChangeSet(doc, ops)
	if err != nil || got != "Hello 😀 Naiad" {
		t.Fatalf("applyChangeSet emoji = %q, %v", got, err)
	}

	// Multi-line insertion.
	var ops2 []json.RawMessage
	_ = json.Unmarshal([]byte(`[[0,"Line 1","Line 2"],14]`), &ops2)
	got2, err := applyChangeSet(got, ops2)
	if err != nil || got2 != "Line 1\nLine 2Hello 😀 Naiad" {
		t.Fatalf("multiline insert = %q, %v", got2, err)
	}

	// Out-of-bounds length mismatch is rejected cleanly.
	var bad []json.RawMessage
	_ = json.Unmarshal([]byte(`[99]`), &bad)
	if _, err := applyChangeSet(doc, bad); err == nil {
		t.Error("expected error on length mismatch")
	}

	// diffChangeSet round-trips with emoji and line breaks.
	before := "One 😀\nTwo\nThree\n"
	after := "One 😀\nTWO CHANGED\nThree\nFour\n"
	cs := diffChangeSet(before, after)
	applied, err := applyChangeSet(before, cs)
	if err != nil || applied != after {
		t.Fatalf("diffChangeSet roundtrip = %q, %v (want %q)", applied, err, after)
	}
}

func TestLiveSectionSliceAndSplice(t *testing.T) {
	doc := "# Notes\n\nIntro.\n\n## Ideas\n\n- A\n- B\n\n## Actions\n\n- Do X\n"
	sec, ok := resolveLiveSection(doc, 0, "Ideas")
	if !ok {
		t.Fatal("section Ideas not found")
	}
	if got := doc[sec.Start:sec.End]; got != "## Ideas\n\n- A\n- B\n\n" {
		t.Fatalf("slice = %q", got)
	}
	updated, from, to := spliceLive(doc, "", -1, 0, "Ideas", "## Ideas\n\n- A\n- B\n- C")
	if updated[from:to] != "## Ideas\n\n- A\n- B\n- C\n\n" || !strings.Contains(updated, "- C\n\n## Actions\n\n- Do X\n") || !strings.Contains(updated, "Intro.") {
		t.Fatalf("spliced doc mismatch:\n%s", updated)
	}
}

func TestLiveScratchpadFlowSectionSpliceAndRestartRecovery(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)
	bob := account(t, s, "bob", false)

	// Seed a page with two sections.
	_, _, err := s.save("Brainstorm", "# Brainstorm\n\n## Ideas\n\n- One\n\n## Logistics\n\n- Room 4\n", "ann", "init", 0)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Ann starts a section-scoped live session on "## Ideas".
	w, body := do("POST", "/s/live/start", ann, `{"page":"Brainstorm","section":"Ideas"}`, "Content-Type", "application/json")
	if w.StatusCode != 200 {
		t.Fatalf("start live: %d %s", w.StatusCode, body)
	}
	var started struct {
		Key     string `json:"key"`
		Version int    `json:"version"`
		Text    string `json:"text"`
	}
	if err := json.Unmarshal([]byte(body), &started); err != nil || started.Key == "" || !strings.Contains(started.Text, "- One") {
		t.Fatalf("bad start response: %s", body)
	}

	// Signed-in room list shows the open session.
	if w, lst := do("GET", "/s/live?page=Brainstorm&format=json", ann, ""); w.StatusCode != 200 || !strings.Contains(lst, `"Ideas"`) {
		t.Fatalf("live list failed: %d %s", w.StatusCode, lst)
	}

	// 2. Ann pushes an edit at v0 -> v1; Bob pushes stale v0 -> gets 409 with missing step!
	nLen := len(started.Text)
	annPush := `{"key":` + jsonStr(started.Key) + `,"version":0,"clientID":"ann1","seq":1,"changes":[` + strconv.Itoa(nLen) + `,[0,"- Two",""]]}`
	if w, out := do("POST", "/s/live/push", ann, annPush); w.StatusCode != 200 || !strings.Contains(out, `"version":1`) {
		t.Fatalf("ann push: %d %s", w.StatusCode, out)
	}
	bobStale := `{"key":` + jsonStr(started.Key) + `,"version":0,"clientID":"bob1","seq":1,"changes":[` + strconv.Itoa(nLen) + `,[0,"- Three",""]]}`
	if w, out := do("POST", "/s/live/push", bob, bobStale); w.StatusCode != 409 || !strings.Contains(out, `"steps"`) {
		t.Fatalf("bob stale push: got %d %s, want 409 with steps", w.StatusCode, out)
	}
	// Bob rebases and pushes at v1 -> v2.
	bobRebased := `{"key":` + jsonStr(started.Key) + `,"version":1,"clientID":"bob1","seq":2,"changes":[` + strconv.Itoa(nLen+6) + `,[0,"- Three",""]]}`
	if w, out := do("POST", "/s/live/push", bob, bobRebased); w.StatusCode != 200 || !strings.Contains(out, `"version":2`) {
		t.Fatalf("bob rebased push: %d %s", w.StatusCode, out)
	}

	// 3. Cursor update succeeds and is visible in state.
	if w, _ := do("POST", "/s/live/cursor", bob, `{"key":`+jsonStr(started.Key)+`,"clientID":"bob1","from":2,"to":8}`); w.StatusCode != 204 {
		t.Fatalf("cursor update: %d", w.StatusCode)
	}

	// 4. Simulate crash/restart recovery: flush to SQLite, drop in-memory hub, reload via startLive.
	rm := s.getLiveRoom(started.Key)
	persistLiveRoom(s.Store, rm)
	liveHubs.Delete(s.Store.w)
	if err := startLive(s.Store); err != nil {
		t.Fatal(err)
	}
	if w, st := do("GET", "/s/live/state?key="+url.QueryEscape(started.Key), ann, ""); w.StatusCode != 200 || !strings.Contains(st, "- Two") || !strings.Contains(st, "- Three") {
		t.Fatalf("recovered room state mismatch: %d %s", w.StatusCode, st)
	}

	// 5. Meanwhile someone edits "## Logistics" outside the live room — saving the live section
	// splices "## Ideas" cleanly while preserving the outside edit!
	cur, _ := s.load("Brainstorm")
	_, _, err = s.save("Brainstorm", strings.ReplaceAll(cur.Text, "Room 4", "Room 9"), "bob", "move room", cur.Rev)
	if err != nil {
		t.Fatal(err)
	}

	// Mid-session checkpoint save (close: false) keeps room open and writes a normal revision.
	if w, out := do("POST", "/s/live/save", ann, `{"key":`+jsonStr(started.Key)+`,"close":false}`); w.StatusCode != 200 || !strings.Contains(out, `"closed":false`) {
		t.Fatalf("mid-session save: %d %s", w.StatusCode, out)
	}
	saved, err := s.load("Brainstorm")
	if err != nil || !strings.Contains(saved.Text, "- Two") || !strings.Contains(saved.Text, "- Three") || !strings.Contains(saved.Text, "Room 9") {
		t.Fatalf("spliced saved page missing expected lines:\n%s", saved.Text)
	}

	// End live session (close: true) saves final revision and removes room.
	if w, out := do("POST", "/s/live/save", bob, `{"key":`+jsonStr(started.Key)+`,"close":true}`); w.StatusCode != 200 || !strings.Contains(out, `"closed":true`) {
		t.Fatalf("end live session: %d %s", w.StatusCode, out)
	}
	if w, _ := do("GET", "/s/live/state?key="+url.QueryEscape(started.Key), ann, ""); w.StatusCode != 404 {
		t.Errorf("closed room still reachable: %d", w.StatusCode)
	}

	// 6. Lazy script /s/static/live.js is served cleanly.
	if w, body := do("GET", "/s/static/live.js", "", ""); w.StatusCode != 200 || !strings.Contains(w.Header.Get("Content-Type"), "javascript") || !strings.Contains(body, "startLiveSession") {
		t.Fatalf("live.js GET failed: %d %s", w.StatusCode, w.Header.Get("Content-Type"))
	}
}

func TestLiveUnsavedDraftPreservedAsSuggestedEdit(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)
	bob := account(t, s, "bob", false)
	carol := account(t, s, "carol", false)

	if _, _, err := s.save("Notes", "# Notes\n\n## Drafts\n\n- Original\n", "ann", "init", 0); err != nil {
		t.Fatal(err)
	}

	// 1. Ann starts a live session on "## Drafts", pushes an edit, and LEAVES without saving!
	w, body := do("POST", "/s/live/start", ann, `{"page":"Notes","section":"Drafts"}`, "Content-Type", "application/json")
	if w.StatusCode != 200 {
		t.Fatalf("start: %d %s", w.StatusCode, body)
	}
	var st struct {
		Key  string `json:"key"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal([]byte(body), &st)

	push := `{"key":` + jsonStr(st.Key) + `,"version":0,"clientID":"ann1","seq":1,"changes":[` + strconv.Itoa(len(st.Text)) + `,[0,"- Preserved idea",""]]}`
	if w, out := do("POST", "/s/live/push", ann, push); w.StatusCode != 200 {
		t.Fatalf("push: %d %s", w.StatusCode, out)
	}
	// Leave immediately (before the 2s timer) -> server flushes to SQLite right away!
	if w, _ := do("POST", "/s/live/cursor", ann, `{"key":`+jsonStr(st.Key)+`,"clientID":"ann1","leave":true}`); w.StatusCode != 204 {
		t.Fatalf("leave: %d", w.StatusCode)
	}

	// 2. Simulate >48h idle + full restart: unsaved edits MUST NOT be auto-discarded!
	if _, err := s.w.Exec(`update live_rooms set updated = 1 where key = ?`, st.Key); err != nil {
		t.Fatal(err)
	}
	liveHubs.Delete(s.Store.w)
	if err := startLive(s.Store); err != nil {
		t.Fatal(err)
	}

	// 3. Normal page view renders the suggested-edit banner with diff and Approve & save / Discard buttons.
	w, html := do("GET", "/w/Notes", carol, "")
	if w.StatusCode != 200 || !strings.Contains(html, "Unsaved live scratchpad draft") || !strings.Contains(html, "Preserved idea") || !strings.Contains(html, "Approve &amp; save") {
		t.Fatalf("expected preserved draft banner on /w/Notes, got %d:\n%s", w.StatusCode, html)
	}
	if w, diffJSON := do("GET", "/s/live/diff?key="+url.QueryEscape(st.Key), carol, ""); w.StatusCode != 200 || !strings.Contains(diffJSON, `"hasChanges":true`) || !strings.Contains(diffJSON, "Preserved idea") {
		t.Fatalf("live diff failed: %d %s", w.StatusCode, diffJSON)
	}

	// 4. Another editor (carol) approves & saves the suggested edit via HTML form POST.
	form := url.Values{"key": {st.Key}, "close": {"1"}}.Encode()
	if w, out := do("POST", "/s/live/save", carol, form, "Content-Type", "application/x-www-form-urlencoded"); w.StatusCode != 303 {
		t.Fatalf("approve & save form: got %d %s, want 303", w.StatusCode, out)
	}
	saved, err := s.load("Notes")
	if err != nil || !strings.Contains(saved.Text, "- Preserved idea") {
		t.Fatalf("approved draft not saved into page:\n%s", saved.Text)
	}

	// 5. Start another session, edit, leave, then explicitly discard via /s/live/discard.
	w, body = do("POST", "/s/live/start", bob, `{"page":"Notes","section":"Drafts"}`, "Content-Type", "application/json")
	if w.StatusCode != 200 {
		t.Fatalf("start 2: %d %s", w.StatusCode, body)
	}
	_ = json.Unmarshal([]byte(body), &st)
	push2 := `{"key":` + jsonStr(st.Key) + `,"version":0,"clientID":"bob1","seq":1,"changes":[` + strconv.Itoa(len(st.Text)) + `,[0,"- Throwaway",""]]}`
	if w, _ := do("POST", "/s/live/push", bob, push2); w.StatusCode != 200 {
		t.Fatalf("push 2: %d", w.StatusCode)
	}
	if w, out := do("POST", "/s/live/discard", bob, `{"key":`+jsonStr(st.Key)+`}`); w.StatusCode != 200 || !strings.Contains(out, `"discarded":true`) {
		t.Fatalf("discard: %d %s", w.StatusCode, out)
	}
	if w, _ := do("GET", "/s/live/state?key="+url.QueryEscape(st.Key), bob, ""); w.StatusCode != 404 {
		t.Errorf("discarded draft still reachable: %d", w.StatusCode)
	}
}

func TestLiveDeletedPagePrivacyAndMultiHunkDiff(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)
	mod := account(t, s, "mod", true)

	p, _, err := s.save("SecretDraft", "Line 1\nLine 2\nLine 3\nLine 4\nLine 5\n", "ann", "init", 0)
	if err != nil {
		t.Fatal(err)
	}
	w, body := do("POST", "/s/live/start", ann, `{"page":"SecretDraft"}`, "Content-Type", "application/json")
	if w.StatusCode != 200 {
		t.Fatalf("start: %d %s", w.StatusCode, body)
	}
	var st struct{ Key string }
	_ = json.Unmarshal([]byte(body), &st)

	// Multi-hunk diff check (reusing compare.go edits): changing line 1 and line 5 must NOT include unchanged lines 2-4!
	rem, add := liveSimpleDiff("L1\nL2\nL3\nL4\nL5", "L1-new\nL2\nL3\nL4\nL5-new")
	if strings.Contains(rem, "L3") || strings.Contains(add, "L3") || !strings.Contains(add, "L1-new") || !strings.Contains(add, "L5-new") {
		t.Fatalf("expected multi-hunk diff excluding unchanged middle, got rem=%q add=%q", rem, add)
	}

	// 13.11: Deleting a page immediately closes its live room (unreachable by anyone).
	if err := s.setDeleted(p, true); err != nil {
		t.Fatal(err)
	}
	if w, _ := do("GET", "/s/live/state?key="+url.QueryEscape(st.Key), ann, ""); w.StatusCode != 404 {
		t.Errorf("deleted page live state leaked to non-mod: %d", w.StatusCode)
	}
	if w, _ := do("GET", "/s/live/diff?key="+url.QueryEscape(st.Key), ann, ""); w.StatusCode != 404 {
		t.Errorf("deleted page live diff leaked to non-mod: %d", w.StatusCode)
	}
	if w, lst := do("GET", "/s/live?format=json", ann, ""); w.StatusCode != 200 || strings.Contains(lst, "SecretDraft") {
		t.Errorf("deleted page listed in /s/live: %s", lst)
	}
	if w, _ := do("GET", "/s/live/state?key="+url.QueryEscape(st.Key), mod, ""); w.StatusCode != 404 {
		t.Errorf("deleted page room should be closed even for moderator, got %d", w.StatusCode)
	}
}

func TestLiveRenameMigratesRoomAndDraft(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", true)

	if _, _, err := s.save("OldBoard", "# Old\n\n## Ideas\n\n- Seed\n", "ann", "init", 0); err != nil {
		t.Fatal(err)
	}
	w, body := do("POST", "/s/live/start", ann, `{"page":"OldBoard","section":"Ideas"}`, "Content-Type", "application/json")
	if w.StatusCode != 200 {
		t.Fatalf("start: %d %s", w.StatusCode, body)
	}
	var st struct {
		Key  string
		Text string
	}
	_ = json.Unmarshal([]byte(body), &st)
	push := `{"key":` + jsonStr(st.Key) + `,"version":0,"clientID":"ann1","seq":1,"changes":[` + strconv.Itoa(len(st.Text)) + `,[0,"- Carried across rename",""]]}`
	if w, out := do("POST", "/s/live/push", ann, push); w.StatusCode != 200 {
		t.Fatalf("push: %d %s", w.StatusCode, out)
	}
	// Flush to SQLite (simulating leave/beacon) before renaming.
	if w, _ := do("POST", "/s/live/cursor", ann, `{"key":`+jsonStr(st.Key)+`,"clientID":"ann1","leave":true}`); w.StatusCode != 204 {
		t.Fatalf("leave: %d", w.StatusCode)
	}

	if _, err := s.rename("OldBoard", "NewBoard", "ann"); err != nil {
		t.Fatalf("rename: %v", err)
	}

	// Old key should be gone; new key should hold the preserved draft and render its banner on /w/NewBoard!
	if w, _ := do("GET", "/s/live/state?key="+url.QueryEscape(st.Key), ann, ""); w.StatusCode != 404 {
		t.Errorf("old room key should 404 after rename, got %d", w.StatusCode)
	}
	newKey := liveRoomKey("NewBoard", "Ideas")
	if w, stBody := do("GET", "/s/live/state?key="+url.QueryEscape(newKey), ann, ""); w.StatusCode != 200 || !strings.Contains(stBody, "Carried across rename") {
		t.Fatalf("new room key missing draft after rename: %d %s", w.StatusCode, stBody)
	}
	if w, pageHTML := do("GET", "/w/NewBoard", ann, ""); w.StatusCode != 200 || !strings.Contains(pageHTML, "live-notice") || !strings.Contains(pageHTML, "Carried across rename") {
		t.Errorf("renamed page should show preserved live draft banner: status=%d", w.StatusCode)
	}
	// Verify SQLite live_rooms row itself was updated too.
	var dbPage string
	if err := s.r.QueryRow(`select page from live_rooms where key=?`, newKey).Scan(&dbPage); err != nil || dbPage != "NewBoard" {
		t.Fatalf("SQLite live_rooms not migrated: err=%v page=%q", err, dbPage)
	}
}

// ---- Dedicated regression tests for PR #13 review points 13.1 through 13.12

// 13.1: Second save ("End live session") must keep external edits merged on the first save.
func TestLive13_1SecondSaveKeepsExternalEdit(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)

	p0, _, err := s.save("ThreeLines", "one\ntwo\nthree\n", "ann", "init", 0)
	if err != nil {
		t.Fatal(err)
	}
	w, body := do("POST", "/s/live/start", ann, `{"page":"ThreeLines"}`, "Content-Type", "application/json")
	if w.StatusCode != 200 {
		t.Fatalf("start: %d %s", w.StatusCode, body)
	}
	var st struct {
		Key  string `json:"key"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal([]byte(body), &st)

	// Ann changes "one" -> "ONE BY ANN" in the room.
	cs := diffChangeSet(st.Text, "ONE BY ANN\ntwo\nthree\n")
	csRaw, _ := json.Marshal(cs)
	push := `{"key":` + jsonStr(st.Key) + `,"version":0,"clientID":"ann1","seq":1,"changes":` + string(csRaw) + `}`
	if w, out := do("POST", "/s/live/push", ann, push); w.StatusCode != 200 {
		t.Fatalf("push: %d %s", w.StatusCode, out)
	}

	// Bob saves "THREE BY BOB" in the ordinary editor outside the live room.
	if _, _, err := s.save("ThreeLines", "one\ntwo\nTHREE BY BOB\n", "bob", "bob edit", p0.Rev); err != nil {
		t.Fatal(err)
	}

	// First save ("Save this version", close: false) merges Bob's line AND pushes it into the room!
	if w, out := do("POST", "/s/live/save", ann, `{"key":`+jsonStr(st.Key)+`,"close":false}`); w.StatusCode != 200 {
		t.Fatalf("first save: %d %s", w.StatusCode, out)
	}
	// Verify room state itself received the merged step and now holds "THREE BY BOB".
	w, stateBody := do("GET", "/s/live/state?key="+url.QueryEscape(st.Key), ann, "")
	if w.StatusCode != 200 || !strings.Contains(stateBody, "THREE BY BOB") || !strings.Contains(stateBody, `"version":2`) {
		t.Fatalf("room state after first save did not receive merged step: %d %s", w.StatusCode, stateBody)
	}

	// Second save ("End live session", close: true) must STILL keep "THREE BY BOB"!
	if w, out := do("POST", "/s/live/save", ann, `{"key":`+jsonStr(st.Key)+`,"close":true}`); w.StatusCode != 200 {
		t.Fatalf("second save: %d %s", w.StatusCode, out)
	}
	got, err := s.load("ThreeLines")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Text, "ONE BY ANN") || !strings.Contains(got.Text, "THREE BY BOB") {
		t.Fatalf("second save lost external edit; page text:\n%s", got.Text)
	}
}

// 13.2: On a true conflict, liveSave refuses with 409 Conflict instead of overwriting.
func TestLive13_2ConflictRefusesInsteadOfOverriding(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)

	p0, _, err := s.save("ConflictPage", "alpha\nbeta\ngamma\n", "ann", "init", 0)
	if err != nil {
		t.Fatal(err)
	}
	w, body := do("POST", "/s/live/start", ann, `{"page":"ConflictPage"}`, "Content-Type", "application/json")
	if w.StatusCode != 200 {
		t.Fatalf("start: %d %s", w.StatusCode, body)
	}
	var st struct {
		Key  string `json:"key"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal([]byte(body), &st)

	csRaw, _ := json.Marshal(diffChangeSet(st.Text, "alpha\nBETA ANN\ngamma\n"))
	if w, out := do("POST", "/s/live/push", ann, `{"key":`+jsonStr(st.Key)+`,"version":0,"clientID":"ann1","seq":1,"changes":`+string(csRaw)+`}`); w.StatusCode != 200 {
		t.Fatalf("push: %d %s", w.StatusCode, out)
	}

	// Bob concurrently edits the exact same line outside the room.
	if _, _, err := s.save("ConflictPage", "alpha\nBETA BOB\ngamma\n", "bob", "bob edit", p0.Rev); err != nil {
		t.Fatal(err)
	}

	// Saving the live room MUST return 409 Conflict and NOT overwrite Bob's edit.
	if w, out := do("POST", "/s/live/save", ann, `{"key":`+jsonStr(st.Key)+`,"close":true}`); w.StatusCode != 409 {
		t.Fatalf("expected 409 Conflict, got %d %s", w.StatusCode, out)
	}
	got, err := s.load("ConflictPage")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Text, "BETA BOB") || strings.Contains(got.Text, "BETA ANN") {
		t.Fatalf("conflict should not have overwritten Bob's edit:\n%s", got.Text)
	}
	var overrides int
	_ = s.r.QueryRow(`select count(*) from revisions where comment like '%overrode%'`).Scan(&overrides)
	if overrides != 0 {
		t.Fatalf("found %d revisions with overrode comment", overrides)
	}
}

// 13.3: Section room keeps base text and runs true 3-way merge against external edits inside the same section.
func TestLive13_3SectionRoomThreeWayMerge(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)

	orig := "# Doc\n\n## Ideas\n\nLine one.\n\nLine two.\n\n## Notes\n\nStay.\n"
	p0, _, err := s.save("SecMerge", orig, "ann", "init", 0)
	if err != nil {
		t.Fatal(err)
	}
	w, body := do("POST", "/s/live/start", ann, `{"page":"SecMerge","section":"Ideas"}`, "Content-Type", "application/json")
	if w.StatusCode != 200 {
		t.Fatalf("start: %d %s", w.StatusCode, body)
	}
	var st struct {
		Key  string `json:"key"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal([]byte(body), &st)

	// Ann edits the top line inside "## Ideas".
	annSec := strings.Replace(st.Text, "Line one.", "Line one (Ann).", 1)
	csRaw, _ := json.Marshal(diffChangeSet(st.Text, annSec))
	if w, out := do("POST", "/s/live/push", ann, `{"key":`+jsonStr(st.Key)+`,"version":0,"clientID":"ann1","seq":1,"changes":`+string(csRaw)+`}`); w.StatusCode != 200 {
		t.Fatalf("push: %d %s", w.StatusCode, out)
	}

	// Bob adds a paragraph at the bottom of "## Ideas" outside the room.
	bobFull := strings.Replace(orig, "Line two.\n", "Line two.\n\nBob's paragraph.\n", 1)
	if _, _, err := s.save("SecMerge", bobFull, "bob", "bob paragraph", p0.Rev); err != nil {
		t.Fatal(err)
	}

	// Ann saves: 3-way merge must keep BOTH Ann's edit AND Bob's paragraph!
	if w, out := do("POST", "/s/live/save", ann, `{"key":`+jsonStr(st.Key)+`,"close":false}`); w.StatusCode != 200 {
		t.Fatalf("section save: %d %s", w.StatusCode, out)
	}
	got, _ := s.load("SecMerge")
	if !strings.Contains(got.Text, "Line one (Ann).") || !strings.Contains(got.Text, "Bob's paragraph.") || !strings.Contains(got.Text, "## Notes") {
		t.Fatalf("section 3-way merge lost content:\n%s", got.Text)
	}

	// Now Bob edits the exact same line ("Line one (Ann).") outside the room while Ann also edits it -> 409!
	cur, _ := s.load("SecMerge")
	if _, _, err := s.save("SecMerge", strings.Replace(cur.Text, "Line one (Ann).", "Line one (Bob conflict).", 1), "bob", "conflict", cur.Rev); err != nil {
		t.Fatal(err)
	}
	w, stateBody := do("GET", "/s/live/state?key="+url.QueryEscape(st.Key), ann, "")
	var curSt struct {
		Version int    `json:"version"`
		Text    string `json:"text"`
	}
	_ = json.Unmarshal([]byte(stateBody), &curSt)
	cs2, _ := json.Marshal(diffChangeSet(curSt.Text, strings.Replace(curSt.Text, "Line one (Ann).", "Line one (Ann conflict).", 1)))
	if w, out := do("POST", "/s/live/push", ann, `{"key":`+jsonStr(st.Key)+`,"version":`+strconv.Itoa(curSt.Version)+`,"clientID":"ann1","seq":2,"changes":`+string(cs2)+`}`); w.StatusCode != 200 {
		t.Fatalf("push 2: %d %s", w.StatusCode, out)
	}
	if w, out := do("POST", "/s/live/save", ann, `{"key":`+jsonStr(st.Key)+`,"close":true}`); w.StatusCode != 409 {
		t.Fatalf("expected 409 on conflicting section edit, got %d %s", w.StatusCode, out)
	}
}

// 13.4: Renaming a heading does not double the section; fenced code blocks are ignored; duplicate headings stay distinct.
func TestLive13_4RenameHeadingFencesAndDuplicateHeadings(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)

	doc := "# Top\n\n```md\n## FakeBacktick\n```\n\n~~~txt\n## FakeTilde\n~~~\n\n## Ideas\n\n- Seed\n\n## Notes\n\nFirst notes.\n\n## Notes\n\nSecond notes.\n"
	if _, _, err := s.save("SectionsPage", doc, "ann", "init", 0); err != nil {
		t.Fatal(err)
	}

	// (a) Headings inside ``` and ~~~ code blocks must be ignored.
	secs := listSections(doc)
	for _, sc := range secs {
		if sc.Title == "FakeBacktick" || sc.Title == "FakeTilde" {
			t.Fatalf("listSections picked up fenced heading %q", sc.Title)
		}
	}
	if w, _ := do("POST", "/s/live/start", ann, `{"page":"SectionsPage","section":"FakeBacktick"}`, "Content-Type", "application/json"); w.StatusCode != 404 {
		t.Fatalf("fenced heading should 404, got %d", w.StatusCode)
	}

	// (b) Rename "## Ideas" -> "## Plans" and save TWICE: "## Plans" must appear only ONCE!
	w, body := do("POST", "/s/live/start", ann, `{"page":"SectionsPage","section":"Ideas"}`, "Content-Type", "application/json")
	if w.StatusCode != 200 {
		t.Fatalf("start Ideas: %d %s", w.StatusCode, body)
	}
	var st struct {
		Key  string `json:"key"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal([]byte(body), &st)

	step1Text := strings.Replace(st.Text, "## Ideas", "## Plans", 1)
	cs1, _ := json.Marshal(diffChangeSet(st.Text, step1Text))
	if w, out := do("POST", "/s/live/push", ann, `{"key":`+jsonStr(st.Key)+`,"version":0,"clientID":"ann1","seq":1,"changes":`+string(cs1)+`}`); w.StatusCode != 200 {
		t.Fatalf("push rename: %d %s", w.StatusCode, out)
	}
	if w, out := do("POST", "/s/live/save", ann, `{"key":`+jsonStr(st.Key)+`,"close":false}`); w.StatusCode != 200 {
		t.Fatalf("first save after rename: %d %s", w.StatusCode, out)
	}

	step2Text := step1Text + "- Added after rename\n"
	cs2, _ := json.Marshal(diffChangeSet(step1Text, step2Text))
	if w, out := do("POST", "/s/live/push", ann, `{"key":`+jsonStr(st.Key)+`,"version":1,"clientID":"ann1","seq":2,"changes":`+string(cs2)+`}`); w.StatusCode != 200 {
		t.Fatalf("push after rename: %d %s", w.StatusCode, out)
	}
	if w, out := do("POST", "/s/live/save", ann, `{"key":`+jsonStr(st.Key)+`,"close":true}`); w.StatusCode != 200 {
		t.Fatalf("second save after rename: %d %s", w.StatusCode, out)
	}
	got, _ := s.load("SectionsPage")
	if c := strings.Count(got.Text, "## Plans"); c != 1 {
		t.Fatalf("expected ## Plans exactly once, got %d:\n%s", c, got.Text)
	}
	if strings.Contains(got.Text, "## Ideas") {
		t.Fatalf("old heading ## Ideas should be gone:\n%s", got.Text)
	}

	// (c) Duplicate "## Notes" headings: pick the SECOND occurrence by sectionIndex and verify only the second changes!
	curSecs := listSections(got.Text)
	var secondNotesIdx int
	seenNotes := 0
	for _, sc := range curSecs {
		if sc.Title == "Notes" {
			seenNotes++
			if seenNotes == 2 {
				secondNotesIdx = sc.Index
			}
		}
	}
	if secondNotesIdx == 0 {
		t.Fatalf("failed to find second Notes heading in %+v", curSecs)
	}
	w, body = do("POST", "/s/live/start", ann, `{"page":"SectionsPage","section":"Notes","sectionIndex":`+strconv.Itoa(secondNotesIdx)+`}`, "Content-Type", "application/json")
	if w.StatusCode != 200 {
		t.Fatalf("start second Notes: %d %s", w.StatusCode, body)
	}
	_ = json.Unmarshal([]byte(body), &st)
	if !strings.Contains(st.Text, "Second notes.") || strings.Contains(st.Text, "First notes.") {
		t.Fatalf("wrong duplicate section selected: %q", st.Text)
	}
	nextNotes := strings.Replace(st.Text, "Second notes.", "Second notes UPDATED.", 1)
	cs3, _ := json.Marshal(diffChangeSet(st.Text, nextNotes))
	if w, out := do("POST", "/s/live/push", ann, `{"key":`+jsonStr(st.Key)+`,"version":0,"clientID":"ann1","seq":1,"changes":`+string(cs3)+`}`); w.StatusCode != 200 {
		t.Fatalf("push second Notes: %d %s", w.StatusCode, out)
	}
	if w, out := do("POST", "/s/live/save", ann, `{"key":`+jsonStr(st.Key)+`,"close":true}`); w.StatusCode != 200 {
		t.Fatalf("save second Notes: %d %s", w.StatusCode, out)
	}
	finalDoc, _ := s.load("SectionsPage")
	if !strings.Contains(finalDoc.Text, "First notes.") || !strings.Contains(finalDoc.Text, "Second notes UPDATED.") {
		t.Fatalf("duplicate heading update corrupted page:\n%s", finalDoc.Text)
	}
}

// 13.7: Start and push use the same 512 KB UTF-8 limit (292 KB page edits & saves cleanly; >512 KB refused cleanly).
func TestLive13_7Consistent512KBLimit(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)

	big := strings.Repeat("a", 292*1024) + "\n"
	if _, _, err := s.save("Big292KB", big, "ann", "init", 0); err != nil {
		t.Fatal(err)
	}
	w, body := do("POST", "/s/live/start", ann, `{"page":"Big292KB"}`, "Content-Type", "application/json")
	if w.StatusCode != 200 {
		t.Fatalf("start 292KB page: %d %s", w.StatusCode, body)
	}
	var st struct {
		Key  string `json:"key"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal([]byte(body), &st)

	// Push an edit onto the 292 KB page (previously failed because len(out)*2 halved the limit to 262 KB!).
	push := `{"key":` + jsonStr(st.Key) + `,"version":0,"clientID":"ann1","seq":1,"changes":[` + strconv.Itoa(len(st.Text)) + `,[0,"TAIL_OK"]]}`
	if w, out := do("POST", "/s/live/push", ann, push); w.StatusCode != 200 {
		t.Fatalf("push on 292KB page refused: %d %s", w.StatusCode, out)
	}

	// Pushing past 512 KB is cleanly refused with 400 and leaves room intact.
	tooMuch := strings.Repeat("x", 240*1024)
	overPush := `{"key":` + jsonStr(st.Key) + `,"version":1,"clientID":"ann1","seq":2,"changes":[` + strconv.Itoa(len(st.Text)+7) + `,[0,` + jsonStr(tooMuch) + `]]}`
	if w, out := do("POST", "/s/live/push", ann, overPush); w.StatusCode != 400 || !strings.Contains(out, "512 KB") {
		t.Fatalf("expected 400 512 KB refusal, got %d %s", w.StatusCode, out)
	}

	// Save persists the valid edit.
	if w, out := do("POST", "/s/live/save", ann, `{"key":`+jsonStr(st.Key)+`,"close":true}`); w.StatusCode != 200 {
		t.Fatalf("save 292KB page: %d %s", w.StatusCode, out)
	}
	got, _ := s.load("Big292KB")
	if !strings.HasSuffix(strings.TrimRight(got.Text, "\n"), "TAIL_OK") {
		t.Fatalf("saved 292KB page missing pushed tail")
	}
}

// 13.9: Reopening the same SQLite database file restores live rooms automatically without calling startLive manually;
// stopLive flushes dirty rooms within the 2s debounce window and closes open SSE streams immediately.
func TestLive13_9RestartReopensRoomsAndShutdownFlushes(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "wiki.db")

	st1, err := open(dbPath, 8)
	if err != nil {
		t.Fatal(err)
	}
	s1 := &Server{Store: st1, name: "Test"}
	h1 := s1.handler()
	ann1 := account(t, s1, "ann", false)
	if _, _, err := s1.save("RestartPage", "Start line\n", "ann", "init", 0); err != nil {
		t.Fatal(err)
	}

	reqDo := func(h http.Handler, method, path, tok, body string) (*http.Response, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if tok != "" {
			r.Header.Set("Authorization", "Bearer "+tok)
		}
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec.Result(), rec.Body.String()
	}

	w, body := reqDo(h1, "POST", "/s/live/start", ann1, `{"page":"RestartPage"}`)
	if w.StatusCode != 200 {
		t.Fatalf("start: %d %s", w.StatusCode, body)
	}
	var started struct {
		Key  string `json:"key"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal([]byte(body), &started)

	// Push an edit — still inside the 2s debounce window (NOT flushed to SQLite yet!).
	push := `{"key":` + jsonStr(started.Key) + `,"version":0,"clientID":"ann1","seq":1,"changes":[` + strconv.Itoa(len(started.Text)) + `,[0,"Last second edit"]]}`
	if w, out := reqDo(h1, "POST", "/s/live/push", ann1, push); w.StatusCode != 200 {
		t.Fatalf("push: %d %s", w.StatusCode, out)
	}

	// Open a live SSE stream and verify stopLive closes it promptly (<1s) while flushing dirty state!
	sseDone := make(chan struct{})
	sseCtx, cancelSSE := context.WithCancel(context.Background())
	defer cancelSSE()
	go func() {
		defer close(sseDone)
		r := httptest.NewRequest("GET", "/s/live/events?key="+url.QueryEscape(started.Key), nil).WithContext(sseCtx)
		r.Header.Set("Authorization", "Bearer "+ann1)
		h1.ServeHTTP(httptest.NewRecorder(), r)
	}()
	// Wait briefly until the SSE subscriber is registered on the room.
	rm := s1.getLiveRoom(started.Key)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		rm.mu.Lock()
		n := len(rm.subs)
		rm.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	stopLive(st1)
	select {
	case <-sseDone:
	case <-time.After(1 * time.Second):
		t.Fatal("stopLive did not close open SSE stream immediately")
	}
	_ = st1.r.Close()
	_ = st1.w.Close()

	// Reopen the SAME database file via open() WITHOUT calling startLive manually!
	st2, err := open(dbPath, 8)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st2.r.Close(); _ = st2.w.Close() }()
	s2 := &Server{Store: st2, name: "Test"}
	h2 := s2.handler()

	// /s/live and /s/live/state on the new server MUST immediately return the recovered room + last-second edit!
	if w, lst := reqDo(h2, "GET", "/s/live?format=json", ann1, ""); w.StatusCode != 200 || !strings.Contains(lst, `"RestartPage"`) {
		t.Fatalf("room missing from /s/live after DB reopen: %d %s", w.StatusCode, lst)
	}
	if w, stBody := reqDo(h2, "GET", "/s/live/state?key="+url.QueryEscape(started.Key), ann1, ""); w.StatusCode != 200 || !strings.Contains(stBody, "Last second edit") {
		t.Fatalf("unflushed edit missing after stopLive + DB reopen: %d %s", w.StatusCode, stBody)
	}
}

// 13.10 (server-side): Idempotent (clientID, seq) repeat recognition and slow-SSE disconnect.
func TestLive13_10ServerIdempotentSeqAndSlowSSE(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)

	if _, _, err := s.save("SeqPage", "base", "ann", "init", 0); err != nil {
		t.Fatal(err)
	}
	w, body := do("POST", "/s/live/start", ann, `{"page":"SeqPage"}`, "Content-Type", "application/json")
	if w.StatusCode != 200 {
		t.Fatalf("start: %d %s", w.StatusCode, body)
	}
	var st struct {
		Key  string `json:"key"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal([]byte(body), &st)

	// Push seq=1 inserting "A" right after "base".
	push := `{"key":` + jsonStr(st.Key) + `,"version":0,"clientID":"c1","seq":1,"changes":[` + strconv.Itoa(len(st.Text)) + `,[0,"A"]]}`
	if w, out := do("POST", "/s/live/push", ann, push); w.StatusCode != 200 || !strings.Contains(out, `"version":1`) {
		t.Fatalf("first push: %d %s", w.StatusCode, out)
	}
	// Retry the exact same (clientID="c1", seq=1) as if HTTP ACK was lost: must return 200 duplicate without doubling!
	if w, out := do("POST", "/s/live/push", ann, push); w.StatusCode != 200 || !strings.Contains(out, `"duplicate":true`) || !strings.Contains(out, `"version":1`) {
		t.Fatalf("idempotent retry: got %d %s", w.StatusCode, out)
	}
	w, stateBody := do("GET", "/s/live/state?key="+url.QueryEscape(st.Key), ann, "")
	if !strings.Contains(stateBody, `"text":`+jsonStr(st.Text+"A")) {
		t.Fatalf("expected text %q (never doubled), got: %s", st.Text+"A", stateBody)
	}

	// Slow SSE reader whose buffer fills must be disconnected (channel closed) instead of silently skipping steps.
	rm := s.getLiveRoom(st.Key)
	slow := make(chan liveSSEMsg, 1)
	rm.mu.Lock()
	rm.subs[slow] = "ann"
	rm.broadcastLocked("step", map[string]any{"v": 2}) // fills buffer of 1
	rm.broadcastLocked("step", map[string]any{"v": 3}) // overflows -> must remove & close slow!
	_, stillSub := rm.subs[slow]
	rm.mu.Unlock()
	if stillSub {
		t.Fatal("slow SSE subscriber was not removed when buffer overflowed")
	}
	<-slow // drain buffered msg
	if _, open := <-slow; open {
		t.Fatal("slow SSE channel should have been closed so client reconnects and catches up")
	}
}

// 13.11 (core): Rooms are visible only to signed-in editors, deleted pages close rooms, and Refused errors return 403.
func TestLive13_11SignedInOnlyAndRefusedStatus(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)

	if _, _, err := s.save("ProtectedPage", "Hello world.\n", "ann", "init", 0); err != nil {
		t.Fatal(err)
	}
	w, body := do("POST", "/s/live/start", ann, `{"page":"ProtectedPage"}`, "Content-Type", "application/json")
	if w.StatusCode != 200 {
		t.Fatalf("start: %d %s", w.StatusCode, body)
	}
	var st struct {
		Key  string `json:"key"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal([]byte(body), &st)
	if w, out := do("POST", "/s/live/push", ann, `{"key":`+jsonStr(st.Key)+`,"version":0,"clientID":"a1","seq":1,"changes":[`+strconv.Itoa(len(st.Text))+`,[0,"Private draft line"]]}`); w.StatusCode != 200 {
		t.Fatalf("push: %d %s", w.StatusCode, out)
	}

	// Anonymous visitor must NOT read any live endpoint or see the draft banner on the page.
	if w, _ := do("GET", "/s/live?format=json", "", ""); w.StatusCode != 401 {
		t.Errorf("anon /s/live?format=json: got %d, want 401", w.StatusCode)
	}
	if w, _ := do("GET", "/s/live/state?key="+url.QueryEscape(st.Key), "", ""); w.StatusCode != 401 {
		t.Errorf("anon /s/live/state: got %d, want 401", w.StatusCode)
	}
	if w, _ := do("GET", "/s/live/diff?key="+url.QueryEscape(st.Key), "", ""); w.StatusCode != 401 {
		t.Errorf("anon /s/live/diff: got %d, want 401", w.StatusCode)
	}
	if w, _ := do("GET", "/s/live/events?key="+url.QueryEscape(st.Key), "", ""); w.StatusCode != 401 {
		t.Errorf("anon /s/live/events: got %d, want 401", w.StatusCode)
	}
	if w, html := do("GET", "/w/ProtectedPage", "", ""); w.StatusCode != 200 || strings.Contains(html, "Private draft line") || strings.Contains(html, `class="live-notice`) {
		t.Errorf("anon page view leaked live draft: status=%d", w.StatusCode)
	}
	// Signed-in editor DOES see it.
	if w, html := do("GET", "/w/ProtectedPage", ann, ""); w.StatusCode != 200 || !strings.Contains(html, "Private draft line") {
		t.Errorf("signed-in page view missing live draft: status=%d", w.StatusCode)
	}
}

// 13.12: Limits on missing pages, rooms per user, runtime idle pruning, step memory bytes, clientID/cursors/streams, and embedded newlines.
func TestLive13_12Limits(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)

	// (a) Non-existent page is refused on start.
	if w, _ := do("POST", "/s/live/start", ann, `{"page":"DoesNotExistYet"}`, "Content-Type", "application/json"); w.StatusCode != 404 {
		t.Fatalf("missing page should return 404, got %d", w.StatusCode)
	}

	// (b) Max liveMaxRoomsPerUser (5) rooms per non-moderator account; 6th returns 429.
	var keys []string
	for i := 1; i <= liveMaxRoomsPerUser+1; i++ {
		title := "LimitPage" + strconv.Itoa(i)
		if _, _, err := s.save(title, "seed\n", "ann", "init", 0); err != nil {
			t.Fatal(err)
		}
		w, body := do("POST", "/s/live/start", ann, `{"page":`+jsonStr(title)+`}`, "Content-Type", "application/json")
		if i <= liveMaxRoomsPerUser {
			if w.StatusCode != 200 {
				t.Fatalf("room %d failed: %d %s", i, w.StatusCode, body)
			}
			var r struct{ Key string }
			_ = json.Unmarshal([]byte(body), &r)
			keys = append(keys, r.Key)
		} else if w.StatusCode != 429 {
			t.Fatalf("room %d should have hit per-user limit 429, got %d %s", i, w.StatusCode, body)
		}
	}

	// (c) Runtime idle pruning closes untouched rooms (text == baseText) older than liveIdleActiveTTL,
	// while keeping rooms that have unsaved edits (text != baseText).
	idleKey := keys[0]
	editedKey := keys[1]
	if w, out := do("POST", "/s/live/push", ann, `{"key":`+jsonStr(editedKey)+`,"version":0,"clientID":"c1","seq":1,"changes":[5,[0,"keep"]]}`); w.StatusCode != 200 {
		t.Fatalf("push edited room: %d %s", w.StatusCode, out)
	}
	oldTime := time.Now().Add(-(liveIdleActiveTTL + 5*time.Minute))
	for _, k := range []string{idleKey, editedKey} {
		rm := s.getLiveRoom(k)
		rm.mu.Lock()
		rm.updated = oldTime
		rm.mu.Unlock()
	}
	// Trigger runtime prune via /s/live?format=json.
	if w, _ := do("GET", "/s/live?format=json", ann, ""); w.StatusCode != 200 {
		t.Fatalf("live list: %d", w.StatusCode)
	}
	if s.getLiveRoom(idleKey) != nil {
		t.Errorf("untouched idle room %s was not pruned at runtime", idleKey)
	}
	if s.getLiveRoom(editedKey) == nil {
		t.Errorf("room %s with unsaved edits must NOT be pruned at runtime", editedKey)
	}

	// (d) Step log byte cap keeps per-room stepBytes <= liveMaxRoomStepBytes and returns 410 on evicted version.
	rm := s.getLiveRoom(editedKey)
	chunk := strings.Repeat("Z", 220*1024)
	for seq := 2; seq <= 14; seq++ {
		rm.mu.Lock()
		v, n := rm.version, len(rm.text)
		rm.mu.Unlock()
		// Replace entire doc with a 220 KB payload so each step is ~220 KB (>2 MB after 10 steps).
		req := `{"key":` + jsonStr(editedKey) + `,"version":` + strconv.Itoa(v) + `,"clientID":"c1","seq":` + strconv.Itoa(seq) + `,"changes":[[` + strconv.Itoa(n) + `,` + jsonStr(chunk+strconv.Itoa(seq)) + `]]}`
		if w, out := do("POST", "/s/live/push", ann, req); w.StatusCode != 200 {
			t.Fatalf("big step %d: %d %s", seq, w.StatusCode, out)
		}
	}
	rm.mu.Lock()
	sb, bo := rm.stepBytes, rm.baseOff
	rm.mu.Unlock()
	if sb > liveMaxRoomStepBytes {
		t.Fatalf("room stepBytes %d exceeded cap %d", sb, liveMaxRoomStepBytes)
	}
	if bo == 0 {
		t.Fatalf("expected old steps to be evicted (baseOff > 0), got 0")
	}
	if w, out := do("POST", "/s/live/push", ann, `{"key":`+jsonStr(editedKey)+`,"version":0,"clientID":"c2","seq":1,"changes":[0]}`); w.StatusCode != 410 || !strings.Contains(out, `"resync":true`) {
		t.Fatalf("evicted version should return 410 resync, got %d %s", w.StatusCode, out)
	}

	// (e) clientID length cap (>32 -> 400), cursor count cap (>50 -> 429), and per-user SSE stream cap (>10 -> 429).
	longID := strings.Repeat("x", liveMaxClientIDLen+1)
	if w, _ := do("POST", "/s/live/push", ann, `{"key":`+jsonStr(editedKey)+`,"version":1,"clientID":`+jsonStr(longID)+`,"changes":[0]}`); w.StatusCode != 400 {
		t.Errorf("long clientID push: got %d, want 400", w.StatusCode)
	}
	if w, _ := do("POST", "/s/live/cursor", ann, `{"key":`+jsonStr(editedKey)+`,"clientID":`+jsonStr(longID)+`,"from":0,"to":0}`); w.StatusCode != 400 {
		t.Errorf("long clientID cursor: got %d, want 400", w.StatusCode)
	}
	for i := 1; i <= liveMaxCursorsPerRoom+1; i++ {
		w, _ := do("POST", "/s/live/cursor", ann, `{"key":`+jsonStr(editedKey)+`,"clientID":"u`+strconv.Itoa(i)+`","from":0,"to":0}`)
		if i <= liveMaxCursorsPerRoom && w.StatusCode != 204 {
			t.Fatalf("cursor %d: got %d, want 204", i, w.StatusCode)
		}
		if i > liveMaxCursorsPerRoom && w.StatusCode != 429 {
			t.Fatalf("cursor %d should hit 429 cap, got %d", i, w.StatusCode)
		}
	}

	// Per-user SSE stream cap.
	h := hubFor(s.Store)
	h.mu.Lock()
	h.userStreams["ann"] = liveMaxStreamsPerUser
	h.mu.Unlock()
	if w, _ := do("GET", "/s/live/events?key="+url.QueryEscape(editedKey), ann, ""); w.StatusCode != 429 {
		t.Errorf("exceeding per-user SSE cap should return 429, got %d", w.StatusCode)
	}
	h.mu.Lock()
	delete(h.userStreams, "ann")
	h.mu.Unlock()

	// (f) applyChangeSet rejects an inserted "line" containing \n or \r.
	for _, raw := range []string{`[[0,"bad\nline"]]`, `[[0,"bad\rline"]]`} {
		var ops []json.RawMessage
		_ = json.Unmarshal([]byte(raw), &ops)
		if _, err := applyChangeSet("", ops); err == nil {
			t.Errorf("applyChangeSet should reject embedded line break in %s", raw)
		}
	}
}

// 13.14: No push answered 200 OK can ever be lost during End & save (close: true).
func TestLive13_14NoLostPushDuringEndAndSave(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)
	bob := account(t, s, "bob", false)

	base := strings.Repeat("word ", 9600) + "\n" // ~48 KB page matching SJK's reproduction
	for round := 0; round < 8; round++ {
		title := "RaceClose" + strconv.Itoa(round)
		if _, _, err := s.save(title, base, "ann", "init", 0); err != nil {
			t.Fatal(err)
		}
		w, body := do("POST", "/s/live/start", ann, `{"page":`+jsonStr(title)+`}`, "Content-Type", "application/json")
		if w.StatusCode != 200 {
			t.Fatalf("round %d start: %d %s", round, w.StatusCode, body)
		}
		var st struct {
			Key  string `json:"key"`
			Text string `json:"text"`
		}
		_ = json.Unmarshal([]byte(body), &st)

		var mu sync.Mutex
		var acked []string
		var wg sync.WaitGroup
		wg.Add(2)

		// Goroutine 1: rapidly pushes distinct markers while Goroutine 2 hits End & save!
		go func() {
			defer wg.Done()
			ver := 0
			docLen := len(st.Text)
			for i := 1; i <= 25; i++ {
				tok := "M" + strconv.Itoa(i) + "!"
				push := `{"key":` + jsonStr(st.Key) + `,"version":` + strconv.Itoa(ver) + `,"clientID":"b1","seq":` + strconv.Itoa(i) + `,"changes":[` + strconv.Itoa(docLen) + `,[0,` + jsonStr(tok) + `]]}`
				rw, _ := do("POST", "/s/live/push", bob, push)
				if rw.StatusCode == 200 {
					mu.Lock()
					acked = append(acked, tok)
					mu.Unlock()
					ver++
					docLen += len(tok)
				} else if rw.StatusCode == 503 || rw.StatusCode == 404 {
					return
				}
			}
		}()

		// Goroutine 2: calls End & save shortly after pushes begin.
		go func() {
			defer wg.Done()
			time.Sleep(time.Duration(round%4) * time.Millisecond)
			rw, out := do("POST", "/s/live/save", ann, `{"key":`+jsonStr(st.Key)+`,"close":true}`)
			if rw.StatusCode != 200 {
				t.Errorf("round %d end&save: %d %s", round, rw.StatusCode, out)
			}
		}()

		wg.Wait()
		got, err := s.load(title)
		if err != nil {
			t.Fatal(err)
		}
		for _, tok := range acked {
			if !strings.Contains(got.Text, tok) {
				t.Fatalf("round %d: push %q got 200 OK but was lost in final saved revision!", round, tok)
			}
		}
	}

	// Verify failed End & save (409 conflict) clears rm.closing so pushes continue working.
	p0, _, err := s.save("CloseRollback", "a\nb\nc\n", "ann", "init", 0)
	if err != nil {
		t.Fatal(err)
	}
	w, body := do("POST", "/s/live/start", ann, `{"page":"CloseRollback"}`, "Content-Type", "application/json")
	if w.StatusCode != 200 {
		t.Fatal(w.StatusCode, body)
	}
	var st2 struct {
		Key  string `json:"key"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal([]byte(body), &st2)
	cs, _ := json.Marshal(diffChangeSet(st2.Text, "a\nANN\nc\n"))
	if w, _ := do("POST", "/s/live/push", ann, `{"key":`+jsonStr(st2.Key)+`,"version":0,"clientID":"a1","seq":1,"changes":`+string(cs)+`}`); w.StatusCode != 200 {
		t.Fatal(w.StatusCode)
	}
	if _, _, err := s.save("CloseRollback", "a\nBOB\nc\n", "bob", "bob", p0.Rev); err != nil {
		t.Fatal(err)
	}
	if w, _ := do("POST", "/s/live/save", ann, `{"key":`+jsonStr(st2.Key)+`,"close":true}`); w.StatusCode != 409 {
		t.Fatalf("expected 409 on conflict close, got %d", w.StatusCode)
	}
	// Room must NOT stay stuck in closing state after 409.
	if w, out := do("POST", "/s/live/push", ann, `{"key":`+jsonStr(st2.Key)+`,"version":1,"clientID":"a1","seq":2,"changes":[8,[0,"ok"]]}`); w.StatusCode != 200 {
		t.Fatalf("push after failed close should succeed, got %d %s", w.StatusCode, out)
	}
}

// 13.15: Discard requires contributor or moderator, is refused while others are active, and retains a restorable copy.
func TestLive13_15DiscardProtectionAndRecovery(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)
	bob := account(t, s, "bob", false)
	carol := account(t, s, "carol", false)

	if _, _, err := s.save("SharedIdeas", "# SharedIdeas\n\nSeed.\n", "ann", "init", 0); err != nil {
		t.Fatal(err)
	}
	w, body := do("POST", "/s/live/start", ann, `{"page":"SharedIdeas"}`, "Content-Type", "application/json")
	if w.StatusCode != 200 {
		t.Fatalf("start: %d %s", w.StatusCode, body)
	}
	var st struct {
		Key  string `json:"key"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal([]byte(body), &st)

	// Ann writes an edit and has an active cursor.
	if w, out := do("POST", "/s/live/push", ann, `{"key":`+jsonStr(st.Key)+`,"version":0,"clientID":"ann1","seq":1,"changes":[`+strconv.Itoa(len(st.Text))+`,[0,"Ann idea"]]}`); w.StatusCode != 200 {
		t.Fatalf("ann push: %d %s", w.StatusCode, out)
	}
	if w, _ := do("POST", "/s/live/cursor", ann, `{"key":`+jsonStr(st.Key)+`,"clientID":"ann1","from":0,"to":0}`); w.StatusCode != 204 {
		t.Fatalf("ann cursor: %d", w.StatusCode)
	}

	// 1. Bob joins without writing anything -> STILL NOT a contributor -> discard returns 403!
	if w, _ := do("POST", "/s/live/start", bob, `{"key":`+jsonStr(st.Key)+`}`, "Content-Type", "application/json"); w.StatusCode != 200 {
		t.Fatalf("bob join: %d", w.StatusCode)
	}
	if w, out := do("POST", "/s/live/discard", bob, `{"key":`+jsonStr(st.Key)+`}`); w.StatusCode != 403 {
		t.Fatalf("non-contributor discard: got %d %s, want 403", w.StatusCode, out)
	}

	// 2. Bob writes an edit (now a contributor), but Ann is still active in the room -> discard returns 409!
	if w, out := do("POST", "/s/live/push", bob, `{"key":`+jsonStr(st.Key)+`,"version":1,"clientID":"bob1","seq":1,"changes":[`+strconv.Itoa(len(st.Text)+8)+`,[0," + Bob"]]}`); w.StatusCode != 200 {
		t.Fatalf("bob push: %d %s", w.StatusCode, out)
	}
	if w, out := do("POST", "/s/live/discard", bob, `{"key":`+jsonStr(st.Key)+`}`); w.StatusCode != 409 {
		t.Fatalf("discard while Ann is active: got %d %s, want 409", w.StatusCode, out)
	}

	// 3. Once Ann leaves, Bob (a contributor) can discard, AND a recoverable copy is kept in live_discarded!
	if w, _ := do("POST", "/s/live/cursor", ann, `{"key":`+jsonStr(st.Key)+`,"clientID":"ann1","leave":true}`); w.StatusCode != 204 {
		t.Fatalf("ann leave: %d", w.StatusCode)
	}
	w, discBody := do("POST", "/s/live/discard", bob, `{"key":`+jsonStr(st.Key)+`}`)
	if w.StatusCode != 200 {
		t.Fatalf("contributor discard after Ann left: %d %s", w.StatusCode, discBody)
	}
	var discResp struct {
		Discarded bool  `json:"discarded"`
		DiscardID int64 `json:"discardId"`
	}
	_ = json.Unmarshal([]byte(discBody), &discResp)
	if !discResp.Discarded || discResp.DiscardID <= 0 {
		t.Fatalf("expected discardId > 0, got %s", discBody)
	}

	// 4. Non-contributor Carol cannot see or restore it (403); contributor Ann sees it in /s/live and restores it!
	if w, out := do("POST", "/s/live/restore", carol, `{"id":`+strconv.FormatInt(discResp.DiscardID, 10)+`}`); w.StatusCode != 403 {
		t.Fatalf("non-contributor restore: got %d %s, want 403", w.StatusCode, out)
	}
	if w, lst := do("GET", "/s/live?format=json", ann, ""); w.StatusCode != 200 || !strings.Contains(lst, `"discarded"`) || !strings.Contains(lst, "SharedIdeas") {
		t.Fatalf("discarded draft not listed for contributor Ann: %d %s", w.StatusCode, lst)
	}
	if w, rest := do("POST", "/s/live/restore", ann, `{"id":`+strconv.FormatInt(discResp.DiscardID, 10)+`}`); w.StatusCode != 200 || !strings.Contains(rest, "Ann idea + Bob") {
		t.Fatalf("restore failed: %d %s", w.StatusCode, rest)
	}
	if w, stBody := do("GET", "/s/live/state?key="+url.QueryEscape(st.Key), ann, ""); w.StatusCode != 200 || !strings.Contains(stBody, "Ann idea + Bob") {
		t.Fatalf("restored room state missing edits: %d %s", w.StatusCode, stBody)
	}
}

// 13.16: mod_live reuses sections.go (listSections/findSection/spliceSection) cleanly alongside PR #21.
func TestLive13_16ReusesCoreSections(t *testing.T) {
	doc := "---\ntags: [test]\n---\n# Title\n\n```sh\n## NotAHeading\n```\n\n## Alpha\n\nOne.\n\n## Alpha\n\nTwo.\n"
	secs := listSections(doc)
	if len(secs) != 2 {
		t.Fatalf("expected 2 sections from core sections.go, got %d: %+v", len(secs), secs)
	}
	sec2, ok := resolveLiveSection(doc, 2, "Alpha")
	if !ok || sec2.Start != secs[1].Start || sec2.End != secs[1].End {
		t.Fatalf("resolveLiveSection did not match sections.go second Alpha: %+v vs %+v", sec2, secs[1])
	}
	spliced, from, _ := spliceLive(doc, "", -1, 2, "Alpha", "## Alpha\n\nTwo edited.")
	if from != sec2.Start || !strings.Contains(spliced, "One.") || !strings.Contains(spliced, "Two edited.") {
		t.Fatalf("spliceLive mismatch:\n%s", spliced)
	}
}

// 13.17: Concurrent rename and idle room pruning never deadlock, and a rolled-back rename leaves hub rooms untouched.
func TestLive13_17RenameAndIdlePruneNoDeadlockAndRollbackSafe(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", true)

	if _, _, err := s.save("MoveA", "Alpha\n", "ann", "init", 0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.save("IdleOne", "Idle\n", "ann", "init", 0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.save("OtherPage", "Other\n", "ann", "init", 0); err != nil {
		t.Fatal(err)
	}
	w, body := do("POST", "/s/live/start", ann, `{"page":"MoveA"}`, "Content-Type", "application/json")
	if w.StatusCode != 200 {
		t.Fatal(w.StatusCode, body)
	}
	w, body = do("POST", "/s/live/start", ann, `{"page":"IdleOne"}`, "Content-Type", "application/json")
	if w.StatusCode != 200 {
		t.Fatal(w.StatusCode, body)
	}

	// (a) Stress rename + idle prune concurrently with a strict 5s timeout (previously deadlocked >8s!).
	done := make(chan struct{})
	go func() {
		defer close(done)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				from, to := "MoveA", "MoveB"
				if i%2 == 1 {
					from, to = "MoveB", "MoveA"
				}
				_, _ = s.rename(from, to, "ann")
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				if rm := s.getLiveRoom(liveRoomKey("IdleOne", "")); rm != nil {
					rm.mu.Lock()
					rm.updated = time.Now().Add(-(liveIdleActiveTTL + time.Minute))
					rm.mu.Unlock()
				}
				do("GET", "/s/live?format=json", ann, "")
				do("POST", "/s/live/start", ann, `{"page":"IdleOne"}`, "Content-Type", "application/json")
			}
		}()
		wg.Wait()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("deadlock between rename and pruneIdleLocked!")
	}

	// (b) Rolled-back rename transaction must NOT move in-memory rooms to the new title!
	if _, _, err := s.save("StayHere", "Keep me\n", "ann", "init", 0); err != nil {
		t.Fatal(err)
	}
	w, body = do("POST", "/s/live/start", ann, `{"page":"StayHere"}`, "Content-Type", "application/json")
	if w.StatusCode != 200 {
		t.Fatal(w.StatusCode, body)
	}
	tx, err := s.w.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := liveRenamed(tx, &Page{Title: "NeverCommitted"}, "StayHere"); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	_ = tx.Rollback()
	if s.getLiveRoom(liveRoomKey("StayHere", "")) == nil {
		t.Fatal("rolled-back rename moved room out of StayHere in memory")
	}
	if s.getLiveRoom(liveRoomKey("NeverCommitted", "")) != nil {
		t.Fatal("rolled-back rename left room under NeverCommitted in memory")
	}
}

// 13.19 (SQLite substr vs LIKE): Deleting a page with '%' in its title must not delete rooms of other pages!
func TestLive13_19PercentTitleDeleteDoesNotMatchOtherPages(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", true)

	p1, _, err := s.save("100%", "Exact 100%\n", "ann", "init", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.save("100% Cotton", "# Cotton\n\n## Loom\n\nWeave.\n", "ann", "init", 0); err != nil {
		t.Fatal(err)
	}

	w1, b1 := do("POST", "/s/live/start", ann, `{"page":"100%"}`, "Content-Type", "application/json")
	w2, b2 := do("POST", "/s/live/start", ann, `{"page":"100% Cotton"}`, "Content-Type", "application/json")
	w3, b3 := do("POST", "/s/live/start", ann, `{"page":"100% Cotton","section":"Loom"}`, "Content-Type", "application/json")
	if w1.StatusCode != 200 || w2.StatusCode != 200 || w3.StatusCode != 200 {
		t.Fatalf("starts failed: %d %d %d", w1.StatusCode, w2.StatusCode, w3.StatusCode)
	}
	var r1, r2, r3 struct{ Key string }
	_ = json.Unmarshal([]byte(b1), &r1)
	_ = json.Unmarshal([]byte(b2), &r2)
	_ = json.Unmarshal([]byte(b3), &r3)

	// Delete "100%": only "100%" room should be deleted; both "100% Cotton" rooms MUST survive in memory AND SQLite!
	if err := s.setDeleted(p1, true); err != nil {
		t.Fatal(err)
	}
	if w, _ := do("GET", "/s/live/state?key="+url.QueryEscape(r1.Key), ann, ""); w.StatusCode != 404 {
		t.Errorf("deleted 100%% room still reachable: %d", w.StatusCode)
	}
	if w, _ := do("GET", "/s/live/state?key="+url.QueryEscape(r2.Key), ann, ""); w.StatusCode != 200 {
		t.Errorf("100%% Cotton room was wrongly deleted: %d", w.StatusCode)
	}
	if w, _ := do("GET", "/s/live/state?key="+url.QueryEscape(r3.Key), ann, ""); w.StatusCode != 200 {
		t.Errorf("100%% Cotton#Loom room was wrongly deleted: %d", w.StatusCode)
	}
	var cnt int
	if err := s.r.QueryRow(`select count(*) from live_rooms where key in (?, ?)`, r2.Key, r3.Key).Scan(&cnt); err != nil || cnt != 2 {
		t.Fatalf("SQLite live_rooms rows for 100%% Cotton were wrongly deleted by LIKE wildcard: count=%d err=%v", cnt, err)
	}
}

func jsonStr(s string) string { b, _ := json.Marshal(s); return string(b) }

// Whoever types while another ends the session gets told where the room's text is in the saved
// page, and what others saved meanwhile, so that late letters can go on top of it.
func TestLiveClosedSaysWhereTheTextIs(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)
	p0, _, err := s.save("Where", "Intro 😀\n\n## Ideas\n\none\n\n## Notes\n\nkeep\n", "ann", "init", 0)
	if err != nil {
		t.Fatal(err)
	}
	_, body := do("POST", "/s/live/start", ann, `{"page":"Where","section":"Ideas","sectionIndex":1}`, "Content-Type", "application/json")
	var st struct{ Key, Text string }
	_ = json.Unmarshal([]byte(body), &st)
	rm := s.getLiveRoom(st.Key)
	ch := make(chan liveSSEMsg, 8)
	rm.mu.Lock()
	rm.subs[ch] = "bob"
	rm.mu.Unlock()
	if _, _, err := s.save("Where", "Intro 😀 longer\n\n## Ideas\n\none\n\nfrom outside\n\n## Notes\n\nkeep\n", "bob", "", p0.Rev); err != nil {
		t.Fatal(err)
	}
	cs, _ := json.Marshal(diffChangeSet(st.Text, "## Ideas now\n\none\n\n"))
	if w, out := do("POST", "/s/live/push", ann, `{"key":`+jsonStr(st.Key)+`,"version":0,"clientID":"a","seq":1,"changes":`+string(cs)+`}`); w.StatusCode != 200 {
		t.Fatal(w.StatusCode, out)
	}
	if w, out := do("POST", "/s/live/save", ann, `{"key":`+jsonStr(st.Key)+`,"close":true}`); w.StatusCode != 200 {
		t.Fatal(w.StatusCode, out)
	}
	room, closed := "## Ideas now\n\none\n\n", false
	first := true
	for m := range ch {
		var d struct {
			Changes    []json.RawMessage `json:"changes"`
			Start, End int
		}
		_ = json.Unmarshal([]byte(m.data), &d)
		switch m.event {
		case "step":
			if first { // ann's own change
				first = false
				continue
			}
			next, err := applyChangeSet(room, d.Changes)
			if err != nil {
				t.Fatal(err)
			}
			room = next
		case "closed":
			closed = true
			got, _ := s.load("Where")
			u := utf16.Encode([]rune(got.Text))
			if part := string(utf16.Decode(u[d.Start:d.End])); part != room || !strings.Contains(part, "from outside") {
				t.Fatalf("the page has %q there, the room %q", part, room)
			}
		}
	}
	if !closed {
		t.Fatal("no word that the session was closed")
	}
}

// A section session stays with its own text whatever becomes of its heading, also with changes from outside.
func TestLive13_21SectionFollowsItsPlace(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)
	for i, txt := range []string{"# Ideas\n\none\n", "#### Ideas\n\none\n\n### Below\n\nx\n", "one\n", "Plans\n\n## Notes\n\nmine\n", "", "## Ideas\n\none\n\n## More\n\ntwo\n"} {
		title := "Head" + strconv.Itoa(i)
		if _, _, err := s.save(title, "Intro\n\nsecond line\n\n## Ideas\n\none\n\n## Notes\n\nkeep\n\nlast\n", "ann", "init", 0); err != nil {
			t.Fatal(err)
		}
		_, body := do("POST", "/s/live/start", ann, `{"page":"`+title+`","section":"Ideas","sectionIndex":1}`, "Content-Type", "application/json")
		var st struct{ Key, Text string }
		_ = json.Unmarshal([]byte(body), &st)
		rm := s.getLiveRoom(st.Key)
		write := func(txt string) {
			rm.mu.Lock()
			rm.text, rm.dirty = txt, true
			rm.mu.Unlock()
		}
		outside := func(old, now string) {
			p, _ := s.load(title)
			if _, _, err := s.save(title, strings.Replace(p.Text, old, now, 1), "bob", "", p.Rev); err != nil {
				t.Fatal(err)
			}
		}
		save := func(closing string) {
			if w, out := do("POST", "/s/live/save", ann, `{"key":`+jsonStr(st.Key)+`,"close":`+closing+`}`); w.StatusCode != 200 {
				t.Fatalf("%q: %d %s", txt, w.StatusCode, out)
			}
		}
		write(txt)
		outside("Intro\n", "Intro, longer\nand longer\n")
		save("false")
		rm.mu.Lock()
		if got := strings.TrimSpace(rm.text); got != strings.TrimSpace(txt) {
			t.Errorf("%q: after the save the session has %q", txt, got)
		}
		rm.mu.Unlock()
		// again, after a restart
		if err := startLive(s.Store); err != nil {
			t.Fatal(err)
		}
		rm = s.getLiveRoom(st.Key)
		more := strings.TrimSpace(txt) + "\n\nadded\n"
		write(more)
		outside("last\n", "last, changed\n")
		save("true")
		want := "Intro, longer\nand longer\n\nsecond line\n\n" + more + "\n## Notes\n\nkeep\n\nlast, changed\n"
		if got, _ := s.load(title); got.Text != want {
			t.Errorf("%q:\n%q\nwant\n%q", txt, got.Text, want)
		}
	}
}

func TestLiveFollow(t *testing.T) {
	from := "a\n\n## I\n\none\ntwo\n\n## N\n\nx\n"
	part := "## I\n\none\ntwo\n\n"
	for _, c := range [][2]string{
		{"a\nb\n\n## I\n\none\ntwo\n\n## N\n\ny\n", part},
		{"a\n\n## I\n\none\nbetween\ntwo\n\n## N\n\nx\n", "## I\n\none\nbetween\ntwo\n\n"},
		{"a\n\n## J\n\none\nand\ntwo\n\n## N\n\nx\n", "## J\n\none\nand\ntwo\n\n"},
		{"a\n\n## I\n\none!\ntwo\n\n## New\n\nz\n\n## N\n\nx\n", "## I\n\none!\ntwo\n\n"},
	} {
		i := strings.Index(from, part)
		if a, b := followLive(from, c[0], i, i+len(part)); c[0][a:b] != c[1] {
			t.Errorf("%q: %q", c[0], c[0][a:b])
		}
	}
}
