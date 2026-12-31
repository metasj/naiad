//go:build !no_drafts

package main

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
)

func TestMerge3(t *testing.T) {
	const old = "# A\n\nOne is here. Two is here. Three is here.\n\nLast line.\n"
	for _, c := range [][4]string{
		{strings.Replace(old, "Last", "Final", 1), strings.Replace(old, "One", "Uno", 1), "# A\n\nUno is here. Two is here. Three is here.\n\nFinal line.\n"},
		{strings.Replace(old, "Three is", "Tres are", 1), strings.Replace(old, "One", "Uno", 1), "# A\n\nUno is here. Two is here. Tres are here.\n\nLast line.\n"},
		{strings.Replace(old, "Two is", "Dos are", 1), strings.Replace(old, "One", "Uno", 1), "# A\n\nUno is here. Dos are here. Three is here.\n\nLast line.\n"},
		{strings.Replace(old, "One", "Uno", 1), strings.Replace(old, "One", "Uno", 1), "# A\n\nUno is here. Two is here. Three is here.\n\nLast line.\n"},
		{strings.Replace(old, "One", "Uno", 1), strings.Replace(old, "One", "Un", 1), ""},
	} {
		got, parts := merge3(old, c[0], c[1])
		if got != c[2] || (parts != nil) != (c[2] == "") {
			t.Errorf("got %q %+v, want %q", got, parts, c[2])
		}
	}
	_, p := merge3(old, strings.Replace(old, "One", "Uno", 1), strings.Replace(strings.Replace(old, "One", "Un", 1), "Last", "End", 1))
	if len(p) != 3 || !p[1].Both || p[1].Now[0][:3] != "Uno" || p[1].Mine[0][:2] != "Un" || strings.Join(p[2].Same, "\n") != "\nEnd line.\n" {
		t.Errorf("%+v", p)
	}
}

func TestMyDrafts(t *testing.T) {
	s, do := setup(t)
	ann, bob := account(t, s, "ann", false), account(t, s, "bob", false)
	text := "# Plough\n\nOne.\n\nMiddle.\n\nEnd.\n"
	p, _, _ := s.save("Plough", text, "zoe", "", 0)
	base := fmt.Sprint(p.Rev)
	if r, _ := do("PUT", "/s/draft/Plough", "", text, "If-Match", base); r.StatusCode != 401 {
		t.Error("no account", r.StatusCode)
	}
	mine := strings.Replace(text, "Middle", "My middle", 1)
	if r, b := do("PUT", "/s/draft/Plough", ann, mine, "If-Match", base); r.StatusCode != 204 {
		t.Fatal(b)
	}
	// Fifty versions later the draft still knows where it began.
	now := p
	for i := range 50 {
		now, _, _ = s.save("Plough", strings.Replace(text, "One", fmt.Sprint("One ", i), 1), "zoe", "", now.Rev)
	}
	_, b := do("GET", "/w/Plough?edit", ann, "")
	if !strings.Contains(b, "My middle") || !strings.Contains(b, `name="base" value="`+base+`"`) || !strings.Contains(b, "changed 50 times") || !strings.Contains(b, "Drafts (1)") {
		t.Error(b)
	}
	if _, b := do("GET", "/w/Plough?edit", bob, ""); strings.Contains(b, "My middle") || strings.Contains(b, "Drafts (") {
		t.Error("bob edits ann's draft")
	}
	// Anyone can read it, but only where it is marked as a draft.
	if r, b := do("GET", "/s/draft/Plough?by=ann", "", ""); r.StatusCode != 200 || !strings.Contains(b, "My middle") || !strings.Contains(b, "Unfinished draft") || r.Header.Get("X-Robots-Tag") != "noindex" {
		t.Error(b)
	}
	if _, b := do("GET", "/w/Plough?history", "", ""); !strings.Contains(b, `/s/draft/Plough?by=ann`) {
		t.Error(b)
	}
	for _, x := range []string{"/s/recent", "/s/search?q=middle", "/w/Plough"} {
		if _, b := do("GET", x, "", ""); strings.Contains(b, "My middle") || strings.Contains(b, "/s/draft/") {
			t.Error("draft shown in", x)
		}
	}
	if _, b := do("GET", "/s/drafts", ann, ""); !strings.Contains(b, "50 changes to the page") {
		t.Error(b)
	}
	if p, merged, err := s.save("Plough", mine, "ann", "", p.Rev); err != nil || !merged || p.Text != "# Plough\n\nOne 49.\n\nMy middle.\n\nEnd.\n" {
		t.Error(p, err)
	}
	_, _, err := s.save("Plough", strings.Replace(text, "One", "Two", 1), "ann", "", p.Rev)
	var c *Conflict
	if !errors.Is(err, ErrConflict) || !errors.As(err, &c) || len(c.Parts) != 3 {
		t.Error(err)
	}
	if r, _ := do("DELETE", "/s/draft/Plough", ann, ""); r.StatusCode != 204 {
		t.Error(r.StatusCode)
	}
	if r, _ := do("GET", "/s/draft/Plough?by=ann", bob, ""); r.StatusCode != 404 {
		t.Error("a discarded draft can be read", r.StatusCode)
	}
	if r, b := do("GET", "/s/draft/Plough?by=ann", account(t, s, "adm", true), ""); r.StatusCode != 200 || !strings.Contains(b, "discarded") {
		t.Error(b)
	}
	if l, _ := s.allMine("ann"); len(l) != 0 {
		t.Error("still there", l)
	}
}

