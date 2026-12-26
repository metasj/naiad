//go:build !no_patrol

package main

import (
	"fmt"
	"math/rand"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var blanks = regexp.MustCompile(`\n{3,}`)

// The short way of rejoin has to give what merging whole texts step by step gives,
// where that finds no clash, and never leave a bad line in.
// Several blank lines count as one, as on the page.
func TestRejoin(t *testing.T) {
	s, err := open(t.TempDir()+"/w.db", 8)
	if err != nil {
		t.Fatal(err)
	}
	whole, done := 0, 0
	one := func(s string) string { return strings.TrimSpace(blanks.ReplaceAllString(s, "\n\n")) }
	for seed := range int64(300) {
		r := rand.New(rand.NewSource(seed))
		var now []string
		for i := range 60 {
			now = append(now, fmt.Sprint("line ", i), "")
		}
		var l []step
		var texts []string
		for i := range 12 {
			if i > 0 {
				p := r.Intn(len(now) + 1)
				del := min(r.Intn(3), len(now)-p)
				now = slices.Concat(now[:p], []string{fmt.Sprintf("edit %d", i), ""}[:r.Intn(3)], now[p+del:])
			}
			text := strings.Join(now, "\n")
			b, err := s.w.Exec(`insert into revisions(page,time,author,comment,size,text) values(?,0,'A','',0,?)`, 100000+seed, pack(text))
			if err != nil {
				t.Fatal(err)
			}
			id, _ := b.LastInsertId()
			l = append(l, step{id, i > 0 && r.Intn(2) == 0})
			texts = append(texts, text)
		}
		want, clash := texts[0], false
		for i := 1; i < len(l) && !clash; i++ {
			if l[i].bad {
				continue
			}
			if want == texts[i-1] || want == texts[i] {
				want = texts[i]
			} else if x, err := merge(l[i].id, texts[i-1], want, texts[i]); err != nil {
				clash = true
			} else {
				want = x
			}
		}
		got, err := rejoin(s.r, l)
		if !clash && (err != nil || one(got) != one(want)) {
			t.Fatalf("seed %d: err %v\nwant %q\ngot  %q", seed, err, want, got)
		}
		for i, x := range l {
			if x.bad && err == nil && slices.Contains(strings.Split(got, "\n"), fmt.Sprint("edit ", i)) {
				t.Fatalf("seed %d: edit %d is still there\n%q", seed, i, got)
			}
		}
		if err == nil {
			done++
		}
		if !clash {
			whole++
		}
	}
	if whole < 50 {
		t.Fatal("too few histories to compare:", whole)
	}
	t.Log("of 300 histories, merging whole texts finished", whole, "and rejoin", done)
}
