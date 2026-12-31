package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAddresses(t *testing.T) {
	var path, cookie string
	in := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.EscapedPath()
		cookie = r.Header.Get("Cookie")
		if path == "/login" {
			http.SetCookie(w, &http.Cookie{Name: "naiad", Value: "new", Path: "/"})
			http.Redirect(w, r, "/w/A_b?edit", 303)
			return
		}
		if r.URL.Query().Has("raw") {
			w.Header().Set("Content-Type", "text/plain")
		} else {
			w.Header().Set("Content-Type", "text/html")
		}
		io.WriteString(w, `<a href="/">h</a><a href="/w/C">c</a><a href="/recent">r</a><a href="//x.org/">x</a><p>href=&#34;/w/&#34;</p>`)
	}))
	defer in.Close()
	h := handler([]*version{newVersion("v1", "", "Welcome_Visitors", strings.TrimPrefix(in.URL, "http://"))})
	get := func(u string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", u, nil)
		r.AddCookie(&http.Cookie{Name: "naiad", Value: "live"})
		r.AddCookie(&http.Cookie{Name: "naiad-v1", Value: "mine"})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for u, want := range map[string]string{"/sandbox/v1/": "/w/Welcome_Visitors", "/sandbox/v1/index": "/w/index", "/sandbox/v1/a%2F%2Fb": "/w/a%2F%2Fb", "/sandbox/v1/fr/A_b": "/w/fr/A_b", "/sandbox/v1/-/recent": "/recent"} {
		if get(u); path != want {
			t.Errorf("%s asks for %s, want %s", u, path, want)
		}
	}
	if cookie != "naiad=mine" {
		t.Error("cookies passed on: ", cookie)
	}
	want := `<a href="/sandbox/v1/">h</a><a href="/sandbox/v1/C">c</a><a href="/sandbox/v1/-/recent">r</a><a href="//x.org/">x</a><p>href=&#34;/w/&#34;</p>`
	if b := get("/sandbox/v1/A").Body.String(); b != want {
		t.Error(b)
	}
	if b := get("/sandbox/v1/A?raw").Body.String(); !strings.Contains(b, `href="/w/C"`) {
		t.Error("the text of a page was changed: ", b)
	}
	w := get("/sandbox/v1/-/login")
	if l, c := w.Header().Get("Location"), w.Header().Get("Set-Cookie"); l != "/sandbox/v1/A_b?edit" || !strings.HasPrefix(c, "naiad-v1=new; Path=/sandbox/v1/") {
		t.Error(l, c)
	}
	if c := get("/sandbox/v9/").Code; c != 404 {
		t.Error("unknown version: ", c)
	}
}

func TestSharedAccounts(t *testing.T) {
	var got, auth string
	in := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, auth = r.PostFormValue("name")+" "+r.PostFormValue("password"), r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, "<nav></nav><main>")
	}))
	defer in.Close()
	v := newVersion("v1", "", "Welcome_Visitors", strings.TrimPrefix(in.URL, "http://"))
	v.pass = map[string]string{"guest": "s1", "admin": "s2"}
	h := handler([]*version{v})
	post := func(path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Authorization", "Bearer live")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for form, want := range map[string]string{"name=guest&password=guest": "guest s1", "name=Admin+&password=admin": "admin s2", "name=admin&password=guest": "admin guest", "name=bob&password=bob": "bob bob"} {
		if post("/sandbox/v1/-/login", form); got != want {
			t.Errorf("%s: %q, want %q", form, got, want)
		}
	}
	if post("/sandbox/v1/-/s/login", "name=guest&password=guest"); got != "guest s1" {
		t.Error("sign-in of versions from 0.1 on: ", got)
	}
	if post("/sandbox/v1/Bee", "name=guest&password=guest"); got != "guest guest" || auth != "" {
		t.Error("a password was given away: ", got, auth)
	}
	if b := post("/sandbox/v1/Bee", "x=1").Body.String(); !strings.Contains(b, "Changes are not kept") {
		t.Error("no notice: ", b)
	}
	if c := post("/sandbox/v1/Bee", strings.Repeat("x", maxBody+1)).Code; c == 200 {
		t.Error("a large text was taken")
	}
}

func TestNextReset(t *testing.T) {
	for in, want := range map[string]string{"2026-12-31T10:59:59Z": "2026-12-31T11:00:00Z", "2026-12-31T11:00:00Z": "2027-01-01T11:00:00Z", "2026-12-30T20:00:00-08:00": "2026-12-31T11:00:00Z"} {
		x, _ := time.Parse(time.RFC3339, in)
		if g := nextReset(x).Format(time.RFC3339); g != want {
			t.Error(in, g)
		}
	}
}
