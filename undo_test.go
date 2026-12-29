//go:build !no_undo

package main

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
)

func TestUndo(t *testing.T) {
	s, do := setup(t)
	ann, bob := account(t, s, "ann", false), account(t, s, "bob", false)
	put := func(who, text string) int64 {
		p, _ := s.load("Plough")
		if p == nil {
			p = &Page{}
		}
		if w, b := do("PUT", "/w/Plough", who, text, "If-Match", fmt.Sprint(p.Rev)); w.StatusCode != 204 {
			t.Fatal(w.StatusCode, b)
		}
		p, _ = s.load("Plough")
		return p.Rev
	}
	first := put(ann, "# Plough\n\none\n\ntwo\n\nthree\n")
	bad := put(bob, "# Plough\n\nSPAM\n\ntwo\n\nthree\n")
	put(ann, "# Plough\n\nSPAM\n\ntwo\n\nthree and more\n")
	undo := func(who string, rev int64) (int, string) {
		w, b := do("POST", "/s/undo", who, url.Values{"title": {"Plough"}, "rev": {fmt.Sprint(rev)}}.Encode(), "Content-Type", "application/x-www-form-urlencoded")
		return w.StatusCode, b
	}
	if _, b := do("GET", fmt.Sprintf("/w/Plough?undo&rev=%d", bad), ann, ""); !strings.Contains(b, "<del>SPAM\n</del><ins>one\n</ins>") {
		t.Error("the page does not show the change: ", b)
	}
	if c, _ := undo("", bad); c != 401 {
		t.Error("undone without an account: ", c)
	}
	if c, _ := undo(ann, bad); c != 303 {
		t.Error(c)
	}
	p, _ := s.load("Plough")
	if p.Text != "# Plough\n\none\n\ntwo\n\nthree and more\n" {
		t.Errorf("%q", p.Text)
	}
	if c, b := undo(ann, bad); c != 409 || !strings.Contains(b, "Nothing is left") && !strings.Contains(b, "Later edits") {
		t.Error("undone twice: ", c, b)
	}
	if c, b := undo(ann, first); c != 409 || !strings.Contains(b, "made the page") {
		t.Error(c, b)
	}
	put(ann, "# Plough\n\nuno\n\ntwo\n\nthree and more\n")
	x := put(bob, "# Plough\n\neins\n\ntwo\n\nthree and more\n")
	put(ann, "# Plough\n\neins zwei\n\ntwo\n\nthree and more\n")
	if c, b := undo(ann, x); c != 409 || !strings.Contains(b, "Later edits") {
		t.Error("an edit under a later one: ", c, b)
	}
}
