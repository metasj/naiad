//go:build !no_sheets && !no_tables

package main

import (
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"testing"
	"time"
)

func reviewCost(f func()) (mb uint64, d time.Duration) {
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	at := time.Now()
	f()
	d = time.Since(at)
	runtime.ReadMemStats(&b)
	return (b.TotalAlloc - a.TotalAlloc) >> 20, d
}

// A text that doubles in each row must be stopped long before it fills the memory.
func TestReviewDoubling(t *testing.T) {
	_, req := setup(t)
	for _, f := range []string{"=prev(A)&prev(A)", "=CONCAT(prev(A),prev(A))", `=TEXTJOIN(\"\",FALSE,prev(A),prev(A))`, `=SUBSTITUTE(prev(A),\"x\",\"xx\")`} {
		body := `{"rows":[["A"],["xxxxxxxx"]` + strings.Repeat(`,["`+f+`"]`, 20) + `]}`
		code := 0
		mb, d := reviewCost(func() { r, _ := req(http.MethodPost, "/s/sheets/eval", "", body); code = r.StatusCode })
		t.Logf("%s: %d bytes, 20 rows: %d MB, %v, %d", f, len(body), mb, d, code)
		if mb > 50 {
			t.Errorf("%s: %d MB", f, mb)
		}
	}
}

// Long texts copied down a column must be charged as work too.
func TestReviewCopies(t *testing.T) {
	_, req := setup(t)
	long := strings.Repeat("x", 30000)
	for _, f := range []string{"=LOWER(prev(A))", `=prev(A)&\"\"`, "=TRIM(prev(A))"} {
		body := `{"rows":[["A"],["` + long + `"]` + strings.Repeat(`,["`+f+`"]`, 1500) + `]}`
		code := 0
		mb, d := reviewCost(func() { r, _ := req(http.MethodPost, "/s/sheets/eval", "", body); code = r.StatusCode })
		t.Logf("%s: %d bytes: %d MB, %v, %d", f, len(body), mb, d, code)
		if mb > 100 {
			t.Errorf("%s: %d MB", f, mb)
		}
	}
}

// A table of ordinary size with a share of the total in each row must be shown.
func TestReviewShare(t *testing.T) {
	s, _ := setup(t)
	for _, n := range []int{400, 500, 2000} {
		for name, col := range map[string]string{"share": "  Share: = Cost/SUM(all(Cost))\n", "plain": "  Twice: = Cost*2\n", "running": "  Run: = prev(Run)+Cost\n"} {
			title := fmt.Sprintf("d:%s%d", name, n)
			s.save(title, "---\ncolumns:\n  Year: number\n  Cost: number\n"+col+"---\n| Year | Cost |\n|---|---|\n"+strings.Repeat("| 1900 | 5 |\n", n), "ann", "", 0)
			h, _ := s.renderInside("![[" + title + "]]\n")
			if got := strings.Count(string(h), "<tr"); got < n {
				t.Errorf("%s, %d rows: %d shown, limit notes %d", name, n, got, strings.Count(string(h), "exceeded"))
			}
		}
	}
}

// When a table exceeds the formula limit, its stored rows are still shown with a note above them.
func TestReviewLimitShowsStoredRows(t *testing.T) {
	s, _ := setup(t)
	// Use above(Cost) on 1,000 rows so range bounds vary per row (not memoizable as whole-column) and hit the budget.
	s.save("d:over", "---\ncolumns:\n  Year: number\n  Cost: number\n  Above: = SUM(above(Cost))\n---\n| Year | Cost |\n|---|---|\n"+strings.Repeat("| 1900 | 5 |\n", 1000), "ann", "", 0)
	h, err := s.renderInside("![[d:over]]\n")
	if err != nil {
		t.Fatal(err)
	}
	hs := string(h)
	if !strings.Contains(hs, "exceeded") {
		t.Errorf("expected limit note above table")
	}
	if got := strings.Count(hs, "<tr"); got < 1000 {
		t.Errorf("expected stored rows to still be shown, got %d <tr>", got)
	}
}
