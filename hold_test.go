//go:build !no_hold && !no_join

package main

import (
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestHold(t *testing.T) {
	s, do := setup(t)
	sends.n = map[string]int{}
	ago := func(d time.Duration) int64 { return time.Now().Add(-d).Unix() }
	joined := func(name string, made time.Duration) string {
		k := account(t, s, name, false)
		s.w.Exec(`insert into joined values(?,?,'')`, name, ago(made))
		return k
	}
	old := account(t, s, "Old", false)
	raw := func(title, who string) (string, string) {
		w, b := do("GET", "/w/"+title+"?raw", who, "")
		if w.StatusCode != 200 {
			return "", ""
		}
		return strings.Trim(w.Header.Get("ETag"), `"`), b
	}
	save := func(title, who, text string) int {
		tag, _ := raw(title, who)
		w, _ := do("PUT", "/w/"+title, who, text, "If-Match", tag)
		return w.StatusCode
	}
	send := func(path, who string, v ...string) int {
		f := url.Values{}
		for i := 0; i+1 < len(v); i += 2 {
			f.Add(v[i], v[i+1])
		}
		w, _ := do("POST", path, who, f.Encode(), "Content-Type", "application/x-www-form-urlencoded")
		return w.StatusCode
	}
	id := func(name, title string) string {
		var n int64
		s.r.QueryRow(`select id from held where name=? and title=? and state<>'added'`, name, title).Scan(&n)
		return fmt.Sprint(n)
	}
	state := func(name, title string) (x string) {
		s.r.QueryRow(`select state from held where name=? and title=? order by id desc`, name, title).Scan(&x)
		return
	}
	long := strings.Repeat("A good sentence about ploughs.\n\n", 20)
	save("Plough", old, long)
	save("Wheat", old, "one\n\ntwo\n\nthree\n")
	save("Rye", old, "one\n")

	// Someone who edits as people do is not held up.
	ann := joined("Ann", time.Minute)
	if save("Rye", ann, "one\n\ntwo\n"); count(s, `select count(*) from revisions where author='Ann'`) != 1 {
		t.Fatal("a clean newcomer's edit is not in the page")
	}
	// Emptying a page is doubtful. It is saved all the same, and only its author sees it.
	bad := joined("Badname", time.Minute)
	if c := save("Plough", bad, "RUBBISH\n"); c != 204 {
		t.Fatal("a doubtful edit is refused", c)
	}
	if c := save("New page", bad, "MORE RUBBISH\n"); c != 204 {
		t.Fatal(c)
	}
	for _, p := range []string{"/w/Plough", "/w/Plough?history", "/s/recent", "/s/search?all&q=rubbish", "/s/suggest?q=New", "/w/New_page", "/s/edits/Badname", "/w/Plough?raw"} {
		for _, who := range []string{"", ann, old} {
			if _, b := do("GET", p, who, ""); strings.Contains(b, "RUBBISH") || strings.Contains(strings.ReplaceAll(b, "/s/edits/Badname", ""), "Badname") {
				t.Error("others see a held edit at", p)
			}
		}
	}
	if _, b := do("GET", "/w/Plough", bad, ""); !strings.Contains(b, "RUBBISH") || !strings.Contains(b, "your own version") {
		t.Error("the author does not see it", b)
	}
	if _, b := do("GET", "/w/New_page?edit", bad, ""); !strings.Contains(b, "MORE RUBBISH") {
		t.Error("the author can't go on with it")
	}
	// Who may judge: nobody new, nobody held, and no one alone but moderators.
	if c := send("/s/review", ann, "do", "yes", "id", id("Badname", "Plough")); c != 403 {
		t.Error("an account whose edit is a minute old judges", c)
	}
	if c := send("/s/review", bad, "do", "yes", "id", id("Badname", "Plough")); c != 403 {
		t.Error("a held account judges", c)
	}
	s.w.Exec(`update revisions set time=time-7200`)
	bo := joined("Bo", 48*time.Hour)
	save("Rye", bo, "one\n\ntwo\n\nfour\n")
	s.w.Exec(`update revisions set time=time-7200`)
	no := func(who, title string) int {
		return send("/s/review", who, "do", "no", "id", id("Badname", title), "why", reasons[4])
	}
	if c := no(ann, "Plough"); c != 303 || state("Badname", "Plough") != "waiting" {
		t.Error("one voice decides", c)
	}
	if c := no(ann, "Plough"); c != 409 {
		t.Error("one account votes twice", c)
	}
	if c := no(bo, "Plough"); c != 303 || state("Badname", "Plough") != "refused" {
		t.Error("two voices don't decide", c, state("Badname", "Plough"))
	}
	if _, b := do("GET", "/w/Plough", bad, ""); strings.Contains(b, "RUBBISH") || !strings.Contains(b, "harms the page") {
		t.Error("the author is not told")
	}
	// The appeal goes to those who came more than a week ago, once.
	if c := send("/s/waiting", bad, "id", id("Badname", "Plough"), "plea", "please"); c != 303 {
		t.Error("appeal", c)
	}
	if c := no(bo, "Plough"); c != 409 {
		t.Error("a newcomer of this week judges an appeal", c)
	}
	cy, di := joined("Cy", 10*24*time.Hour), joined("Di", 10*24*time.Hour)
	save("Oats", cy, "one\n")
	save("Barley", di, "one\n")
	s.w.Exec(`update revisions set time=time-7200`)
	no(cy, "Plough")
	if no(di, "Plough"); state("Badname", "Plough") != "final" {
		t.Error("appeal", state("Badname", "Plough"))
	}
	if c := send("/s/waiting", bad, "id", id("Badname", "Plough")); c != 409 {
		t.Error("a second appeal", c)
	}

	// An edit is joined with what others changed since. Where both changed the same words, its author is asked.
	eve := joined("Eve", time.Minute)
	s.setClass("Eve", uncertain, "test")
	save("Wheat", eve, "one\n\ntwo\n\nthree\n\nby Eve\n")
	save("Oats", eve, "one by Eve\n")
	save("Wheat", old, "one changed\n\ntwo\n\nthree\n")
	save("Oats", old, "one by Old\n")
	mod := joined("Mod", 0)
	s.w.Exec(`insert into moderators values('Mod')`)
	for _, x := range []string{"Wheat", "Oats"} {
		if c := send("/s/review", mod, "do", "yes", "id", id("Eve", x)); c != 303 {
			t.Error(x, c)
		}
	}
	if _, b := raw("Wheat", ""); b != "one changed\n\ntwo\n\nthree\n\nby Eve\n" {
		t.Errorf("%q", b)
	}
	if _, b := raw("Oats", ""); b != "one by Old\n" || state("Eve", "Oats") != "redo" {
		t.Error(b, state("Eve", "Oats"))
	}
	if _, b := do("GET", "/w/Oats?edit&mine", eve, ""); !strings.Contains(b, "one by Eve") {
		t.Error("the author's text is lost")
	}

	// A rush of new accounts: all are held, and they can't let each other in.
	var rush []string
	for i := range 6 {
		k := joined(fmt.Sprint("Rush ", i), 0)
		if c := save("Rush page "+fmt.Sprint(i), k, "x\n"); c != 204 {
			t.Error(c)
		}
		rush = append(rush, k)
	}
	if n := count(s, `select count(*) from held where name like 'Rush%' and state='waiting'`); n < 2 {
		t.Error("held of a rush:", n)
	}
	for _, k := range rush {
		if c := send("/s/review", k, "do", "yes", "id", id("Rush 5", "Rush page 5")); c != 403 {
			t.Error("an account of the rush judges", c)
		}
	}
	if c := send("/s/review", ann, "do", "clean", "name", "Rush 5"); c != 403 {
		t.Error("not a moderator", c)
	}
	if c := send("/s/review", mod, "do", "clean", "name", "Rush 5"); c != 303 || state("Rush 5", "Rush page 5") != "added" {
		t.Error("put all in", c)
	}
	if save("Rush page 5", rush[5], "y\n"); count(s, `select count(*) from revisions where author='Rush 5'`) != 2 {
		t.Error("an account found clean is still held")
	}
	if c := send("/s/review", mod, "do", "refuse", "name", "Rush 4"); c != 303 || state("Rush 4", "Rush page 4") != "refused" {
		t.Error("refuse all", c)
	}
	if c := save("Other", rush[4], "z\n"); c != 204 || state("Rush 4", "Other") != "waiting" {
		t.Error("a refused account meets a wall", c)
	}
	// Ten saves in a minute: only moderators see the rest, and three good ones do not let in the others.
	gus := joined("Gus", 5*time.Hour)
	for i := range 14 {
		save(fmt.Sprint("Gus page ", i), gus, "x\n")
	}
	if n := count(s, `select count(*) from revisions where author='Gus'`); n != fastSaves-1 {
		t.Error("in the pages:", n)
	}
	if class, _ := s.class("Gus"); class != messy {
		t.Error("ten saves in a minute are", class)
	}
	for i := 5; i < 9; i++ {
		send("/s/review", mod, "do", "yes", "id", id("Gus", fmt.Sprint("Gus page ", i)))
	}
	if state("Gus", "Gus page 12") != "waiting" {
		t.Error("edits nobody looked at were added")
	}
	// Votes go with their edit, because its number can be given again.
	var gone int64
	s.r.QueryRow(`select max(id) from held where name='Gus'`).Scan(&gone)
	s.w.Exec(`insert into heldvotes values(?,'Ann',0,1,'',0)`, gone)
	// When space runs out, the edits of messy accounts go first.
	if err := s.shrinkHeld(heldBytes.Load()); err != nil {
		t.Fatal(err)
	}
	if err := s.shrinkHeld(heldBytes.Load() - 1); err != nil || count(s, `select count(*) from held where name='Gus'`) != 0 {
		t.Error("the messy account's edits are still there", err)
	}
	if count(s, `select count(*) from heldvotes where held not in (select id from held)`) != 0 {
		t.Error("votes outlived their edit")
	}
	if state("Rush 3", "Rush page 3") != "waiting" && state("Rush 5", "Rush page 5") != "added" {
		t.Error("others lost theirs")
	}
	// All accounts of a day in one step.
	send("/s/review", mod, "do", "watch")
	fay := joined("Fay", 3*time.Hour)
	if save("Rye", fay, "one\n\ntwo\n\nfour\n\nfive\n"); state("Fay", "Rye") != "waiting" {
		t.Error("not watched")
	}
}

// The version an edit names as its base can be any number, also that of a text only admins may read.
func TestHeldBase(t *testing.T) {
	s, _ := setup(t)
	s.save("Plough", "one\n", "Old", "", 0)
	a, _, _ := s.save("Other", "PRIVATE\n", "Old", "", 0)
	s.w.Exec(`update pages set deleted=1 where id=?`, a.ID)
	p, _ := s.find("Plough")
	b, _, _ := s.save("Plough", "one\n\nPRIVATE\n", "Old", "", p.Rev)
	s.save("Plough", "one\n\ntwo\n", "Old", "", b.Rev)
	s.w.Exec(`update revisions set hidden=1 where id=?`, b.Rev)
	for _, base := range []int64{a.Rev, b.Rev} {
		h := heldEdit{Title: "Plough", Base: base, Text: "x\n"}
		if s.differs(&h); strings.Contains(h.Removed, "PRIVATE") {
			t.Error("reviewers see a hidden text", base)
		}
	}
}

func TestHoldGuard(t *testing.T) {
	s, _ := setup(t)
	s.setClass("Eve", uncertain, "test")
	for path, want := range map[string]bool{"/s/note": false, "/s/talk/7": false, "/s/talk/lang": true, "/w/Plough": true} {
		if err := holdGuard(s, httptest.NewRequest("POST", path, nil), &User{Name: "Eve"}); (err == nil) != want {
			t.Error(path, err)
		}
	}
}

// What a held account may send follows from what an address takes, also for addresses that nobody described.
func TestHoldSends(t *testing.T) {
	s, _ := setup(t)
	account(t, s, "Zed", false)
	u := &User{Name: "Zed"}
	if err := s.setClass("Zed", messy, ""); err != nil {
		t.Fatal(err)
	}
	for path, free := range map[string]bool{"/w/Rye": true, "/t/grain": true, "/s/preview": true, "/s/logout": true, "/s/waiting": true,
		"/s/an/address/nobody/described": false, "/s/listed/take": false, "/s/note": false, "/s/note/7": false, "/s/upload": false, "/s/undo": false, "/s/rename": false} {
		if err := holdGuard(s, httptest.NewRequest("POST", path, nil), u); (err == nil) != free {
			t.Errorf("%s: %v", path, err)
		}
	}
}
