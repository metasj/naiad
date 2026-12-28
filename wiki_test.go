package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func setup(t *testing.T) (*Server, func(method, path, token, body string, h ...string) (*http.Response, string)) {
	st, err := open(filepath.Join(t.TempDir(), "t.db"), 8)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.r.Close(); st.w.Close() }) // Windows removes no open file
	s := &Server{st, "Test", ""}
	srv := httptest.NewServer(s.handler())
	t.Cleanup(srv.Close)
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return s, func(method, path, token, body string, h ...string) (*http.Response, string) {
		r, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		for i := 0; i+1 < len(h); i += 2 {
			r.Header.Set(h[i], h[i+1])
		}
		w, err := c.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(w.Body)
		w.Body.Close()
		return w, string(b)
	}
}

func account(t *testing.T, s *Server, name string, admin bool) string {
	if _, err := s.w.Exec(`insert into users values(?,?,?)`, name, "x", admin); err != nil {
		t.Fatal(err)
	}
	k, err := s.newSession(name, 1e12)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestEditing(t *testing.T) {
	s, do := setup(t)
	ed, ad := account(t, s, "ed", false), account(t, s, "ad", true)
	want := func(w *http.Response, code int, what string) {
		t.Helper()
		if w.StatusCode != code {
			t.Errorf("%s: got %d, want %d", what, w.StatusCode, code)
		}
	}
	w, _ := do("PUT", "/w/Plough", "", "x")
	want(w, 401, "save without an account")
	w, _ = do("PUT", "/w/Plough", ed, "---\ntags: [farm, tools]\n---\n# Plough\none\n\ntwo\n\nthree [[wheat]]\n")
	want(w, 204, "new page")
	base := w.Header.Get("ETag")
	w, _ = do("PUT", "/w/Plough", ad, "---\ntags: [farm, tools]\n---\n# Plough\nONE\n\ntwo\n\nthree [[wheat]]\n", "If-Match", base)
	want(w, 204, "second edit")
	w, _ = do("PUT", "/w/Plough", ed, "---\ntags: [farm, tools]\n---\n# Plough\none\n\ntwo\n\nTHREE [[wheat]]\n", "If-Match", base)
	want(w, 204, "edit from the older version")
	_, b := do("GET", "/w/Plough?raw", "", "")
	if !strings.Contains(b, "ONE\n\ntwo\n\nTHREE") {
		t.Errorf("edits not merged: %q", b)
	}
	w, _ = do("PUT", "/w/Plough", ed, "# Plough\nuno\n", "If-Match", base)
	want(w, 409, "clashing edit")
	w, _ = do("PUT", "/w/Plough", ed, "gone\n")
	want(w, 409, "blind overwrite")

	_, b = do("GET", "/w/Plough", "", "")
	if !strings.Contains(b, `href="/w/wheat" class="new"`) {
		t.Error("link to a missing page is not marked")
	}
	do("PUT", "/w/Wheat", ed, "# Wheat\ngrain\n")
	_, b = do("GET", "/w/Plough", "", "")
	if strings.Contains(b, `class="new"`) {
		t.Error("link still marked after the page was written")
	}
	for path, text := range map[string]string{"/w/Wheat": ">Plough<", "/list/tag/farm": ">Plough<", "/search?q=THREE": ">Plough<",
		"/suggest?q=plo": `"Plough"`, "/w/Plough?history": "ad</td>", "/recent": "Wheat"} {
		if _, b = do("GET", path, "", ""); !strings.Contains(b, text) {
			t.Errorf("%s lacks %q", path, text)
		}
	}
	do("PUT", "/w/Aratrum", ed, "---\ntags: redirect\n---\nSee [[Plough#Of use|x]].\n")
	w, _ = do("GET", "/w/Aratrum", "", "")
	if l := w.Header.Get("Location"); l != "/w/Plough?redirect#Of_use" {
		t.Errorf("redirect goes to %q", l)
	}

	form := func(kv ...string) string {
		v := url.Values{}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v.Encode()
	}
	ct := []string{"Content-Type", "application/x-www-form-urlencoded"}
	w, _ = do("POST", "/admin", ed, form("title", "Plough", "do", "delete"), ct...)
	want(w, 403, "delete by an editor")
	w, _ = do("POST", "/admin", ad, form("title", "Plough", "do", "delete"), append(ct, "Sec-Fetch-Site", "cross-site")...)
	want(w, 403, "delete asked for by another site")
	w, _ = do("POST", "/admin", ad, form("title", "Plough", "do", "delete"), ct...)
	want(w, 303, "delete by an admin")
	for _, path := range []string{"/w/Plough", "/w/Plough?raw", "/w/Plough?history", "/w/Plough?rev=1", "/search?q=three&all", "/suggest?q=plo", "/list/tag/farm", "/list/links/Wheat", "/recent"} {
		if _, b = do("GET", path, ed, ""); strings.Contains(strings.ToLower(b), "three") && !strings.Contains(path, "search") || strings.Contains(b, ">Plough</a>") && !strings.Contains(path, "history") || strings.Contains(b, "ad</td>") && strings.Contains(path, "Plough") {
			t.Errorf("%s shows a deleted page", path)
		}
	}
	w, _ = do("PUT", "/w/Plough", ed, "again\n")
	want(w, 400, "writing over a deleted page")
	do("POST", "/admin", ad, form("title", "Plough", "do", "restore"), ct...)
	if _, b = do("GET", "/search?q=three&all", "", ""); !strings.Contains(b, "Plough") {
		t.Error("restored page not found by search")
	}
	w, _ = do("POST", "/admin", ad, form("title", "Plough", "do", "hide", "rev", "1"), ct...)
	w, _ = do("GET", "/w/Plough?rev=1", ed, "")
	want(w, 403, "reading a hidden version")
	w, _ = do("GET", "/w/Plough?rev=1&raw", "", "")
	want(w, 403, "reading a hidden version as text")
}

func TestUnsafeText(t *testing.T) {
	s, do := setup(t)
	k := account(t, s, "ed", false)
	do("PUT", "/w/X", k, "<script>alert(1)</script>\n\n<img src=x onerror=alert(1)>\n\n[a](javascript:alert(1)) [[javascript:alert(1)|b]] [[\"onmouseover=\"alert(1)|c]] ![[\"onerror=\"a.png]]\n\n# <svg onload=alert(1)>\n")
	w, b := do("GET", "/w/X", "", "")
	for _, bad := range []string{"<script>alert", "onerror=alert", `href="javascript`, `"onmouseover`, "<svg", `"onerror`} {
		if strings.Contains(b, bad) {
			t.Errorf("page contains %s", bad)
		}
	}
	if !strings.Contains(w.Header.Get("Content-Security-Policy"), "script-src 'self'") {
		t.Error("no script policy")
	}
	for _, q := range []string{`"`, `a OR`, `*`, `title:x`, `NEAR(a b)`, `a"b`, "-x", "^x", "''"} {
		if w, _ = do("GET", "/search?all&q="+url.QueryEscape(q), "", ""); w.StatusCode != 200 {
			t.Errorf("search %q gives %d", q, w.StatusCode)
		}
	}
	if w, _ = do("GET", "/login?next=//evil.example", "", ""); w.StatusCode != 200 {
		t.Error("login page")
	}
	if _, b = do("GET", "/login?next=//evil.example", "", ""); strings.Contains(b, "evil") {
		t.Error("login sends people to another site")
	}
}

func TestAwkwardTitles(t *testing.T) {
	s, do := setup(t)
	k := account(t, s, "ed", false)
	for _, title := range []string{"a//b", "/dev/zero", "x/", "//", "C++", "What?", "50% off", "A & B", "vol.pdf/54", "\u00c9tat", "a \"b\""} {
		w, b := do("PUT", pageURL(title), k, "# T\nbody\n")
		if w.StatusCode != 204 {
			t.Errorf("save %q: %d %s", title, w.StatusCode, b)
			continue
		}
		if w, b = do("GET", w.Header.Get("X-Page"), "", ""); w.StatusCode != 200 || !strings.Contains(b, "body") {
			t.Errorf("read %q: %d", title, w.StatusCode)
		}
		if p, err := s.find(title); err != nil || p.Title != title {
			t.Errorf("stored %q as %q", title, p.Title)
		}
	}
}

func TestExists(t *testing.T) {
	s, do := setup(t)
	ed := account(t, s, "ed", false)
	do("PUT", "/w/Plough", ed, "x")
	_, b := do("POST", "/exists", "", "t=plough&t=Plow&t=Scots_plough", "Content-Type", "application/x-www-form-urlencoded")
	if strings.TrimSpace(b) != `["Plow","Scots_plough"]` {
		t.Errorf("missing pages: got %s", b)
	}
}

// A page made with a fuller Naiad is readable here, and a save changes only what was edited.
const fuller = "---\nid: 7\ntags: [farm, Old_tools]\nsource: EB1\n---\n# Plough\n\n:::infobox\n# Swing plough\n![[up.jpg]]\nMade of: [[Ash|ash wood]]\nOrigin: Rotherham[^a]\n:::\n\nWords.[^a]\n\n![[up.jpg|440|right]]\n*A plough.*\n\n| A | B |\n| --- | --- |\n| [[Horse\\|T2]] | x |\n\n![[nav:Tools]]\n\n<b>raw</b> and $x^2$ \n\n[^a]: Adam, *Ploughs*, 1808.\n"

func TestFullerPages(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)
	do("PUT", "/w/Horse", ann, "# Horse\n")
	do("PUT", "/w/Plough", ann, fuller)
	w, b := do("GET", "/w/Plough?raw", "", "")
	if b != fuller {
		t.Errorf("not the same text back: %q", b)
	}
	do("PUT", "/w/Plough", ann, strings.Replace(fuller, "Words.", "More words.", 1), "If-Match", w.Header.Get("ETag"))
	if _, b = do("GET", "/w/Plough?raw", "", ""); b != strings.Replace(fuller, "Words.", "More words.", 1) {
		t.Errorf("more than the edit changed: %q", b)
	}
	_, b = do("GET", "/w/Plough", "", "")
	for _, x := range []string{`width="440"`, `ash wood</a><br`, `<a href="/w/Horse">T2</a>`, "Adam, <em>Ploughs</em>", "/w/nav:Tools"} {
		if !strings.Contains(b, x) {
			t.Errorf("page lacks %s", x)
		}
	}
	if strings.Contains(b, ":::") {
		t.Error("box marks are shown")
	}
	if _, b = do("GET", "/list/tag/old_tools", "", ""); !strings.Contains(b, "Plough") {
		t.Error("tag not found by its folded name")
	}
}

