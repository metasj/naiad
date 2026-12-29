//go:build !no_subwikis && !no_tags && !no_boxes && !no_sources && !no_collections && !no_redirects && !no_rename

package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A wiki file from before the short names opens with the new ones, and the old addresses and links still lead right.
func TestOlderNames(t *testing.T) {
	f := filepath.Join(t.TempDir(), "t.db")
	st, err := open(f, 8)
	if err != nil {
		t.Fatal(err)
	}
	work := "Encyclopædia Britannica, third edition"
	b := st.bulk()
	for _, x := range [][2]string{
		{"Britannica", "---\nkind: source\ndefinitions under: 200 words\ntags: [charter]\n---\n# Britannica\n\nTexts as published. See [[tag:grain]].\n"},
		{"Britannica/Wheat", "---\ntags: [grain]\n---\n# Wheat\n*Transcribed.*\n\n[[" + work + "]], vol. 18, p. [2](https://x.org/2). Published 1797. Transcribed by Jim.\n\nA grain, [[tag:grain]], [[Britannica]].\n"},
		{"Britannica/Britannica", "# Britannica\n\nA plant.\n"},
		{"Britannica/" + work, "---\ntags: [works]\n---\n# " + work + "\n\nEighteen volumes.\n\n## Volumes\n\nMany.\n"},
		{"source:Britannica 3rd Ed", "---\nof: " + work + "\nin: Britannica\nshort: 3rd Ed.\nsays:\n  - Transcribed by Jim\n---\n# Britannica, 3rd Ed.\n\nHow the texts came here.\n"},
		{"/t/grain", "---\ntags: crops\n---\n# Grain\n"},
		{"Page", "[[subwiki:Britannica]], [[tag:grain]], [[source:Britannica 3rd Ed]]\n"},
	} {
		if err := b.add(x[0], x[1]); err != nil {
			t.Fatal(err)
		}
	}
	b.done()
	for _, x := range [][2]string{{"Britannica", "subwiki:Britannica"}, {"/t/grain", "tag:grain"}} {
		if _, err := st.w.Exec(`update names set name=lower(?2) where name=lower(?1)`, x[0], x[1]); err != nil {
			t.Fatal(err)
		}
		st.w.Exec(`update pages set title=?2 where title=?1`, x[0], x[1])
	}
	if _, err := st.w.Exec(`insert into names(name) values('britannica')`); err != nil { // the topic of the plant had this one
		t.Fatal(err)
	}
	st.w.Exec(`update topics set name=(select id from names where name='britannica') where page=(select id from pages where title='Britannica/Britannica')`)
	st.w.Exec(`drop table charters`)
	st.w.Exec(`drop table editions`)
	st.w.Close()
	st.r.Close()
	for range 2 { // the second time changes nothing
		if st, err = open(f, 8); err != nil {
			t.Fatal(err)
		}
		var n int
		st.r.QueryRow(`select count(*) from revisions`).Scan(&n)
		if n != 7+3 {
			t.Error("versions:", n)
		}
		st.w.Close()
		st.r.Close()
	}
	st, _ = open(f, 8)
	s, do := serve(t, st)
	_ = s
	for path, want := range map[string]string{"/w/subwiki:Britannica": "/w/Britannica", "/w/tag:grain": "/t/grain", "/w/t:grain": "/t/grain", "/w/t/grain": "",
		"/w/source:Britannica_3rd_Ed": "/w/Britannica/Encyclop%C3%A6dia_Britannica%2C_third_edition?redirect"} {
		if w, _ := do("GET", path, "", ""); w.Header.Get("Location") != want {
			t.Errorf("%s leads to %s (%d)", path, w.Header.Get("Location"), w.StatusCode)
		}
	}
	for path, want := range map[string][]string{
		"/w/Britannica":       {"Texts as published", `href="/t/grain"`, "an article on Britannica is in"},
		"/w/Britannica?raw":   {"---\nkind: published\ncolumns: 200\n---\n# Britannica"},
		"/w/Britannica/Wheat": {`<div class="srcline"><a href="/w/Britannica">Britannica</a>, <a href="/w/Britannica/Encyclop`, "3rd Ed.</a> (1797)", `href="/w/Britannica/Britannica"`, "<i>source</i>"},
		"/t/grain":            {">Wheat</a> <span class=\"dim\">Britannica<", ">crops<", ">Grain</h1>"},
		"/w/Page":             {`href="/w/Britannica"`, `href="/t/grain"`},
		"/w/Contents":         {"Texts as published", `<a href="/w/Britannica/Contents">3 pages</a>`, `<a href="/w/Page">Page</a>`},
		"/w/Britannica/" + strings.ReplaceAll(work, " ", "_") + "?raw": {"---\nlabel: 3rd Ed.\nhide:\n  - Transcribed by Jim\ntags: [works]\n---\n# " + work + "\n\nEighteen volumes.\n\nHow the texts came here.\n\n## Volumes"},
	} {
		w, b := do("GET", path, "", "")
		for _, x := range want {
			if !strings.Contains(b, x) {
				t.Errorf("%s (%d) lacks %s\n%s", path, w.StatusCode, x, b[max(0, strings.Index(b, "<main")):])
			}
		}
	}
	if _, b := do("GET", "/w/Page", "", ""); strings.Contains(b, `class="new"`) {
		t.Error("a link with an old name is red")
	}
}

