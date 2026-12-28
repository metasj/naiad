//go:build !no_map

package main

import (
	"bufio"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"
)

func TestMap(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", true)
	do("PUT", "/w/Britannica", ann, "---\nkind: published\nfollow: agriculture; Bee + Yak; Nothing\n---\nTexts as published.\n\n## Rules\n\nNone.\n")
	line := func(title, to, source, place, more string) string {
		b, _ := json.Marshal(map[string]string{"title": "Britannica/" + title, "to": to, "source": source, "text": "# " + title + "\n*Transcribed.*\n\n" + place + " Published.\n\n" + more})
		return string(b)
	}
	const one, two = "Encyclopædia Britannica, first edition", "Encyclopædia Britannica, third edition"
	at := func(work, place string) string { return "[[" + work + "|" + work + "]], " + place }
	long := strings.Repeat("The art of the farmer. ", 3000)
	if _, _, _, err := s.importHistory(strings.NewReader(strings.Join([]string{
		line("Zinc", "1771-08-31", one, at(one, "p. [["+one+" - Volume III, M-Z.pdf/900|900]]."), "Metal."),
		line("Aaron Burr", "1771-08-31", one, at(one, "p. [["+one+" - Volume I, A-B.pdf/90|90]]."), "A man."),
		line("Bee", "1771-08-31", one, at(one, "p. [["+one+" - Volume I, A-B.pdf/80|80]]."), "An insect."),
		line("Agriculture", "1771-08-31", one, at(one, "pp. [["+one+" - Volume I, A-B.pdf/40|40]]-[["+one+" - Volume I, A-B.pdf/70|70]]."), "An art."),
		line("Tillage", "1771-08-31", one, "[[Agriculture]]. "+at(one, "Part II, pp. [["+one+" - Volume I, A-B.pdf/54|54]]."), long),
		line("Alum", "1771-08-31", one, at(one, "p. [["+one+" - Volume I, A-B.pdf/60|60]]."), "A salt."),
		line("Till", "1771-08-31", one, "See [[Tillage]].", ""),
		line("Bee", "1797-12-31", two, at(two, "vol. 3, p. [120](https://example.org/3/120)."), "A better insect."),
		line("Yak", "1797-12-31", two, at(two, "vol. 18, p. [7](https://example.org/18/7)."), "An ox."),
	}, "\n"))); err != nil {
		t.Fatal(err)
	}
	get := func(view string) (v mapView) {
		w, body := do("GET", "/subwikis/britannica/map?view="+view, "", "")
		if w.StatusCode != 200 {
			t.Fatal(view, w.StatusCode, body)
		}
		r := bufio.NewReader(strings.NewReader(body))
		head, _ := r.ReadBytes('\n')
		if err := json.Unmarshal(head, &v); err != nil {
			t.Fatal(err)
		}
		rest, _ := io.ReadAll(r)
		v.titles = strings.Split(strings.TrimSpace(string(rest)), "\n")
		return
	}
	for view, want := range map[string]string{ // in the order of print, a treatise's pages after the page that opens it
		"0": "Agriculture Tillage Alum Bee Aaron Burr Zinc Bee Yak",
		"1": "Agriculture Tillage Alum Bee Aaron Burr Zinc",
		"2": "Bee Yak",
	} {
		if got := get(view); strings.Join(got.titles, " ") != want || len(got.Sizes) != len(got.titles) || len(got.Kinds) != len(got.titles) {
			t.Errorf("view %s: %q", view, got.titles)
		}
	}
	topics := func(v mapView) string { b, _ := json.Marshal(v.Follow); return string(b) }
	if got := topics(get("0")); got != `[{"name":"agriculture","at":[{"name":"Agriculture","from":0,"n":2}]},{"name":"Bee, Yak","at":[{"name":"Bee","from":3,"n":1},{"name":"Bee","from":6,"n":1},{"name":"Yak","from":7,"n":1}]}]` {
		t.Error("topics: ", got)
	}
	if got := topics(get("2")); got != `[{"name":"Bee, Yak","at":[{"name":"Bee","from":0,"n":1},{"name":"Yak","from":1,"n":1}]}]` {
		t.Error("topics of an edition: ", got)
	}
	v := get("1")
	if v.Kinds != "cbffff" || len(v.Parts) != 1 || v.Parts[0] != (mapPart{"Agriculture", 0, 2}) {
		t.Error("treatise: ", v.Kinds, v.Parts)
	}
	small := printOrder([]*placed{{title: "Bee", key: "bee", size: 900}, {title: "Hive", key: "hive", size: 700, parent: "Bee"}})
	if p := drawing("w", small, nil).Parts; len(p) != 1 || p[0] != (mapPart{"Bee", 0, 2}) { // of any length
		t.Error("short treatise: ", p)
	}
	if g := v.Groups; len(g) != 3 || g[0].Name != "A" || g[0].N != 3 || g[1].N != 2 {
		t.Error("letters: ", g)
	}
	for size, want := range map[int]string{1_000: "f", 1_500: "a", 6_000: "g", 50_000: "g", 70_000: "c", 310_000: "e"} { // on one page
		words := 0 // the count of a short text; others have none
		if size < 2_000 {
			words = size * 199 / 1_000
		}
		if l := printOrder([]*placed{{title: "Botany", key: "botany", size: size, words: words}}); drawing("w", l, nil).Kinds != want {
			t.Error(size, drawing("w", l, nil).Kinds)
		}
	}
	if v.Views[1].Name != "First edition" || v.Views[1].Years != "1771" || v.Views[2].At != "1797" {
		t.Error("names: ", v.Views)
	}
	for _, path := range []string{"/subwikis/britannica/map?view=9", "/subwikis/other/map"} {
		if w, _ := do("GET", path, "", ""); w.StatusCode != 404 {
			t.Error(path, w.StatusCode)
		}
	}
	// An edition that is loaded later, or taken out, needs no change here: the map follows within mapAge.
	const three = "Encyclopædia Britannica, fourteenth edition"
	later := func(n int) mapView {
		t.Helper()
		keptMaps.Range(func(_, k any) bool { k.(*keptMap).made.Store(0); return true })
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if v := get("0"); len(v.Views) == n || time.Now().After(end) {
				return v
			}
		}
	}
	if _, _, _, err := s.importHistory(strings.NewReader(line("Bee", "1929-09-01", three, at(three, "vol. 3, p. [300](https://example.org/3/300)."), "A bee of 1929.") + "\n" +
		line("Radio", "1929-09-01", three, at(three, "vol. 18, p. [880](https://example.org/18/880)."), "Waves."))); err != nil {
		t.Fatal(err)
	}
	if v = later(4); len(v.Views) != 4 || v.Views[3].Name != "Fourteenth edition" || v.Views[3].Years != "1929" || strings.Join(v.titles, " ") != "Agriculture Tillage Alum Bee Aaron Burr Zinc Bee Yak Bee Radio" {
		t.Error("a new edition: ", v.Views, v.titles)
	}
	if _, err := s.w.Exec(`delete from revisions where source=?`, two); err != nil {
		t.Fatal(err)
	}
	if v = later(3); len(v.Views) != 3 || v.Views[2].Name != "Fourteenth edition" {
		t.Error("an edition taken out: ", v.Views)
	}
	if _, body := do("GET", "/w/Britannica", "", ""); !strings.Contains(body, `<figure id="map" data-name="Britannica" data-edition="" data-place="first">`) {
		t.Error("no map on the landing page")
	}
	if _, body := do("GET", "/w/Britannica/Bee", "", ""); strings.Contains(body, `id="map"`) {
		t.Error("a map on an article")
	}
}