func TestDraftMovesWithPage(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)
	p, _, _ := s.save("Plough", "One.\n", "zoe", "", 0)
	do("PUT", "/s/draft/Plough", ann, "Two.\n", "If-Match", fmt.Sprint(p.Rev))
	tx, err := s.w.Begin()
	if err != nil {
		t.Fatal(err)
	}
	tx.Exec(`update pages set title='Plow' where id=?`, p.ID)
	p.Title = "Plow"
	for _, m := range modules {
		if m.Renamed != nil {
			if err = m.Renamed(tx, p, "Plough"); err != nil {
				t.Fatal(err)
			}
		}
	}
	tx.Commit()
	if m, err := s.mine("ann", "Plow"); err != nil || m.Text != "Two.\n" || m.Title != "Plow" {
		t.Error(m, err)
	}
	if _, err = s.mine("ann", "Plough"); err == nil {
		t.Error("a draft stayed at the old title")
	}
}

// Someone whose version was hidden while they were writing gets both texts to choose from, and nothing of the hidden one.
func TestHiddenBaseOfDraft(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)
	s.save("Plough", "# Plough\n\none\n\ntwo\n\nthree\n", "zoe", "", 0)
	was, _, _ := s.save("Plough", "# Plough\n\none\n\nsecret\n\nthree\n", "zoe", "", 1)
	now, _, _ := s.save("Plough", "# Plough\n\none\n\ntwo\n\nthree\n", "zoe", "", was.Rev)
	if _, err := s.w.Exec(`update revisions set hidden=1 where id=?`, was.Rev); err != nil {
		t.Fatal(err)
	}
	send := func(text string, base int64) (int, string) {
		w, b := do("POST", "/w/Plough", ann, url.Values{"text": {text}, "base": {fmt.Sprint(base)}}.Encode(), "Content-Type", "application/x-www-form-urlencoded", "X-Editor", "1")
		return w.StatusCode, b
	}
	code, b := send("# Plough\n\none\n\nguess\n\nTHREE\n", was.Rev)
	if want := fmt.Sprintf(`{"rev":%d,"parts":[{"same":["# Plough","","one",""]},{"now":["two"],"mine":["guess"],"both":true},{"same":[""]},{"now":["three"],"mine":["THREE"],"both":true},{"same":[""]}]}`, now.Rev); code != 409 || strings.TrimSpace(b) != want {
		t.Errorf("%d %s", code, b)
	}
	// The right guess is answered in the same way.
	if code, b = send("# Plough\n\none\n\nsecret\n\nTHREE\n", was.Rev); code != 409 || strings.Count(b, `"both"`) != 2 {
		t.Errorf("%d %s", code, b)
	}
	// What was chosen is published on the version the answer named.
	if code, b = send("# Plough\n\none\n\ntwo\n\nTHREE\n", now.Rev); code != 204 {
		t.Errorf("%d %s", code, b)
	}
}

// A draft on the server is one of the whole page. Opening a section must not put it into the section's form.
func TestSectionEditWithDraft(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)
	if _, _, err := s.save("P", "Lead\n\n## A\n\na\n\n## B\n\nb\n", "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	if _, b := do("GET", "/w/P?edit&section=1", ann, ""); !strings.Contains(b, `name="section"`) || strings.Contains(b, "Lead\n") {
		t.Fatal("without a draft only the section should open")
	}
	if w, b := do("PUT", "/s/draft/P", ann, "Lead, longer\n\n## A\n\na\n\n## B\n\nb\n", "If-Match", "1"); w.StatusCode >= 300 {
		t.Fatal(w.StatusCode, b)
	}
	if _, b := do("GET", "/w/P?edit&section=1", ann, ""); strings.Contains(b, `name="section"`) || !strings.Contains(b, "Lead, longer") {
		t.Fatal("a draft of the whole page was opened as a section")
	}
}
