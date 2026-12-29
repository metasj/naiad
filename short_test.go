//go:build !no_short && !no_map

package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestShort(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", true)
	charter := "---\nkind: source\n---\nTexts as published.\n"
	do("PUT", "/w/subwiki:Britannica", ann, charter)
	const work = "Encyclopædia Britannica, third edition"
	line := func(title, to, page, text string) string {
		b, _ := json.Marshal(map[string]string{"title": "Britannica/" + title, "to": to, "source": work,
			"text": "# " + title + "\n*Transcribed.*\n\n[[" + work + "]], vol. 17, p. [" + page + "](https://example.org/" + page + "). Published.\n\n" + text})
		return string(b)
	}
	many := strings.Repeat("word ", 190)
	in := []string{
		line("Steel", "1797-12-31", "1", "STEEL, iron. "+strings.Repeat("Long. ", 300)),
		line("Steris", "1797-12-31", "2", "STERIS, a plant. See [[Steel]]."),
		line("Stern-Mast", "1797-12-31", "2", "STERN-Mast, a sail."),
	}
	for _, x := range []string{"A", "B", "C", "D", "E", "F"} {
		in = append(in, line("Sto"+x, "1797-12-31", "3", "STO"+x+", "+many))
	}
	in = append(in, line("Zinc", "1797-12-31", "4", "ZINC, a metal."))
	if _, _, _, err := s.importHistory(strings.NewReader(strings.Join(in, "\n"))); err != nil {
		t.Fatal(err)
	}
	made := func() {
		x, _ := keptShorts.LoadOrStore(shortKey(s, "Britannica"), &keptShort{})
		if err := x.(*keptShort).make(s, "Britannica"); err != nil {
			t.Fatal(err)
		}
	}
	made()
	if _, b := do("GET", "/w/Britannica/Steris", "", ""); strings.Contains(b, `class="defs"`) {
		t.Error("grouped without a line in the charter")
	}
	change := func(u, text string) {
		w, _ := do("GET", u+"?raw", "", "")
		if w, b := do("PUT", u, ann, text, "If-Match", w.Header.Get("ETag")); w.StatusCode >= 300 {
			t.Fatal(u, w.StatusCode, b)
		}
	}
	change("/w/subwiki:Britannica", strings.Replace(charter, "source\n", "source\ndefinitions under: 200 words\n", 1))
	made()
	_, b := do("GET", "/w/Britannica/Steris", "", "")
	for _, want := range []string{`class="defs"`, "vol. 17, pp. 2–3", `id="hit"`, ">STERIS</a>, a plant", ">STERN</a>-Mast", ">STOF</a>", "Zinc to Zinc"} {
		if !strings.Contains(b, want) {
			t.Errorf("no %s in %s", want, b)
		}
	}
	if strings.Contains(b, "ZINC") || strings.Contains(b, "<h1") {
		t.Error("the next page is here too, or a title")
	}
	for _, u := range []string{"/w/Britannica/Steel", "/w/Britannica/Steris?alone", "/w/Britannica/Steris?raw", "/w/Britannica/Steris?history"} {
		if w, b := do("GET", u, "", ""); w.StatusCode != 200 || strings.Contains(b, `class="defs"`) {
			t.Error(u, w.StatusCode)
		}
	}
	// With a page about the import, the shared line stands above, with all printed pages of this page.
	do("PUT", "/w/source:Britannica 3rd Ed", ann, "---\nof: "+work+"\nin: Britannica\nshort: 3rd Ed.\n---\nWho made it.\n")
	_, b = do("GET", "/w/Britannica/Steris", "", "")
	for _, want := range []string{`class="srcline"`, "<i>source</i>", `vol. 17, pp. <a href="https://example.org/2">2</a>-<a href="https://example.org/3">3</a>.`} {
		if !strings.Contains(b, want) {
			t.Errorf("no %s in the source line", want)
		}
	}
	// A correction shows at once, on the pages of its neighbours too.
	_, raw := do("GET", "/w/Britannica/Steris?raw", "", "")
	change("/w/Britannica/Steris", strings.Replace(raw, "a plant", "a genus of plants", 1))
	for _, u := range []string{"/w/Britannica/Steris", "/w/Britannica/StoA"} {
		if _, b := do("GET", u, "", ""); !strings.Contains(b, "a genus of plants") || !strings.Contains(b, `class="defs"`) {
			t.Error("not corrected in", u, b)
		}
	}
}

