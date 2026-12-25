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
	save("nav:Tools", "# Tools\n\n:::navbox\ntitle: Farm tools\nField: [[Plough]] · [[Harrow]]\nMore: ![[nav:Tools]]\n:::\n\nNot shown elsewhere.\n")
	src := "# Plough\n\n:::infobox\ntitle: The plough\nimage: ![[no.jpg]]\ncaption: A *swing* plough\n## Use\nInvented by: [[Adam|A. <b>]][^a]\nEmpty:\nhttps://example.org/x\n:::\nText after.\n\n![[nav:Tools]]\n\n![[nav:None]]\n\n[^a]: Ploughs, 1808.\n"
	h, err := s.render(src)
	if err != nil {
		t.Fatal(err)
	}
	got := string(markSelf([]byte(h), "Plough"))
	for _, w := range []string{`<div class="infobox"><table>`, `<th colspan="2" class="title">The plough</th>`, `<td colspan="2" class="image"><a href="/w/no.jpg"`, `<em>swing</em>`,
		`<th colspan="2" class="section">Use</th>`, `<th scope="row">Invented by</th><td><a href="/w/Adam" class="new">A. &lt;b&gt;</a><sup`, "</table></div>\n<p>Text after.</p>",
		`Farm tools`, `<th scope="row">Field</th>`, `About this box`, `<a href="/w/nav:None" class="new">nav:None</a>`, `Ploughs, 1808.`} {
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
