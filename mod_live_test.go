//go:build !no_live

package main

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"testing"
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
}

func TestLiveSectionSliceAndSplice(t *testing.T) {
	doc := "# Notes\n\nIntro.\n\n## Ideas\n\n- A\n- B\n\n## Actions\n\n- Do X\n"
	st, en, ok := findSectionRange(doc, "Ideas")
	if !ok {
		t.Fatal("section Ideas not found")
	}
	if got := doc[st:en]; got != "## Ideas\n\n- A\n- B\n\n" {
		t.Fatalf("slice = %q", got)
	}
	updated := spliceSection(doc, "Ideas", "## Ideas\n\n- A\n- B\n- C")
	if !strings.Contains(updated, "- C\n\n## Actions\n\n- Do X\n") || !strings.Contains(updated, "Intro.") {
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

	// Public room list shows the open session.
	if w, lst := do("GET", "/s/live?page=Brainstorm&format=json", "", ""); w.StatusCode != 200 || !strings.Contains(lst, `"Ideas"`) {
		t.Fatalf("live list failed: %d %s", w.StatusCode, lst)
	}

	// 2. Ann pushes an edit at v0 -> v1; Bob pushes stale v0 -> gets 409 with missing step!
	nLen := len(started.Text)
	annPush := `{"key":` + jsonStr(started.Key) + `,"version":0,"clientID":"ann1","changes":[` + strconv.Itoa(nLen) + `,[0,"- Two\n"]]}`
	if w, out := do("POST", "/s/live/push", ann, annPush); w.StatusCode != 200 || !strings.Contains(out, `"version":1`) {
		t.Fatalf("ann push: %d %s", w.StatusCode, out)
	}
	bobStale := `{"key":` + jsonStr(started.Key) + `,"version":0,"clientID":"bob1","changes":[` + strconv.Itoa(nLen) + `,[0,"- Three\n"]]}`
	if w, out := do("POST", "/s/live/push", bob, bobStale); w.StatusCode != 409 || !strings.Contains(out, `"steps"`) {
		t.Fatalf("bob stale push: got %d %s, want 409 with steps", w.StatusCode, out)
	}
	// Bob rebases and pushes at v1 -> v2.
	bobRebased := `{"key":` + jsonStr(started.Key) + `,"version":1,"clientID":"bob1","changes":[` + strconv.Itoa(nLen+6) + `,[0,"- Three\n"]]}`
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
	liveHubs.Delete(s.Store)
	if err := startLive(s.Store); err != nil {
		t.Fatal(err)
	}
	if w, st := do("GET", "/s/live/state?key=" + url.QueryEscape(started.Key), "", ""); w.StatusCode != 200 || !strings.Contains(st, "- Two") || !strings.Contains(st, "- Three") {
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
	if w, _ := do("GET", "/s/live/state?key=" + url.QueryEscape(started.Key), "", ""); w.StatusCode != 404 {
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

	push := `{"key":` + jsonStr(st.Key) + `,"version":0,"clientID":"ann1","changes":[` + strconv.Itoa(len(st.Text)) + `,[0,"- Preserved idea\n"]]}`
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
	liveHubs.Delete(s.Store)
	if err := startLive(s.Store); err != nil {
		t.Fatal(err)
	}

	// 3. Normal page view renders the suggested-edit banner with diff and Approve & save / Discard buttons.
	w, html := do("GET", "/w/Notes", carol, "")
	if w.StatusCode != 200 || !strings.Contains(html, "Unsaved live scratchpad draft") || !strings.Contains(html, "Preserved idea") || !strings.Contains(html, "Approve &amp; save") {
		t.Fatalf("expected preserved draft banner on /w/Notes, got %d:\n%s", w.StatusCode, html)
	}
	if w, diffJSON := do("GET", "/s/live/diff?key="+url.QueryEscape(st.Key), "", ""); w.StatusCode != 200 || !strings.Contains(diffJSON, `"hasChanges":true`) || !strings.Contains(diffJSON, "Preserved idea") {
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
	push2 := `{"key":` + jsonStr(st.Key) + `,"version":0,"clientID":"bob1","changes":[` + strconv.Itoa(len(st.Text)) + `,[0,"- Throwaway\n"]]}`
	if w, _ := do("POST", "/s/live/push", bob, push2); w.StatusCode != 200 {
		t.Fatalf("push 2: %d", w.StatusCode)
	}
	if w, out := do("POST", "/s/live/discard", bob, `{"key":`+jsonStr(st.Key)+`}`); w.StatusCode != 200 || !strings.Contains(out, `"discarded":true`) {
		t.Fatalf("discard: %d %s", w.StatusCode, out)
	}
	if w, _ := do("GET", "/s/live/state?key="+url.QueryEscape(st.Key), "", ""); w.StatusCode != 404 {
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

	// Delete the page: non-moderator must get 404 on state/diff/start and not see it in /s/live!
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
		t.Errorf("deleted page listed in /s/live for non-mod: %s", lst)
	}
	// Moderator CAN still access it.
	if w, _ := do("GET", "/s/live/state?key="+url.QueryEscape(st.Key), mod, ""); w.StatusCode != 200 {
		t.Errorf("moderator should still access deleted page live state: %d", w.StatusCode)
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
	push := `{"key":` + jsonStr(st.Key) + `,"version":0,"clientID":"ann1","changes":[` + strconv.Itoa(len(st.Text)) + `,[0,"- Carried across rename\n"]]}`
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

func jsonStr(s string) string { b, _ := json.Marshal(s); return string(b) }