func TestShortLinks(t *testing.T) {
	body := "CURULE chair.\n\n## See also\nFrench: [[fr/Curule|Curule]]\nFrench: [[fr/Siège#Chaise|Siège (Chaise)]]"
	for _, x := range []struct {
		shown, want string
		moved       int
	}{
		{"fr/Curule fr/Siège", "CURULE chair.", 2},
		{"fr/Curule", "CURULE chair.\n\n## See also\nFrench: [[fr/Siège#Chaise|Siège (Chaise)]]", 1},
		{"fr/Rome", body, 0},
	} {
		shown := map[string]bool{}
		for _, n := range strings.Fields(x.shown) {
			shown[fold(n)] = true
		}
		got, moved := withoutLinks(body, shown)
		if got != x.want || len(moved) != x.moved {
			t.Errorf("%s shown: %q, moved %v", x.shown, got, moved)
		}
		if x.moved == 2 && moved[fold("fr/Siège")][0] != "[[fr/Siège#Chaise|Siège (Chaise)]]" {
			t.Error("the section is lost", moved)
		}
	}
}

// Pages in other languages show their name without the language, in the turns and in the columns.
func TestShortLanguageNames(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", true)
	do("PUT", "/w/subwiki:Brockhaus", ann, "---\nkind: source\ndefinitions under: 200 words\n---\nTexts as published.\n")
	const work = "Brockhaus, 14. Auflage"
	var in []string
	for i, x := range []string{"Aal", "Abart", "Abend", "Achse"} {
		text := strings.ToUpper(x) + ", ein Wort. " + strings.Repeat("wort ", 150)
		if i == 0 {
			text = "Ein Fisch."
		}
		b, _ := json.Marshal(map[string]string{"title": "Brockhaus/de/" + x, "to": "1894-12-31", "source": work,
			"text": fmt.Sprintf("# %s\n*Transcribed.*\n\n[[%s]], vol. 1, p. [%d](https://example.org/%d). Published.\n\n%s", x, work, i+1, i+1, text)})
		in = append(in, string(b))
	}
	if _, _, _, err := s.importHistory(strings.NewReader(strings.Join(in, "\n"))); err != nil {
		t.Fatal(err)
	}
	x, _ := keptShorts.LoadOrStore(shortKey(s, "Brockhaus"), &keptShort{})
	if err := x.(*keptShort).make(s, "Brockhaus"); err != nil {
		t.Fatal(err)
	}
	_, b := do("GET", "/w/Brockhaus/de/Aal", "", "")
	_, b, _ = strings.Cut(b, `<div class="short">`) // the tab's title keeps the whole name
	if !strings.Contains(b, `class="defs"`) || !strings.Contains(b, ">Aal</a>") || !strings.Contains(b, "ABART") {
		t.Error("no columns with the words", b)
	}
	if strings.Contains(b, ">de/") || strings.Contains(b, " de/") {
		t.Error("the language stands before a word", b)
	}
}

// A text that begins with its headword in bold doesn't get it twice, and what stands under "See also" is one small line.
func TestShortBody(t *testing.T) {
	s, _ := setup(t)
	for _, x := range []struct{ text, want, not string }{
		{"**Reglise** wird bereitet.\n\n## See also\n\nEnglish: [[Liquorice]]\nNachtrag: [[de/Reglise (Nachtrag)|Reglise]]", `">Reglise</a> wird`, "Reglise</a>. "},
		{"**Die Reglise & Co**, ein Wort.\n\n## See also\n\nEnglish: [[Liquorice]]\n\n", `">Die Reglise &amp; Co</a>, ein`, "Reglise</a>. "},
		{"Eine Paste.\n\n## See also\n\nEnglish: [[Liquorice]]", `">Reglise</a>. Eine`, "<strong>"},
		{"REGLISE, a paste.\n\n## See also\n\nSome words, with [[Liquorice]].", `">REGLISE</a>, a`, `class="also"`},
	} {
		h, err := s.shortBody(&shortText{title: "Brockhaus/de/Reglise", body: x.text}, shortRow{Name: "Reglise"})
		b := string(h)
		small := strings.Contains(b, `<p class="also"><span>English: <a`) && !strings.Contains(b, "See also")
		if err != nil || !strings.Contains(b, x.want) || strings.Contains(b, x.not) || small == strings.Contains(x.text, "Some words") {
			t.Errorf("%q gives %s %v", x.text, b, err)
		}
	}
}
