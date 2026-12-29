//go:build !no_batch && !no_notes

package main

import (
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDrafts(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)
	do("PUT", "/w/Plough", ann, farm)
	s.w.Exec(`insert into drafter values(?)`, hash("tok"))
	leave := func(text string) string {
		w, _ := do("POST", "/s/note", ann, url.Values{"title": {"Plough"}, "kind": {"suggestion"}, "text": {text}}.Encode(), "Content-Type", "application/x-www-form-urlencoded")
		return w.Header.Get("X-Note")
	}
	if w, _ := do("GET", "/s/drafts", ann, ""); w.StatusCode != 401 {
		t.Fatal("an ordinary token must not do", w.StatusCode)
	}
	if w, _ := do("PUT", "/w/Plough", "tok", "x"); w.StatusCode == 200 || w.StatusCode == 303 {
		t.Fatal("the drafting token must not write", w.StatusCode)
	}
	if _, b := do("GET", "/s/drafts", "tok", ""); b != "" {
		t.Fatal("nothing open", b)
	}
	answers := map[string][2]string{ // suggestion: model's answer, what the note then says
		"The horse should be called a mare": {"\n<<<\n[[Horse]]\n===\n[[Horse|mare]]\n>>>\nwhy: As asked.", ""},
		"The horse is not on the page":      {"\n<<<\nzzz\n===\ny\n>>>", "does not match"},
		"A horse needs a link":              {"\n<<<\n[[Horse]]\n===\n[[Horse]] https://spam.example\n>>>", "outside address"},
		"The horse link is odd":             {"\n<<<\n[[Horse]]\n===\n[[Horse\n>>>", "breaks a link"},
		"The horse has no friends":          {"\n<<<\n[[Horse]]\n===\n[[Horse]] and [[Unicorn]]\n>>>", "does not exist"},
		"The horse is unclear to me":        {"\nno: not clear", "no draft: not clear"},
		"The horse stays the same":          {"\n<<<\n[[Horse]]\n===\n[[Horse]]\n>>>", "changes nothing"},
		"The horse gets no usable answer":   {"\nSure!", "expected form"},
		"The horse is described badly":      {"\n<<<\n[[Horse]]\n===\n" + strings.Repeat("a ", 3000) + "\n>>>", "too much text"},
		"fix":                               {"", "too short"},
	}
	ids, back := map[string]string{}, ""
	for q, a := range answers {
		ids[q] = leave(q)
		if a[0] != "" {
			back += "#" + ids[q] + a[0] + "\n"
		}
	}
	_, b := do("GET", "/s/drafts", "tok", "")
	if !strings.HasPrefix(b, "Each item") || strings.Count(b, "ASK: ") != 9 || strings.Count(b, "PAGE Plough:\n") != 1 || strings.Count(b, "PAGE Plough: shown above") != 8 || strings.Contains(b, "tags: farm") {
		t.Fatal(b)
	}
	skipped := leave("The horse waits for the next batch")
	_, b = do("POST", "/s/drafts", "tok", back)
	if !strings.HasPrefix(b, "1 drafts ready for an editor, 9 left for an editor to write, 1 without an answer") || !strings.Contains(b, "horse waits for the next batch") || strings.Contains(b, "https://spam") {
		t.Error(b)
	}
	for q, a := range answers {
		n, _ := s.note(atoi(ids[q]))
		if a[1] == "" && (len(n.Edits) != 1 || n.EditsBy != drafter) || a[1] != "" && (len(n.Edits) != 0 || !strings.Contains(n.Answer, a[1])) || n.State != "open" {
			t.Errorf("%s: %+v", q, n)
		}
	}
	if _, b := do("GET", "/s/drafts", "tok", ""); strings.Count(b, "ASK: ") != 1 || !strings.Contains(b, "#"+skipped+"\n") {
		t.Error("only the unanswered one comes again", b)
	}
	if p, _ := s.load("Plough"); p.Text != farm {
		t.Error("a draft changed the page itself")
	}
}

func TestPlace(t *testing.T) {
	src := "He had a ticket or note at the bag, than a mile."
	d := draft{Note: &Note{Text: "x"}, src: src, from: 0, to: len(src)}
	for _, c := range [][3]string{{"or note", "", "ticket at the"}, {"a mile", "about a mile", "than about a mile"}, {"at", "by", "note by the"}} {
		e, why := d.check([]Edit{{c[0], c[1]}})
		if now, _ := apply(src, e); why != "" || !strings.Contains(now, c[2]) {
			t.Errorf("%v: %q %s", c, now, why)
		}
	}
	if _, why := d.check([]Edit{{"a", "the"}}); why == "" {
		t.Error("two places")
	}
}

func TestWindow(t *testing.T) {
	long := strings.Repeat("Filler words stand here for lengthé.\n", 1000)
	src := "---\ntags: x\n---\n" + long + "The abbey was built in 1204 by [[monks]].\n" + long
	for _, n := range []*Note{{Text: "Why say the abbey was built in 1210?"}, {Text: "wrong", Quote: "built in 1204"}, {Text: "“1204” should be “1210”"}} {
		a, z := window(src, place(src, n), 5000)
		if !strings.Contains(src[a:z], "built in 1204") || z-a > 5000 || z-a < 4500 || !utf8.ValidString(src[a:z]) || src[a-1] != '\n' {
			t.Errorf("%+v: %d %d", n, a, z)
		}
	}
	if a, z := window(src, place(src, &Note{Text: "zebra crossing"}), 5000); a != 16 || z > 5016 {
		t.Error("no place, so the beginning", a, z)
	}
	if one := strings.Repeat("é", 9000); true {
		if a, z := window(one, 9001, 5000); !utf8.ValidString(one[a:z]) || z-a < 4900 {
			t.Error("one long line", a, z)
		}
	}
	if l := near("[[far]] "+long+"[[close]] here", &Note{Text: "see [[asked]]"}, 40000); strings.Join(l, " ") != "asked close far" {
		t.Error(l)
	}
}

func TestDraftLines(t *testing.T) {
	src := "## Questions\n\n- What do they mean, and are they stable?\n\nEnd."
	a := readAnswers("Here you are\n#7\n<<<\nmean, and are they stable?\n===\nmean?\n- Are they stable?\n>>>\n<<<\nEnd.\n===\n>>>\nwhy: Two questions.\n#8 no: which one?")
	e, why := draft{Note: &Note{Text: "x"}, src: src, to: len(src)}.check(a[7].e)
	if now, _ := apply(src, e); why != "" || now != "## Questions\n\n- What do they mean?\n- Are they stable?\n\n" || a[7].why != "Two questions." || a[8].no != "which one?" {
		t.Errorf("%q %s %+v", now, why, a[7])
	}
}

func TestTalk(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)
	do("PUT", "/w/Plough", ann, farm)
	for _, q := range []string{`(1,1,'Fix that comment''s word',0,'open',0)`, `(2,0,'Old and settled',0,'done',0)`, `(3,0,'Which field?',0,'open',0)`, `(4,0,'I mean the box',1,'open',0)`, `(5,0,'Rude',0,'open',1)`} {
		if _, err := s.w.Exec(`insert into notes(page,time,author,id,suggestion,text,parent,state,hidden) select p.id,1,'ann',v.* from pages p, (values` + q + `) v limit 1`); err != nil {
			t.Fatal(err)
		}
	}
	l, err := s.toDraft()
	if err != nil || len(l) != 1 || l[0].talk != "- [reply to this suggestion] I mean the box\n- Which field?\n" {
		t.Errorf("%v %+v", err, l)
	}
}
