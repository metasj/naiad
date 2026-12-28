//go:build !no_notes

package main

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"
)

// Lists of similar entries, edited in several ways at once. Each comment must stay on its own entry, or say that its words changed.
func TestHighlightLists(t *testing.T) {
	syl := []string{"ab", "ber", "car", "dun", "el", "for", "gla", "haw", "in", "jed", "kel", "lan", "mon", "nor", "ob", "per"}
	kinds := []string{"a town of Scotland", "a village of England", "a parish of Wales", "a burgh of Fife"}
	for _, n := range []int{10, 100, 300, 1000} {
		for _, how := range []string{"insert", "delete", "both", "swap", "reword"} {
			rnd := rand.New(rand.NewSource(int64(n)))
			var names, a, b []string
			seen := map[string]bool{}
			for len(names) < n {
				x := syl[rnd.Intn(16)] + syl[rnd.Intn(16)] + syl[rnd.Intn(16)]
				if !seen[x] {
					seen[x] = true
					names = append(names, strings.ToUpper(x))
				}
			}
			want := make([]bool, n)
			for i, x := range names {
				k, pop := kinds[rnd.Intn(4)], 100+rnd.Intn(9000)
				line := func(verb string) string {
					return fmt.Sprintf("%s, %s, %s a market for corn and wool every week in summer, and the plough is made there. Pop. %d.", x, k, verb, pop)
				}
				a = append(a, line("has"))
				if (how == "insert" || how == "both") && i%7 == 0 {
					b = append(b, fmt.Sprintf("NEW%d, %s, holds a market for corn and wool every week in summer, and the plough is made there. Pop. %d.", i, k, 50+i))
				}
				if (how == "delete" || how == "both") && i%5 == 2 {
					continue
				}
				want[i] = true
				l := line("holds")
				if how == "reword" {
					l = fmt.Sprintf("%s. This place, %s, still holds a weekly market for corn, and the plough is made there by smiths.", x, k)
				}
				b = append(b, l)
			}
			if how == "swap" {
				for i := 0; i+1 < len(b); i += 2 {
					b[i], b[i+1] = b[i+1], b[i]
				}
			}
			old, now := strings.Join(a, "\n\n")+"\n", strings.Join(b, "\n\n")+"\n"
			start := time.Now()
			tm := buildTextMap(old, now)
			d := time.Since(start)
			osh, oat := shown(old)
			nsh, nat := shown(now)
			wrong, flagged, lost, ghost, ghostOK := 0, 0, 0, 0, 0
			for i, x := range names {
				c := anchorFromShown(int64(i+1), 1, 1, osh, oat, "plough", i, "", "", nil)
				c = advanceAnchor(c, tm, nsh, nat, 2, nil)
				if c.Status == "removed" {
					if want[i] {
						lost++
					}
					continue
				}
				right := strings.HasPrefix(now[strings.LastIndex(now[:c.FromPos], "\n")+1:], x)
				if !want[i] {
					ghost++
					if c.Status == "ok" {
						ghostOK++
					}
				} else if !right && c.Status == "ok" {
					wrong++
				} else if c.Status == "edited" {
					flagged++
				}
			}
			t.Logf("%4d entries, %-6s: %d on the wrong entry marked ok, %d marked changed, %d lost; of deleted entries %d moved elsewhere, %d of them marked ok; %v", n, how, wrong, flagged, lost, ghost, ghostOK, d.Round(time.Millisecond))
			if wrong > 0 || lost > 0 {
				t.Errorf("%d entries, %s: %d comments moved to another entry without a mark, %d lost though their entry is still there", n, how, wrong, lost)
			}
		}
	}
}
