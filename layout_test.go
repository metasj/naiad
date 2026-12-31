package main

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestHeavyPages(t *testing.T) {
	if hasModule("guard") {
		t.Skip("TestGuardHeavyPages is for this")
	}
	s, _ := setup(t)
	s.save("Horse", "An animal.", "ann", "", 0)
	var links strings.Builder
	for i := range mostLinks + 1 {
		links.WriteString("[[p" + strconv.Itoa(i) + "]] ")
	}
	deep := ""
	for i := range 300 {
		deep += strings.Repeat("  ", i) + "- a\n"
	}
	wide := strings.Repeat("|a", 1100) + "|\n" + strings.Repeat("|-", 1100) + "|\n"
	for name, x := range map[string]struct {
		text string
		no   bool
	}{
		"a long page":        {strings.Repeat("The [[Horse]] and the [[Unicorn]].\n\n", 20000), false},
		"a long table":       {"| a | b |\n|---|---|\n" + strings.Repeat("| 1 | [[Horse]] |\n", 1500), false},
		"open brackets":      {strings.Repeat("[[a", 100000), true},
		"stars":              {strings.Repeat("*a_ ", 10000), true},
		"a wide table":       {wide + strings.Repeat("|\n", 40000), true},
		"a repeated address": {"[a]: " + strings.Repeat("x", 4000) + "\n" + strings.Repeat("[a]", 2500), true},
		"footnotes":          {strings.Repeat("[^1]\n\n", 100000), true},
		"deep lists":         {deep + strings.Repeat("\n", 100000), true},
	} {
		at := time.Now()
		h, err := s.render(x.text)
		if err != nil || strings.Contains(string(h), "too heavy") != x.no {
			t.Errorf("%s: %v %.80q", name, err, h)
		}
		if d := time.Since(at); d > 5*time.Second {
			t.Errorf("%s took %v", name, d)
		}
	}
	if _, _, err := s.save("Links", links.String(), "ann", "", 0); err == nil {
		t.Error("a page with too many links was saved")
	}
	if err := tooLarge(strings.Repeat("a", mostText+1)); err == nil {
		t.Error("more than 2 MB can be saved")
	}
}

// Joining two edits of a text with very many lines could take a minute, in which nobody else could save.
func TestLongMerge(t *testing.T) {
	s, _ := setup(t)
	many := func(n int) string {
		var b strings.Builder
		for i := range 60000 {
			b.WriteString(strconv.Itoa(i*n%53) + "\n")
		}
		return b.String()
	}
	p, _, err := s.save("Long", many(1), "ann", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	s.save("Long", many(2), "ann", "", p.Rev)
	at := time.Now()
	if _, _, err = s.save("Long", many(3), "bob", "", p.Rev); !errors.Is(err, ErrConflict) || time.Since(at) > 5*time.Second {
		t.Error(err, time.Since(at))
	}
}
