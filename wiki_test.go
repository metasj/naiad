package main

import (
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func setup(t *testing.T) (*Server, func(method, path, token, body string, h ...string) (*http.Response, string)) {
	st, err := open(filepath.Join(t.TempDir(), "t.db"), 8)
	if err != nil {
		t.Fatal(err)
	}
	return serve(t, st)
}

func serve(t *testing.T, st *Store) (*Server, func(method, path, token, body string, h ...string) (*http.Response, string)) {
	t.Cleanup(func() { st.r.Close(); st.w.Close() }) // Windows removes no open file
	s := &Server{Store: st, name: "Test"}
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
	for path, text := range map[string]string{"/w/Wheat": `href="/s/list/links/Wheat"`, "/s/list/links/Wheat": ">Plough<", "/s/list/tag/farm": ">Plough<", "/s/search?q=THREE": ">Plough<",
		"/s/suggest?q=plo": `"Plough"`, "/w/Plough?history": "ad</td>", "/s/recent": "Wheat"} {
		w, b := do("GET", path, "", "")
		if w.StatusCode == 301 { // a module may have a better place for it
			_, b = do("GET", w.Header.Get("Location"), "", "")
		}
		if !strings.Contains(b, text) {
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
	w, _ = do("POST", "/s/deleted", ed, form("title", "Plough", "do", "delete"), ct...)
	want(w, 403, "delete by an editor")
	w, _ = do("POST", "/s/deleted", ad, form("title", "Plough", "do", "delete"), append(ct, "Sec-Fetch-Site", "cross-site")...)
	want(w, 403, "delete asked for by another site")
	w, _ = do("POST", "/s/deleted", ad, form("title", "Plough", "do", "delete"), ct...)
	want(w, 303, "delete by an admin")
	for _, path := range []string{"/w/Plough", "/w/Plough?raw", "/w/Plough?history", "/w/Plough?rev=1", "/s/search?q=three&all", "/s/suggest?q=plo", "/s/list/tag/farm", "/s/list/links/Wheat", "/s/recent"} {
		if _, b = do("GET", path, ed, ""); strings.Contains(strings.ToLower(b), "three") && !strings.Contains(path, "search") || strings.Contains(b, ">Plough</a>") && !strings.Contains(path, "history") || strings.Contains(b, "ad</td>") && strings.Contains(path, "Plough") {
			t.Errorf("%s shows a deleted page", path)
		}
	}
	w, _ = do("PUT", "/w/Plough", ed, "again\n")
	want(w, 400, "writing over a deleted page")
	do("POST", "/s/deleted", ad, form("title", "Plough", "do", "restore"), ct...)
	if _, b = do("GET", "/s/search?q=three&all", "", ""); !strings.Contains(b, "Plough") {
		t.Error("restored page not found by search")
	}
	w, _ = do("POST", "/s/deleted", ad, form("title", "Plough", "do", "hide", "rev", "1"), ct...)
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
		if w, _ = do("GET", "/s/search?all&q="+url.QueryEscape(q), "", ""); w.StatusCode != 200 {
			t.Errorf("search %q gives %d", q, w.StatusCode)
		}
	}
	if w, _ = do("GET", "/s/login?next=//evil.example", "", ""); w.StatusCode != 200 {
		t.Error("login page")
	}
	if _, b = do("GET", "/s/login?next=//evil.example", "", ""); strings.Contains(b, "evil") {
		t.Error("login sends people to another site")
	}
}

// hrefs gives the addresses of a page's links that start with start, as a browser would read them.
func hrefs(body, start string) (l []string) {
	for _, x := range strings.Split(body, ` href="`)[1:] {
		if h := html.UnescapeString(x[:strings.Index(x, `"`)]); strings.HasPrefix(h, start) {
			l = append(l, h)
		}
	}
	return
}

func TestLinksToAwkwardNames(t *testing.T) {
	s, do := setup(t)
	k := account(t, s, "ed", false)
	hash, _ := bcrypt.GenerateFromPassword([]byte("secret"), bcrypt.MinCost)
	if _, err := s.w.Exec(`update users set hash=? where name='ed'`, hash); err != nil {
		t.Fatal(err)
	}
	signIn := func(next string) string {
		f := url.Values{"name": {"ed"}, "password": {"secret"}, "next": {next}}
		w, _ := do("POST", "/s/login", "", f.Encode(), "Content-Type", "application/x-www-form-urlencoded")
		if w.StatusCode != 303 {
			t.Errorf("sign in for %q: %d", next, w.StatusCode)
		}
		return w.Header.Get("Location")
	}
	for i, title := range []string{"a//b", "/dev/zero", "x/", "//", "C++", "What?", "50% off", "100%25", "A & B", "vol.pdf/54", "\u00c9tat", "a \"b\"", "../up"} {
		w, body := do("PUT", pageURL(title), k, "# T\nbody\n")
		if w.StatusCode != 204 {
			t.Errorf("save %q: %d %s", title, w.StatusCode, body)
			continue
		}
		if p, err := s.find(title); err != nil || p.Title != title {
			t.Errorf("stored %q as %q (%v)", title, p.Title, err)
		}
		from := fmt.Sprint("/w/Linking", i)
		do("PUT", from, k, "[["+title+"]]\n")
		w, b := do("GET", w.Header.Get("X-Page"), "", "")
		if w.StatusCode != 200 || !strings.Contains(b, "body") {
			t.Errorf("read %q: %d", title, w.StatusCode)
		}
		if l := hrefs(b, "/s/list/links/"); len(l) != 1 {
			t.Errorf("%q: links to all links: %q", title, l)
		} else if w, b := do("GET", l[0], "", ""); w.StatusCode != 200 || !strings.Contains(b, `href="`+from+`"`) {
			t.Errorf("%q: %s gives %d without the page that links here", title, l[0], w.StatusCode)
		}
		l := hrefs(b, "/s/login")
		if len(l) == 0 {
			t.Errorf("%q: no link to sign in", title)
		}
		for _, x := range l {
			u, _ := url.Parse(x)
			if to := signIn(u.Query().Get("next")); to != pageURL(title) {
				t.Errorf("%q: signing in leads to %s, not %s", title, to, pageURL(title))
			}
		}
		w, _ = do("GET", pageURL(title)+"?edit", "", "")
		u, _ := url.Parse(w.Header.Get("Location"))
		if to := signIn(u.Query().Get("next")); to != pageURL(title)+"?edit" {
			t.Errorf("%q: signing in to edit leads to %s", title, to)
		}
	}
	for i, tag := range []string{"C#", "why?", "a//b", "/top", "50%", "Old tools", "farm/tools"} {
		page := fmt.Sprint("/w/Tagged", i)
		do("PUT", page, k, "---\ntags:\n  - "+tag+"\n---\nbody\n")
		_, b := do("GET", page, "", "")
		_, b, _ = strings.Cut(b, "</nav>")                                          // which has a link to all tags
		if l := append(hrefs(b, "/s/list/tag/"), hrefs(b, "/t/")...); len(l) != 1 { // the module tags has the second address
			t.Errorf("tag %q: links %q", tag, l)
		} else if w, b := do("GET", l[0], "", ""); w.StatusCode != 200 || !strings.Contains(b, `href="`+page+`"`) {
			t.Errorf("tag %q: %s gives %d without its page", tag, l[0], w.StatusCode)
		}
	}
	// Whatever next says, signing in stays on this wiki. Browsers read a backslash as a slash.
	for _, next := range []string{"", "//evil.example", "https://evil.example/w/", `/\evil.example`, `/w/../\evil.example`, "/w/..//evil.example",
		`/w/x/../../\evil.example`, "/w/%2e%2e//evil.example", "/w/..%5Cevil.example", "/w/../%5Cevil.example", "/w/%zz", "/w/\t/evil.example"} {
		to := signIn(next)
		if to != "/" && !strings.HasPrefix(to, "/w/") || strings.ContainsAny(to, `\`) {
			t.Errorf("next=%q leads to %q", next, to)
		}
	}
}

func TestExists(t *testing.T) {
	s, do := setup(t)
	ed := account(t, s, "ed", false)
	do("PUT", "/w/Plough", ed, "x")
	_, b := do("POST", "/s/exists", "", "t=plough&t=Plow&t=Scots_plough", "Content-Type", "application/x-www-form-urlencoded")
	if strings.TrimSpace(b) != `["Plow","Scots_plough"]` {
		t.Errorf("missing pages: got %s", b)
	}
}

func TestTableLinks(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)
	do("PUT", "/w/concepts/transformer", ann, "# Transformer\n\n## Parts\n")
	do("PUT", "/w/Table", ann, "| A | B | C |\n| --- | --- | --- |\n| [[concepts/transformer|T1]] | [[concepts/transformer\\|T2]] | [[concepts/transformer#Parts|T3]] |\n")
	_, b := do("GET", "/w/Table", "", "")
	for _, want := range []string{`<a href="/w/concepts/transformer">T1</a>`, `<a href="/w/concepts/transformer">T2</a>`, `<a href="/w/concepts/transformer#Parts">T3</a>`} {
		if !strings.Contains(b, want) {
			t.Errorf("no %s in %s", want, b[strings.Index(b, "<table"):strings.Index(b, "</table")])
		}
	}
	if l := linksOf("| [[concepts/transformer\\|T2]] |"); len(l) != 1 || l[0] != "concepts/transformer" {
		t.Errorf("%q", l)
	}
}

// A page made with a fuller Naiad is readable here, and a save changes only what was edited.
const fuller = "---\nid: 7\ntags: [farm, Old_tools]\nsource: EB1\n---\n# Plough\n\n> [!infobox] Swing plough\n> ![[up.jpg]]\n> Made of: [[Ash|ash wood]]\n> Origin: Rotherham[^a]\n\nWords.[^a]\n\n![[up.jpg|440|right]]\n*A plough.*\n\n| A | B |\n| --- | --- |\n| [[Horse\\|T2]] | x |\n\n![[Tools]]\n\n<b>raw</b> and $x^2$ \n\n[^a]: Adam, *Ploughs*, 1808.\n"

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
	if w, b = do("GET", "/s/list/tag/old_tools", "", ""); w.StatusCode == 200 && !strings.Contains(b, "Plough") { // the module tags sends you to its own page
		t.Error("tag not found by its folded name")
	}
	for _, m := range modules {
		if m.Name == "images" || m.Name == "boxes" {
			return // these show the page in their own way
		}
	}
	_, b = do("GET", "/w/Plough", "", "")
	for _, x := range []string{`width="440"`, `ash wood</a><br`, `<a href="/w/Horse">T2</a>`, "Adam, <em>Ploughs</em>", "/w/Tools"} {
		if !strings.Contains(b, x) {
			t.Errorf("page lacks %s", x)
		}
	}
	if strings.Contains(b, "[!infobox]") {
		t.Error("callout mark is shown")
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
	origHash := noHash
	noHash, _ = bcrypt.GenerateFromPassword([]byte("x"), bcrypt.MinCost)
	t.Cleanup(func() {
		noHash = origHash
		wrong.Lock()
		wrong.n = map[string]int{}
		wrong.Unlock()
	})
	_, do := setup(t)
	form := []string{"Content-Type", "application/x-www-form-urlencoded", "X-Forwarded-For"}
	try := func(from string) int {
		w, _ := do("POST", "/s/login", "", "name=ann&password=no", append(form, from)...)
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
		{":::yes, I agree\n\nThe middle.\n\n:::\n\nThe end.", ":::yes, I agree", ""}, // a reply copied from a MediaWiki talk page
		{"---\nsource: EB1\n---\n# Plough\n\n> [!infobox]\n> Made of: ash\n> Origin: Rotherham\n\n![[up.jpg]]\n\n| a | b |\n| - | - |\n\n[[Ash]] is used.", "Ash is used.", "EB1"},
		{"# Plough\n\n> [!infobox] Plough\n> Made of: ash\n>\n> Origin: Rotherham\nThe text.", "The text.", ""},
		{"# Barley\n\n> [!infobox] Barley\n> Kingdom: Plants\n>\n> ![[b.jpg]]\n\n> [!contents]\n\nBarley is a grain.", "Barley is a grain.", ""},
		{"> [!Navbox]- Grains\n> [[Rye]]\n# Barley\nBarley is a grain.", "Barley is a grain.", ""},
		{"> [!infobox] Barley\n> Kingdom: Plants", "", ""},
		{"> [!note] Mind this\n\nBarley is a grain.", "> !note Mind this", ""},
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
		if _, b := do("GET", "/s/search?q="+q, "", ""); !strings.Contains(b, "The horse is an animal.") || strings.Contains(b, "wrote this") || strings.Contains(b, "pony") {
			t.Error(q, b)
		}
	}
	if first, _ := brief(text); first != "The horse is an animal." {
		t.Error(first)
	}
}

func count(s *Server, q string) (n int) { s.r.QueryRow(q).Scan(&n); return }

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

	do("POST", "/s/deleted", ad, "title=Plough&do=delete", "Content-Type", "application/x-www-form-urlencoded")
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

// Deleting a page takes two steps, away from the page itself, and can be undone.
func TestDeleteAndRestore(t *testing.T) {
	s, do := setup(t)
	ed, ad := account(t, s, "ed", false), account(t, s, "ad", true)
	do("PUT", "/w/Plough", ed, "one\n")
	form := []string{"Content-Type", "application/x-www-form-urlencoded"}
	if _, b := do("GET", "/w/Plough", ad, ""); strings.Contains(strings.ToLower(b), "delete") {
		t.Error("the page itself offers to delete it")
	}
	if _, b := do("GET", "/w/Plough?history", ed, ""); strings.Contains(b, "/s/deleted?delete") {
		t.Error("an editor is offered to delete")
	}
	if _, b := do("GET", "/w/Plough?history", ad, ""); !strings.Contains(b, `href="/s/deleted?delete=Plough"`) {
		t.Error("the history does not lead to deleting")
	}
	if w, _ := do("GET", "/s/deleted?delete=Plough", ed, ""); w.StatusCode != 403 {
		t.Error("an editor sees the question", w.StatusCode)
	}
	if w, b := do("GET", "/s/deleted?delete=Plough", ad, ""); w.StatusCode != 200 || !strings.Contains(b, `value="delete"`) {
		t.Error("no question before deleting", w.StatusCode)
	}
	if w, _ := do("GET", "/w/Plough", "", ""); w.StatusCode != 200 {
		t.Error("asking has deleted the page")
	}
	do("POST", "/s/deleted", ad, "title=Plough&do=delete", form...)
	if _, b := do("GET", "/w/Plough?raw", "", ""); strings.Contains(b, "one") {
		t.Error("a deleted page can be read")
	}
	if _, b := do("GET", "/w/Plough", ad, ""); !strings.Contains(b, `value="restore"`) {
		t.Error("an admin can't restore it")
	}
	do("POST", "/s/deleted", ad, "title=Plough&do=restore", form...)
	if _, b := do("GET", "/w/Plough?raw", "", ""); b != "one\n" {
		t.Errorf("restored: %q", b)
	}
	if n := len(s.mustSearch(t, "one")); n != 1 {
		t.Errorf("search finds %d after restoring", n)
	}
}

func (s *Server) mustSearch(t *testing.T, q string) (out []string) {
	rows, err := s.r.Query(`select p.id, p.title from pages p where p.id in (select rowid from search where search match ?)`, q)
	out, _, err = scanTitles(rows, err)
	if err != nil {
		t.Fatal(err)
	}
	return
}

func TestEmbedFallbackAndMediaFragments(t *testing.T) {
	s, _ := setup(t)
	cases := []struct {
		md   string
		want []string // any one matching suffices
		nope []string
	}{
		{"![[talk.webm|440]]", []string{`<a href="/w/talk.webm" class="new">talk.webm</a>`}, []string{">440<", "</a></a>"}},
		{"![[talk.webm#t=95|440]]", []string{`<a href="/w/talk.webm#t=95" class="new">talk.webm</a>`}, []string{">440<", "</a></a>"}},
		{"![[book.pdf|400|page=12]]", []string{`<a href="/w/book.pdf" class="new">book.pdf</a>`}, []string{"page=12", "</a></a>"}},
		{"![[sheet:Harvests]]", []string{`<a href="/w/sheet:Harvests" class="new">sheet:Harvests</a>`}, []string{"</a></a>"}},
		{"![[plough.jpg|440|right|crop=120,80,900,600]]", []string{`width="440"`, `style="width:440px"`}, []string{"crop="}},
		{"[[talk.webm#t=95,120|clip]]", []string{`<a href="/w/talk.webm#t=95,120" class="new">clip</a>`}, []string{"</a></a>"}},
		{"[[plough.jpg#xywh=pixel:120,80,900,600|handle]]", []string{`<a href="/w/plough.jpg#xywh=pixel:120,80,900,600" class="new">handle</a>`}, []string{"</a></a>"}},
	}
	for _, c := range cases {
		out, err := s.render(c.md)
		if err != nil {
			t.Fatalf("render(%q): %v", c.md, err)
		}
		got := string(out)
		matched := false
		for _, w := range c.want {
			if strings.Contains(got, w) {
				matched = true
				break
			}
		}
		if !matched {
			t.Errorf("render(%q) = %q, want one of %q", c.md, got, c.want)
		}
		for _, n := range c.nope {
			if strings.Contains(got, n) {
				t.Errorf("render(%q) = %q, should not contain %q", c.md, got, n)
			}
		}
	}
}

// Without a form for boxes, they show as lines.
func TestPlainBoxes(t *testing.T) {
	for in, want := range map[string]string{
		"A.\n\n> [!infobox] Plough\n> Made of: ash\n>\n> ![[x.jpg]]\nB.":  "A.\n\n\nPlough  \nMade of: ash  \n  \n![[x.jpg]]  \nB.",
		"> [!navbox]\n> Field: [[Plough]]\n\n> A quotation.\n> [!note] C": "\n  \nField: [[Plough]]  \n\n> A quotation.\n> [!note] C",
	} {
		if got := ready(in, true); got != want {
			t.Errorf("%q", got)
		}
	}
}

func TestTablePipeEscaping(t *testing.T) {
	s, _ := setup(t)
	s.save("Horse", "# Horse\n", "ann", "", 0)

	// Fenced code blocks must not have table-like lines mutated.
	md := "```md\n| [[Horse|Steed]] |\n| --- |\n```\n\n~~~md\n| [[Horse|Pony]] |\n| --- |\n~~~\n"
	out, err := s.render(md)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), `\|`) {
		t.Errorf("fenced code mutated: %s", out)
	}

	// Pipe-less GFM tables and tables indented inside lists must escape pipes inside wikilinks.
	for name, src := range map[string]string{
		"pipe-less":     "A | B\n--- | ---\n[[Horse|Steed]] | plain\n",
		"table in list": "- item\n\n    | a | b |\n    | --- | --- |\n    | [[Horse|Steed]] | plain |\n",
	} {
		out, err = s.render(src)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(out), `<td><a href="/w/Horse">Steed</a></td>`) || !strings.Contains(string(out), `<td>plain</td>`) {
			t.Errorf("%s broke link: %s", name, out)
		}
	}

	// Multi-pipe embeds inside table cells must not split the cell on later pipes.
	multi := "| Image | Note |\n| --- | --- |\n| ![[up.jpg|440|right]] | ok |\n"
	out, err = s.render(multi)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	hasEmbed := strings.Contains(got, `width="440"`) || strings.Contains(got, `width:440px`) || strings.Contains(got, `href="/w/up.jpg"`)
	if !hasEmbed || !strings.Contains(got, `<td>ok</td>`) || strings.Contains(got, `<td>440`) || strings.Contains(got, `<td>right`) {
		t.Errorf("multi-pipe embed in table split cell: %s", got)
	}
}

// A link to a page that exists is never shown as missing, whatever stands around it.
func TestLinksKnownToExist(t *testing.T) {
	s, _ := setup(t)
	for _, n := range []string{"Horse", "Plough"} {
		if _, _, err := s.save(n, "x\n", "ann", "", 0); err != nil {
			t.Fatal(err)
		}
	}
	for name, text := range map[string]string{
		"escaped backticks":           "\\`[[Horse]]\\`\n",
		"a backtick in two items":     "- 5` tall\n- [[Horse]]\n- 6` tall\n",
		"a backtick in two cells":     "| a | b | c |\n| --- | --- | --- |\n| 5` | [[Horse]] | 6` |\n",
		"a backtick in two labels":    "[[Horse|5` horse]] and [[Plough|6` plough]]\n",
		"an open fence in a list":     "- item\n\n  ```\n  code\n\n[[Horse]] after\n",
		"brackets in the words shown": "[[Horse|the [old] horse]]\n",
		"brackets in a section":       "[[Horse#a[1]|x]]\n",
	} {
		h, err := s.layOut(text)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(h), `href="/w/Horse`) || strings.Contains(string(h), `class="new"`) {
			t.Errorf("%s: %s", name, h)
		}
	}
}

func TestDuplicateHeadingSuppression(t *testing.T) {
	s, do := setup(t)
	ed := account(t, s, "ed", false)
	cases := []struct {
		title, text string
		want        bool
	}{
		{"CommentHead", "---\n# a yaml comment\ntags: a\n---\nBody text.\n", true},
		{"CodeHead", "```sh\n# not a heading\n```\nBody.\n", true},
		{"BoxHead", "> [!infobox] Box Title\n> # Box Heading\n\nBody.\n", true},
		{"OwnHead", "---\ntags: a\n---\n\n# Custom Title\nBody.\n", false},
	}
	for _, c := range cases {
		do("PUT", "/w/"+c.title, ed, c.text)
		_, b := do("GET", "/w/"+c.title, "", "")
		if got := strings.Contains(b, "<article><h1>"+c.title+"</h1>"); got != c.want {
			t.Errorf("%s: hasPageH1=%v, want %v", c.title, got, c.want)
		}
	}
}

func TestRedirectEdgeCases(t *testing.T) {
	s, do := setup(t)
	ed := account(t, s, "ed", false)
	do("PUT", "/w/Plough", ed, "# Plough\nbody\n")
	do("PUT", "/w/OldPlough", ed, "---\ntags: Redirect\n---\n![[pic.jpg]]\nSee [[Plough#Use|here]].\n")
	w, _ := do("GET", "/w/OldPlough", "", "")
	if w.StatusCode != 302 || w.Header.Get("Location") != "/w/Plough?redirect#Use" {
		t.Errorf("redirect: %d -> %q", w.StatusCode, w.Header.Get("Location"))
	}
	w, _ = do("GET", "/w/OldPlough?brief", "", "")
	if w.StatusCode != 302 || w.Header.Get("Location") != "/w/Plough?redirect&brief#Use" {
		t.Errorf("brief redirect: %d -> %q", w.StatusCode, w.Header.Get("Location"))
	}
}

func TestSnippetBoundaries(t *testing.T) {
	longWord := strings.Repeat("a", 120) + "needle tail"
	if sn := snippet(longWord, "needle"); !strings.Contains(sn, "needle") {
		t.Errorf("snippet clipped match with no preceding space: %q", sn)
	}
	spaced := strings.Repeat("word ", 25) + "needle tail"
	if sn := snippet(spaced, "needle"); strings.HasPrefix(sn, " ") || !strings.Contains(sn, "needle") {
		t.Errorf("snippet has bad boundary: %q", sn)
	}
}

func TestAdminUIAndDeletedList(t *testing.T) {
	s, do := setup(t)
	ed, ad := account(t, s, "ed", false), account(t, s, "ad", true)
	ct := []string{"Content-Type", "application/x-www-form-urlencoded"}

	do("PUT", "/w/Plough", ed, "v1\n")
	w, _ := do("GET", "/w/Plough?raw", "", "")
	do("PUT", "/w/Plough", ed, "v2\n", "If-Match", w.Header.Get("ETag"))

	_, hEd := do("GET", "/w/Plough?history", ed, "")
	_, hAd := do("GET", "/w/Plough?history", ad, "")
	if strings.Contains(hEd, `name="do" value="hide"`) {
		t.Error("editor sees hide button")
	}
	if strings.Count(hAd, `name="do" value="hide"`) != 1 {
		t.Errorf("admin history hide button count = %d, want 1", strings.Count(hAd, `name="do" value="hide"`))
	}

	w, _ = do("POST", "/s/deleted", ad, "title=Plough&do=hide&rev=1", ct...)
	if w.StatusCode != 303 || w.Header.Get("Location") != "/w/Plough?history" {
		t.Errorf("hide redirect: %d -> %q", w.StatusCode, w.Header.Get("Location"))
	}
	_, hAd = do("GET", "/w/Plough?history", ad, "")
	if !strings.Contains(hAd, `name="do" value="show"`) {
		t.Error("hidden rev lacks Show button")
	}

	do("POST", "/s/deleted", ad, "title=Plough&do=delete", ct...)
	if w, _ := do("GET", "/s/deleted", ed, ""); w.StatusCode != 403 {
		t.Errorf("editor GET /s/deleted: %d", w.StatusCode)
	}
	if w, b := do("GET", "/s/deleted", ad, ""); w.StatusCode != 200 || !strings.Contains(b, ">Plough<") {
		t.Errorf("admin GET /s/deleted: %d %q", w.StatusCode, b)
	}
	_, dAd := do("GET", "/w/Plough", ad, "")
	if strings.Contains(dAd, `?edit`) {
		t.Error("deleted page still shows Edit link")
	}
	w, _ = do("GET", "/w/Plough?edit", ad, "")
	if w.StatusCode != 303 || w.Header.Get("Location") != "/w/Plough" {
		t.Errorf("admin ?edit on deleted page: %d -> %q", w.StatusCode, w.Header.Get("Location"))
	}
}

func TestPreviewAndCSP(t *testing.T) {
	s, do := setup(t)
	ed := account(t, s, "ed", false)
	ct := []string{"Content-Type", "application/x-www-form-urlencoded"}

	if w, _ := do("POST", "/s/preview", "", "text=hi", ct...); w.StatusCode != 401 {
		t.Errorf("unauth preview: %d", w.StatusCode)
	}
	w, b := do("POST", "/s/preview", ed, url.Values{"text": {"hello **world**"}}.Encode(), ct...)
	if w.StatusCode != 200 || !strings.Contains(b, "<strong>world</strong>") {
		t.Errorf("preview: %d %q", w.StatusCode, b)
	}
	if !strings.Contains(w.Header.Get("Content-Security-Policy"), "font-src 'self' data:") {
		t.Errorf("CSP lacks font-src: %s", w.Header.Get("Content-Security-Policy"))
	}
	if w, _ := do("POST", "/s/preview", ed, url.Values{"text": {"---\ntags: x" + manyTags() + "\n---\n"}}.Encode(), ct...); w.StatusCode != 403 {
		t.Errorf("preview tooLarge: got %d, want 403", w.StatusCode)
	}
}

func TestFilesEndpoint(t *testing.T) {
	s, do := setup(t)
	// Without -files configured, /f/ always returns 404.
	if w, _ := do("GET", "/f/a.png", "", ""); w.StatusCode != 404 {
		t.Errorf("empty files dir: got %d, want 404", w.StatusCode)
	}
	dir := t.TempDir()
	s.files = dir
	if err := os.WriteFile(filepath.Join(dir, "pic.png"), []byte("PNGDATA"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "note.pdf"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, b := do("GET", "/f/pic.png", "", "")
	if w.StatusCode != 200 || b != "PNGDATA" || !strings.Contains(w.Header.Get("Cache-Control"), "max-age=") {
		t.Errorf("valid image: %d %q cc=%q", w.StatusCode, b, w.Header.Get("Cache-Control"))
	}
	for _, bad := range []string{"/f/note.pdf", "/f/..%2Fpic.png", `/f/sub\pic.png`, "/f/missing.jpg"} {
		if w, _ := do("GET", bad, "", ""); w.StatusCode != 404 {
			t.Errorf("GET %s: got %d, want 404", bad, w.StatusCode)
		}
	}
}

func TestLogoutAndFormSave(t *testing.T) {
	s, do := setup(t)
	ed := account(t, s, "ed", false)
	ct := []string{"Content-Type", "application/x-www-form-urlencoded"}

	// Browser form POST redirects to page; X-Editor POST returns 204.
	w, _ := do("POST", "/w/FormPage", ed, url.Values{"text": {"first\n"}, "base": {"0"}, "comment": {"init"}}.Encode(), ct...)
	if w.StatusCode != 303 || w.Header.Get("Location") != "/w/FormPage" {
		t.Errorf("form POST: %d -> %q", w.StatusCode, w.Header.Get("Location"))
	}
	base := strings.Trim(w.Header.Get("ETag"), `"`)
	w, _ = do("POST", "/w/FormPage", ed, url.Values{"text": {"second\n"}, "base": {base}}.Encode(), append(ct, "X-Editor", "1")...)
	if w.StatusCode != 204 || w.Header.Get("X-Page") != "/w/FormPage" {
		t.Errorf("editor POST: %d x-page=%q", w.StatusCode, w.Header.Get("X-Page"))
	}

	// Cookie auth works, then POST /s/logout deletes the session and clears the cookie.
	cookie := []string{"Cookie", "naiad=" + ed}
	if w, _ := do("GET", "/w/FormPage?edit", "", "", cookie...); w.StatusCode != 200 {
		t.Errorf("cookie edit before logout: %d", w.StatusCode)
	}
	w, _ = do("POST", "/s/logout", "", "", cookie...)
	if w.StatusCode != 303 || !strings.Contains(w.Header.Get("Set-Cookie"), "Max-Age=0") {
		t.Errorf("logout: %d cookie=%q", w.StatusCode, w.Header.Get("Set-Cookie"))
	}
	if w, _ := do("GET", "/w/FormPage?edit", "", "", cookie...); w.StatusCode != 303 {
		t.Errorf("cookie edit after logout should redirect to login, got %d", w.StatusCode)
	}
}

func TestBriefHTTPAndPagination(t *testing.T) {
	s, do := setup(t)
	ed := account(t, s, "ed", false)

	// ?brief on missing page returns 404.
	if w, _ := do("GET", "/w/NoSuch?brief", "", ""); w.StatusCode != 404 {
		t.Errorf("missing ?brief: %d", w.StatusCode)
	}
	// ?brief on existing page returns 4 lines and skips > [!infobox] callouts.
	do("PUT", "/w/Plough", ed, "---\nsource: EB1\n---\n> [!infobox] Plough\n> ignored\n\nA farm tool.\n")
	w, b := do("GET", "/w/Plough?brief", "", "")
	lines := strings.Split(strings.TrimSuffix(b, "\n"), "\n")
	if w.StatusCode != 200 || len(lines) != 4 || lines[0] != "Plough" || lines[1] != "A farm tool." || lines[3] != "EB1" {
		t.Errorf("?brief: %d %q", w.StatusCode, b)
	}

	// Canonical title redirect, root redirect, and invalid rev 404.
	if w, _ := do("GET", "/", "", ""); w.StatusCode != 302 || w.Header.Get("Location") != "/w/index" {
		t.Errorf("GET /: %d -> %q", w.StatusCode, w.Header.Get("Location"))
	}
	if w, _ := do("GET", "/w/plough", "", ""); w.StatusCode != 302 || w.Header.Get("Location") != "/w/Plough" {
		t.Errorf("canonical redirect: %d -> %q", w.StatusCode, w.Header.Get("Location"))
	}
	if w, _ := do("GET", "/w/Plough?rev=99999", "", ""); w.StatusCode != 404 {
		t.Errorf("bad rev: %d", w.StatusCode)
	}
	if !hasFixedPrefix("t:farm") {
		t.Error("hasFixedPrefix(t:farm) = false")
	}

	// Image width options never read caption numbers.
	for _, tc := range []struct {
		opts string
		want int
	}{
		{"right|440px", 440},
		{"thumb|220|cap", 220},
		{"Plate 4|1808", 0},
		{"Figure|3|440", 0},
	} {
		if got := imageWidth(tc.opts); got != tc.want {
			t.Errorf("imageWidth(%q) = %d, want %d", tc.opts, got, tc.want)
		}
	}

	// Safe <br> inside tables, image width options (never reading caption numbers), and blank line before callout box.
	h, err := s.render("| Taxon | Media |\n| --- | --- |\n| *A. obscurus*<br>Gray, 1828<br />code `<br>` | ![[up.jpg|right|440px]] ![[up.jpg|thumb|220|cap]] ![[up.jpg|Plate 4|1808]] ![[up.jpg|Figure|3|440]] |\n| Bad | <br onclick=\"x\"><script>alert(1)</script>ok |\n\nText above\n> [!infobox] Box Title\n> Made of: ash\n")
	if err != nil {
		t.Fatal(err)
	}
	hs := string(h)
	wants := []string{"<em>A. obscurus</em><br>", "<code>&lt;br&gt;</code>", "<p>Text above</p>"}
	if !hasModule("images") {
		wants = append(wants, `width="440"`, `width="220"`)
	}
	if !hasModule("boxes") {
		wants = append(wants, "<p>Box Title<br>")
	} else {
		wants = append(wants, "Box Title")
	}
	for _, want := range wants {
		if !strings.Contains(hs, want) {
			t.Errorf("rendered page missing %q:\n%s", want, hs)
		}
	}
	for _, nope := range []string{"onclick", "<script>", `width="1808"`, `width="3"`} {
		if strings.Contains(hs, nope) {
			t.Errorf("rendered page should not contain %q:\n%s", nope, hs)
		}
	}

	// Cursor pagination on tag listing (/t/many with tags module, /s/list/tag/many without)
	// and /s/list/links/Plough (> 200 pages triggers ?after= link).
	bulk := s.bulk()
	for i := range 205 {
		if err := bulk.add(fmt.Sprintf("P%03d", i), "---\ntags: many\n---\n[[Plough]]\n"); err != nil {
			t.Fatal(err)
		}
	}
	if err := bulk.done(); err != nil {
		t.Fatal(err)
	}
	tagList := "/s/list/tag/many"
	if hasModule("tags") {
		tagList = "/t/many"
	}
	for _, base := range []string{tagList, "/s/list/links/Plough"} {
		_, p1 := do("GET", base, "", "")
		idx := strings.Index(p1, `after=`)
		if idx < 0 {
			t.Fatalf("%s page 1 lacks More link", base)
		}
		after := p1[idx+len(`after=`):]
		after, _, _ = strings.Cut(after, `"`)
		_, p2 := do("GET", base+"?after="+after, "", "")
		if !strings.Contains(p2, "P204") || strings.Contains(p2, `after=`) {
			t.Errorf("%s page 2 unexpected: %q", base, p2)
		}
	}
}

func TestSignInName(t *testing.T) {
	s, do := setup(t)
	for name, password := range map[string]string{"ann": "one", "Bob": "two", "bob": "three"} {
		h, _ := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
		s.w.Exec(`insert into users values(?,?,0)`, name, string(h))
	}
	for _, x := range []struct{ name, password, as string }{{"ann", "one", "ann"}, {"Ann ", "one", "ann"}, {"Bob", "two", "Bob"}, {"bob", "three", "bob"}, {"Bob", "three", ""}, {"Ann", "two", ""}, {" ", "one", ""}} {
		w, _ := do("POST", "/s/login", "", url.Values{"name": {x.name}, "password": {x.password}}.Encode(), "Content-Type", "application/x-www-form-urlencoded")
		as := ""
		if c := w.Cookies(); len(c) > 0 {
			s.r.QueryRow(`select user from sessions where token=?`, hash(c[0].Value)).Scan(&as)
		}
		if as != x.as {
			t.Errorf("%q with %q: signed in as %q", x.name, x.password, as)
		}
	}
}
