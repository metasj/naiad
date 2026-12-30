//go:build !no_languages && !no_subwikis

package main

import (
	"strings"
	"testing"
)

func TestLanguages(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", true)
	for _, w := range []string{"Britannica", "Encyclopédie", "Brockhaus"} {
		imported(t, s, w, "---\nkind: open\n---\nA work.\n")
	}
	put := func(title, text string) {
		t.Helper()
		if w, b := do("PUT", "/w/"+title, ann, text); w.StatusCode >= 300 {
			t.Fatal(title, w.StatusCode, b)
		}
	}
	put("Britannica/Music", "# Music\n\nSounds.\n")
	put("Britannica/Horology", "---\ntags: [redirect]\n---\nSee [[Clock]].\n")
	put("Britannica/Clock", "# Clock\n\nTime.\n")
	put("Encyclopédie/fr/Musique", "# Musique\n\nDes sons. English: [[Clock]]\n\nEnglish: [[Music]]\n")
	put("Encyclopédie/fr/Horloge", "# Horloge\n\nEnglish: [[Horology]]\n")
	put("Encyclopédie/fr/Nasse", "# Nasse\n\nEnglish: [[Fish trap]] (pêche)\n")
	put("Brockhaus/de/Musik", "# Musik\n\n- English: [[Britannica/music]]\n")
	put("Brockhaus/de/Uhr", "# Uhr\n\nEnglish: [[Clock]]\n")
	put("Encyclopédie/fr/Aiguille", "# Aiguille\n\nEnglish: [[Clock#Hands]]\n")
	check := func(when string) {
		t.Helper()
		fr, de, en := `href="/w/Encyclop%C3%A9die/fr/Musique">Musique</a>`, `href="/w/Brockhaus/de/Musik">Musik</a>`, `href="/w/Britannica/Music">Music</a>`
		for title, want := range map[string][]string{
			"Britannica/Music":        {"Français", fr, "Deutsch", de},
			"Encyclopédie/fr/Musique": {"English", en, "Deutsch", de},
			"Brockhaus/de/Musik":      {"English", en, "Français", fr},
			"Britannica/Clock":        {`fr/Horloge">Horloge</a>`},
			"Encyclopédie/fr/Horloge": {`href="/w/Britannica/Clock">Clock</a>`, `href="/w/Brockhaus/de/Uhr">Uhr</a>`},
			"Fish trap":               {`fr/Nasse">Nasse</a>`},
		} {
			_, b := do("GET", "/w/"+strings.ReplaceAll(title, " ", "_"), "", "")
			_, b, _ = strings.Cut(b, `<div class="languages"`)
			b, _, _ = strings.Cut(b, "<article")
			for _, x := range want {
				if !strings.Contains(b, x) {
					t.Errorf("%s: %s lacks %s: %s", when, title, x, b)
				}
			}
			if title == "Britannica/Clock" && (strings.Contains(b, "Musique") || strings.Contains(b, "Aiguille")) {
				t.Error("a mention in a sentence or a link to a section counts: ", b)
			}
		}
	}
	check("written")
	if _, err := s.w.Exec(`delete from named where name<>0`); err != nil { // as if a program without this module had added them
		t.Fatal(err)
	}
	if err := (&Store{r: s.w, w: s.w}).startLanguages(); err != nil {
		t.Fatal(err)
	}
	check("found at the start")
	p, _ := s.load("Encyclopédie/fr/Nasse")
	if _, _, err := s.save(p.Title, "# Nasse\n\nSans anglais.\n", "ann", "", p.Rev); err != nil {
		t.Fatal(err)
	}
	if _, b := do("GET", "/w/Fish_trap", "", ""); strings.Contains(b, "Nasse") {
		t.Error("a line that went still counts")
	}
}
