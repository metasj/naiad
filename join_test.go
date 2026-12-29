//go:build !no_join

package main

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestJoin(t *testing.T) {
	s, do := setup(t)
	boss := account(t, s, "Boss", true)
	joins.n, sends.n = map[string]int{}, map[string]int{}
	form := []string{"Content-Type", "application/x-www-form-urlencoded"}
	join := func(name, password string, v ...string) (int, string) {
		f := url.Values{"name": {name}, "password": {password}, "shown": {stamp(time.Now().Unix() - 5)}, "next": {"/w/Plough"}}
		if len(v) == 2 {
			f.Set(v[0], v[1])
		}
		w, b := do("POST", "/s/join", "", f.Encode(), form...)
		if c := w.Cookies(); len(c) == 1 {
			return w.StatusCode, c[0].Value
		}
		return w.StatusCode, b
	}
	for _, x := range [][]string{{"boss", "long enough"}, {"BOSS", "long enough"}, {"Import", "long enough"}, {"a/b", "long enough"}, {"<i>x", "long enough"}, {"x", "long enough"}, {"Аnn", "long enough"}, {"Ann", "short"}, {"Longname", "longname"},
		{"Ann", strings.Repeat("x", 73)}, {"Ann", "long enough", "website", "http://x"}, {"Ann", "long enough", "shown", stamp(time.Now().Unix())}, {"Ann", "long enough", "shown", "5.aa"}} {
		if c, _ := join(x[0], x[1], x[2:]...); c != 400 {
			t.Error(x, c)
		}
	}
	c, ann := join("Ann", "long enough")
	if c != 303 {
		t.Fatal(c, ann)
	}
	s.w.Exec(`insert into standing values('Ann','','',0)`) // the module hold would keep doubtful edits instead
	save := func(title, who, text string) int {
		w, _ := do("GET", "/w/"+title+"?raw", "", "")
		w, _ = do("PUT", "/w/"+title, who, text, "If-Match", strings.Trim(w.Header.Get("ETag"), `"`))
		return w.StatusCode
	}
	if c := save("Plough", ann, "one https://a.example/1 https://a.example/2 https://a.example/3\n"); c != 204 {
		t.Error("a new account can't edit", c)
	}
	if c := save("Plough", ann, "one https://a.example/1 https://a.example/2 https://a.example/3 https://a.example/4\n"); c != 204 {
		t.Error("links that were there count", c)
	}
	if c := save("Plough", ann, "https://b.example/1 https://b.example/2 https://b.example/3 https://b.example/4"); c != 403 {
		t.Error("four new links", c)
	}
	n := 0
	for i := range 8 {
		if save(fmt.Sprint("Page ", i), ann, "text\n") == 204 {
			n++
		}
	}
	if n != newPages-1 {
		t.Error(n, "new pages")
	}
	for i := range 40 {
		n = save("Plough", ann, fmt.Sprint("text ", i))
	}
	if n != 403 {
		t.Error("no limit an hour")
	}
	if w, _ := do("POST", "/s/preview", ann, "text=x", form...); w.StatusCode != 200 {
		t.Error("the limit stops previews", w.StatusCode)
	}
	do("POST", "/s/accounts", boss, "name=Ann&do=trust", form...)
	if c := save("Plough", ann, "https://b.example/1 https://b.example/2 https://b.example/3 https://b.example/4"); c != 204 {
		t.Error("trusted, but limited", c)
	}
	if w, _ := do("POST", "/s/accounts", ann, "name=Boss&do=block", form...); w.StatusCode != 403 {
		t.Error("anyone can block")
	}
	do("POST", "/s/accounts", boss, "name=Ann&do=block", form...)
	if c := save("Plough", ann, "blocked"); c != 403 {
		t.Error("blocked, but writes", c)
	}
	if w, _ := do("POST", "/s/accounts", boss, "name=Boss&do=block", form...); w.StatusCode != 400 {
		t.Error("an admin was blocked")
	}
	if c := save("Plough", boss, strings.Repeat("https://c.example/x ", 1)+"https://c.example/1 https://c.example/2 https://c.example/3 https://c.example/4"); c != 204 {
		t.Error(c)
	}
	if _, b := do("GET", "/s/edits/Ann", "", ""); !strings.Contains(b, "Plough") || strings.Contains(b, "Block this") {
		t.Error(b)
	}
	if _, b := do("GET", "/s/accounts", boss, ""); !strings.Contains(b, "blocked") {
		t.Error(b)
	}
	join("Cy", "long enough")
	join("Di", "long enough")
	if c, _ := join("Ed", "long enough"); c != 429 {
		t.Error("no limit on accounts", c)
	}
	// old and busy enough, an account has no limits
	s.w.Exec(`update joined set made=made-90000 where name='Cy'`)
	if _, fresh := accountState(s.r, "Cy"); !fresh {
		t.Error("no edits yet")
	}
	for i := range newEdits {
		if _, _, err := s.save("Rake", fmt.Sprint("text ", i), "Cy", "", mustRev(s, "Rake")); err != nil {
			t.Fatal(err)
		}
	}
	if _, fresh := accountState(s.r, "Cy"); fresh {
		t.Error("still new")
	}
	if _, b := do("GET", "/s/login?next=/w/Plough", "", ""); !strings.Contains(b, "/s/join?next=") {
		t.Error("the sign-in page does not lead to a new account")
	}
}

func mustRev(s *Server, title string) int64 {
	p, err := s.load(title)
	if err != nil {
		return 0
	}
	return p.Rev
}
