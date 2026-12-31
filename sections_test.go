package main

import (
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestListSectionsAndFencedCode(t *testing.T) {
	doc := strings.Join([]string{
		"---",
		"tags: farm, plough",
		"---",
		"# Swing Plough",
		"",
		"Lead paragraph.",
		"",
		"## History ##",
		"",
		"Introduced in 1763.",
		"",
		"```sh",
		"## Not a heading inside backtick fence",
		"### Also not a heading",
		"```",
		"",
		"### East Lothian",
		"",
		"Heavy clay ridges.",
		"",
		"~~~",
		"## Not a heading inside tilde fence",
		"~~~",
		"",
		"## Notes",
		"",
		"First notes block.",
		"",
		"## Notes",
		"",
		"Second notes block.",
		"",
	}, "\n")

	secs := listSections(doc)
	if len(secs) != 4 {
		t.Fatalf("got %d sections, want 4: %+v", len(secs), secs)
	}
	want := []struct {
		idx   int
		lvl   int
		title string
		id    string
	}{
		{1, 2, "History", "History"},
		{2, 3, "East Lothian", "East_Lothian"},
		{3, 2, "Notes", "Notes"},
		{4, 2, "Notes", "Notes_2"},
	}
	for i, w := range want {
		s := secs[i]
		if s.Index != w.idx || s.Level != w.lvl || s.Title != w.title || s.ID != w.id {
			t.Errorf("section[%d] = %+v, want %+v", i, s, w)
		}
	}

	// Section 1 (## History) includes its ### East Lothian subsection, stops before ## Notes.
	h1 := doc[secs[0].Start:secs[0].End]
	if !strings.Contains(h1, "### East Lothian") || strings.Contains(h1, "## Notes") {
		t.Errorf("section 1 bounds wrong:\n%s", h1)
	}
	// Section 2 (### East Lothian) stops before ## Notes.
	h2 := doc[secs[1].Start:secs[1].End]
	if !strings.HasPrefix(h2, "### East Lothian") || strings.Contains(h2, "## Notes") {
		t.Errorf("section 2 bounds wrong:\n%s", h2)
	}
	// Duplicate headings resolved cleanly by index ("3" vs "4").
	s3, ok := findSection(doc, "3")
	if !ok || !strings.Contains(doc[s3.Start:s3.End], "First notes block.") {
		t.Fatalf("findSection(3) failed: %+v", s3)
	}
	s4, ok := findSection(doc, "4")
	if !ok || !strings.Contains(doc[s4.Start:s4.End], "Second notes block.") {
		t.Fatalf("findSection(4) failed: %+v", s4)
	}
	// Name fallback also resolves.
	byName, ok := findSection(doc, "East Lothian")
	if !ok || byName.Index != 2 {
		t.Fatalf("findSection(name) = %+v ok=%v", byName, ok)
	}
	// Lead section ("0") skips YAML frontmatter and stops before ## History.
	lead, ok := findSection(doc, "0")
	if !ok || strings.Contains(doc[lead.Start:lead.End], "tags: farm") || strings.Contains(doc[lead.Start:lead.End], "## History") {
		t.Fatalf("findSection(0) wrong: %q", doc[lead.Start:lead.End])
	}

	// Splice section 3 preserves frontmatter, section 1/2, and section 4.
	out := spliceSection(doc, s3, "## Notes\n\nUpdated first notes.")
	for _, must := range []string{"tags: farm, plough", "## History ##", "Updated first notes.\n\n## Notes", "Second notes block."} {
		if !strings.Contains(out, must) {
			t.Errorf("spliced doc missing %q:\n%s", must, out)
		}
	}
}

func TestSectionEditingHTTPAndConcurrentMerge(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)
	bob := account(t, s, "bob", false)

	initial := "---\ntags: history\n---\n# Plough\n\nLead text.\n\n## History\n\nOriginal history.\n\n## Design\n\nOriginal design.\n\n## Notes\n\nFirst notes.\n\n## Notes\n\nSecond notes.\n"
	p1, _, err := s.save("Plough", initial, "ann", "init", 0)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Anonymous view has NO section edit links; signed-in view has links 1..4 on current rev only.
	if _, anonHTML := do("GET", "/w/Plough", "", ""); strings.Contains(anonHTML, `<a class="sec-edit"`) {
		t.Errorf("anonymous view should not show sec-edit links")
	}
	w, userHTML := do("GET", "/w/Plough", ann, "")
	if w.StatusCode != 200 {
		t.Fatalf("GET /w/Plough: %d", w.StatusCode)
	}
	for _, want := range []string{
		`href="/w/Plough?edit&amp;section=1"`,
		`href="/w/Plough?edit&amp;section=2"`,
		`href="/w/Plough?edit&amp;section=3"`,
		`href="/w/Plough?edit&amp;section=4"`,
		`aria-label="Edit section: Design"></a>`,
	} {
		if !strings.Contains(userHTML, want) {
			t.Errorf("signed-in view missing %s in:\n%s", want, userHTML)
		}
	}

	// 2. GET ?edit&section=2 loads ONLY ## Design, hides #details, prefills summary.
	w, edHTML := do("GET", "/w/Plough?edit&section=2", ann, "")
	if w.StatusCode != 200 {
		t.Fatalf("GET section edit: %d", w.StatusCode)
	}
	for _, want := range []string{
		`name="section" value="2"`,
		`Editing section: <b>Design</b>`,
		`<details id="details" hidden>`,
		`/* Design */ `,
		"Original design.",
	} {
		if !strings.Contains(edHTML, want) {
			t.Errorf("section edit page missing %q", want)
		}
	}
	if strings.Contains(edHTML, "Original history.") || strings.Contains(edHTML, "tags: history") {
		t.Errorf("section edit textarea leaked other sections or frontmatter")
	}

	// 3. Concurrent non-overlapping section edits:
	// Bob saves section 4 (second "## Notes") against p1.Rev first...
	formBob := url.Values{
		"base":    {strconv.FormatInt(p1.Rev, 10)},
		"section": {"4"},
		"text":    {"## Notes\n\nSecond notes revised by Bob."},
		"comment": {"/* Notes */ bob edit"},
	}
	w, body := do("POST", "/w/Plough", bob, formBob.Encode(), "Content-Type", "application/x-www-form-urlencoded", "X-Editor", "1")
	if w.StatusCode != 204 {
		t.Fatalf("Bob section 4 save: %d %s", w.StatusCode, body)
	}
	if got := w.Header.Get("X-Page"); got != "/w/Plough#Notes_2" {
		t.Errorf("Bob X-Page = %q, want /w/Plough#Notes_2", got)
	}

	// ...then Ann saves section 1 ("## History") STILL against stale base p1.Rev -> 3-way merges cleanly!
	formAnn := url.Values{
		"base":    {strconv.FormatInt(p1.Rev, 10)},
		"section": {"1"},
		"text":    {"## History\n\nHistory expanded by Ann."},
		"comment": {"/* History */ ann edit"},
	}
	w, body = do("POST", "/w/Plough", ann, formAnn.Encode(), "Content-Type", "application/x-www-form-urlencoded", "X-Editor", "1")
	if w.StatusCode != 204 {
		t.Fatalf("Ann concurrent section 1 save failed to merge: %d %s", w.StatusCode, body)
	}
	if got := w.Header.Get("X-Page"); got != "/w/Plough#History" {
		t.Errorf("Ann X-Page = %q, want /w/Plough#History", got)
	}

	latest, err := s.load("Plough")
	if err != nil {
		t.Fatal(err)
	}
	for _, must := range []string{
		"tags: history",
		"History expanded by Ann.",
		"Original design.",
		"First notes.",
		"Second notes revised by Bob.",
	} {
		if !strings.Contains(latest.Text, must) {
			t.Errorf("merged page missing %q:\n%s", must, latest.Text)
		}
	}

	// 4. Conflicting concurrent edit to the SAME section returns 409 Conflict!
	formConflict := url.Values{
		"base":    {strconv.FormatInt(p1.Rev, 10)},
		"section": {"1"},
		"text":    {"## History\n\nConflicting rewrite by Bob."},
		"comment": {"conflict"},
	}
	if w, _ := do("POST", "/w/Plough", bob, formConflict.Encode(), "Content-Type", "application/x-www-form-urlencoded"); w.StatusCode != 409 {
		t.Errorf("conflicting edit to same section should 409, got %d", w.StatusCode)
	}

	// 5. Old revision view must NOT render section edit links.
	if _, oldHTML := do("GET", "/w/Plough?rev="+strconv.FormatInt(p1.Rev, 10), ann, ""); strings.Contains(oldHTML, `<a class="sec-edit"`) {
		t.Errorf("old revision view should not show sec-edit links")
	}
}
