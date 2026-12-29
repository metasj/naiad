//go:build !no_subwikis

package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFrontPageHasNoSubject(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", true)
	do("PUT", "/w/Britannica", ann, "---\nkind: open\n---\nTexts.\n")
	do("PUT", "/w/Britannica/Index", ann, "# Index\n\nA finger.\n")
	do("PUT", "/w/index", ann, "# Welcome\n")
	do("PUT", "/w/Britannica/Rye", ann, "# Rye\n")
	do("PUT", "/w/Rye", ann, "# Rye\n")
	if _, b := do("GET", "/w/index", "", ""); strings.Contains(b, "also in") {
		t.Error("the front page names an article called Index")
	}
	if _, b := do("GET", "/w/Rye", "", "", "Cookie", "elsewhere=1"); !strings.Contains(b, "also in") || !strings.Contains(b, `<a href="/Rye">overview`) {
		t.Error("another page does not name the article of its title")
	}
}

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
	if w, _ := do("PUT", "/w/Britannica", bob, "---\nkind: published\n---\nMine.\n"); w.StatusCode != 403 {
		t.Error("an editor made a published work: ", w.StatusCode)
	}
	do("PUT", "/w/Britannica", ann, "---\nkind: published\n---\nTexts as published.\n")
	do("PUT", "/w/Before_1800", ann, "---\nkind: open\n---\nWhat was known before 1800.\n")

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
		"/Wheat":                              {"Both wheats", "New wheat", "1771, 1784", "2 articles"},
		"/w/Britannica/Wheat":                 {"New wheat", `also in <a href="/w/Before_1800/Wheat">Before 1800</a>`, "What links here", `href="/s/list/links/Britannica/Wheat"`},
		"/w/Britannica/Wheat?rev=raaaaaaaaaa": {`<a href="/w/Britannica/Barley">Barley</a>`, `<a href="/w/Rye" class="out">Rye</a>`},
		"/w/Before_1800/Wheat":                {`<a href="/w/Barley" class="out">Barley</a>`},
		"/w/Britannica/Barley":                {`<a href="/w/Britannica/Wheat">wheat</a>`},
		"/w/Rye":                              {`<a href="/w/Wheat">Wheat</a>`},
		"/w/Barley":                           {"Bob was here", `also in <a href="/w/Britannica/Barley">Britannica</a>`},
		"/w/Contents":                         {"Texts as published", "3 pages", `<a href="/w/Before_1800">Before 1800</a> (<a href="/w/Before_1800/Contents">1</a>)`, `<a href="/w/Rye">Rye</a>`},
		"/w/Britannica/Contents":              {`<a href="/w/Britannica/Oats">Oats</a>`},
		"/s/suggest?q=oat":                    {`["Oats"]`},
		"/w/Before_1800/Wheat?history":        {`<a href="/v/raaaaaaaaaa">`},
	} {
		if w, b := do("GET", path, "", "", "Cookie", "elsewhere=1"); w.StatusCode != 200 {
			t.Error(path, w.StatusCode, w.Header.Get("Location"))
		} else {
			for _, x := range want {
				if !strings.Contains(b, x) {
					t.Errorf("%s lacks %s\n%s", path, x, b)
				}
			}
		}
	}
	for path, want := range map[string]string{"/w/Oats": "/w/Britannica/Oats", "/w/Wheat": "/Wheat", "/w/Wheat?rev=raaaaaaaaaa": "/v/raaaaaaaaaa", "/v/raaaaaaaaaa": "/w/Britannica/Wheat?rev=raaaaaaaaaa", "/s/search?q=wheat": "/w/wheat"} {
		if w, _ := do("GET", path, "", ""); w.Header.Get("Location") != want {
			t.Error(path, w.StatusCode, w.Header.Get("Location"))
		}
	}
	for _, x := range []struct {
		title, who string
		code       int
	}{{"Britannica/Wheat", bob, 204}, {"Britannica/New", bob, 403}, {"Before_1800/Wheat", bob, 204}} {
		w, _ := do("GET", "/w/"+x.title+"?raw", "", "")
		rev := strings.Trim(w.Header.Get("ETag"), `"`)
		if w, b := do("PUT", "/w/"+x.title, x.who, "# Changed\n", "If-Match", rev); w.StatusCode != x.code {
			t.Error(x.title, w.StatusCode, b)
		}
	}

	// that was a correction, which keeps its date; curators can be named
	p, _ = s.load("Britannica/Wheat")
	if l, _ := s.versions(p); len(l) != 3 || l[0].Asof != "1784-09-18T00:00:01" || l[0].Source != "EB2" || l[0].Author != "bob" || !l[0].Current {
		t.Errorf("%+v", l)
	}
	do("PUT", "/w/Britannica", ann, "---\nkind: published\ncurators: [ann, Cy]\n---\nTexts as published.\n", "If-Match", strings.Trim(etag(do, "Britannica"), `"`))
	for path, codes := range map[string][2]int{"/w/Britannica/Wheat?edit": {200, 403}, "/s/correct/raaaaaaaaaa": {200, 403}} {
		for i, who := range []string{ann, bob} {
			if w, b := do("GET", path, who, ""); w.StatusCode != codes[i] {
				t.Error(path, i, w.StatusCode, b)
			} else if i == 0 && !strings.Contains(b, "keeps its date and source") {
				t.Error(path, "does not say that the date stays")
			}
		}
	}
	if w, _ := do("PUT", "/w/Britannica/Wheat", bob, "# Again\n", "If-Match", strings.Trim(etag(do, "Britannica/Wheat"), `"`)); w.StatusCode != 403 {
		t.Error("not a curator", w.StatusCode)
	}
}

