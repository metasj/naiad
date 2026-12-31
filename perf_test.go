package main

import (
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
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
	return &Server{Store: st, name: "Bench", files: ""}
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
	hits, n, err := s.search("Shared Target", 10)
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
		_ = ready(doc, true)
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
		hits, _, err := s.search("plough", 30)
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
