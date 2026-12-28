//go:build !no_boxes

package main

import (
	"strings"
	"testing"
)

func TestBoxes(t *testing.T) {
	s, _ := setup(t)
	save := func(title, text string) {
		t.Helper()
		if _, _, err := s.save(title, text, "ann", "", 0); err != nil {
			t.Fatal(err)
		}
	}
	save("Tools box", "# Tools\n\n:::navbox\ntitle: Farm tools\nField: [[Plough]] · [[Harrow]]\nMore: ![[Tools box]]\n:::\n\nNot shown elsewhere.\n")
	src := "# Plough\n\n:::infobox\ntitle: The plough\nimage: ![[no.jpg]]\ncaption: A *swing* plough\n## Use\nInvented by: [[Adam|A. <b>]][^a]\nEmpty:\nhttps://example.org/x\n:::\nText after.\n\n![[Tools box]]\n\n![[None]]\n\n[^a]: Ploughs, 1808.\n"
	h, err := s.render(src)
	if err != nil {
		t.Fatal(err)
	}
	got := string(markSelf([]byte(h), "Plough"))
	for _, w := range []string{`<div class="infobox"><table>`, `<th colspan="2" class="title">The plough</th>`, `<td colspan="2" class="image"><a href="/w/no.jpg"`, `<em>swing</em>`,
		`<th colspan="2" class="section">Use</th>`, `<th scope="row">Invented by</th><td><a href="/w/Adam" class="new">A. &lt;b&gt;</a><sup`, "</table></div>\n<p>Text after.</p>",
		`Farm tools`, `<th scope="row">Field</th>`, `About this box`, `<a href="/w/None" class="new">None</a>`, `Ploughs, 1808.`} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %s in\n%s", w, got)
		}
	}
	for _, w := range []string{"Empty", "Not shown", ":::"} {
		if strings.Contains(got, w) {
			t.Errorf("should not show %q in\n%s", w, got)
		}
	}
	if strings.Count(got, `class="navbox"`) != 1 {
		t.Error("a box inside a box")
	}
	save("Plough", src)
	h, _ = s.render(src)
	if got = string(markSelf([]byte(h), "Plough")); !strings.Contains(got, `<a aria-current="page" href="/w/Plough">`) {
		t.Error("this page is not marked in its box")
	}
	// A box that is never closed ends at the blank line.
	if h, _ = s.render(":::infobox\nA: b\n## None\n\nThe rest.\n"); !strings.Contains(string(h), "<p>The rest.</p>") || strings.Contains(string(h), "None") {
		t.Error(h)
	}
}

// The two ways to write a box give the same page.
func TestQuotedBoxes(t *testing.T) {
	s, _ := setup(t)
	for _, c := range [][2]string{
		{"# Plough\n\n:::infobox\ntitle: The *plough*\nimage: ![[no.jpg]]\n## Use\nMade of: [[Ash]][^a]\nEmpty:\nhttps://example.org/x\n:::\nText after.\n\n[^a]: A note.\n",
			"# Plough\n\n> [!infobox] The *plough*\n> image: ![[no.jpg]]\n> ## Use\n>\n>Made of: [[Ash]][^a]\n> Empty:\n> https://example.org/x\nText after.\n\n[^a]: A note.\n"},
		{":::infobox\nA: b\n:::\n\nEnd.\n", "> [!infobox]\n> A: b\n\nEnd.\n"},
		{":::infobox\ntitle: Ash\nA: b\n:::\n", "> [!INFOBOX]- Ash\n> A: b\n"},
		{":::navbox\ntitle: Tools\n:::\n\n> A quotation.\n", ">[!navbox] Tools\r\n\r\n> A quotation.\r\n"},
	} {
		old, err := s.render(c[0])
		if err != nil {
			t.Fatal(err)
		}
		if h, err := s.render(c[1]); err != nil || h != old || !strings.Contains(string(h), "<table>") {
			t.Errorf("%v\n%s\nis not\n%s", err, h, old)
		}
	}
	if h, _ := s.render("> [!infobox]\n> # Ash\n> ###### Facts\n> | Kind | Tree |\n> | - | - |\n> | Wood | hard |\n"); !strings.Contains(string(h), "<blockquote>") || !strings.Contains(string(h), "<td>hard</td>") {
		t.Error("a theme's infobox lost its table", h)
	}
	if h, _ := s.render("> [!note] Read this\n> soon\n"); !strings.Contains(string(h), "<blockquote>") {
		t.Error("another callout is not a quotation", h)
	}
	if b := boxOf("# Tools\n\n> [!infobox] No\n\n> [!navbox] Tools\n> Field: [[Plough]]\nWords.\n"); b != "> [!navbox] Tools\n> Field: [[Plough]]\n" {
		t.Errorf("%q", b)
	}
}
