package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// peer is an editor in a room, as the browser sees it.
type peer struct {
	t          *testing.T
	at         string
	me, id, by string
	in         *bufio.Reader
	leave      func() error
}

func sitDown(t *testing.T, at, title, me, token string) (*peer, map[string]any) {
	t.Helper()
	r, _ := http.NewRequest("GET", at+"/s/live?"+url.Values{"title": {title}, "me": {me}}.Encode(), nil)
	r.Header.Set("Authorization", "Bearer "+token)
	w, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Body.Close() })
	if w.StatusCode != 200 {
		return nil, nil
	}
	p := &peer{t: t, at: at, me: me, by: token, in: bufio.NewReader(w.Body), leave: w.Body.Close}
	hello := p.hear("id")
	p.id, _ = hello["id"].(string)
	return p, hello
}

// hear waits for the next message that has this key.
func (p *peer) hear(key string) map[string]any {
	p.t.Helper()
	got := make(chan map[string]any, 1)
	go func() {
		for {
			l, err := p.in.ReadString('\n')
			if err != nil {
				got <- nil
				return
			}
			var m map[string]any
			if d, ok := strings.CutPrefix(l, "data: "); ok && json.Unmarshal([]byte(d), &m) == nil && m[key] != nil {
				got <- m
				return
			}
		}
	}()
	select {
	case m := <-got:
		return m
	case <-time.After(5 * time.Second):
		p.t.Fatalf("%s heard nothing about %q", p.me, key)
		return nil
	}
}

func (p *peer) say(title string, f ...string) int {
	v := url.Values{"title": {title}, "me": {p.me}, "id": {p.id}}
	for i := 0; i+1 < len(f); i += 2 {
		v.Set(f[i], f[i+1])
	}
	r, _ := http.NewRequest("POST", p.at+"/s/live", strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Authorization", "Bearer "+p.by)
	w, err := http.DefaultClient.Do(r)
	if err != nil {
		p.t.Fatal(err)
	}
	w.Body.Close()
	return w.StatusCode
}

func TestLive(t *testing.T) {
	s, do := setup(t)
	srv := httptest.NewServer(s.handler())
	t.Cleanup(srv.Close)
	ann, bo := account(t, s, "Ann", false), account(t, s, "Bo", false)
	w, _ := do("PUT", "/w/Plough", ann, "one\n")
	rev := strings.Trim(w.Header.Get("ETag"), `"`)

	if p, _ := sitDown(t, srv.URL, "Plough", "x", "nobody"); p != nil {
		t.Error("a reader without an account got a seat")
	}
	a, hello := sitDown(t, srv.URL, "Plough", "a1", ann)
	if hello["text"] != "one\n" || fmt.Sprint(hello["base"]) != rev {
		t.Errorf("hello: %v", hello)
	}
	if c := a.say("Plough", "v", "0", "steps", `[[3,[0," two"],1]]`); c != 200 {
		t.Errorf("first change: %d", c)
	}
	b, hello := sitDown(t, srv.URL, "plough", "b1", bo) // capitals don't make another room
	if st, _ := hello["steps"].([]any); b.id != a.id || len(st) != 1 {
		t.Fatalf("Bo missed what was typed before: %v", hello)
	}
	if c := b.say("Plough", "v", "0", "steps", `[[4]]`); c != 204 {
		t.Errorf("a change to an older text: %d, want 204", c)
	}
	if c := b.say("Plough", "v", "1", "steps", `[[7,[0,"!"],1]]`); c != 200 {
		t.Errorf("Bo's change: %d", c)
	}
	for m := a.hear("steps"); ; m = a.hear("steps") {
		if m["v"] == 1.0 {
			if !strings.Contains(fmt.Sprint(m["steps"]), "b1") {
				t.Errorf("whose change is it? %v", m)
			}
			break
		}
	}
	b.say("Plough", "at", "2")
	if m := a.hear("at"); m["name"] != "Bo" || m["at"] != 2.0 {
		t.Errorf("cursor: %v", m)
	}
	thief := *b
	thief.me = "a1"
	if c := thief.say("Plough", "v", "2", "steps", `[[8]]`); c != http.StatusGone {
		t.Errorf("Bo wrote as Ann: %d", c)
	}

	save := func(by, base, text string) *http.Response {
		w, _ := do("POST", "/w/Plough", by, url.Values{"text": {text}, "base": {base}, "live": {a.id}}.Encode(), "Content-Type", "application/x-www-form-urlencoded", "X-Editor", "1")
		return w
	}
	w = save(ann, rev, "one two!\n")
	now := strings.Trim(w.Header.Get("ETag"), `"`)
	if m := b.hear("saved"); m["saved"] != "Ann" || fmt.Sprint(m["base"]) != now {
		t.Errorf("after a save: %v, want base %s", m, now)
	}
	if _, h := do("GET", "/w/Plough?history", "", ""); !strings.Contains(h, "with Bo") {
		t.Error("the history does not name Bo")
	}
	do("PUT", "/w/Plough", ann, "zero\n\none two!\n", "If-Match", now)
	if w = save(bo, now, "one two!\n\nthree\n"); w.StatusCode != 204 || w.Header.Get("X-Merged") == "" {
		t.Errorf("save after an edit from outside: %d, merged %q", w.StatusCode, w.Header.Get("X-Merged"))
	}
	if m := a.hear("saved"); m["base"] != nil {
		for m["saved"] != "Bo" {
			m = a.hear("saved")
		}
		if m["base"] != nil {
			t.Error("the room skipped the edit from outside")
		}
	}

	b.leave()
	if m := a.hear("left"); m["left"] != "b1" {
		t.Errorf("Bo left: %v", m)
	}
	if c := a.say("Plough", "v", "2", "steps", `["`+strings.Repeat("x", mostTyped)+`"]`); c != http.StatusGone {
		t.Errorf("a room without end: %d", c)
	}
	a.hear("shut")
	if s.rooms.has("Plough") {
		t.Error("the room is still open")
	}
}

func TestLiveSeats(t *testing.T) {
	s, do := setup(t)
	srv := httptest.NewServer(s.handler())
	t.Cleanup(srv.Close)
	k := account(t, s, "Ann", false)
	do("PUT", "/w/Plough", k, "one\n")
	for i := range mostSeats {
		if p, _ := sitDown(t, srv.URL, "Plough", fmt.Sprint("m", i), k); p == nil {
			t.Fatalf("seat %d refused", i)
		}
	}
	if p, _ := sitDown(t, srv.URL, "Plough", "more", k); p != nil {
		t.Error("one account took more seats than it may")
	}
	s.rooms.shutAll()
}
