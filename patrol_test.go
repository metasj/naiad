//go:build !no_patrol && !no_join

package main

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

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

func TestPatrolPage(t *testing.T) {
	st, err := open(t.TempDir()+"/w.db", 8)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: st, name: "Test"}
	h := s.handler()
	now := time.Now().Unix()
	for _, n := range []string{"boss", "mod", "bad", "ann"} {
		st.w.Exec(`insert into users values(?,'x',?)`, n, n == "boss")
	}
	st.w.Exec(`insert into joined values('mod',?,'moderator'),('bad',?,'')`, now, now)
	keys := map[string]string{"": ""}
	for _, n := range []string{"boss", "mod", "bad", "ann"} {
		keys[n], _ = s.newSession(n, time.Hour)
	}
	ask := func(who, method, form string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/patrol", strings.NewReader(form))
		if who != "" {
			r.Header.Set("Authorization", "Bearer "+keys[who])
		}
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	st.save("A", "good\n", "ann", "", 0)
	st.save("B", "<script>rubbish</script>\n", "bad", "", 0)
	for _, who := range []string{"", "ann", "bad"} {
		if ask(who, "GET", "").Code != 403 || ask(who, "POST", "do=clean&name=ann&page=1").Code != 403 {
			t.Errorf("%q may use patrol", who)
		}
	}
	for _, who := range []string{"mod", "boss"} {
		b := ask(who, "GET", "").Body.String()
		if i, j := strings.Index(b, `value="bad"`), strings.Index(b, `value="ann"`); i < 0 || j < i || strings.Contains(b, "<script>rub") {
			t.Errorf("%s sees %s", who, b)
		}
	}
	for i := range 5 { // as many new pages as a new account may make; an old edit is not shown among those of the last day
		p, _, _ := st.save("Bad "+string(rune('a'+i)), "x\n", "bad", "", 0)
		if i == 0 {
			st.w.Exec(`update revisions set time=? where id=?`, now-7*24*3600, p.Rev)
		}
	}
	seen := func(limit int, since int64) (out string) {
		a := watched{Name: "bad"}
		if err := s.latest(&a, 0, since, limit); err != nil {
			t.Fatal(err)
		}
		for _, e := range a.Latest {
			out += e.Title + ";"
		}
		return out
	}
	if l := seen(3, now-3600); l != "B;Bad b;Bad c;" {
		t.Error("shown for the last day:", l)
	}
	if l := seen(6, 0); strings.Count(l, ";") != 6 {
		t.Error("not six edits:", l)
	}
	if b := ask("mod", "POST", "do=slow&minutes=5&share=6&page=1").Body.String(); !strings.Contains(b, "slowed down for 5 more min") {
		t.Error(b)
	}
	if b := ask("mod", "POST", "do=slow&minutes=0&page=1").Body.String(); strings.Contains(b, "more min") {
		t.Error("still slow")
	}
	if b := ask("mod", "POST", "do=clean&name=bad&page=1").Body.String(); !strings.Contains(b, "Blocked bad. Edits taken out: 6.") || strings.Contains(b, `value="bad"`) {
		t.Error(b)
	}
}
