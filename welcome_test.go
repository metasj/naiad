//go:build !no_welcome && !no_join

package main

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestWelcome(t *testing.T) {
	s, do := setup(t)
	sends.n = map[string]int{}
	old := account(t, s, "Old", false)
	ann := account(t, s, "Ann", false)
	form := []string{"Content-Type", "application/x-www-form-urlencoded"}
	save := func(title, who, text string) (int, string) {
		w, _ := do("GET", "/w/"+title+"?raw", "", "")
		w, b := do("PUT", "/w/"+title, who, text, "If-Match", strings.Trim(w.Header.Get("ETag"), `"`))
		return w.StatusCode, b
	}
	for _, x := range []string{"one\n", "one\n\nA good sentence.\n", "one\n\nA good sentence.\n\nRUBBISH here\n", "one\n\nA good sentence.\n"} {
		if c, b := save("Plough", old, x); c != 204 {
			t.Fatal(c, b)
		}
	}
	made := func(ago time.Duration) {
		s.w.Exec(`insert or replace into joined values('Ann',?,'')`, time.Now().Add(-ago).Unix())
	}
	made(10 * time.Second)
	if _, b := do("GET", "/s/welcome", ann, ""); strings.Contains(b, "RUBBISH") || strings.Contains(b, `id="task"`) {
		t.Error("shows an edit that has just come in")
	}
	s.w.Exec(`update revisions set time=time-7200`)
	field := regexp.MustCompile(`name="(rev|part|shown|sign)" value="([^"]*)"`)
	seen := map[string]bool{}
	for i := range tasks {
		_, b := do("GET", "/s/welcome?next=/w/Plough", ann, "")
		f := url.Values{"next": {"/w/Plough"}}
		for _, m := range field.FindAllStringSubmatch(b, -1) {
			f.Set(m[1], m[2])
		}
		if len(f) != 5 || seen[f.Get("rev")] {
			t.Fatal("no task, or the same again", i, f, b)
		}
		seen[f.Get("rev")] = true
		if f.Set("answer", "good"); strings.Contains(b, "RUBBISH") {
			f.Set("answer", "bad")
		}
		if i == 0 {
			g, _ := url.ParseQuery(f.Encode())
			g.Set("rev", "99")
			do("POST", "/s/welcome", ann, g.Encode(), form...)
			if n := count(s, `select count(*) from tasks`); n != 0 {
				t.Error("took an answer to a task it never gave")
			}
		}
		if w, b := do("POST", "/s/welcome", ann, f.Encode(), form...); w.StatusCode != 200 || !strings.Contains(b, "Thank you") {
			t.Error(w.StatusCode, b)
		}
	}
	if _, b := do("GET", "/s/welcome", ann, ""); !strings.Contains(b, "That was all") {
		t.Error("no end", b)
	}
	if n := noted(s, "Ann"); n != "" {
		t.Error("moderators see it too early:", n)
	}
	made(2 * time.Hour)
	s.w.Exec(`update tasks set time=time-7200`)
	if n := noted(s, "Ann"); !strings.Contains(n, "3 of 3 answered") {
		t.Error(n)
	}
	s.w.Exec(`delete from tasks`)
	if n := noted(s, "Ann"); !strings.Contains(n, "Skipped") {
		t.Error(n)
	}
	if w, b := do("GET", "/s/welcome", old, ""); w.StatusCode != 200 || strings.Contains(b, "Welcome,") || !strings.Contains(b, "<h1>First tasks</h1>") {
		t.Error("an old account is welcomed", w.StatusCode)
	}
	if c, b := save("Sickle", account(t, s, "Zed", false), "A tool with a curved blade.\n"); c != 204 && c != 201 {
		t.Fatal(c, b)
	}
	s.w.Exec(`update revisions set time=time-7200`)
	if _, b := do("GET", "/s/tasks", old, ""); !strings.Contains(b, `id="task"`) || strings.Contains(b, "You can edit right away") {
		t.Error("no first task among the open tasks", b)
	}
}

// What an admin has hidden must not come back as the lines that the next edit took out.
func TestWelcomeHidden(t *testing.T) {
	s, _ := setup(t)
	for _, x := range []string{"one\n", "one\n\nPRIVATE address of somebody\n", "one\n"} {
		p, _ := s.find("Plough")
		s.save("Plough", x, "Old", "", p.Rev)
	}
	s.w.Exec(`update revisions set time=time-7200, hidden=(id=2)`)
	for range 50 {
		if k, err := s.newTask("Ann"); err != nil || k != nil && strings.Contains(k.Removed+k.Added+k.Text, "PRIVATE") {
			t.Fatal("a newcomer sees a hidden text", k, err)
		}
	}
}
