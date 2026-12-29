//go:build !no_cites && !no_subwikis

package main

import (
	"strings"
	"testing"
)

const eb3Page = "---\nwork: \"Britannica/Encyclopædia Britannica, third edition\"\n---\n# Encyclopædia Britannica, third edition\n\n*Encyclopædia Britannica*, third edition, 1797.\n\n" +
	"| Volume | Published | Page images |\n| --- | --- | --- |\n| 4 | 1797 | https://example.org/{1=100+12 97=2000}/x |\n| 5 | 1797 | Scans of volume 5/{} |\n| Supplement | 1801 |  |\n"

func TestCitations(t *testing.T) {
	s, do := setup(t)
	imported(t, s, "d/source/eb3", eb3Page)
	imported(t, s, "d/source/darwin1859", "Charles Darwin, *On the Origin of Species*, 1859. [@eb3, 4:1]\n")
	x, err := s.record("eb3")
	if err != nil || x == nil {
		t.Fatal(err)
	}
	for place, want := range map[string]string{
		"4:3":              "vol. 4, p. [3](https://example.org/124/x)",
		"4:96-98":          "vol. 4, pp. [96](https://example.org/1240/x)-[98](https://example.org/2001/x)",
		"4:1, 3, 5:7":      "vol. 4, pp. [1](https://example.org/100/x), [3](https://example.org/124/x); vol. 5, p. [[Scans of volume 5/7|7]]",
		"vol. 4, p. 1":     "vol. 4, p. [1](https://example.org/100/x)",
		"Supplement:9":     "Supplement, p. 9",
		"6:12":             "vol. 6, p. 12",
		"p. 12":            "p. 12",
		"chap. 3, near it": "chap. 3, near it",
	} {
		if got, _ := x.place(place); got != want {
			t.Errorf("%s: %s", place, got)
		}
	}
	imported(t, s, "Barley", "# Barley\n\nA grain.[@eb3, 4:3] Old.[^a] Sown[@darwin1859, 12] in spring.[@eb3, 4:98; @darwin1859, 12] Mail [@nobody, 3] and `[@eb3, 4:3]`.[^a] Again.[@eb3, 4:3]\n\n[^a]: A note, see [@eb3, 5:7].\n")
	_, b := do("GET", "/w/Barley", "", "")
	for _, want := range []string{
		`A grain.<sup id="citeref:1-1"><a href="#cite:1.1" class="footnote-ref" role="doc-noteref">1.1</a></sup>`,
		`<a href="#fn:2" class="footnote-ref"`, `href="#cite:3" class="footnote-ref" role="doc-noteref">3</a>`,
		`role="doc-noteref">1.2</a></sup><sup id="citeref:3-2">`, "[@nobody, 3]", "<code>[@eb3, 4:3]</code>", `<li id="fn:2">`,
		`<li id="cite:1"><p><em>Encyclopædia Britannica</em>, third edition, 1797.</p><ul class="places"><li id="cite:1.1"><span class="dim">1.1</span> vol. 4, p. <a href="https://example.org/124/x"`,
		`<li id="cite:3"><p>Charles Darwin, <em>On the Origin of Species</em>, 1859. [@eb3, 4:1] P. 12.`} {
		if !strings.Contains(b, want) {
			t.Errorf("no %s in\n%s", want, b[max(0, strings.Index(b, "<article")):])
		}
	}
	if strings.Count(b, `class="footnotes"`) != 1 {
		t.Error("two lists")
	}
	if _, b = do("GET", "/s/list/links/d/source/eb3", "", ""); !strings.Contains(b, "Barley") {
		t.Error("the source does not know who cites it", b)
	}
}
