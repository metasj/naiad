package main

import (
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const sectioned = "---\ntags: a\n---\nlead\n\n> [!infobox]\n> a\n\n## One\nfirst\n\n```\n## code\n```\n\n### Inner\nx\n\nSetext\n---\n\n## Two\nsecond\n\n## One\nthird\n"

// The link at each heading leads to exactly that section, and putting it back unchanged gives the same page.
func TestSections(t *testing.T) {
	s, _ := setup(t)
	h, err := s.layOut(sectioned)
	if err != nil {
		t.Fatal(err)
	}
	links := regexp.MustCompile(`href="\?edit=(\d+)#([^"]*)"`).FindAllStringSubmatch(string(h), -1)
	want := []string{"One|## One\nfirst\n\n```\n## code\n```\n\n### Inner\nx\n\nSetext\n---\n\n", "Inner|### Inner\nx\n\nSetext\n---\n\n", "Two|## Two\nsecond\n\n", "One_2|## One\nthird\n"}
	if len(links) != len(want) {
		t.Fatalf("links: %q", links)
	}
	for i, l := range links {
		n, _ := strconv.Atoi(l[1])
		from, to := section(sectioned, n)
		if got := l[2] + "|" + sectioned[from:to]; got != want[i] {
			t.Errorf("got %q, want %q", got, want[i])
		}
	}
}

func TestSaveSection(t *testing.T) {
	s, _ := setup(t)
	s.w.Exec(`insert into users values('ann','x',0)`)
	tok, _ := s.newSession("ann", 1e12)
	first, _, err := s.save("Long", sectioned, "ann", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	post := func(title string, base int64, at, text string) int {
		r := httptest.NewRequest("POST", pageURL(title), strings.NewReader(url.Values{"text": {text}, "base": {strconv.FormatInt(base, 10)}, "at": {at}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("X-Editor", "1")
		r.Header.Set("Authorization", "Bearer "+tok)
		w := httptest.NewRecorder()
		s.handler().ServeHTTP(w, r)
		return w.Code
	}
	is := func(want string) {
		t.Helper()
		if p, _ := s.load("Long"); strings.TrimSpace(p.Text) != strings.TrimSpace(want) {
			t.Errorf("got %q\nwant %q", p.Text, want)
		}
	}
	at := strconv.Itoa(1 + strings.Count(sectioned[len("---\ntags: a\n---\n"):strings.Index(sectioned, "## Two")], "\n"))
	// The same section sent twice from the same version, as when the answer to the first got lost.
	changed := strings.Replace(sectioned, "## Two\nsecond", "## Two\nsecond, better", 1)
	for range 2 {
		if c := post("Long", first.Rev, at, "## Two\nsecond, better"); c != 204 {
			t.Fatal(c)
		}
		is(changed)
	}
	// Someone else changes the top and adds a section meanwhile: both edits stay, and nothing is doubled.
	p, _ := s.load("Long")
	if _, _, err := s.save("Long", strings.Replace(changed, "lead\n", "lead\n\n## New\nnew\n", 1), "bob", "", p.Rev); err != nil {
		t.Fatal(err)
	}
	if c := post("Long", p.Rev, at, "## Two, renamed\nsecond, better"); c != 204 {
		t.Fatal(c)
	}
	now := strings.Replace(strings.Replace(changed, "lead\n", "lead\n\n## New\nnew\n", 1), "## Two\n", "## Two, renamed\n", 1)
	is(now)
	// Both change the same line: refused.
	if c := post("Long", first.Rev, at, "## Two\nsecond, other"); c != 409 {
		t.Errorf("conflict gives %d", c)
	}
	// An emptied section goes, a version of another page is not taken.
	p, _ = s.load("Long")
	from := strings.Count(now[len("---\ntags: a\n---\n"):strings.Index(now, "## Two")], "\n") + 1
	other, _, _ := s.save("Other", "## Secret\ntext\n\n## B\nb\n", "bob", "", 0)
	if c := post("Long", other.Rev, "4", "x"); c != 409 {
		t.Errorf("a version of another page gives %d", c)
	}
	if c := post("Long", p.Rev, strconv.Itoa(from), " "); c != 204 {
		t.Error(c)
	}
	is(strings.Replace(now, "## Two, renamed\nsecond, better\n\n", "", 1))
}