func TestPlainPictures(t *testing.T) {
	s, _ := setup(t)
	for text, want := range map[string]string{
		"![a square](sub/my%20pic.png)":   `<img src="/f/my%20pic.png" alt="a square">`,
		"![x](https://example.org/a.png)": `<img src="https://example.org/a.png" alt="x">`,
		"![x](//example.org/a.png)":       `<img src="//example.org/a.png" alt="x">`,
		"[x](a.png)":                      `<a href="a.png">x</a>`,
	} {
		if b, _ := s.render(text); !strings.Contains(string(b), want) {
			t.Errorf("%s gives %s", text, b)
		}
	}
}

func TestWrongPasswords(t *testing.T) {
	_, do := setup(t)
	form := []string{"Content-Type", "application/x-www-form-urlencoded", "X-Forwarded-For"}
	try := func(from string) int {
		w, _ := do("POST", "/login", "", "name=ann&password=no", append(form, from)...)
		return w.StatusCode
	}
	for i := 0; i < mayTry; i++ {
		if c := try("made.up, 192.0.2.7"); c != 403 {
			t.Fatal(i, c)
		}
	}
	if c := try("198.51.100.1, 192.0.2.7"); c != 429 {
		t.Error("no limit: ", c)
	}
	if c := try("192.0.2.8"); c != 403 {
		t.Error("another address is stopped too: ", c)
	}
}

