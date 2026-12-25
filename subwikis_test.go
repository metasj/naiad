//go:build !no_subwikis

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSubwikis(t *testing.T) {
	s, do := setup(t)
	ann, bob := account(t, s, "ann", true), account(t, s, "bob", false)
	history := func(l ...string) {
		if _, _, _, err := s.importHistory(strings.NewReader(strings.Join(l, "\n"))); err != nil {
			t.Fatal(err)
		}
	}
	history(`{"id":"raaaaaaaaaa","title":"Wheat","to":"1771-08-31","source":"EB1","text":"# Wheat\n\nOld wheat, see [[Barley]] and [[Rye]].\n"}`,
		`{"id":"rbbbbbbbbbb","title":"Wheat","to":"1784-09-18","source":"EB2","text":"# Wheat\n\nNew wheat.\n"}`,
		`{"id":"rcccccccccc","title":"Wheat","to":"1784-09-18","combines":["raaaaaaaaaa","rbbbbbbbbbb"],"comment":"Combines raaaaaaaaaa","text":"# Wheat\n\nBoth wheats, see [[Barley]].\n"}`,
		`{"id":"rdddddddddd","title":"Barley","to":"1771-08-31","source":"EB1","text":"# Barley\n\nA grain like [[wheat]].\n"}`)
	do("PUT", "/w/Rye", bob, "# Rye\n\nAn ordinary page on [[Wheat]].\n")
	p, _ := s.load("Barley")
	if _, _, err := s.save("Barley", p.Text+"\nBob was here.\n", "bob", "", p.Rev); err != nil {
		t.Fatal(err)
	}
	was, _ := s.load("Wheat")
	if w, _ := do("PUT", "/w/subwiki:Britannica", bob, "Mine.\n"); w.StatusCode != 403 {
		t.Error("an editor wrote a charter: ", w.StatusCode)
	}
	do("PUT", "/w/subwiki:Britannica", ann, "---\nkind: source\n---\nTexts as published.\n")
	do("PUT", "/w/subwiki:Before_1800", ann, "What was known before 1800.\n")

	file := filepath.Join(t.TempDir(), "x.jsonl")
	line := func(id, title, sub string) string {
		return `{"id":"` + id + `","title":"` + title + `","subwiki":"` + sub + `","text":""}`
	}
	os.WriteFile(file, []byte(strings.Join([]string{line("raaaaaaaaaa", "Wheat", "britannica"), line("rbbbbbbbbbb", "Wheat", "britannica"), line("rdddddddddd", "Barley", "britannica"),
		`{"id":"reeeeeeeeee","title":"Oats","to":"1771-08-31","source":"EB1","subwiki":"britannica","text":"# Oats\n\nFood.\n"}`, line("rcccccccccc", "Wheat", "before-1800")}, "\n")), 0o600)
	for range 2 { // the second time changes nothing
		if err := sortFiles(s, []string{file}); err != nil {
			t.Fatal(err)
		}
	}
	for title, want := range map[string]string{"Britannica/Wheat": "New wheat", "Before 1800/Wheat": "Both wheats", "Britannica/Oats": "Food", "Britannica/Barley": "A grain like", "Barley": "Bob was here"} {
		if p, err := s.load(title); err != nil || !strings.Contains(p.Text, want) {
			t.Errorf("%s: %v %v", title, p, err)
		}
	}
	if p, _ := s.load("Britannica/Wheat"); p.ID != was.ID {
		t.Error("the page lost its number, and with it its comments")
	}
	for path, want := range map[string][]string{
		"/w/Wheat":                            {"Both wheats", "New wheat", "1771, 1784", "2 subwikis"},
		"/w/Britannica/Wheat":                 {"New wheat", `also in <a href="/w/Before_1800/Wheat">Before 1800</a>`, "Linked from", `href="/w/Britannica/Barley"`},
		"/w/Britannica/Wheat?rev=raaaaaaaaaa": {`<a href="/w/Britannica/Barley">Barley</a>`, `<a href="/w/Rye">Rye</a>`},
		"/w/Before_1800/Wheat":                {`<a href="/w/Barley">Barley</a>`},
		"/w/Britannica/Barley":                {`<a href="/w/Britannica/Wheat">wheat</a>`},
		"/w/Rye":                              {`<a href="/w/Wheat">Wheat</a>`},
		"/w/Barley":                           {"Bob was here", `also in <a href="/w/Britannica/Barley">Britannica</a>`},
		"/subwikis":                           {"Texts as published", "3 pages", "1 pages"},
		"/subwikis/Britannica":                {`<a href="/w/Britannica/Oats">Oats</a>`},
		"/suggest?q=oat":                      {`["Oats"]`},
		"/w/Before_1800/Wheat?history":        {`<a href="/v/raaaaaaaaaa">`},
	} {
		if w, b := do("GET", path, "", ""); w.StatusCode != 200 {
			t.Error(path, w.StatusCode, w.Header.Get("Location"))
		} else {
			for _, x := range want {
				if !strings.Contains(b, x) {
					t.Errorf("%s lacks %s\n%s", path, x, b)
				}
			}
		}
	}
	for path, want := range map[string]string{"/w/Oats": "/w/Britannica/Oats", "/w/Wheat?rev=raaaaaaaaaa": "/v/raaaaaaaaaa", "/v/raaaaaaaaaa": "/w/Britannica/Wheat?rev=raaaaaaaaaa", "/search?q=wheat": "/w/wheat"} {
		if w, _ := do("GET", path, "", ""); w.Header.Get("Location") != want {
			t.Error(path, w.StatusCode, w.Header.Get("Location"))
		}
	}
	for _, x := range []struct {
		title, who string
		code       int
	}{{"Britannica/Wheat", ann, 403}, {"Britannica/New", bob, 403}, {"Before_1800/Wheat", bob, 204}} {
		w, _ := do("GET", "/w/"+x.title+"?raw", "", "")
		rev := strings.Trim(w.Header.Get("ETag"), `"`)
		if w, b := do("PUT", "/w/"+x.title, x.who, "# Changed\n", "If-Match", rev); w.StatusCode != x.code {
			t.Error(x.title, w.StatusCode, b)
		}
	}
}
