package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Picture pages name their work and plate in the properties, and those pages list them;
// unclosed brackets and code blocks/spans are not indexed as links.
func TestLinksOfAndProperties(t *testing.T) {
	text := "---\ntags: file\nwork: \"[[Encyclopædia]]\"\ndepicts:\n- \"[[Air-pump]]\"\n---\n" +
		"Unclosed [[1, 2] and `[[InlineCode]]` and ``[[DoubleCode]]``.\n" +
		"```\n[[FencedCode]]\n```\n" +
		"~~~\n[[TildeCode]]\n~~~\n" +
		"Real [[Wheat]], [[Horse\\|T2]], ![[nav:Tools]], [[Plough#Part|p]], [[Air|the [thin] air]].\n"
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
	for _, want := range []string{"encyclopædia", "air-pump", "wheat", "horse", "nav:tools", "plough", "air"} {
		if !has[want] {
			t.Errorf("linksOf missed %q in %q", want, got)
		}
	}
}

func TestTagsParsing(t *testing.T) {
	cases := []struct {
		text string
		want string
	}{
		{"---\ntags: [farmer's tools, a - b, \"comma, tag\"]\n---\nbody\n", "farmer's tools|a - b|comma, tag"},
		{"---\ntags:\n  - farmer's tools\n  - a - b\n---\nbody\n", "farmer's tools|a - b"},
		{"---\ntags: [farm, tools] # keep\n---\nx\n", "farm|tools"},
	}
	for _, c := range cases {
		if got := strings.Join(tagsOf(c.text), "|"); got != c.want {
			t.Errorf("tagsOf(%q) = %q, want %q", c.text, got, c.want)
		}
	}
}

func TestStoreIndexesAndSessionPruning(t *testing.T) {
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
}

// Forty people change different paragraphs of one page at once: nobody is told of a conflict.
func TestManySavesAtOnce(t *testing.T) {
	const n = 40
	for range 3 {
		s, _ := setup(t)
		var l []string
		for i := range n {
			l = append(l, fmt.Sprintf("line %d", i))
		}
		p, _, err := s.save("Hot", strings.Join(l, "\n\n")+"\n", "ann", "", 0)
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for i := range n {
			wg.Go(func() {
				m := append([]string{}, l...)
				m[i] = "CHANGED " + m[i]
				if _, _, err := s.save("Hot", strings.Join(m, "\n\n")+"\n", "ann", "", p.Rev); err != nil {
					t.Error(i, err)
				}
			})
		}
		wg.Wait()
		if q, _ := s.load("Hot"); strings.Count(q.Text, "CHANGED") != n {
			t.Error(strings.Count(q.Text, "CHANGED"), "of", n, "changes kept")
		}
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
		{"user", "alice", "admin", "extra"},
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

	// Silence CLI stdout during the test so go test -v stays clean.
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	origStdout := os.Stdout
	os.Stdout = devNull
	t.Cleanup(func() { os.Stdout = origStdout; devNull.Close() })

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

func TestFrontmatterAndCalloutHelpers(t *testing.T) {
	head, body := split("\uFEFF--- \nkind: table\nsource: \"EB3\"\ncolumns:\n  Year: year\n  Cost: = Price * Quarters\n---\nBody.\n")
	if body != "Body.\n" {
		t.Fatalf("split body = %q, want Body.\\n", body)
	}
	fm := parseFrontmatter(head)
	if fm.Get("kind") != "table" || fm.Get("source") != "EB3" {
		t.Errorf("frontmatter scalars = %+v", fm.Fields)
	}
	if cols := fm.Sections["columns"]; len(cols) != 2 || cols[0].Key != "Year" || cols[1].Val != "= Price * Quarters" {
		t.Errorf("frontmatter columns = %+v", cols)
	}
}