func TestFrom(t *testing.T) {
	const here, there = "127.0.0.1:5000", "203.0.113.9:5000"
	for _, x := range []struct {
		peer, want string
		sent       []string // one header line each
	}{
		{here, "127.0.0.1", nil},
		{here, "192.0.2.7", []string{"192.0.2.7"}},
		{here, "192.0.2.7", []string{"198.51.100.1, 192.0.2.7"}},
		{here, "192.0.2.7", []string{"198.51.100.1", "192.0.2.7"}}, // the server in front added a line of its own
		{here, "192.0.2.7", []string{"198.51.100.1", "198.51.100.2, 192.0.2.7"}},
		{here, "127.0.0.1", []string{"198.51.100.1", "unknown"}},
		{"[::1]:5000", "2001:db8:1:2::", []string{"198.51.100.1", "2001:db8:1:2:3::4"}},
		{there, "203.0.113.9", []string{"198.51.100.1", "192.0.2.7"}}, // no server in front
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = x.peer
		for _, l := range x.sent {
			r.Header.Add("X-Forwarded-For", l)
		}
		if a := from(r); a != x.want {
			t.Errorf("%s with %q: %s, want %s", x.peer, x.sent, a, x.want)
		}
	}
}

func TestBrief(t *testing.T) {
	for _, x := range [][3]string{
		{"---\nid: 1\n---\n# Wheat\n*A note by script.*\n\n[[EB2|Britannica]], vol. 10. Published 1784.\n\n**WHEAT**, in botany.\n\nMore.", "WHEAT, in botany.", "Britannica, vol. 10. Published 1784."},
		{"---\nsource: EB1\n---\n# Plough\n\n:::infobox\nMade of: ash\n\nOrigin: Rotherham\n:::\n\n![[up.jpg]]\n\n| a | b |\n| - | - |\n\n[[Ash]] is used.", "Ash is used.", "EB1"},
		{"[[Start]] here.", "Start here.", ""},
		{"# Empty", "", ""},
	} {
		if a, b := brief(x[0]); a != x[1] || b != x[2] {
			t.Errorf("brief: %q %q, want %q %q", a, b, x[1], x[2])
		}
	}
}

