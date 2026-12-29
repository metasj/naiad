package main

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTablePipeEscaping(t *testing.T) {
	s, _ := setup(t)
	s.save("Horse", "# Horse\n", "ann", "", 0)

	// Fenced code blocks must not have table-like lines mutated.
	md := "```md\n| [[Horse|Steed]] |\n| --- |\n```\n\n~~~md\n| [[Horse|Pony]] |\n| --- |\n~~~\n"
	out, err := s.render(md)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), `\|`) {
		t.Errorf("fenced code mutated: %s", out)
	}

	// Pipe-less GFM tables must escape pipes inside wikilinks.
	pipeless := "A | B\n--- | ---\n[[Horse|Steed]] | plain\n"
	out, err = s.render(pipeless)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `<td><a href="/w/Horse">Steed</a></td>`) || !strings.Contains(string(out), `<td>plain</td>`) {
		t.Errorf("pipe-less table broke link: %s", out)
	}

	// Multi-pipe embeds inside table cells must not split the cell on later pipes.
	multi := "| Image | Note |\n| --- | --- |\n| ![[up.jpg|440|right]] | ok |\n"
	out, err = s.render(multi)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !strings.Contains(got, `width="440"`) || !strings.Contains(got, `<td>ok</td>`) || strings.Contains(got, `<td>right`) {
		t.Errorf("multi-pipe embed in table split cell: %s", got)
	}
}

func TestDuplicateHeadingSuppression(t *testing.T) {
	s, do := setup(t)
	ed := account(t, s, "ed", false)
	cases := []struct {
		title string
		text  string
		want  bool // whether view renders the page's own <h1>Title</h1>
	}{
		{"CommentHead", "---\n# a yaml comment\ntags: a\n---\nBody text.\n", true},
		{"CodeHead", "```sh\n# not a heading\n```\nBody.\n", true},
		{"BoxHead", ":::infobox\n# Box Title\n:::\nBody.\n", true},
		{"OwnHead", "---\ntags: a\n---\n\n# Custom Title\nBody.\n", false},
	}
	for _, c := range cases {
		do("PUT", "/w/"+c.title, ed, c.text)
		_, b := do("GET", "/w/"+c.title, "", "")
		hasPageH1 := strings.Contains(b, "<article><h1>"+c.title+"</h1>")
		if hasPageH1 != c.want {
			t.Errorf("%s: hasPageH1=%v, want %v; body=%s", c.title, hasPageH1, c.want, b)
		}
	}
}

func TestTagsAndRedirects(t *testing.T) {
	s, do := setup(t)
	ed := account(t, s, "ed", false)

	// Apostrophes, hyphens, and quoted commas stay intact in YAML tags.
	inlineTags := tagsOf("---\ntags: [farmer's tools, a - b, \"comma, tag\"]\n---\nbody\n")
	want := []string{"farmer's tools", "a - b", "comma, tag"}
	if len(inlineTags) != len(want) {
		t.Fatalf("inline tagsOf = %q, want %q", inlineTags, want)
	}
	for i := range want {
		if inlineTags[i] != want[i] {
			t.Errorf("inline tag[%d] = %q, want %q", i, inlineTags[i], want[i])
		}
	}
	blockTags := tagsOf("---\ntags:\n  - farmer's tools\n  - a - b\n---\nbody\n")
	if len(blockTags) != 2 || blockTags[0] != "farmer's tools" || blockTags[1] != "a - b" {
		t.Errorf("block tagsOf = %q", blockTags)
	}

	// Case-insensitive redirect tag and skipping preceding image embed.
	do("PUT", "/w/Plough", ed, "# Plough\nbody\n")
	do("PUT", "/w/OldPlough", ed, "---\ntags: Redirect\n---\n![[pic.jpg]]\nSee [[Plough#Use|here]].\n")
	w, _ := do("GET", "/w/OldPlough", "", "")
	if w.StatusCode != 302 || w.Header.Get("Location") != "/w/Plough?redirect#Use" {
		t.Errorf("redirect: %d -> %q", w.StatusCode, w.Header.Get("Location"))
	}
}

func TestLinksOfProseOnly(t *testing.T) {
	text := "---\ntitle: [[InFrontmatter]]\n---\n" +
		"Unclosed [[1, 2] and `[[InlineCode]]` and ``[[DoubleCode]]``.\n" +
		"```\n[[FencedCode]]\n```\n" +
		"~~~\n[[TildeCode]]\n~~~\n" +
		"Real [[Wheat]], [[Horse\\|T2]], ![[nav:Tools]], [[Plough#Part|p]].\n"
	got := linksOf(text)
	has := map[string]bool{}
	for _, g := range got {
		has[g] = true
	}
	for _, nope := range []string{"1, 2", "inlinecode", "doublecode", "fencedcode", "tildecode"} {
		if has[nope] {
			t.Errorf("linksOf indexed non-prose/unclosed %q in %q", nope, got)
		}
	}
	for _, want := range []string{"infrontmatter", "wheat", "horse", "nav:tools", "plough"} {
		if !has[want] {
			t.Errorf("linksOf missed %q in %q", want, got)
		}
	}
}