// An article of a subject counts even where its source gives neither volume nor page.
func TestMapWithoutPlace(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", true)
	do("PUT", "/w/Work", ann, "---\nkind: published\n---\nTexts as published.\n\n## Rules\n\nNone.\n")
	line := func(title, place string) string {
		b, _ := json.Marshal(map[string]string{"title": "Work/" + title, "to": "1791-12-31", "source": "Work, sayings", "text": "# " + title + "\n[[Work|Work]]" + place + ". Text: read by machine.\n\nA text.\n"})
		return string(b)
	}
	if _, _, _, err := s.importHistory(strings.NewReader(line("fr/Bee (Work, Chemistry)", ", page 7") + "\n" + line("fr/Champagne (Work, Sayings)", "") + "\n" + line("Work, list of volumes", ""))); err != nil {
		t.Fatal(err)
	}
	if _, body := do("GET", "/subwikis/work/map", "", ""); !strings.Contains(body, "Champagne") || !strings.Contains(body, "Bee") || strings.Contains(body, "list of volumes") {
		t.Error(body)
	}
}

// A view shows what it draws on, from before its year, and leads to the articles where they are.
func TestMapOfOverlay(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", true)
	do("PUT", "/w/Britannica", ann, "---\nkind: published\n---\nTexts.\n")
	imported(t, s, "Encyclopédie", "---\nkind: published\n---\nTexts.\n")
	do("PUT", "/w/Before 1800", ann, "---\nkind: view\ndraws: Britannica, Encyclopédie\nbefore: 1800\n---\nAll together.\n")
	if w, _ := do("PUT", "/w/Before 1800/Bee", ann, "# Bee\n\nPut together.\n"); w.StatusCode != 403 {
		t.Error("a view got a page of its own")
	}
	line := func(title, to, source string) string {
		b, _ := json.Marshal(map[string]string{"title": title, "to": to, "source": source, "text": "# " + title + "\n[[W|W]], page 7.\n\nA text.\n"})
		return string(b)
	}
	if _, _, _, err := s.importHistory(strings.NewReader(strings.Join([]string{
		line("Britannica/Bee", "1771-08-31", "Encyclopædia Britannica, first edition"),
		line("Britannica/Bee", "1889-12-31", "Encyclopædia Britannica, ninth edition"),
		line("Encyclopédie/fr/Abeille", "1751-07-01", "Encyclopédie, first edition"),
		line("Encyclopédie/fr/Abricot", "1776-12-31", "Supplément à l'Encyclopédie"),
	}, "\n"))); err != nil {
		t.Fatal(err)
	}
	imported(t, s, "Before 1800/Bee", "# Bee\n\nPut together.\n") // from before it was a view
	if _, b := do("GET", "/w/Before_1800/Bee", "", ""); !strings.Contains(b, `<a href="/w/Britannica/Bee">Britannica</a>`) || !strings.Contains(b, "1771") || strings.Contains(b, "1889") || strings.Contains(b, "Put together") {
		t.Error("the view of one subject", b[strings.Index(b, "<main"):])
	}
	if _, b := do("GET", "/w/Britannica/Bee", "", ""); strings.Contains(b, "Before 1800") {
		t.Error("the view counts as a subwiki with an article")
	}
	_, body := do("GET", "/subwikis/before 1800/map", "", "")
	var v mapView
	head, titles, _ := strings.Cut(body, "\n")
	if err := json.Unmarshal([]byte(head), &v); err != nil {
		t.Fatal(err, body)
	}
	got := ""
	for _, x := range v.Views {
		got += x.Name + " " + x.At + " " + x.Prefix + "; "
	}
	if want := "All works  ; Encyclopédie, first edition 1751 Encyclopédie/; Britannica, first edition 1771 Britannica/; Supplément à l'Encyclopédie 1776 Encyclopédie/; "; got != want {
		t.Error(got)
	}
	if titles != "fr/Abeille\nBee\nfr/Abricot\n" || len(v.Groups) != 3 || v.Groups[1].View != 2 {
		t.Error(titles, v.Groups)
	}
	if _, body = do("GET", "/subwikis/before 1800/map?view=1", "", ""); !strings.Contains(body, `"prefix":"Encyclopédie/"`) || !strings.Contains(body, `"after":"encyclopédie/fr/a"`) {
		t.Error(body)
	}
}

func TestMapPlaces(t *testing.T) {
	for text, want := range map[string]placed{
		"# A\n[[W, x|W, y]], vol. XVII, p. [[W - Volume XVII.pdf/416|416]]. Published":           {vol: 17, leaf: 416, found: true},
		"# A\n[[W|W]], [[W - Volume II|vol. II]], page [scan 8](https://example.org). A man":     {vol: 2, leaf: 8, found: true},
		"# A\n[[W|W]], page 187. Lacombe":                                                        {leaf: 187, found: true},
		"# A\n[[B]]. [[W|W]], vol. 1, pp. [270](https://example.org)-[272](https://example.org)": {vol: 1, leaf: 270, parent: "B", found: true},
		"# A\nSee [[B]].": {},
	} {
		var p placed
		if p.place(text); p != want {
			t.Errorf("%s: %+v", text, p)
		}
	}
}
