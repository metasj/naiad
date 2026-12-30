//go:build !no_sheets && !no_tables

package main

import (
	"strings"
	"testing"
)

// A page over the formula limit stays readable, and says so when a table's filter was not applied.
func TestReviewOverLimit(t *testing.T) {
	s, _ := setup(t)
	s.save("d:big", "---\ncolumns:\n  Year: number\n  Cost: number\n  Share: = Cost/SUM(all(Cost))\n---\n| Year | Cost |\n|---|---|\n"+strings.Repeat("| 1900 | 5 |\n", 5000), "ann", "", 0)
	h, err := s.renderInside(strings.Repeat("![[d:big]]\n\n", 10))
	if err != nil || strings.Count(string(h), "<tr") < 5000 {
		t.Errorf("ten tables of 5,000 rows: %d rows shown (%v)", strings.Count(string(h), "<tr"), err)
	}
	h, _ = s.renderInside(strings.Repeat("![[d:big]]\n\n", 6) + "![[d:big|where=Cost > 6|rows=3]]\n")
	if x := string(h); strings.Contains(x[strings.LastIndex(x, "exceeded"):], "<td") && !strings.Contains(x, "without its filter") {
		t.Error("rows that don't match the filter are shown without a word about it")
	}
}
