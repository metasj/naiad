//go:build !no_languages && !no_subwikis && !no_redirects

package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLanguagesThroughRedirects(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", true)
	for title, text := range map[string]string{"Britannica": "---\nkind: open\n---\nA work.\n", "Encyclopédie": "---\nkind: open\n---\nA work.\n", "Brockhaus": "---\nkind: open\n---\nA work.\n"} {
		imported(t, s, title, text)
	}
	for title, text := range map[string]string{"Britannica/Cask": "# Cask\n\nA vessel.\n", "Encyclopédie/fr/Tonneau": "# Tonneau\n\nEnglish: [[Barrel]]\n",
		"Encyclopédie/fr/Douve": "# Douve\n\nEnglish: [[Cask staves]]\n", "Brockhaus/de/Fass": "# Fass\n\nEnglish: [[Cask]]\n"} {
		do("PUT", "/w/"+title, ann, text)
	}
	list := filepath.Join(t.TempDir(), "names.tsv")
	os.WriteFile(list, []byte("Barrel\tCask\nCask staves\tCask\t\tbroader\n"), 0o600)
	if err := s.loadRedirects(list, io.Discard); err != nil {
		t.Fatal(err)
	}
	do("PUT", "/w/Britannica/Tun", ann, "# Tun\n\nA cask.\n")
	list = filepath.Join(t.TempDir(), "more.tsv")
	os.WriteFile(list, []byte("Great cask\tTun\n"), 0o600)
	if err := s.loadRedirects(list, io.Discard); err != nil {
		t.Fatal(err)
	}
	p, _ := s.load("Britannica/Tun") // later it only leads on
	if _, _, err := s.save(p.Title, "---\ntags: [redirect]\n---\nSee [[Cask]].\n", "ann", "", p.Rev); err != nil {
		t.Fatal(err)
	}
	do("PUT", "/w/Encyclop%C3%A9die/fr/Foudre", ann, "# Foudre\n\nEnglish: [[Great cask]]\n")
	for title, want := range map[string][]string{"Britannica/Cask": {"fr/Tonneau", "de/Fass", "fr/Foudre"}, "Encyclop%C3%A9die/fr/Foudre": {"Britannica/Cask", "de/Fass"}, "Encyclop%C3%A9die/fr/Tonneau": {"Britannica/Cask", "de/Fass"},
		"Brockhaus/de/Fass": {"Britannica/Cask", "fr/Tonneau"}, "Encyclop%C3%A9die/fr/Douve": nil} {
		_, b := do("GET", "/w/"+title, "", "")
		_, b, _ = strings.Cut(b, `<div class="languages"`)
		b, _, _ = strings.Cut(b, "<article")
		for _, x := range want {
			if !strings.Contains(b, x) {
				t.Errorf("%s lacks %s: %s", title, x, b)
			}
		}
		if want == nil && b != "" || strings.Contains(b, "Douve") {
			t.Errorf("%s: a part counts as the same subject: %s", title, b)
		}
	}
}
