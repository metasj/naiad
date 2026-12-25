//go:build !no_refs

package main

import (
	"strings"
	"testing"
)

func TestReferences(t *testing.T) {
	s, _ := setup(t)
	h, err := s.render("Ploughs are old.[^adam1808] They are heavy.[^adam1808]\n\n| A |\n| --- |\n| ox[^b] |\n\n[^adam1808]: Adam, *Ploughs*, 1808. https://example.org/a\n[^b]: See [[Horse]].\n")
	b := string(h)
	if err != nil || strings.Count(b, `class="footnote-ref"`) != 3 || strings.Count(b, "<li id=") != 2 || strings.Count(b, `class="footnote-backref"`) != 3 || !strings.Contains(b, `<a href="https://example.org/a">`) {
		t.Error(b, err)
	}
}
