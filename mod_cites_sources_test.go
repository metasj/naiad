//go:build !no_cites && !no_sources

package main

import (
	"regexp"
	"strings"
	"testing"
)

// The line above the title is the same with a long and with a short note.
func TestShortNotes(t *testing.T) {
	s, do := setup(t)
	imported(t, s, "Britannica", "---\nkind: published\n---\nTexts.\n")
	imported(t, s, "Britannica/Encyclopædia Britannica, third edition", "---\nlabel: 3rd Ed.\nhide:\n  - Transcribed by N\n---\n# Encyclopædia Britannica, third edition\n\nA work.\n")
	imported(t, s, "d/source/eb3", eb3Page)
	note := func(page, url string) string {
		return "*Transcribed from the Encyclopædia Britannica, third edition (1797).*\n\n[[Encyclopædia Britannica, third edition|EB]], vol. IV, p. [" + page + "](" + url + "). Published 1788-1797. Transcribed by N. Signed X.\n\n"
	}
	imported(t, s, "Britannica/Wheat", "---\ntags: [grain]\n---\n# Wheat\n"+note("3", "https://example.org/124/x")+"WHEAT, a *grain*.\n")
	imported(t, s, "Britannica/Oats", "# Oats\n"+note("3", "https://example.org/other")+"OATS, a grain.\n")
	main := func(path string) string {
		_, b := do("GET", path, "", "")
		b = b[strings.Index(b, "<main"):]
		b = regexp.MustCompile(`(?s)<p hidden>.*?</p>|<footer.*`).ReplaceAllString(b, "")
		return b
	}
	was, other := main("/w/Britannica/Wheat"), main("/w/Britannica/Oats")
	if !strings.Contains(was, `3rd Ed.</a> (1797), vol. 4, p. <a href="https://example.org/124/x"`) && !strings.Contains(was, "vol. IV, p. ") {
		t.Error(was)
	}
	if err := shortenNotes(s, []string{"Britannica"}); err != nil {
		t.Fatal(err)
	}
	p, _ := s.load("Britannica/Wheat")
	if p.Text != "---\ntags: [grain]\n---\n# Wheat\n[@eb3, 4:3] Signed X.\n\nWHEAT, a *grain*.\n" {
		t.Errorf("%q", p.Text)
	}
	if is := main("/w/Britannica/Wheat"); is != strings.Replace(was, "vol. IV", "vol. 4", 1) {
		t.Errorf("another page:\n%s\n%s", was, is)
	}
	if main("/w/Britannica/Oats") != other {
		t.Error("a note that leads elsewhere was changed")
	}
	if x, src := brief(p.Text); x != "WHEAT, a grain." || src != "[@eb3, 4:3] Signed X." {
		t.Errorf("brief: %q %q", x, src)
	}
}
