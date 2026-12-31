//go:build !no_guard

package main

import (
	"html/template"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAsideCacheAndInvalidation(t *testing.T) {
	s, _ := setup(t)
	if _, _, err := s.save("Horse", "An animal.", "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("The [[Horse]] and the [[Unicorn]].\n\n", 10000)
	if !setAside(long) {
		t.Fatal("expected heavy page")
	}

	size := func() int {
		layouts.Lock()
		defer layouts.Unlock()
		return len(layouts.m)
	}
	had := size()
	h1, err := s.render(long)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(h1), `<a href="/w/Unicorn" class="new">Unicorn</a>`) {
		t.Fatalf("expected redlink for Unicorn before creation")
	}
	if cached := size() - had; cached != 1 {
		t.Fatalf("%d layouts were kept, not 1", cached)
	}

	// Second render hits the cache directly.
	h2, err := s.render(long)
	if err != nil || h2 != h1 {
		t.Fatalf("cached render mismatch: err=%v same=%v", err, h2 == h1)
	}

	// Creating the linked page  invalidates the cached HTML.
	p, _, err := s.save("Unicorn", "A mythical horse.", "ann", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	h3, err := s.render(long)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(h3), `class="new"`) {
		t.Fatalf("expected Unicorn link to resolve after creation")
	}

	// Deleting the page brings the mark back.
	if err := s.setDeleted(p, true); err != nil {
		t.Fatal(err)
	}
	h4, err := s.render(long)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(h4), `<a href="/w/Unicorn" class="new">Unicorn</a>`) {
		t.Fatalf("expected redlink for Unicorn after deletion")
	}
}

// An import beside the running server changes what a kept layout shows.
func TestAsideCacheSeesOtherPrograms(t *testing.T) {
	s, _ := setup(t)
	long := strings.Repeat("The [[Unicorn]].\n\n", 20000)
	if h, err := s.render(long); err != nil || !strings.Contains(string(h), `class="new"`) {
		t.Fatal("no missing link", err)
	}
	var file string
	if err := s.r.QueryRow(`select file from pragma_database_list where name='main'`).Scan(&file); err != nil {
		t.Fatal(err)
	}
	other, err := open(file, 8)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { other.r.Close(); other.w.Close() }()
	if _, _, err := other.save("Unicorn", "x\n", "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	if h, err := s.render(long); err != nil || strings.Contains(string(h), `class="new"`) {
		t.Fatal("the link still shows as missing", err)
	}
}

func TestRenderCacheConcurrent(t *testing.T) {
	var c renderCache
	// Oversized items are skipped.
	big := make([]byte, asideMaxItem+1)
	c.put(asideKey{hash: [32]byte{1}}, template.HTML(big))
	if _, ok := c.get(asideKey{hash: [32]byte{1}}); ok {
		t.Fatal("oversized item should not be cached")
	}
	// Eviction caps entry count at asideMaxEntries.
	for i := range asideMaxEntries + 10 {
		var k asideKey
		k.hash[0] = byte(i)
		k.hash[1] = byte(i >> 8)
		c.put(k, "ok")
	}
	c.Lock()
	n := len(c.m)
	c.Unlock()
	if n != asideMaxEntries {
		t.Fatalf("cache len = %d, want %d", n, asideMaxEntries)
	}
	// Concurrent puts and gets remain race-free.
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 50 {
				var k asideKey
				k.hash[0] = byte(id)
				k.hash[1] = byte(i)
				c.put(k, template.HTML(strings.Repeat("x", 1024)))
				_, _ = c.get(k)
			}
		}(g)
	}
	wg.Wait()
}

