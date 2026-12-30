//go:build !no_embed && !no_sheets && !no_tables

package main

import (
	"strings"
	"testing"
)

// The module embed shows pages, and sheets shows tables. Each leaves the other's marks alone.
func TestEmbeddedPageAndTable(t *testing.T) {
	s, _ := setup(t)
	put := func(title, text string) {
		if _, _, err := s.save(title, text, "bob", "", 0); err != nil {
			t.Fatal(title, err)
		}
	}
	put("d:prices", "---\ncolumns:\n  Year: number\n  Cost: number\n  Twice: = Cost*2\n---\n| Year | Cost |\n|---|---|\n| 1790 | 21 |\n| 1791 | 5 |\n")
	put("Omn", "Words of Omn.\n")
	put("Sums", "| A | B |\n|---|---|\n| 21 | `=A*2` |\n")
	h, err := s.renderInside("![[d:prices]]\n\n![[d:prices|where=Cost < 10]]\n\n![[Omn]]\n\n![[Sums]]\n")
	x := string(h)
	if err != nil || strings.Count(x, `class="sheet-table"`) != 2 || strings.Count(x, `data-val="42"`) != 1 || strings.Count(x, `data-val="10"`) != 2 {
		t.Errorf("the tables are not shown as they should be (%v)\n%s", err, x)
	}
	if strings.Count(x, `class="embed"`) != 1 || !strings.Contains(x, "Words of Omn.") {
		t.Errorf("the page is not shown\n%s", x)
	}
	if !strings.Contains(x, ">Sums</a>") { // formulas take long to lay out, so this page stays a link
		t.Errorf("a page with formulas should be a link here\n%s", x)
	}
}
