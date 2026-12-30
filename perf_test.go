package main

import (
	"html/template"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

func benchServer(b *testing.B) *Server {
	b.Helper()
	st, err := open(filepath.Join(b.TempDir(), "b.db"), 8)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { st.r.Close(); st.w.Close() })
	return &Server{Store: st, name: "Bench"}
}

func TestAsideCacheAndInvalidation(t *testing.T) {
	s, _ := setup(t)
	if _, _, err := s.save("Horse", "An animal.", "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("The [[Horse]] and the [[Unicorn]].\n\n", 10000)
	if !heavy(long) {
		t.Fatal("expected heavy page")
	}

	h1, err := s.render(long)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(h1), `<a href="/w/Unicorn" class="new">Unicorn</a>`) {
		t.Fatalf("expected redlink for Unicorn before creation")
	}
	s.asideCache.Lock()
	cached := len(s.asideCache.m)
	s.asideCache.Unlock()
	if cached != 1 {
		t.Fatalf("asideCache entries = %d, want 1", cached)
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

func TestRawIfNoneMatch304(t *testing.T) {
	s, do := setup(t)
	ad := account(t, s, "boss", true)
	p, _, err := s.save("Plough", "Turns the soil.", "boss", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	etag := `"` + strconv.FormatInt(p.Rev, 10) + `"`

	// Matching ETag returns 304 without body.
	w, body := do("GET", "/w/Plough?raw", "", "", "If-None-Match", etag)
	if w.StatusCode != http.StatusNotModified || body != "" || w.Header.Get("ETag") != etag {
		t.Fatalf("304 response: code=%d body=%q etag=%q", w.StatusCode, body, w.Header.Get("ETag"))
	}

	// Stale ETag returns full raw text.
	w, body = do("GET", "/w/Plough?raw", "", "", "If-None-Match", `"999999"`)
	if w.StatusCode != http.StatusOK || !strings.Contains(body, "Turns the soil.") {
		t.Fatalf("stale ETag response: code=%d body=%q", w.StatusCode, body)
	}

	// Hidden revision must still return 403 for non-admins even with matching ETag, and 304 for admins.
	if _, err := s.w.Exec(`update revisions set hidden=1 where id=?`, p.Rev); err != nil {
		t.Fatal(err)
	}
	w, _ = do("GET", "/w/Plough?raw", "", "", "If-None-Match", etag)
	if w.StatusCode != http.StatusForbidden {
		t.Fatalf("hidden rev for anon with If-None-Match: code=%d, want 403", w.StatusCode)
	}

	w, _ = do("GET", "/w/Plough?raw", ad, "")
	if w.StatusCode != http.StatusOK {
		t.Fatalf("admin raw fetch: code=%d", w.StatusCode)
	}
	w, _ = do("GET", "/w/Plough?raw", ad, "", "If-None-Match", etag)
	if w.StatusCode != http.StatusNotModified {
		t.Fatalf("hidden rev for admin with If-None-Match: code=%d, want 304", w.StatusCode)
	}
}

func TestSnippetWindowLargePage(t *testing.T) {
	pad := strings.Repeat("The café ploughs the meadow at dawn. ", 4000) // ~152 KB with UTF-8
	body := pad + "\n<!-- hidden needle inside comment -->\n" + pad + "\nFound the golden needle near the end.\n"

	got := snippet(body, "needle")
	if !utf8.ValidString(got) {
		t.Fatalf("snippet returned invalid UTF-8: %q", got)
	}
	if !strings.Contains(got, "golden needle") || strings.Contains(got, "hidden needle") {
		t.Fatalf("unexpected snippet for late match: %q", got)
	}

	// Match only in a comment falls back to visible leading text.
	onlyComment := "Visible opening text. " + pad + "<!-- secretword -->"
	got = snippet(onlyComment, "secretword")
	if !strings.HasPrefix(got, "Visible opening text.") || strings.Contains(got, "secretword") {
		t.Fatalf("comment-only match fallback wrong: %q", got)
	}

	// Unclosed HTML comment does not hide subsequent text (matches unseen regex).
	unclosed := pad + "<!-- not closed visible targetword here"
	got = snippet(unclosed, "targetword")
	if !strings.Contains(got, "targetword") {
		t.Fatalf("unclosed comment hid trailing match: %q", got)
	}

	// Empty query returns bounded leading snippet.
	got = snippet(body, "")
	if len([]rune(got)) == 0 || len([]rune(got)) > 240 {
		t.Fatalf("empty query snippet rune len=%d", len([]rune(got)))
	}
}

func TestTablesAndBoxesZeroCopy(t *testing.T) {
	// Has [[, |, and - but no actual GFM table: tables() should return the exact same string.
	noTable := "See [[Horse|a well-known animal]] - nothing tabular here.\nAnother line.\n"
	if got := tables(noTable); got != noTable {
		t.Fatalf("tables mutated non-table text: %q", got)
	}
	// Plain blockquote without callout marker: basicBoxes() should return unchanged.
	plainQuote := "> A plain quotation.\n"
	if got := basicBoxes(plainQuote); got != plainQuote {
		t.Fatalf("basicBoxes mutated plain quote: %q", got)
	}
	// Obsidian callouts (> [!note]) and callouts inside code fences stay untouched.
	noteAndFence := "> [!note] Keep\n> unchanged\n\n```md\n> [!infobox] Demo\n> k: v\n```\n"
	if got := boxes(noteAndFence, true); got != noteAndFence {
		t.Fatalf("boxes mutated note or fenced callout: %q", got)
	}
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

func TestCleanTitleAndFoldFastPath(t *testing.T) {
	refClean := func(s string) string {
		return strings.Join(strings.Fields(strings.ReplaceAll(s, "_", " ")), " ")
	}
	cases := []string{
		"", " ", "Plough", "plough", "Plough and Harrow", "Plough_and_Harrow",
		"  leading", "trailing  ", "two  spaces", "tab\there", "line\nbreak",
		"Café", "CAFÉ", "Ångström_Unit", "a-b/c:d(e)", "already clean 123",
	}
	for _, tc := range cases {
		wantC := refClean(tc)
		if got := cleanTitle(tc); got != wantC {
			t.Errorf("cleanTitle(%q) = %q, want %q", tc, got, wantC)
		}
		wantF := strings.ToLower(wantC)
		if got := fold(tc); got != wantF {
			t.Errorf("fold(%q) = %q, want %q", tc, got, wantF)
		}
	}
}

func TestBulkNamesAndDeletedPages(t *testing.T) {
	s, _ := setup(t)
	b := s.bulk()
	for i := range 50 {
		title := "Page " + strconv.Itoa(i)
		if err := b.add(title, "Links to [[Shared Target]] and [[Page 0]]."); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.done(); err != nil {
		t.Fatal(err)
	}

	// Verify links and search work for bulk-imported pages.
	hits, n, err := s.search("Shared Target", 10, "")
	if err != nil || n < 50 || len(hits) != 10 {
		t.Fatalf("search after bulk: err=%v n=%d hits=%d", err, n, len(hits))
	}

	// A page that an admin deleted stays deleted when the same folder is imported again.
	p, err := s.load("Page 1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.setDeleted(p, true); err != nil {
		t.Fatal(err)
	}
	b2 := s.bulk()
	if err := b2.add("Page 1", "Links to [[Shared Target]] and [[Page 0]]."); err != nil {
		t.Fatal(err)
	}
	if err := b2.done(); err != nil {
		t.Fatal(err)
	}
	if p, err := s.load("Page 1"); err != nil || !p.Deleted {
		t.Fatal("an unchanged import brought back a deleted page", err)
	}
}

// ---- Benchmarks

func BenchmarkLayOut(b *testing.B) {
	s := benchServer(b)
	for i := range 20 {
		s.save("Target "+strconv.Itoa(i), "Target body.", "ann", "", 0)
	}
	var sb strings.Builder
	sb.WriteString("---\ntags: [farm, history]\n---\n\n# Overview\n\n")
	for i := range 30 {
		sb.WriteString("A paragraph referencing [[Target " + strconv.Itoa(i%20) + "]] and [[Missing " + strconv.Itoa(i%10) + "|missing label]] with **bold** and `[[Code Link]]`.\n\n")
	}
	doc := sb.String()
	b.ResetTimer()
	for b.Loop() {
		if _, err := s.layOut(doc); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSnippetLarge(b *testing.B) {
	pad := strings.Repeat("The plough turns the dark soil in autumn along the river valley. ", 15000) // ~975 KB
	doc := pad + "\nA rare golden harvest needle appears near the end.\n"
	b.ResetTimer()
	for b.Loop() {
		_ = snippet(doc, "needle")
	}
}

func BenchmarkTablesNoTable(b *testing.B) {
	doc := strings.Repeat("See [[Horse|a well-known farm animal]] - used across the fields.\n", 1000)
	b.ResetTimer()
	for b.Loop() {
		_ = tables(doc)
	}
}

func BenchmarkSearch(b *testing.B) {
	s := benchServer(b)
	bk := s.bulk()
	for i := range 300 {
		title := "Article " + strconv.Itoa(i)
		body := "Historical note about farming and ploughs in county " + strconv.Itoa(i) + "."
		if i%15 == 0 {
			title = "Plough Note " + strconv.Itoa(i)
		}
		if err := bk.add(title, body); err != nil {
			b.Fatal(err)
		}
	}
	if err := bk.done(); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for b.Loop() {
		hits, _, err := s.search("plough", 30, "")
		if err != nil || len(hits) == 0 {
			b.Fatalf("search failed: err=%v len=%d", err, len(hits))
		}
	}
}

func BenchmarkCleanTitleFold(b *testing.B) {
	titles := []string{"Plough", "plough", "Plough and Harrow", "Plough_and_Harrow", "  Messy  Title  "}
	b.ResetTimer()
	for b.Loop() {
		for _, t := range titles {
			_ = fold(t)
		}
	}
}
