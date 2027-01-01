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
	save("Tools box", "# Tools\n\n> [!navbox] Farm tools\n> Field: [[Plough]] · [[Harrow]]\n> More: ![[Tools box]]\n\nNot shown elsewhere.\n")
	src := "# Plough\n\n> [!infobox] The plough\n> image: ![[no.jpg]]\n> caption: A *swing* plough\n> ## Use\n> Invented by: [[Adam|A. <b>]][^a]\n> Empty:\n> https://example.org/x\nText after.\n\n![[Tools box]]\n\n![[None]]\n\n[^a]: Ploughs, 1808.\n"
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
	if h, _ = s.render("> [!infobox]\n> A: b\n> ## None\n\nThe rest.\n"); !strings.Contains(string(h), "<p>The rest.</p>") || strings.Contains(string(h), "None") {
		t.Error(h)
	}
}

// A box ends where its quotation does, and other callouts stay quotations.
func TestQuotedBoxes(t *testing.T) {
	s, _ := setup(t)
	a, _ := s.render("> [!infobox] Ash\n> A: b\n")
	b, _ := s.render(">[!INFOBOX]- Ash\r\n>A: b\r\n>\r\n")
	if a != b || !strings.Contains(string(a), "<table>") {
		t.Errorf("%s\nis not\n%s", a, b)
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

func TestBoxLinkLabels(t *testing.T) {
	s, _ := setup(t)
	if _, _, err := s.save("Members", "# Members\n", "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	h, err := s.render("> [!infobox] Club\n> [[Members]]: Yes\n> [[Members#Founders|Members: founders]]: 3\n> [[Unknown|<new>]]: No\n> [[t:Club|Club]] : Local\n> Seats: 40\n> https://example.org\n> [[Members]]:not a field\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`<th scope="row"><a href="/w/Members">Members</a></th><td>Yes</td>`,
		`<th scope="row"><a href="/w/Members#Founders">Members: founders</a></th><td>3</td>`,
		`<th scope="row"><a href="/w/Unknown" class="new">&lt;new&gt;</a></th><td>No</td>`,
		`<th scope="row"><a href="/t/Club" class="new">Club</a></th><td>Local</td>`,
		`<th scope="row">Seats</th><td>40</td>`,
		`<td colspan="2" class="wide"><a href="/w/Members">Members</a>:not a field</td>`,
	} {
		if !strings.Contains(string(h), want) {
			t.Errorf("missing %s in\n%s", want, h)
		}
	}
}