func etag(do func(method, path, token, body string, h ...string) (*http.Response, string), title string) string {
	w, _ := do("GET", "/w/"+title+"?raw", "", "")
	return w.Header.Get("ETag")
}

// A charter that changes while the wiki runs counts from the next view on.
func TestCharterChanges(t *testing.T) {
	s, _ := setup(t)
	account(t, s, "adm", true)
	s.save("Atlas", "---\nkind: published\n---\nOld maps.", "adm", "", 0)
	for _, x := range []struct {
		text, rules string
		source      bool
	}{{"", "Old maps.", true}, {"---\nkind: view\n---\nNew rules.", "New rules.", false}} {
		if x.text != "" {
			p, _ := s.load("Atlas")
			s.save("Atlas", x.text, "adm", "", p.Rev)
		}
		for range 2 { // the second time from what was kept
			if l, err := s.subwikis(); err != nil || len(l) != 1 || l[0].Rules != x.rules || l[0].Source != x.source {
				t.Error(l, err)
			}
		}
	}
}

// imported writes a page as the command import does, which old wikis with other rules came from.
func imported(t *testing.T, s *Server, title, text string) {
	t.Helper()
	b := s.bulk()
	if err := b.add(title, text); err != nil {
		t.Fatal(err)
	}
	if err := b.done(); err != nil {
		t.Fatal(err)
	}
}

