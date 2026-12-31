//go:build !no_embed && !no_boxes && !no_sheets

package main

import (
	"strings"
	"testing"
)

// A kept layout of a long page must not go on showing the old text of the pages that show in it.
func TestReviewKeptLayouts(t *testing.T) {
	s, _ := setup(t)
	table := "---\ncolumns:\n  A: text\n---\n| A |\n|---|\n| WORD |\n"
	for page, text := range map[string]string{"Omn": "WORD here.\n", "Tools": "> [!navbox] Tools\n> WORD\n", "d:prices": table} {
		long := strings.Repeat("Words about *ploughs*.\n\n", 9000) + "![[" + page + "]]\n"
		if !setAside(long) {
			t.Fatal("the page is not long enough")
		}
		p, _, err := s.save(page, strings.ReplaceAll(text, "WORD", "before"), "ann", "", 0)
		if err != nil {
			t.Fatal(err)
		}
		if h, err := s.on("Long").render(long); err != nil || !strings.Contains(string(h), "before") {
			t.Fatalf("%s is not shown (%v)", page, err)
		}
		if _, _, err = s.save(page, strings.ReplaceAll(text, "WORD", "after"), "ann", "", p.Rev); err != nil {
			t.Fatal(err)
		}
		if h, _ := s.on("Long").render(long); strings.Contains(string(h), "before") || !strings.Contains(string(h), "after") {
			t.Errorf("the long page shows the old text of %s", page)
		}
	}
}
