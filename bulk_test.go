package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestImportKeepsRules(t *testing.T) {
	s, do := setup(t)
	ed := account(t, s, "ed", false)
	load := func(title, text string) error {
		t.Helper()
		b := s.bulk()
		err := b.add(title, text)
		if e := b.done(); e != nil {
			t.Fatal(e)
		}
		return err
	}
	versions := func() (n int) {
		s.r.QueryRow(`select count(*) from revisions`).Scan(&n)
		return
	}
	long := strings.Repeat("a line of Scotland\n", 70000) // 1.3 MB
	files := [][3]string{                                 // title, text in the file, text of the page
		{"Crlf", "---\r\ntags: farm\r\n---\r\n# Crlf\r\n", "---\ntags: farm\n---\n# Crlf\n"},
		{"Top only", "---\ntags: farm\n---", "---\ntags: farm\n---\n"},
		{"Bytes", "caf\xe9", "caf\uFFFD\n"},
		{"Empty", "", ""},
		{"Scotland", long, long},
	}
	for range 2 { // the second time changes nothing
		for _, f := range files {
			if err := load(f[0], f[1]); err != nil {
				t.Errorf("%s: %v", f[0], err)
			}
			if p, err := s.load(f[0]); err != nil || p.Text != f[2] {
				t.Errorf("%s is stored as %.40q, %v", f[0], p.Text, err)
			}
		}
		if n := versions(); n != len(files) {
			t.Errorf("%d versions of %d pages", n, len(files))
		}
	}
	var tagged int
	if s.r.QueryRow(`select count(*) from tags where tag='farm'`).Scan(&tagged); tagged != 2 {
		t.Errorf("%d pages kept their tag, want 2", tagged)
	}
	if w, _ := do("PUT", "/w/Scotland", ed, long+"one more\n", "If-Match", `"5"`); w.StatusCode != 204 {
		t.Errorf("an imported long page can't be saved: %d", w.StatusCode)
	}

	for title, text := range map[string]string{"Too long": strings.Repeat("a", mostText), "Too many tags": "---\ntags: x" + manyTags() + "\n---\n", "a|b": "x\n"} {
		if err := load(title, text); err != ErrTitle && !errors.As(err, new(Refused)) {
			t.Errorf("%s: got %v", title, err)
		}
		if _, err := s.load(title); err == nil {
			t.Errorf("%s was added", title)
		}
	}

	// Pages of an older import, stored as they came.
	old := func(title, text string) {
		load(title, "x\n")
		s.w.Exec(`update revisions set text=?, size=? where id=(select rev from pages where title=?)`, pack(text), len(text), title)
	}
	old("Old", "# Old\nno end")
	old("Old top", "---\ntags: farm\n---")
	n := versions()
	load("Old", "# Old\nno end")
	if versions() != n {
		t.Error("a line end alone made a new version")
	}
	for range 2 {
		load("Old top", "---\ntags: farm\n---")
	}
	if versions() != n+1 {
		t.Error("tags that were not understood should be repaired, once")
	}

	// Re-importing a soft-deleted page with updated text revives and re-indexes it.
	p, err := s.find("Old")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.setDeleted(p, true); err != nil {
		t.Fatal(err)
	}
	if err := load("Old", "# Old\nrevivedbody\n"); err != nil {
		t.Fatal(err)
	}
	if p, err := s.load("Old"); err != nil || p.Deleted || !strings.Contains(p.Text, "revivedbody") {
		t.Errorf("revived page = %+v, err=%v", p, err)
	}
	if n := len(s.mustSearch(t, "revivedbody")); n != 1 {
		t.Errorf("search finds %d after bulk revive, want 1", n)
	}

	// UTF-8 BOM and trailing spaces on --- frontmatter lines are cleaned and parsed cleanly.
	if err := load("BomPage", "\uFEFF--- \ntags: bomtag\n--- \nBody.\n"); err != nil {
		t.Fatal(err)
	}
	if p, err := s.load("BomPage"); err != nil || strings.HasPrefix(p.Text, "\uFEFF") {
		t.Errorf("BOM not stripped: %q err=%v", p.Text, err)
	}
	var bomTagged int
	if s.r.QueryRow(`select count(*) from tags where tag='bomtag'`).Scan(&bomTagged); bomTagged != 1 {
		t.Errorf("BOM frontmatter tag count = %d, want 1", bomTagged)
	}

	// Case-variant titles during bulk import are recorded in Bulk.Dupes.
	b := s.bulk()
	if err := b.add("Plough", "One.\n"); err != nil {
		t.Fatal(err)
	}
	if err := b.add("plough", "Two.\n"); err != nil {
		t.Fatal(err)
	}
	if err := b.done(); err != nil {
		t.Fatal(err)
	}
	if len(b.Dupes) != 1 || b.Dupes[0] != [2]string{"plough", "Plough"} {
		t.Errorf("Bulk.Dupes = %+v, want [[plough Plough]]", b.Dupes)
	}
}

func manyTags() string {
	var b strings.Builder
	for i := range mostTags + 1 {
		fmt.Fprintf(&b, ", t%d", i)
	}
	return b.String()
}