func TestSnippetBoundaries(t *testing.T) {
	// Long unbroken token (>80 bytes) before the match must not clip the match.
	longWord := strings.Repeat("a", 120) + "needle tail"
	sn := snippet(longWord, "needle")
	if !strings.Contains(sn, "needle") {
		t.Errorf("snippet clipped match with no preceding space: %q", sn)
	}
	// Normal spaces before match must not leave a leading space in snippet.
	spaced := strings.Repeat("word ", 25) + "needle tail"
	sn = snippet(spaced, "needle")
	if strings.HasPrefix(sn, " ") || !strings.Contains(sn, "needle") {
		t.Errorf("snippet has bad boundary: %q", sn)
	}
}

func TestAdminUIAndDeletedEdit(t *testing.T) {
	s, do := setup(t)
	ed, ad := account(t, s, "ed", false), account(t, s, "ad", true)
	ct := []string{"Content-Type", "application/x-www-form-urlencoded"}

	do("PUT", "/w/Plough", ed, "v1\n")
	w, _ := do("GET", "/w/Plough?raw", "", "")
	do("PUT", "/w/Plough", ed, "v2\n", "If-Match", w.Header.Get("ETag"))

	// Admin nav link shown only to admins.
	_, bEd := do("GET", "/w/Plough", ed, "")
	_, bAd := do("GET", "/w/Plough", ad, "")
	if strings.Contains(bEd, `href="/admin"`) {
		t.Error("editor sees /admin nav link")
	}
	if !strings.Contains(bAd, `href="/admin"`) {
		t.Error("admin missing /admin nav link")
	}

	// History page shows Hide button for older rev (rev 1) to admin, not current rev (rev 2), and not to editor.
	_, hEd := do("GET", "/w/Plough?history", ed, "")
	_, hAd := do("GET", "/w/Plough?history", ad, "")
	if strings.Contains(hEd, `name="do" value="hide"`) {
		t.Error("editor sees hide button")
	}
	if strings.Count(hAd, `name="do" value="hide"`) != 1 {
		t.Errorf("admin history hide button count = %d, want 1", strings.Count(hAd, `name="do" value="hide"`))
	}

	// Hide redirects back to ?history and then shows Show button.
	w, _ = do("POST", "/admin", ad, "title=Plough&do=hide&rev=1", ct...)
	if w.StatusCode != 303 || w.Header.Get("Location") != "/w/Plough?history" {
		t.Errorf("hide redirect: %d -> %q", w.StatusCode, w.Header.Get("Location"))
	}
	_, hAd = do("GET", "/w/Plough?history", ad, "")
	if !strings.Contains(hAd, `name="do" value="show"`) {
		t.Error("hidden rev lacks Show button")
	}

	// Deleted page hides Edit nav link and redirects admin ?edit to view page.
	do("POST", "/admin", ad, "title=Plough&do=delete", ct...)
	_, dAd := do("GET", "/w/Plough", ad, "")
	if strings.Contains(dAd, `?edit`) {
		t.Error("deleted page still shows Edit link")
	}
	w, _ = do("GET", "/w/Plough?edit", ad, "")
	if w.StatusCode != 303 || w.Header.Get("Location") != "/w/Plough" {
		t.Errorf("admin ?edit on deleted page: %d -> %q", w.StatusCode, w.Header.Get("Location"))
	}
}

func TestPreviewAndCSP(t *testing.T) {
	s, do := setup(t)
	ed := account(t, s, "ed", false)
	ct := []string{"Content-Type", "application/x-www-form-urlencoded"}

	w, _ := do("POST", "/preview", "", "text=hi", ct...)
	if w.StatusCode != 401 {
		t.Errorf("unauth preview: %d", w.StatusCode)
	}
	w, b := do("POST", "/preview", ed, url.Values{"text": {"hello **world**"}}.Encode(), ct...)
	if w.StatusCode != 200 || !strings.Contains(b, "<strong>world</strong>") {
		t.Errorf("preview: %d %q", w.StatusCode, b)
	}
	if !strings.Contains(w.Header.Get("Content-Security-Policy"), "font-src 'self' data:") {
		t.Errorf("CSP lacks font-src: %s", w.Header.Get("Content-Security-Policy"))
	}
	w, _ = do("POST", "/preview", ed, url.Values{"text": {"---\ntags: x" + manyTags() + "\n---\n"}}.Encode(), ct...)
	if w.StatusCode != 403 {
		t.Errorf("preview tooLarge: got %d, want 403", w.StatusCode)
	}
}

