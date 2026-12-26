//go:build !no_patrol && !no_join

package main

import "testing"

func TestClean(t *testing.T) {
	st, err := open(t.TempDir()+"/w.db", 8)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: st}
	st.w.Exec(`insert into users values('mod','x',0),('bad','x',0),('ann','x',0)`)
	say := func(title, text, who string) {
		p, e := st.load(title)
		base := int64(0)
		if e == nil {
			base = p.Rev
		}
		if _, _, err := st.save(title, text, who, "", base); err != nil {
			t.Fatal(title, err)
		}
	}
	say("A", "one\n\ntwo\n\nthree\n", "ann")
	say("A", "one\n\nrubbish\n\nthree\n", "bad")
	say("A", "one\n\nrubbish\n\nthree\n\nfour\n", "ann") // stays
	say("A", "junk\n", "bad")
	say("B", "rubbish\n", "bad") // a page of its own
	say("C", "one\n", "ann")
	say("C", "rubbish\n", "bad")
	say("C", "one\n", "ann") // somebody was quicker
	say("D", "rubbish\n", "bad")
	say("D", "rubbish\n\nmore\n", "ann") // needs a person
	var c cleaned
	if err := s.clean("bad", &User{Name: "mod"}, &c); err != nil {
		t.Fatal(err)
	}
	if p, _ := st.load("A"); p.Text != "one\n\ntwo\n\nthree\n\nfour\n" {
		t.Errorf("A is %q", p.Text)
	}
	if p, _ := st.load("C"); p.Text != "one\n" {
		t.Errorf("C is %q", p.Text)
	}
	if p, _ := st.find("B"); !p.Deleted {
		t.Error("B is still there")
	}
	if c.Undone != 4 || c.Restored != 1 || c.Deleted != 1 || len(c.Left) != 1 {
		t.Errorf("%+v", c)
	}
	if b, _ := accountState(st.r, "bad"); !b {
		t.Error("not blocked")
	}
	if s.clean("ann", &User{Name: "mod"}, &c) != nil || s.clean("nobody", nil, &c) == nil {
		t.Error("who can be cleaned")
	}
}
