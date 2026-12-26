//go:build !no_who

package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestWho(t *testing.T) {
	s, do := setup(t)
	var rev int64
	save := func(who, text string) {
		t.Helper()
		p, _, err := s.save("Plough", text, who, "", rev)
		if err != nil {
			t.Fatal(err)
		}
		rev = p.Rev
	}
	// by gives the text as name(words) in order.
	by := func() string {
		t.Helper()
		c, err := stored(s.r, rev)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, x := range c.spans(0) {
			out = append(out, fmt.Sprintf("%s(%s)", first(signed(s.Store, x.rev)), strings.Join(strings.Fields(c.text[x.from:x.to]), " ")))
		}
		return strings.Join(out, " ")
	}
	want := func(w string) {
		t.Helper()
		if g := by(); g != w {
			t.Errorf("got  %s\nwant %s", g, w)
		}
	}
	const one, two = "A plough turns the soil before the seed is sown.", "It is drawn by oxen or by horses in most places."
	save("ann", one+"\n")
	save("bob", one+"\n\n"+two+"\n")
	want("ann(" + one + ") bob(" + two + ")")
	save("cat", strings.Replace(one, "soil", "heavy soil", 1)+"\n\n"+two+"\n")
	want("ann(A plough turns the) cat(heavy) ann(soil before the seed is sown.) bob(" + two + ")")
	// Moving a paragraph, blanking the page and bringing it back change nobody's credit.
	save("dan", two+"\n\n"+one+"\n")
	want("bob(" + two + ") ann(" + one + ")")
	save("eve", "Nothing.\n")
	save("ann", two+"\n\n"+one+" New.\n")
	last := rev
	want("bob(" + two + ") ann(" + one + ") ann(New.)")
	c, _ := stored(s.r, rev)
	if c.by[len(c.by)-1] != last || c.by[len(c.by)-2] == last {
		t.Error("only the new word belongs to the last change", c.by)
	}
	// The same comes out when it is worked out later from the history.
	s.w.Exec(`delete from words`)
	again, err := credits(s.r, pageID(t, s), rev, nil)
	if err != nil || fmt.Sprint(again.by) != fmt.Sprint(c.by) {
		t.Error(again.by, c.by, err)
	}
	r, page := do("GET", "/w/Plough?who", "", "")
	if r.StatusCode != 200 || !strings.Contains(page, `title="ann, `) || !strings.Contains(page, `title="bob, `) {
		t.Error(page)
	}
	// Links in tables, code and references keep their places.
	src := "---\ntags: x\n---\nSee [[Horse|a horse]] & `co de`.[^a]\n\n| A |\n| --- |\n| x [[Horse|big horse]] y |\n\nEnd *here* now.\n\n[^a]: Source one.\n"
	p, _, _ := s.save("Two", src, "ann", "", 0)
	if _, _, err := s.save("Two", strings.NewReplacer("big", "very big", "now", "just now").Replace(src), "bob", "", p.Rev); err != nil {
		t.Fatal(err)
	}
	_, page = do("GET", "/w/Two?who", "", "")
	for _, w := range []string{`>very</span>`, `>just</span>`, `>here</span>`, `&amp;`} {
		if !strings.Contains(page, w) {
			t.Errorf("missing %s in %s", w, page)
		}
	}
}

func pageID(t *testing.T, s *Server) (id int64) {
	p, err := s.find("Plough")
	if err != nil {
		t.Fatal(err)
	}
	return p.ID
}

func TestWhoLarge(t *testing.T) {
	s, _ := setup(t)
	var b strings.Builder
	for i := 0; b.Len() < mostText-1000; i++ {
		fmt.Fprintf(&b, "Paragraph %d says that field number %d was ploughed on day %d by hand.\n\n", i, i*7%1000, i%365)
	}
	text := b.String()
	p, _, err := s.save("Big", text, "ann", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		text = "Start " + text + "One more end.\n"
		at := time.Now()
		if p, _, err = s.save("Big", text, "bob", "", p.Rev); err != nil {
			t.Fatal(err)
		}
		t.Log("save of 2 MB", time.Since(at))
	}
	c, err := stored(s.r, p.Rev)
	if err != nil || c.by[3] == c.by[2] {
		t.Error("the old words lost their writer", c.by[:5], err)
	}
}

func first(a, _ string) string { return a }
