//go:build !no_who && !no_history

package main

import (
	"strings"
	"testing"
)

// Authorship with dated history: an older source that comes in later gets the credit for its words.
func TestWhoWithHistory(t *testing.T) {
	s, do := setup(t)
	const one = "A plough turns the soil before the seed goes in."
	p, _, err := s.save("Plough", one+" New.\n", "bob", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.importHistory(strings.NewReader(`{"title":"Plough","to":"1771-08-31","source":"First edition","text":"` + one + `\n"}`)); err != nil {
		t.Fatal(err)
	}
	if x, _ := s.load("Plough"); x.Rev != p.Rev {
		t.Fatal("the import went on top")
	}
	_, page := do("GET", "/w/Plough?who", "", "")
	if !strings.Contains(page, `title="First edition, 1771">A plough turns the soil`) || !strings.Contains(page, `title="bob, `) {
		t.Error(page)
	}
}