func TestAsideCacheInvalidatesOnDataTableEdit(t *testing.T) {
	if !hasModule("sheets") {
		t.Skip("sheets module not enabled")
	}
	s, _ := setup(t)
	p, _, err := s.save("d:grain", "---\ncolumns:\n  Year: year\n  Price: number\n---\n| Year | Price |\n| --- | --: |\n| 1790 | 54 |\n", "ann", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	host := "See prices:\n\n![[d:grain]]\n"
	h1, err := s.render(host)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(h1), ">54<") {
		t.Fatalf("first render missing initial price 54:\n%s", h1)
	}
	// Edit d:grain in place (same page ID, new rev): cached layout must invalidate.
	if _, _, err := s.save("d:grain", "---\ncolumns:\n  Year: year\n  Price: number\n---\n| Year | Price |\n| --- | --: |\n| 1790 | 99 |\n", "ann", "", p.Rev); err != nil {
		t.Fatal(err)
	}
	h2, err := s.render(host)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(h2), ">99<") || strings.Contains(string(h2), ">54<") {
		t.Fatalf("cached layout served stale embedded d: table after edit:\n%s", h2)
	}
}

// The second process is this program itself, which in a test is the test.
func TestMain(m *testing.M) {
	if os.Getenv("NAIAD_LAYOUT") != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

func TestGuardHeavyPages(t *testing.T) {
	s, _ := setup(t)
	ok := func(name, text, want string) {
		t.Helper()
		at := time.Now()
		h, err := s.on("X").render(text)
		if err != nil || !strings.Contains(string(h), want) {
			t.Errorf("%s: %v %.80q", name, err, h)
		}
		if d := time.Since(at); d > 25*time.Second {
			t.Errorf("%s took %v", name, d)
		}
	}
	s.save("Horse", "An animal.", "ann", "", 0)
	long := strings.Repeat("The [[Horse]] and the [[Unicorn]].\n\n", 10000)
	if !setAside(long) || setAside("A [[Horse]].\n\n| a | b |\n|---|---|\n| 1 | 2 |\n") {
		t.Error("heavy is wrong")
	}
	ok("a long page", long, `<p>The <a href="/w/Horse">Horse</a> and the <a href="/w/Unicorn" class="new">Unicorn</a>.</p>`)
	ok("a wide table", strings.Repeat("|a", 11000)+"|\n"+strings.Repeat("|-", 11000)+"|\n"+strings.Repeat("|\n", 40000), "too heavy")
	ok("the same again", strings.Repeat("|a", 11000)+"|\n"+strings.Repeat("|-", 11000)+"|\n"+strings.Repeat("|\n", 40000), "too heavy")
	ok("a small page after it", "A [[Horse]].", "Horse")

	at := time.Now()
	if _, _, err := s.save("Brackets", strings.Repeat("[[a", 100000), "ann", "", 0); err != nil || time.Since(at) > 5*time.Second {
		t.Error("open brackets:", err, time.Since(at))
	}
	var many strings.Builder
	for i := range mostLinks + 1 {
		many.WriteString("[[p" + strconv.Itoa(i) + "]] ")
	}
	if _, _, err := s.save("Links", many.String(), "ann", "", 0); err == nil {
		t.Error("a page with too many links was saved")
	}
	if err := tooLarge(strings.Repeat("a", mostText+1)); err == nil {
		t.Error("more than 2 MB can be saved")
	}
}

func TestHeavyTriggers(t *testing.T) {
	// Reference-link amplification: long target repeated by many marks.
	ref := "[a]: " + strings.Repeat("x", 4000) + "\n" + strings.Repeat("[a]", 2500)
	if !setAside(ref) {
		t.Error("reference-link amplification should be heavy")
	}
	// Many marks under plainText size.
	if !setAside(strings.Repeat("*", plainMarks+1)) {
		t.Error("marks over plainMarks should be heavy")
	}
	// Wide table cells under plainText size.
	tbl := strings.Repeat("|a", 200) + "|\n" + strings.Repeat("|-", 200) + "|\n" + strings.Repeat("|\n", 600)
	if !setAside(tbl) {
		t.Error("cells over plainCells should be heavy")
	}
	if setAside("Short normal text with [a](https://example.org) and *emphasis*.\n") {
		t.Error("plain short page should not be heavy")
	}
}