func TestHiddenComments(t *testing.T) {
	s, do := setup(t)
	text := "<!-- a secretary\n\nwrote this -->\n\nThe horse <!-- or pony --> is an animal.\n"
	s.save("Horse", text, "ann", "", 0)
	for _, q := range []string{"animal", "secretary"} {
		if _, b := do("GET", "/search?q="+q, "", ""); !strings.Contains(b, "The horse is an animal.") || strings.Contains(b, "wrote this") || strings.Contains(b, "pony") {
			t.Error(q, b)
		}
	}
	if first, _ := brief(text); first != "The horse is an animal." {
		t.Error(first)
	}
}

// A title in other capitals is the same page for saving as it is for reading.
func TestCapitals(t *testing.T) {
	s, do := setup(t)
	ed, ad := account(t, s, "ed", false), account(t, s, "ad", true)
	put := func(title, text string, code int, h ...string) *http.Response {
		t.Helper()
		w, b := do("PUT", "/w/"+title, ed, text, h...)
		if w.StatusCode != code {
			t.Errorf("save %s: got %d %s, want %d", title, w.StatusCode, b, code)
		}
		return w
	}
	pages := func(want int) {
		t.Helper()
		var n int
		if s.r.QueryRow(`select count(*) from pages`).Scan(&n); n != want {
			t.Errorf("%d pages, want %d", n, want)
		}
	}
	put("Plough", "one\n", 204)
	w, _ := do("GET", "/w/plough?raw", "", "")
	w = put("plough", "two\n", 204, "If-Match", w.Header.Get("ETag"))
	if x := w.Header.Get("X-Page"); x != "/w/Plough" {
		t.Errorf("saved as %s", x)
	}
	put("PLOUGH", "blind\n", 409)
	if _, b := do("GET", "/w/Plough?raw", "", ""); b != "two\n" {
		t.Errorf("Plough holds %q", b)
	}
	var title string
	if s.r.QueryRow(`select p.title from pages p where p.id in (select rowid from search where search match 'two')`).Scan(&title); title != "Plough" {
		t.Errorf("search finds %q", title)
	}
	pages(1)

	do("POST", "/admin", ad, "title=Plough&do=delete", "Content-Type", "application/x-www-form-urlencoded")
	put("plough", "again\n", 400)
	pages(1)

	// Two pages that an import made stay two, and each is edited by its own title.
	b := s.bulk()
	for _, x := range []string{"Polish", "polish"} {
		if err := b.add(x, x+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.done(); err != nil {
		t.Fatal(err)
	}
	pages(3)
	p, _ := s.find("polish")
	put("polish", "to rub\n", 204, "If-Match", fmt.Sprint(p.Rev))
	if p, _ = s.load("Polish"); p.Text != "Polish\n" {
		t.Errorf("Polish holds %q", p.Text)
	}
	if p, _ = s.load("polish"); p.Text != "to rub\n" {
		t.Errorf("polish holds %q", p.Text)
	}
}
