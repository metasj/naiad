//go:build !no_embed

package main

import (
	"strings"
	"testing"
)

func TestEmbeddedPage(t *testing.T) {
	s, do := setup(t)
	put := func(title, text string) {
		var base int64
		if p, err := s.find(title); err == nil {
			base = p.Rev
		}
		if _, _, err := s.save(title, text, "bob", "", base); err != nil {
			t.Fatal(title, err)
		}
	}
	main := func(path string) string {
		_, b := do("GET", path, "", "")
		return b[strings.Index(b, "<main"):strings.Index(b, "</main>")]
	}
	put("Omn", "---\ntags: [ai]\n---\n# Modern <topics>\n\nAbout [[Whale]] and [[index]].\n\n## Start\n\nOld words.\n\n![[index]]\n\n![[Omn]]\n")
	put("Omn/Whale", "# Whale\n")
	put("Old", "---\ntags: redirect\n---\nSee [[Omn]].\n")
	put("index", "# Home\n\n![[Omn]]\n\n## Start\n\nOwn words, and ![[Omn]] in a line.\n\n![[Nowhere]]\n\n![[talk.webm]]\n")
	b := main("/w/index")
	for _, x := range []string{`<section class="embed"><h2><a href="/w/Omn">Modern &lt;topics&gt;</a></h2>`, "Old words.", `>index</a>`, `<h2 id="Start">Start</h2>`, `class="new">Nowhere</a>`, `class="new">talk.webm</a>`} {
		if !strings.Contains(b, x) {
			t.Errorf("the front page lacks %s\n%s", x, b)
		}
	}
	if hasModule("subwikis") && !strings.Contains(b, `<a href="/w/Omn/Whale">Whale</a>`) {
		t.Error("a link of the shown page leads elsewhere\n", b)
	}
	if strings.Count(b, `class="embed"`) != 1 || strings.Contains(b, "tags:") || strings.Count(b, `id="Start"`) != 1 {
		t.Error("shown too often, or with its details or the same heading twice\n", b)
	}
	put("Noted", "Own.[^1]\n\n![[Omn/Whale]]\n\n[^1]: Of this page.\n")
	put("Omn/Whale", "# Whale\n\nBig.[^1]\n\n[^1]: Of the whale.\n")
	if b = main("/w/Noted"); strings.Count(b, `id="fn:1"`) != 1 || strings.Count(b, `href="#Omn.2FWhale-fn:1"`) != 1 || strings.Count(b, `id="Omn.2FWhale-fn:1"`) != 1 {
		t.Error("the notes of the two pages are mixed up\n", b)
	}
	put("Omn", "New words.\n")
	if b = main("/w/index"); !strings.Contains(b, "New words.") || strings.Contains(b, "Old words.") || !strings.Contains(b, `<a href="/w/Omn">Omn</a></h2>`) {
		t.Error("the shown page is not the current one\n", b)
	}
	put("Other", "![[Old]]\n")
	if b = main("/w/Other"); !strings.Contains(b, "New words.") {
		t.Error("a redirect is not followed\n", b)
	}
	if p, err := s.find("Omn"); err != nil {
		t.Fatal(err)
	} else if _, err = s.w.Exec(`update revisions set hidden=1 where page=?`, p.ID); err != nil {
		t.Fatal(err)
	}
	if b = main("/w/index"); strings.Contains(b, "New words.") {
		t.Error("a hidden text is shown\n", b)
	}
	put("Loud", strings.Repeat("[[a]] ", 30000))
	put("Other", "![[Loud]]\n\n"+strings.Repeat("![[Omn/Whale]]\n\n", 15))
	if b = main("/w/Other"); strings.Count(b, `class="embed"`) != mostEmbeds || len(b) > 10000 {
		t.Error("too much is shown", len(b), strings.Count(b, `class="embed"`))
	}
}