// Any page can have others under it. Its article is where they start, and everyone can write it.
func TestPagesUnderPages(t *testing.T) {
	s, do := setup(t)
	ann, bob := account(t, s, "ann", true), account(t, s, "bob", false)
	put := func(who, title, text string) int {
		w, _ := do("PUT", "/w/"+strings.ReplaceAll(title, " ", "_"), who, text, "If-Match", strings.Trim(etag(do, strings.ReplaceAll(title, " ", "_")), `"`))
		return w.StatusCode
	}
	see := func(path string, want ...string) string {
		t.Helper()
		w, b := do("GET", path, bob, "")
		b = b[max(0, strings.Index(b, "<main")):]
		for _, x := range want {
			if !strings.Contains(b, x) {
				t.Errorf("%s (%d %s) lacks %s in\n%s", path, w.StatusCode, w.Header.Get("Location"), x, b)
			}
		}
		return b
	}
	put(bob, "Théâtre", "# Théâtre\n\nA play, see [[Stage]].\n")
	if b := see("/w/Théâtre"); strings.Contains(b, "contents") {
		t.Error("a list of no pages")
	}
	if l, _ := s.subwikis(); len(l) != 0 {
		t.Error("a page without others under it", l)
	}
	put(bob, "Théâtre/Stage", "# Stage\n\nBoards, see [[Curtain]] and [[Rope]].\n")
	put(bob, "Théâtre/Stage/Curtain", "# Curtain\n\nRed, see [[Rope]] and [[Stage]].\n")
	put(bob, "Théâtre/Stage/Rope", "# Rope\n\nOf the [[curtain]].\n")
	put(bob, "Théâtre/Rope", "# Rope\n\nAnother.\n")
	see("/w/Théâtre", `href="/w/Th%C3%A9%C3%A2tre/Stage">Stage</a>`, "4 pages", "all of them", "Standard layout", `/d/template/Overview?edit`)
	see("/w/Théâtre/Stage", "2 pages", `href="/w/Th%C3%A9%C3%A2tre/Stage/Curtain">Curtain</a>`, `href="/w/Th%C3%A9%C3%A2tre/Stage/Rope">Rope</a>`)
	see("/w/Théâtre/Stage/Curtain", `href="/w/Th%C3%A9%C3%A2tre/Stage/Rope">Rope</a>`, `href="/w/Th%C3%A9%C3%A2tre/Stage">Stage</a>`, `› <a href="/w/Th%C3%A9%C3%A2tre/Stage">Stage</a>`)
	see("/w/Théâtre/Rope", "Another")
	see("/Curtain", "Red, see")
	see("/w/Théâtre/Contents", "<h1", "4 pages", ">Stage/Curtain</a>", "Standard layout")
	if b := see("/w/Théâtre/Contents?from=stage"); strings.Contains(b, ">Rope</a>") || !strings.Contains(b, ">Stage</a>") {
		t.Error("the list does not begin where it was asked to", b)
	}
	see("/w/Théâtre/Contents?edit", "&gt; [!contents]")
	see("/w/Théâtre?edit&layout", "A play", "&gt; [!contents]")

	// Its page of contents is a page like others, and so are the standard texts.
	if c := put(bob, "Théâtre/Contents", "# What is here\n\n> [!contents]\n> show: 1\n> columns: 2\n\nMore to come. [[Contents]]\n"); c != 204 && c != 201 {
		t.Error("the page of contents can't be written", c)
	}
	see("/w/Théâtre/Contents", "What is here", "More to come", `columns:2`, `?from=stage">More</a>`, "4 pages")
	see("/w/Théâtre/Contents?from=stage%2Fr", ">Stage/Rope</a>")
	do("PUT", "/d/template/Overview", bob, "Under this page:\n\n> [!contents]\n> show: 0\n")
	if b := see("/w/Théâtre", "Under this page:", "4 pages"); strings.Contains(b, "<ul>") {
		t.Error("the setting has no effect", b)
	}
	put(bob, "Théâtre", "# Théâtre\n\n> [!contents]\n> of: Stage\n\nA play.\n")
	if b := see("/w/Théâtre", "2 pages", ">Curtain</a>"); strings.Contains(b, "Under this page") {
		t.Error("two lists", b)
	}

	// An admin makes it a published work. All can still write its article.
	if c := put(bob, "Théâtre", "---\nkind: published\n---\nMine.\n"); c != 403 {
		t.Error("an editor closed a work", c)
	}
	put(ann, "Théâtre", "---\nkind: published\ncurators: ann\n---\nOld texts.\n")
	if c := put(bob, "Théâtre", "---\nkind: published\ncurators: ann\n---\nOld texts, and what they are.\n"); c != 204 {
		t.Error("the article is closed", c)
	}
	for _, x := range []string{"---\nkind: published\ncurators: bob\n---\nOld texts.\n", "Mine.\n"} {
		if c := put(bob, "Théâtre", x); c != 403 {
			t.Error("an editor changed the settings of a work", c)
		}
	}
	if c := put(bob, "Théâtre/New", "# New\n"); c != 403 {
		t.Error("a new text in a published work", c)
	}
	if c := put(bob, "Théâtre/Contents", "# Contents\n\nAll.\n"); c != 204 {
		t.Error("the contents of a published work are closed", c)
	}
	if p, _ := s.load("Théâtre/Contents"); p == nil || !strings.Contains(p.Text, "All.") {
		t.Error("not saved")
	}
	var topic int
	s.r.QueryRow(`select count(*) from topics t join names n on n.id=t.name where n.name like '%contents'`).Scan(&topic)
	if topic != 0 {
		t.Error("contents are a topic")
	}
}