func TestPlainNames(t *testing.T) {
	s, do := setup(t)
	bob := account(t, s, "bob", false)
	imported(t, s, "Encyclopédie méthodique", "---\nkind: open\n---\nTextes.\n")
	imported(t, s, "Britannica", "---\nkind: open\n---\nTexts.\n")
	imported(t, s, "Encyclopédie méthodique/fr/Mortier (Méthodique, Chimie)", "# Mortier\n\nUn vase.\n")
	imported(t, s, "Encyclopédie méthodique/fr/Mort", "---\ntags: [medicine]\n---\n# Mort\n\nEnglish: [[Death]]\n")
	for title, text := range map[string]string{
		"Britannica/Ombre": "# Ombre\n\nA card game.\n", "Britannica/Death": "# Death\n\nFrench: [[fr/Mort|Mort]], [[Encyclopédie méthodique/fr/Mort]], [[fr/Mortier (Méthodique, Chimie)|Mortier]]\n",
		"Encyclopédie méthodique/fr/Ombre":                       "# Ombre\n\nUne ombre. [[fr/Mort]], [[Mort]], [[Rien]]\n",
		"Encyclopédie méthodique/fr/Abaque (Méthodique, Marine)": "# Abaque\n\nVoyez [[fr/Mortier (Méthodique, Chimie)|Mortier]].\n",
		"Encyclopédie méthodique/Encyclopédie méthodique":        "# Encyclopédie méthodique\n\nThe work.\n"} {
		imported(t, s, title, text)
	}
	for range 2 { // the second time changes nothing
		if err := renameSubwiki(s, []string{"Encyclopédie méthodique", "Methodique", "fr"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := renameSubwiki(s, []string{"Methodique", "Methodique", "fr"}); err != nil {
		t.Fatal(err)
	}
	if _, b := do("GET", "/w/Methodique?raw", "", ""); strings.Count(b, "language:") != 1 {
		t.Error(b)
	}
	for path, want := range map[string]string{"/w/Encyclopédie_méthodique/fr/Mort": "/w/Methodique/Mort", "/w/Encyclopedie_methodique/Mort": "/w/Methodique/Mort", "/w/Methodique/fr/Mort": "/w/Methodique/Mort", "/w/Méthodique/Mort": "/w/Methodique/Mort", "/w/fr/Mort": "/w/Methodique/Mort", "/w/Encyclopédie_méthodique": "/w/Methodique",
		"/w/Encyclopédie_méthodique/fr/Mortier_(Méthodique,_Chimie)": "/w/Methodique/Mortier_%28Chimie%29", "/w/fr/Mortier_(Méthodique,_Chimie)": "/w/Methodique/Mortier_%28Chimie%29", "/w/Methodique/Mortier_(Methodique,_Chimie)": "/w/Methodique/Mortier_%28Chimie%29"} {
		if w, _ := do("GET", path, "", ""); w.Header.Get("Location") != want {
			t.Errorf("%s leads to %q (%d)", path, w.Header.Get("Location"), w.StatusCode)
		}
	}
	for path, want := range map[string][]string{
		"/w/Methodique":                             {"Textes"},
		"/w/Methodique/Ombre":                       {`<a href="/w/Methodique/Mort">fr/Mort</a>`, `<a href="/w/Methodique/Mort">Mort</a>`, `<a href="/w/Methodique/Rien" class="new">Rien`, "Encyclopédie méthodique</b>"},
		"/w/Britannica/Death":                       {`<a href="/w/Methodique/Mortier_%28Chimie%29" class="out">Mortier</a>`, `<a href="/w/Methodique/Mort" class="out">Mort</a>`, `<a href="/w/Methodique/Mort" class="out">Encyclopédie méthodique/fr/Mort</a>`, "Français"},
		"/w/Methodique/Mort":                        {`href="/w/Britannica/Death"`},
		"/w/Methodique/Abaque_(Marine)":             {`<a href="/w/Methodique/Mortier_%28Chimie%29">Mortier</a>`},
		"/s/list/links/Methodique/Mortier_(Chimie)": {"Abaque (Marine)"},
	} {
		_, b := do("GET", path, "", "")
		for _, x := range want {
			if !strings.Contains(strings.ToLower(b), strings.ToLower(x)) {
				t.Errorf("%s lacks %s\n%s", path, x, b[max(0, strings.Index(b, "<main")):])
			}
		}
	}
	if _, b := do("GET", "/w/Britannica/Ombre", "", ""); strings.Contains(b, "also in") || strings.Contains(b, "<b>Français") || strings.Contains(b, "Une ombre") {
		t.Error("a French word counts as the English one", b[strings.Index(b, "<main"):][:900])
	}
	// A file from before the renaming brings its texts to the pages as they are called now.
	f := filepath.Join(t.TempDir(), "old.jsonl")
	os.WriteFile(f, []byte(`{"subwiki": "Encyclopédie méthodique", "title": "fr/Mortier (Méthodique, Chimie)", "from": "1790-01-01", "to": "1790-12-31", "text": "Un vase de fer."}`+"\n"), 0o644)
	if err := sortFiles(s, []string{f}); err != nil {
		t.Fatal(err)
	}
	if _, b := do("GET", "/w/Methodique/Mortier_(Chimie)?history", "", ""); !strings.Contains(b, "1790") {
		t.Error("the text from an older file is not at the new title", b[strings.Index(b, "<main"):])
	}
	// Someone edits a page, and one is new: they are found in the same ways.
	do("PUT", "/w/Methodique/Vie", bob, "# Vie\n\n[[Mort]]\n")
	if w, _ := do("GET", "/w/fr/Vie", "", ""); w.Header.Get("Location") != "/w/Methodique/Vie" {
		t.Error("a new page is not found by its language")
	}
	if _, b := do("GET", "/s/list/links/Methodique/Mort", "", ""); !strings.Contains(b, "Methodique/Vie") || !strings.Contains(b, "Methodique/Ombre") {
		t.Error("what links here", b[max(0, strings.Index(b, "<main")):])
	}
	if _, b := do("GET", "/t/medicine?lang=fr", "", ""); !strings.Contains(b, "Methodique/Mort") {
		t.Error("a tag does not know the language")
	}
}

func TestTagChoice(t *testing.T) {
	s, do := setup(t)
	imported(t, s, "Britannica", "---\nkind: open\n---\nTexts.\n")
	imported(t, s, "Encyclopedie", "---\nkind: open\nlanguage: fr\ntitle: Encyclopédie\n---\nTextes.\n")
	for title, tags := range map[string]string{"Britannica/Wheat": "grain, plants", "Britannica/Mill": "grain", "Encyclopedie/Blé": "grain, plants", "Rye": "grain, plants", "/d/words/Q1": "grain"} {
		imported(t, s, title, "---\ntags: ["+tags+"]\n---\n# X\n")
	}
	for q, want := range map[string]string{"": "Mill Wheat Blé Rye Q1", "?in=Britannica": "Mill Wheat", "?in=Britannica&in=Encyclopedie": "Mill Wheat Blé", "?lang=fr": "Blé", "?with=plants": "Wheat Blé Rye",
		"?with=plants&in=Britannica": "Wheat", "?in=-": "Rye", "?in=d:words": "Q1", "?in=Nowhere": ""} {
		_, b := do("GET", "/t/grain"+q, "", "")
		_, l, _ := strings.Cut(b, `<ul class="cols">`)
		l, _, _ = strings.Cut(l, "</ul>")
		for _, x := range []string{"Mill", "Wheat", "Blé", "Rye", "Q1"} {
			if strings.Contains(l, x+"<") != strings.Contains(want, x) {
				t.Errorf("%s: %s wrong in %s", q, x, l)
			}
		}
	}
	_, b := do("GET", "/t/grain?in=Britannica", "", "")
	for _, x := range []string{"2 of 5 pages", `<a href="/t/grain" class="on" aria-current="true" title="Take this out" rel="nofollow">Britannica <small>2`, `href="/t/grain?in=Britannica&amp;in=Encyclopedie"`, `>Encyclopédie <small>1`, `href="/t/grain?in=Britannica&amp;with=plants"`} {
		if !strings.Contains(b, x) {
			t.Errorf("no %s in %s", x, b[max(0, strings.Index(b, `class="tagview`)):])
		}
	}
}

func TestCollections(t *testing.T) {
	s, do := setup(t)
	bob := account(t, s, "bob", false)
	do("PUT", "/d/wikidata/Q42", bob, "# Douglas Adams\n\nA writer.\n")
	do("PUT", "/w/d:wikidata/Q1", bob, "# Universe\n")
	do("PUT", "/d/wikidata-old/Q1", bob, "x\n")
	do("PUT", "/d/prices", bob, "| a |\n| - |\n| 1 |\n")
	do("PUT", "/w/Hitchhiker", bob, "By [[d:wikidata/Q42|Adams]], in [[d:wikidata]], not [[d:none]].\n")
	for path, want := range map[string][]string{
		"/d/wikidata/Q42": {"A writer", `<a href="/d/wikidata">`},
		"/d/wikidata":     {"2 items", `<a href="/d/wikidata/Q42">Q42</a> <span class="dim">Douglas Adams`, "Universe"},
		"/d/":             {`href="/d/wikidata">wikidata</a> <span class="dim">2`, "wikidata-old", "prices"},
		"/w/Hitchhiker":   {`<a href="/d/wikidata/Q42">Adams</a>`, `<a href="/d/wikidata">`, `<a href="/d/none" class="new">`},
	} {
		w, b := do("GET", path, "", "")
		for _, x := range want {
			if w.StatusCode != 200 || !strings.Contains(b, x) {
				t.Errorf("%s (%d) lacks %s\n%s", path, w.StatusCode, x, b[max(0, strings.Index(b, "<main")):])
			}
		}
	}
	if w, _ := do("GET", "/w/d:wikidata/Q42", "", ""); w.Header.Get("Location") != "/d/wikidata/Q42" {
		t.Error("the long address does not lead to the short one")
	}
}

func TestRenamedBox(t *testing.T) {
	s, do := setup(t)
	bob := account(t, s, "bob", false)
	do("PUT", "/w/Crops", bob, "# Crops\n\n> [!navbox] Crops of Europe\n> Grain: [[Wheat]]\n")
	do("PUT", "/w/Wheat", bob, "# Wheat\n\n![[Crops]]\n\n![[Rye]]\n")
	if _, err := s.rename("Crops", "Crops of Europe", "bob"); err != nil {
		t.Fatal(err)
	}
	if _, b := do("GET", "/w/Wheat", "", ""); !strings.Contains(b, `class="navbox"`) || !strings.Contains(b, `href="/w/Crops_of_Europe">About this box`) || !strings.Contains(b, `class="new">Rye`) {
		t.Error("the box is gone after its page was renamed", b[strings.Index(b, "<main"):])
	}
}

// Inside a subwiki its pages go by their bare names, in search, suggestions, lists and titles.
func TestInside(t *testing.T) {
	s, do := setup(t)
	bob := account(t, s, "bob", false)
	imported(t, s, "Britannica", "---\nkind: open\n---\nSee [[Wheat]].\n")
	imported(t, s, "Encyclopedie", "---\nkind: open\nlanguage: fr\ntitle: Encyclopédie\n---\nTextes.\n")
	for _, x := range []string{"Britannica/Whey", "Britannica/Wheat", "Encyclopedie/Whist", "Encyclopedie/Wheat", "Wheat", "White"} {
		imported(t, s, x, "Words on [[Whey]].\n")
	}
	for path, want := range map[string]string{
		"/s/suggest?q=wh&in=Britannica/Whey": `["Wheat","Whey","Wheat","White"]`,
		"/s/suggest?q=whist&in=Encyclopedie": `["Whist"]`,
		"/w/Britannica":                      `<a href="/w/Britannica/Wheat">Wheat</a>`,
		"/w/Britannica/Wheat":                `<h1>Wheat</h1>`,
		"/w/Britannica/Wheat?history":        `>Wheat</a></h1>`,
		"/w/Encyclopedie/Wheat":              `<a href="/w/Encyclopedie">Encyclopédie</a>`,
		"/s/search?q=words&in=Britannica":    `">Whey</a><br>`,
		"/s/list/links/Britannica/Whey":      `<a href="/w/Britannica/Wheat">Wheat</a>`,
	} {
		if _, b := do("GET", path, "", ""); !strings.Contains(strings.ReplaceAll(b, ` class="in"`, ""), want) {
			t.Errorf("%s lacks %s\n%s", path, want, b[max(0, strings.Index(b, "<nav")):])
		}
	}
	if _, b := do("GET", "/s/search?q=words&in=Britannica", "", ""); strings.Contains(b, "Whist") || !strings.Contains(b, "2 pages") {
		t.Error("the search leaves the subwiki")
	}
	for path, want := range map[string]string{"/s/search?q=wheat&in=Britannica": "/w/Britannica/Wheat", "/s/search?q=wheat": "/w/Wheat", "/s/to?in=Britannica&t=whey": "/w/Britannica/Whey", "/s/to?in=Britannica&t=New": "/w/Britannica/New", "/s/to?in=Britannica&t=White": "/w/White"} {
		if w, _ := do("GET", path, "", ""); w.Header.Get("Location") != want {
			t.Errorf("%s leads to %s", path, w.Header.Get("Location"))
		}
	}
	if w, b := do("GET", "/w/Britannica/New?edit", bob, ""); !strings.Contains(b, "# New\n") || strings.Contains(b, "<h1>Britannica") {
		t.Error("a new page starts with the name of its subwiki", w.StatusCode)
	}
}

// /Wheat shows a title in all subwikis. Pages say where else their title is only to those who switched that on.
func TestEverywhere(t *testing.T) {
	s, do := setup(t)
	imported(t, s, "Britannica", "---\nkind: open\n---\nTexts.\n")
	imported(t, s, "Encyclopedie", "---\nkind: open\nlanguage: fr\ntitle: Encyclopédie\n---\nTextes.\n")
	imported(t, s, "Britannica/Wheat", "# Wheat\n\nA grain.\n")
	imported(t, s, "Encyclopedie/Blé", "# Blé\n\nPlante. \n\nEnglish: [[Wheat]]\n")
	imported(t, s, "Encyclopedie/Wheat", "# Wheat\n\nMot anglois.\n")
	imported(t, s, "Wheat", "# Wheat\n\nOur own words.\n")
	if w, b := do("GET", "/wheat", "", ""); w.StatusCode != 200 || !strings.Contains(b, "<h1>Wheat</h1>") || !strings.Contains(b, "3 articles have this title") || strings.Count(b, "<details") != 3 {
		t.Error("three pages, and none leads", b)
	} else if languageNamed("fr") != "" && !strings.Contains(b, "Blé</a> (Encyclopédie)") {
		t.Error("the overview does not know Blé")
	}
	if w, b := do("GET", "/Britannica", "", ""); !strings.Contains(b, "<p>Texts.</p>") {
		t.Error("the article about a work", w.StatusCode, b)
	}
	if w, _ := do("POST", "/Wheat", "", ""); w.StatusCode != 404 {
		t.Error("something was sent to a title", w.StatusCode)
	}
	_, off := do("GET", "/w/Britannica/Wheat", "", "")
	_, on := do("GET", "/w/Britannica/Wheat", "", "", "Cookie", "elsewhere=1")
	if strings.Contains(off, "also in") || !strings.Contains(off, "Same title elsewhere (2)") || !strings.Contains(on, "Hide same title") || !strings.Contains(on, `<a href="/w/Encyclopedie/Wheat">Encyclopédie</a>`) {
		t.Error("the switch")
	}
	w, _ := do("POST", "/s/elsewhere", "", "on=1&next=/w/Britannica/Wheat", "Content-Type", "application/x-www-form-urlencoded")
	if w.Header.Get("Location") != "/w/Britannica/Wheat" || !strings.HasPrefix(w.Header.Get("Set-Cookie"), "elsewhere=1") {
		t.Error("switching on", w.Header)
	}
}

// An address without a subwiki gives an overview, whose form depends on how many pages there are and how much they say.
func TestOverview(t *testing.T) {
	s, do := setup(t)
	for i := range 21 {
		n := string(rune('A'+i)) + "book"
		imported(t, s, n, "---\nkind: open\n---\nTexts.\n")
		if i < 9 {
			imported(t, s, n+"/Nine", "# Nine\n\nThe number nine in a book of numbers. More of it.\n\nSecond paragraph.\n\n## Uses\n\nCounting.\n")
		}
		if i < 10 {
			imported(t, s, n+"/Ten", "# Ten\n\nThe number ten in a book of numbers. More of it.\n\nSecond paragraph.\n")
		}
		imported(t, s, n+"/Many", "# Many\n\nThe word many in a book of words. More of it.\n\nSecond paragraph.\n")
	}
	imported(t, s, "Abook/One", "# One\n\nAlone.\n")
	imported(t, s, "Abook/Crops", "# Crops\n\n"+strings.Repeat("Grain grows in fields. ", 20)+"\n")
	imported(t, s, "Bbook/Crops", "# Crops\n\nThe stomachs of birds.\n")
	for _, x := range []struct {
		path      string
		code      int
		has, lack []string
	}{
		{"/Crop_rotation", 404, []string{`href="/Crops"`, `action="/s/search"`, "Start an article", `href="/w/Abook/Crop_rotation?edit"`}, nil},
		{"/one", 200, []string{"Alone.", `From <a href="/w/Abook">Abook</a>`}, []string{"articles have this title", "<details"}},
		{"/Crops", 200, []string{"Grain grows", `For “The stomachs of birds.” see <a href="/w/Bbook/Crops">Bbook</a>`}, []string{"articles have this title"}},
		{"/Nine", 200, []string{"9 articles", "Uncollapse all", "<details", "Second paragraph"}, []string{"<details class=\"option\" open", "Counting"}},
		{"/Ten", 200, []string{"10 articles", "More of it"}, []string{"<details", "Second paragraph"}},
		{"/Many", 200, []string{"21 articles", "The word many in a book of words."}, []string{"<details", "More of it"}},
	} {
		w, b := do("GET", x.path, "", "")
		if w.StatusCode != x.code {
			t.Error(x.path, w.StatusCode)
		}
		for _, h := range x.has {
			if !strings.Contains(b, h) {
				t.Errorf("%s lacks %s\n%s", x.path, h, b)
			}
		}
		for _, h := range x.lack {
			if strings.Contains(b, h) {
				t.Errorf("%s has %s", x.path, h)
			}
		}
	}
	// What is kept gives way when a page changes, or a new one comes.
	p, _ := s.load("Abook/One")
	if _, _, err := s.save("Abook/One", "# One\n\nNo longer so.\n", "bob", "", p.Rev); err != nil {
		t.Fatal(err)
	}
	if _, b := do("GET", "/One", "", ""); !strings.Contains(b, "No longer so.") {
		t.Error("an old overview")
	}
	imported(t, s, "Bbook/One", "# One\n\nAnother.\n")
	if _, b := do("GET", "/One", "", ""); !strings.Contains(b, "2 articles") {
		t.Error("an overview without the new page")
	}
}

// One letter for each kind of address. An older one, such as /recent, is a topic like any other word.
func TestLetters(t *testing.T) {
	s, do := setup(t)
	bob, ad := account(t, s, "bob", false), account(t, s, "ad", true)
	imported(t, s, "Britannica", "---\nkind: published\n---\nTexts.\n")
	imported(t, s, "Britannica/Mine", "# Mine\n\nA hole.\n")
	form := []string{"Content-Type", "application/x-www-form-urlencoded"}
	for path, code := range map[string]int{"/recent": 404, "/drafts": 404, "/tags": 404, "/Mine": 200, "/mine": 200} {
		if w, _ := do("GET", path, "", ""); w.StatusCode != code || w.Header.Get("Location") != "" {
			t.Error(path, w.StatusCode, w.Header.Get("Location"))
		}
	}
	if w, _ := do("POST", "/s/elsewhere", "", "on=1&next=/s/recent", form...); w.Header.Get("Location") != "/s/recent" || w.Header.Get("Set-Cookie") == "" {
		t.Error("the box at the top of pages", w.StatusCode, w.Header)
	}
	if w, _ := do("GET", "/r/chemistry", "", ""); w.StatusCode != 404 {
		t.Error("forums", w.StatusCode)
	}
	for who, want := range map[string][2]string{"": {"/s/recent", "/s/drafts"}, bob: {"/s/home", "/s/deleted"}, ad: {"/s/deleted", "none"}} {
		if _, b := do("GET", "/s/", who, ""); !strings.Contains(b, `"`+want[0]+`"`) || strings.Contains(b, `"`+want[1]+`"`) {
			t.Error("special pages", want)
		}
	}
	admin := &User{Name: "ad", Moderator: true}
	for _, x := range special {
		for _, p := range x.Pages {
			if w, _ := do("GET", "/s/"+p.Name, ad, ""); p.here(admin) && w.StatusCode != 200 {
				t.Error(p.Name, w.StatusCode)
			}
		}
		if x.Name == "" || len(pagesIn(x.Name, admin)) == 0 {
			continue
		}
		w, b := do("GET", "/s/"+x.Name, ad, "")
		if w.StatusCode != 200 || strings.Count(b, "<h1") != 1 || strings.Count(b, "<nav") != 1 || strings.Count(b, "</body>") != 1 {
			t.Error(x.Name, w.StatusCode, b)
		}
		for _, p := range pagesIn(x.Name, admin) {
			if !strings.Contains(b, `<h2><a href="/s/`+p.Name+`">`) {
				t.Error(x.Name, "lacks", p.Name)
			}
		}
	}
}

// Every address begins with a letter and a slash, but for topics, the front page and what browsers ask for.
func TestOnlyLetters(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	route := regexp.MustCompile(`m\.HandleFunc\("(?:[A-Z]+ )?/([^"]*)`)
	n := 0
	for _, f := range files {
		b, _ := os.ReadFile(f)
		for _, m := range route.FindAllStringSubmatch(string(b), -1) {
			if n++; !regexp.MustCompile(`^([wtdfrsv]/|"|\{|favicon.ico$|subwikis)`).MatchString(m[1]) && m[1] != "" {
				t.Errorf("%s: /%s", f, m[1])
			}
		}
	}
	if n < 20 {
		t.Error(n)
	}
}

// No first letter with a slash is reserved: a tag is t:grain, and a page has /w/ before it.
func TestFreeNames(t *testing.T) {
	s, do := setup(t)
	bob := account(t, s, "bob", false)
	do("PUT", "/t/grain", bob, "The tag.\n")
	names := []string{"s/recent", "r/chemistry", "f/a", "w/Crops", "v/x", "t/grain", "d/prices", "T/Grain 2", "S/x", "s", "t", "/dev/null", "D:Ream", "T: a letter"}
	text := ""
	for _, n := range names {
		if _, _, err := s.save(n, "Page "+n+".\n", "bob", "", 0); err != nil {
			t.Error(n, err)
		}
		if w, b := do("GET", pageURL(n), "", ""); w.StatusCode != 200 || !strings.Contains(b, "Page "+n+".") {
			t.Error(n, "at", pageURL(n), w.StatusCode, w.Header.Get("Location"))
		}
		if got := titleOfFile(fileOf(n)); got != n || strings.HasPrefix(n, "t/") && fileOf(n) == fileOf("t:"+n[2:]) {
			t.Error("file", n, fileOf(n), got)
		}
		text += "[[" + n + "]]\n"
	}
	s.save("All", text+"[[t:grain|the tag]] [[/w/s/recent|by address]]\n", "bob", "", 0)
	_, b := do("GET", "/w/All", "", "")
	for _, n := range names {
		if !strings.Contains(b, `<a href="`+pageURL(n)+`">`+n+`</a>`) {
			t.Error("no link to", n)
		}
	}
	if !strings.Contains(b, `<a href="/t/grain">the tag</a>`) || !strings.Contains(b, `<a href="/w/s/recent">by address</a>`) {
		t.Error(b)
	}
	if _, b := do("GET", "/t/grain", "", ""); !strings.Contains(b, "The tag.") {
		t.Error("the tag gave way to a page")
	}
	if fileOf("t:grain") != "t/grain" || titleOfFile("t/grain") != "t:grain" {
		t.Error("the file of a tag")
	}
	if to := topicURL("s/recent"); to != "/w/s/recent" {
		t.Error(to)
	}
	do("PUT", "/d/ream", bob, "An item.\n")
	if _, b := do("GET", "/w/D:Ream", "", ""); !strings.Contains(b, "Page D:Ream.") || fold(fold("D:Ream")) != fold("D:Ream") || fold("D:Ream") == fold("d:ream") {
		t.Error("a page and an item are mixed up", b)
	}
	if !hasModule("subwikis") {
		return
	}
	do("PUT", "/w/Q", bob, "The letter.\n") // a single letter can have pages under it, with a warning for editors
	do("PUT", "/w/Q/Deep", bob, "A page under it.\n")
	if all, _ := s.subwikis(); named(all, "Q") == nil {
		t.Error("a single letter can't have pages under it", all)
	}
	for _, at := range []string{"/w/Q", "/w/Q/Deep?edit", "/w/Q/New?edit"} {
		if _, b := do("GET", at, bob, ""); !strings.Contains(b, "easy to confuse") {
			t.Error("no warning at", at)
		}
	}
	if _, b := do("GET", "/w/Q", "", ""); strings.Contains(b, "easy to confuse") {
		t.Error("readers see the warning")
	}
	if _, b := do("GET", "/w/D:Ream", bob, ""); strings.Contains(b, "easy to confuse") {
		t.Error("a warning without cause")
	}
}