func TestScalingOptimizations(t *testing.T) {
	s, _ := setup(t)

	// Verify partial index pages_deleted is used for GET /admin query.
	var detail string
	rows, err := s.r.Query(`explain query plan select id, title from pages where deleted=1 order by id limit 1000`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var a, b, c int
		var d string
		rows.Scan(&a, &b, &c, &d)
		detail += d + " "
	}
	rows.Close()
	if !strings.Contains(detail, "pages_deleted") {
		t.Errorf("deleted query plan did not use pages_deleted: %s", detail)
	}

	// Expired sessions are pruned on newSession.
	s.w.Exec(`insert into users values('u','x',0)`)
	s.w.Exec(`insert into sessions values('old','u',?)`, time.Now().Add(-time.Hour).Unix())
	if _, err := s.newSession("u", time.Hour); err != nil {
		t.Fatal(err)
	}
	var n int
	s.r.QueryRow(`select count(*) from sessions`).Scan(&n)
	if n != 1 {
		t.Errorf("sessions count = %d, want 1 (expired not pruned)", n)
	}

	// Concurrent non-conflicting saves on the same page both succeed via optimistic retry.
	p0, _, err := s.save("Shared", "line1\n\nline2\n\nline3\n", "ed", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _, e := s.save("Shared", "LINE1\n\nline2\n\nline3\n", "ed", "", p0.Rev)
		errs <- e
	}()
	go func() {
		defer wg.Done()
		_, _, e := s.save("Shared", "line1\n\nline2\n\nLINE3\n", "ad", "", p0.Rev)
		errs <- e
	}()
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Errorf("concurrent save failed: %v", e)
		}
	}
	p, err := s.load("Shared")
	if err != nil || !strings.Contains(p.Text, "LINE1") || !strings.Contains(p.Text, "LINE3") {
		t.Errorf("concurrent merge result = %q, err=%v", p.Text, err)
	}
}

func TestCLIValidationAndImportExport(t *testing.T) {
	for _, bad := range [][]string{
		nil,
		{"unknown"},
		{"import"},
		{"export"},
		{"backup"},
		{"user"},
		{"user", "alice", "superuser"},
		{"token"},
	} {
		if err := validateArgs(bad); !errors.Is(err, errUsage) {
			t.Errorf("validateArgs(%q) = %v, want errUsage", bad, err)
		}
	}
	for _, good := range [][]string{
		{"serve"},
		{"import", "dir"},
		{"export", "dir"},
		{"backup", "b.db"},
		{"user", "alice"},
		{"user", "alice", "admin"},
		{"token", "alice"},
	} {
		if err := validateArgs(good); err != nil {
			t.Errorf("validateArgs(%q) = %v, want nil", good, err)
		}
	}

	tmp := t.TempDir()
	db := filepath.Join(tmp, "wiki.db")
	inDir := filepath.Join(tmp, "in")
	outDir := filepath.Join(tmp, "out")
	if err := os.MkdirAll(filepath.Join(inDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inDir, "Plough.md"), []byte("# Plough\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inDir, "sub", "Tool.md"), []byte("# Tool\nnested\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"import", inDir}, db, "", "", "Test", 8); err != nil {
		t.Fatal("import:", err)
	}
	if err := run([]string{"export", outDir}, db, "", "", "Test", 8); err != nil {
		t.Fatal("export:", err)
	}
	for _, rel := range []string{"Plough.md", filepath.Join("sub", "Tool.md")} {
		got, err := os.ReadFile(filepath.Join(outDir, rel))
		want, _ := os.ReadFile(filepath.Join(inDir, rel))
		if err != nil || string(got) != string(want) {
			t.Errorf("export %s = %q (%v), want %q", rel, got, err, want)
		}
	}
	if err := run([]string{"user", "alice", "admin"}, db, "", "", "Test", 8); err != nil {
		t.Fatal("user:", err)
	}
	if err := run([]string{"token", "alice"}, db, "", "", "Test", 8); err != nil {
		t.Fatal("token:", err)
	}
	bak := filepath.Join(tmp, "bak.db")
	if err := run([]string{"backup", bak}, db, "", "", "Test", 8); err != nil {
		t.Fatal("backup:", err)
	}
	if _, err := os.Stat(bak); err != nil {
		t.Fatal("backup missing:", err)
	}
}
