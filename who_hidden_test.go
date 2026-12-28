//go:build !no_who

package main

import (
	"strings"
	"testing"
)

// The writer and the comment of a hidden version are not shown, as in the history, though its words may still be in the page.
func TestWhoOfHidden(t *testing.T) {
	s, do := setup(t)
	a, _, _ := s.save("Plough", "one two three four\n", "zoe", "", 0)
	b, _, _ := s.save("Plough", "one two three four\n\nfive six seven eight\n", "realname", "rude words", a.Rev)
	s.save("Plough", "one two three four\n\nfive six seven eight\n\nnine ten eleven\n", "zoe", "", b.Rev)
	if _, x := do("GET", "/w/Plough?who", "", ""); !strings.Contains(x, "realname") || !strings.Contains(x, "rude words") {
		t.Error("not shown before it is hidden")
	}
	if _, err := s.w.Exec(`update revisions set hidden=1 where id=?`, b.Rev); err != nil {
		t.Fatal(err)
	}
	if _, x := do("GET", "/w/Plough?who", "", ""); strings.Contains(x, "realname") || strings.Contains(x, "rude words") || !strings.Contains(x, "A hidden version") || !strings.Contains(x, "zoe") {
		t.Error(x)
	}
}
