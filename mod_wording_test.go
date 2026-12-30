//go:build !no_wording

package main

import (
	"net/url"
	"strings"
	"testing"
)

func TestWordingLevels(t *testing.T) {
	s, do := setup(t)
	ann, bo, ad := account(t, s, "ann", false), account(t, s, "bo", false), account(t, s, "ad", true)
	do("PUT", "/w/Plough", ann, "# Plough\nIt turns the soil.\n")
	post := func(path, who string, want int, kv ...string) string {
		t.Helper()
		v := url.Values{}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		w, _ := do("POST", path, who, v.Encode(), "Content-Type", "application/x-www-form-urlencoded")
		if w.StatusCode != want {
			t.Errorf("%s %v: got %d, want %d", path, kv, w.StatusCode, want)
		}
		return w.Header.Get("X-Note")
	}
	sees := func(who string, h []string, yes string, no ...string) {
		t.Helper()
		_, b := do("GET", "/w/Plough", who, "", h...)
		if !strings.Contains(b, yes) {
			t.Errorf("%q is missing", yes)
		}
		for _, x := range no {
			if strings.Contains(b, x) {
				t.Errorf("%q should not be there", x)
			}
		}
	}
	id := post("/s/note", ann, 303, "title", "Plough", "text", "This is RUBBISH, who wrote it?")
	calm := "/s/note/" + id + "/drama-free"
	post(calm, "", 401, "text", "x")
	post(calm, bo, 400, "text", " ")
	post("/s/note/"+id+"/loud", bo, 404, "text", "x")
	post("/s/note/999/simplified", bo, 404, "text", "x")
	post("/s/wording", bo, 400, "title", "Plough", "level", "loud")
	post(calm, bo, 303, "text", "I think this is wrong. <script>alert(1)</script>", "model", "Some model")

	// The original stays what everyone gets who has not chosen a level.
	sees(bo, nil, "RUBBISH", "I think this is wrong", `role="switch"`)
	post("/s/wording", bo, 303, "title", "Plough", "level", "drama-free")
	sees(bo, nil, "I think this is wrong", "<script>alert(1)")
	sees(bo, nil, "RUBBISH")
	sees(bo, nil, "by bo, with Some model")
	sees("", nil, "RUBBISH", "I think this is wrong")
	sees("", []string{"Cookie", "wording=drama-free"}, "I think this is wrong", "Add a drama-free")
	sees("", []string{"Cookie", "wording=simplified"}, "0 of 1 comments", "I think this is wrong")
	post("/s/wording", bo, 303, "title", "Plough", "level", "simplified")
	sees(bo, nil, "Add a simplified wording")
	post("/s/note/"+id+"/simplified", bo, 303, "do", "fine")
	sees(bo, nil, "RUBBISH", "Add a simplified wording", `role="switch"`)

	// The author's own wording stands; an admin can hide any version, and the one before comes back.
	post(calm, ann, 303, "text", "Who can check this?")
	post(calm, bo, 403, "text", "Something else")
	h := []string{"Cookie", "wording=drama-free"}
	sees("", h, "in their own words", "I think this is wrong")
	post(calm, bo, 403, "do", "hide", "version", "3")
	post(calm, ad, 303, "do", "hide", "version", "3")
	sees("", h, "I think this is wrong", "Who can check this")
	if _, b := do("GET", calm, bo, ""); strings.Contains(b, "Who can check this") || !strings.Contains(b, "I think this is wrong") {
		t.Error("hidden version on its page, or an earlier one missing")
	}
	if _, b := do("GET", "/s/recent", "", ""); !strings.Contains(b, "drama-free: I think this is wrong") || strings.Contains(b, "Who can check") {
		t.Error("recent changes")
	}

	// A hidden comment takes its wordings with it.
	post("/s/note/"+id, ad, 303, "do", "hide")
	sees("", h, "It turns the soil", "I think this is wrong")
	if w, _ := do("GET", calm, bo, ""); w.StatusCode != 404 {
		t.Error("wording of a hidden comment:", w.StatusCode)
	}
	post(calm, bo, 404, "text", "x")
	if _, b := do("GET", "/s/recent", "", ""); strings.Contains(b, "I think this is wrong") {
		t.Error("wording of a hidden comment in recent changes")
	}
}
