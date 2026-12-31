//go:build !no_live && !no_join && !no_hold

package main

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 13.11 (cross-module): Held accounts (mod_hold) and fresh accounts (mod_join) cannot bypass
// moderation or link/size limits through a live scratchpad, and Refused errors return 403.
func TestLive13_11HoldAndJoinProtections(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)
	held := account(t, s, "helduser", false)
	fresh := account(t, s, "freshuser", false)

	// Mark helduser as uncertain (held for review) and freshuser as a newly registered account.
	if err := s.setClass("helduser", uncertain, "test probation"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.w.Exec(`insert into joined(name, made, state) values(?,?,?)`, "freshuser", time.Now().Unix(), ""); err != nil {
		t.Fatal(err)
	}

	if _, _, err := s.save("GuardPage", "Initial content.\n", "ann", "init", 0); err != nil {
		t.Fatal(err)
	}

	// Ann opens a live room.
	w, body := do("POST", "/s/live/start", ann, `{"page":"GuardPage"}`, "Content-Type", "application/json")
	if w.StatusCode != 200 {
		t.Fatalf("start: %d %s", w.StatusCode, body)
	}
	var st struct {
		Key  string `json:"key"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal([]byte(body), &st)

	// 1. Held account is refused on liveStart and livePush (403 with clear message).
	if w, out := do("POST", "/s/live/start", held, `{"page":"GuardPage"}`, "Content-Type", "application/json"); w.StatusCode != 403 || !strings.Contains(out, "looked at") {
		t.Fatalf("held account start: got %d %s, want 403", w.StatusCode, out)
	}
	if w, out := do("POST", "/s/live/push", held, `{"key":`+jsonStr(st.Key)+`,"version":0,"clientID":"h1","seq":1,"changes":[`+strconv.Itoa(len(st.Text))+`,[0,"sneaky"]]}`); w.StatusCode != 403 {
		t.Fatalf("held account push: got %d %s, want 403", w.StatusCode, out)
	}

	// Even if a held account calls /s/live/save on an existing room, m.Take intercepts it (never saves straight to page!).
	if w, out := do("POST", "/s/live/push", ann, `{"key":`+jsonStr(st.Key)+`,"version":0,"clientID":"a1","seq":1,"changes":[`+strconv.Itoa(len(st.Text))+`,[0,"Ann draft"]]}`); w.StatusCode != 200 {
		t.Fatalf("ann push: %d %s", w.StatusCode, out)
	}
	if w, out := do("POST", "/s/live/save", held, `{"key":`+jsonStr(st.Key)+`,"close":true}`); w.StatusCode != 200 || !strings.Contains(out, `"held":true`) {
		t.Fatalf("held account save should be intercepted by Take: got %d %s", w.StatusCode, out)
	}
	got, _ := s.load("GuardPage")
	if strings.Contains(got.Text, "Ann draft") {
		t.Fatalf("held account save bypassed review and modified live page directly:\n%s", got.Text)
	}

	// 2. Fresh account pushing >3 external links is refused with 403 and the real refusal message.
	spamLinks := " https://a.example https://b.example https://c.example https://d.example"
	if w, out := do("POST", "/s/live/push", fresh, `{"key":`+jsonStr(st.Key)+`,"version":1,"clientID":"f1","seq":1,"changes":[`+strconv.Itoa(len(st.Text)+9)+`,[0,`+jsonStr(spamLinks)+`]]}`); w.StatusCode != 403 || !strings.Contains(out, "links") {
		t.Fatalf("fresh account >3 links push: got %d %s, want 403 with link limit message", w.StatusCode, out)
	}

	// 3. Fresh account pushing >300 KB is refused with 403 (joinLiveCheck newBytes).
	bigFresh := strings.Repeat("b", newBytes+1024)
	if w, out := do("POST", "/s/live/push", fresh, `{"key":`+jsonStr(st.Key)+`,"version":1,"clientID":"f1","seq":2,"changes":[`+strconv.Itoa(len(st.Text)+9)+`,[0,`+jsonStr(bigFresh)+`]]}`); w.StatusCode != 403 || !strings.Contains(out, "KB") {
		t.Fatalf("fresh account >300KB push: got %d %s, want 403 with KB limit message", w.StatusCode, out)
	}

	// 4. Refused error from s.save (e.g. fresh account saving a room where someone else added >3 links) returns 403 with its own text, NOT 500!
	if w, out := do("POST", "/s/live/push", ann, `{"key":`+jsonStr(st.Key)+`,"version":1,"clientID":"a1","seq":2,"changes":[`+strconv.Itoa(len(st.Text)+9)+`,[0,`+jsonStr(spamLinks)+`]]}`); w.StatusCode != 200 {
		t.Fatalf("ann push links: %d %s", w.StatusCode, out)
	}
	// Mark freshuser as judged so mod_hold doesn't intercept before s.save's joinSaved Refused error.
	if err := s.setClass("freshuser", "", "judged"); err != nil {
		t.Fatal(err)
	}
	if w, out := do("POST", "/s/live/save", fresh, `{"key":`+jsonStr(st.Key)+`,"close":true}`); w.StatusCode != 403 || strings.Contains(out, "Something went wrong") || !strings.Contains(out, "links") {
		t.Fatalf("Refused from s.save should return 403 with real message, got %d %q", w.StatusCode, out)
	}
}

// 13.15 (cross-module): Held accounts (mod_hold) and fresh accounts (mod_join) cannot discard an in-use room.
func TestLive13_15HeldAndFreshCannotDiscard(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)
	held := account(t, s, "helduser", false)
	fresh := account(t, s, "freshuser", false)

	if err := s.setClass("helduser", uncertain, "test probation"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.w.Exec(`insert into joined(name, made, state) values(?,?,?)`, "freshuser", time.Now().Unix(), ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.save("TeamScratch", "Start.\n", "ann", "init", 0); err != nil {
		t.Fatal(err)
	}
	w, body := do("POST", "/s/live/start", ann, `{"page":"TeamScratch"}`, "Content-Type", "application/json")
	if w.StatusCode != 200 {
		t.Fatalf("start: %d %s", w.StatusCode, body)
	}
	var st struct {
		Key  string `json:"key"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal([]byte(body), &st)
	if w, out := do("POST", "/s/live/push", ann, `{"key":`+jsonStr(st.Key)+`,"version":0,"clientID":"a1","seq":1,"changes":[`+strconv.Itoa(len(st.Text))+`,[0,"Important notes"]]}`); w.StatusCode != 200 {
		t.Fatalf("push: %d %s", w.StatusCode, out)
	}
	if w, _ := do("POST", "/s/live/cursor", ann, `{"key":`+jsonStr(st.Key)+`,"clientID":"a1","from":0,"to":0}`); w.StatusCode != 204 {
		t.Fatalf("cursor: %d", w.StatusCode)
	}

	// Held account refused with 403.
	if w, out := do("POST", "/s/live/discard", held, `{"key":`+jsonStr(st.Key)+`}`); w.StatusCode != 403 {
		t.Fatalf("held account discard: got %d %s, want 403", w.StatusCode, out)
	}
	// Fresh non-contributor account refused with 403.
	if w, out := do("POST", "/s/live/discard", fresh, `{"key":`+jsonStr(st.Key)+`}`); w.StatusCode != 403 {
		t.Fatalf("fresh account discard: got %d %s, want 403", w.StatusCode, out)
	}
	// Room is still intact!
	if w, stBody := do("GET", "/s/live/state?key="+st.Key, ann, ""); w.StatusCode != 200 || !strings.Contains(stBody, "Important notes") {
		t.Fatalf("room was damaged after refused discards: %d %s", w.StatusCode, stBody)
	}
}
