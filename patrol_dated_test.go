//go:build !no_patrol && !no_join && !no_history

package main

import (
	"strings"
	"testing"
)

// A correction of a dated text keeps its date, so the text before it is not the version with the number before.
func TestCleanDated(t *testing.T) {
	s, _ := setup(t)
	s.w.Exec(`insert into users values('mod','x',0),('bad','x',0),('ann','x',0)`)
	load := func(title, day, source, text string) {
		t.Helper()
		if _, _, _, err := s.importHistory(strings.NewReader(`{"title":"` + title + `","to":"` + day + `","source":"` + source + `","text":"` + text + `\n"}`)); err != nil {
			t.Fatal(err)
		}
	}
	correct := func(title, who, text string) {
		t.Helper()
		p, _ := s.load(title)
		p, _, err := s.save(title, text, who, "", p.Rev)
		if err != nil {
			t.Fatal(err)
		}
		var was int64
		s.r.QueryRow(`select max(id) from revisions where page=? and asof is not null and id<?`, p.ID, p.Rev).Scan(&was)
		s.r.QueryRow(`select r.id from revisions r where page=? and asof is not null and hidden=0 and id<>? order by `+newest+` limit 1`, p.ID, p.Rev).Scan(&was)
		tx, _ := s.w.Begin()
		defer tx.Rollback()
		if err = keepDate(tx, p.Rev, was); err == nil {
			err = tx.Commit()
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, x := range []string{"A", "B", "C", "D"} { // the older edition is loaded last
		load(x, "1797-01-01", "EB3", "third [["+x+"3]]")
		load(x, "1771-08-31", "EB1", "first")
	}
	correct("A", "bad", "rubbish\n")
	correct("A", "bad", "more rubbish\n")
	correct("B", "bad", "rubbish\n")
	correct("B", "ann", "rubbish and a repair\n")
	was, _ := s.load("C")
	s.save("C", "a modern rubbish page\n", "bad", "", was.Rev) // undated, above the texts
	p, _ := s.load("D")
	p, _, _ = s.save("D", "third [[D3]]\n\nrubbish\n", "bad", "", p.Rev)
	s.save("D", "ann first\n\nthird [[D3]]\n\nrubbish\n", "ann", "", p.Rev)

	var c cleaned
	if err := s.clean("bad", &User{Name: "mod", Admin: true}, &c); err != nil {
		t.Fatal(err)
	}
	for x, want := range map[string]string{"A": "third [[A3]]\n", "B": "rubbish and a repair\n", "C": "third [[C3]]\n", "D": "ann first\n\nthird [[D3]]\n"} {
		if p, err := s.load(x); err != nil || p.Text != want {
			t.Errorf("%s is %q, %v", x, p.Text, err)
		}
	}
	if p, _ := s.load("C"); p.Rev != was.Rev {
		t.Error("C has a new version")
	}
	if h, _, _ := s.search("rubbish", 9, ""); len(h) != 1 { // B
		t.Error("found", h)
	}
	if h, _, _ := s.search("third", 9, ""); len(h) != 3 {
		t.Error("the texts that are back are not found", h)
	}
	if strings.Join(c.Left, " ") != "B" || c.Undone != 4 || c.Restored != 3 {
		t.Errorf("%+v", c)
	}
}
