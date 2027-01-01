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
	if err := s.clean("bad", &User{Name: "mod", Admin: true}, &c); err != nil {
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
	if s.clean("ann", &User{Name: "mod", Admin: true}, &c) != nil || s.clean("nobody", &User{Name: "mod", Admin: true}, &c) == nil {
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
	st.w.Exec(`insert into joined values('mod',?,''),('bad',?,'')`, now, now)
	st.w.Exec(`insert into moderators values('mod')`)
	keys := map[string]string{"": ""}
	for _, n := range []string{"boss", "mod", "bad", "ann"} {
		keys[n], _ = s.newSession(n, time.Hour)
	}
	ask := func(who, method, form string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/s/patrol", strings.NewReader(form))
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
	// A moderator takes the edits out, and only an admin blocks.
	if b := ask("mod", "POST", "do=clean&name=bad&page=1").Body.String(); !strings.Contains(b, "Cleaned up after bad. Edits taken out: 6.") || strings.Contains(b, `value="bad"`) {
		t.Error(b)
	}
	if b, _ := accountState(st.r, "bad"); b {
		t.Error("a moderator blocked")
	}
	// The history doesn't call an account blocked that isn't.
	st.w.Exec(`insert into users values('odd','x',0)`)
	m, _, _ := st.save("Mixed", "good\n", "ann", "", 0)
	st.save("Mixed", "good\nbad\n", "odd", "", m.Rev)
	ask("mod", "POST", "do=clean&name=odd&page=1")
	var who, comment string
	st.r.QueryRow(`select r.author,r.comment from revisions r join pages p on p.id=r.page where p.title='Mixed' order by r.id desc limit 1`).Scan(&who, &comment)
	if who != "mod" || comment != "Took out edits during a clean-up" {
		t.Errorf("%q: %q", who, comment)
	}
	account := func(who, do string) int {
		r := httptest.NewRequest("POST", "/s/accounts", strings.NewReader("name="+do))
		r.Header.Set("Authorization", "Bearer "+keys[who])
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	for _, x := range []struct {
		who, do string
		code    int
	}{{"ann", "bad&do=trust", 403}, {"mod", "bad&do=block", 403}, {"mod", "bad&do=trust", 303}, {"boss", "bad&do=block", 303}, {"mod", "bad&do=trust", 403}, {"mod", "bad&do=unblock", 403}} {
		if c := account(x.who, x.do); c != x.code {
			t.Error(x, c)
		}
	}
	if b := ask("boss", "POST", "do=clean&name=ann&page=1").Body.String(); !strings.Contains(b, "Blocked ann.") {
		t.Error(b)
	}
	// Moderators delete and restore; blocking one ends the role.
	st.save("Page", "text\n", "boss", "", 0)
	admin := func(who, form string) int {
		r := httptest.NewRequest("POST", "/s/deleted", strings.NewReader(form))
		r.Header.Set("Authorization", "Bearer "+keys[who])
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if a, b, c := admin("mod", "title=Page&do=delete"), admin("mod", "title=Page&do=restore"), account("boss", "mod&do=block"); a != 303 || b != 303 || c != 303 {
		t.Error("moderator", a, b, c)
	}
	if c := admin("mod", "title=Page&do=delete"); c != 403 {
		t.Error("still a moderator after the block", c)
	}
}

// What was hidden stays out when the edits of a second account on the same page are taken out.
func TestCleanAfterHidden(t *testing.T) {
	st, err := open(t.TempDir()+"/w.db", 8)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.r.Close(); st.w.Close() })
	s := &Server{Store: st}
	st.w.Exec(`insert into users values('mod','x',0),('bad','x',0),('bad2','x',0),('ann','x',0)`)
	for _, e := range [][3]string{
		{"A", "one\n", "ann"}, {"A", "one\nsecret\n", "bad"}, {"A", "one\nspam\n", "bad2"},
		{"B", "secret\n", "bad"}, {"B", "spam\n", "bad2"}, // nobody else wrote here
		{"C", "one\n\ntwo\n", "ann"}, {"C", "one\n\ntwo\nsecret\n", "bad"}, {"C", "one\n\ntwo\nspam\n", "bad2"}, {"C", "ONE\n\ntwo\nspam\n", "ann"},
	} {
		base := int64(0)
		if p, e := st.find(e[0]); e == nil {
			base = p.Rev
		}
		if _, _, err := st.save(e[0], e[1], e[2], "", base); err != nil {
			t.Fatal(e, err)
		}
	}
	for _, who := range []string{"bad", "bad2"} {
		// Page B is left to a person, who hides the first version by hand.
		if _, err := st.w.Exec(`update revisions set hidden=1 where author='bad'`); err != nil {
			t.Fatal(err)
		}
		var c cleaned
		if err := s.clean(who, &User{Name: "mod", Admin: true}, &c); err != nil {
			t.Fatal(err)
		}
	}
	for title, want := range map[string]string{"A": "one\n", "C": "ONE\n\ntwo\n"} {
		if p, err := st.load(title); err != nil || p.Text != want {
			t.Errorf("%s is %q, want %q", title, p.Text, want)
		}
	}
	if p, err := st.load("B"); err != nil || !p.Deleted {
		t.Errorf("B is %q and not deleted", p.Text)
	}
}
