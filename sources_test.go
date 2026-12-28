//go:build !no_sources

package main

import (
	"regexp"
	"strings"
	"testing"
)

const sourced = "---\ntags: [x]\n---\n# Wheat\n*Transcribed from the Encyclopædia Britannica, third edition (1797). Article by [[Ann Lee]].*\n\n[[Farming]]. [[Encyclopædia Britannica, third edition|Encyclopaedia Britannica, third edition]], vol. 18, pp. [2](https://x.org/2)-[3](https://x.org/3). Published 1788-1797. Transcribed by Jim Clifford. Page images: Library of Scotland. Page 3 is torn.\n\nWHEAT, a grain.\n"

func TestSources(t *testing.T) {
	s, do := setup(t)
	ann, bob := account(t, s, "ann", true), account(t, s, "bob", false)
	do("PUT", "/w/Britannica", ann, "---\nkind: open\n---\nTexts.\n")
	do("PUT", "/w/Britannica/Wheat", bob, sourced)
	do("PUT", "/w/Oats", bob, "# Oats\n\nSee [[Wheat]], a grain.\n")

	_, before := do("GET", "/w/Britannica/Wheat", "", "")
	if strings.Contains(before, `class="srcline"`) || !strings.Contains(before, "Published 1788-1797") {
		t.Error("a work without a page about it does not look as before")
	}
	page := "---\nlabel: 3rd Ed.\nhide:\n  - Transcribed by Jim Clifford\n  - \"Page images: Library of Scotland\"\n---\n# Britannica, 3rd Ed.\n"
	if w, _ := do("PUT", "/w/Britannica/Encyclop%C3%A6dia_Britannica,_third_edition", bob, page); w.StatusCode != 403 {
		t.Error("an editor wrote a page about an import:", w.StatusCode)
	}
	if w, b := do("PUT", "/w/Britannica/Encyclop%C3%A6dia_Britannica,_third_edition", ann, page); w.StatusCode != 204 {
		t.Fatal(w.StatusCode, b)
	}
	_, now := do("GET", "/w/Britannica/Wheat", "", "")
	hidden := `</h1><p hidden>Transcribed from the Encyclopædia Britannica, third edition (1797). Article by Ann Lee. Farming. Encyclopaedia Britannica, third edition, vol. 18, pp. 2-3. Published`
	if !strings.Contains(now, hidden) {
		t.Error("the words that are not shown are not there for comments to count")
	}
	now = regexp.MustCompile(`<p hidden>.*?</p>`).ReplaceAllString(now, "")
	for _, x := range []string{`3rd Ed.</a> (1797), in <a href="/w/Britannica/Farming"`, `vol. 18, pp. <a href="https://x.org/2">2</a>-<a href="https://x.org/3">3</a>.`, `<a href="/w/Britannica/Encyclop%C3%A6dia_Britannica%2C_third_edition"><i>source</i></a>`, "Article by", "Page 3 is torn."} {
		if !strings.Contains(now, x) {
			t.Errorf("missing: %s", x)
		}
	}
	for _, x := range []string{"Published 1788", "Transcribed", "Library of Scotland"} {
		if strings.Contains(now, x) {
			t.Errorf("still there: %s", x)
		}
	}
	if i, j := strings.Index(now, `class="srcline"`), strings.Index(now, "<h1"); i < 0 || i > j {
		t.Error("the line is not above the title")
	}
	if _, raw := do("GET", "/w/Britannica/Wheat?raw", "", ""); raw != sourced {
		t.Error("the stored text changed")
	}
	if _, o := do("GET", "/w/Oats", "", ""); strings.Contains(o, `class="srcline"`) || !strings.Contains(o, "a grain") {
		t.Error("an ordinary page got a line")
	}
}

func TestParseRef(t *testing.T) {
	for line, want := range map[string]int{
		"[[W|w]], vol. 1, p. [2](https://x.org/2). Published 1797.":                    1,
		"[[W|w]], vol. 1, pp. [2](https://x.org/2)-[3](https://x.org/3). Published 1.": 2,
		"[[Wheat]], a grain, is sown in autumn.":                                       -1,
		"Wheat, vol. 1.":                                                               -1,
	} {
		r, ok := parseRef(line)
		if ok != (want >= 0) || ok && len(r.Leaves()) != want {
			t.Errorf("%s: %v %v", line, ok, r)
		}
	}
}
