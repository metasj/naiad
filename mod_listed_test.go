//go:build !no_listed && !no_subwikis && !no_cites

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestListed(t *testing.T) {
	st, err := open(t.TempDir()+"/w.db", 8)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: st, name: "Test"}
	h := s.handler()
	answer, kind := "BARLEY, a grain.\n\n== Use ==\nBeer.", "json"
	far := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch kind {
		case "json":
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			json.NewEncoder(w).Encode(map[string]any{"query": map[string]any{"pages": map[string]any{"7": map[string]any{"title": r.URL.Query().Get("t"), "extract": answer}}}})
		case "file":
			w.Header().Set("Content-Type", "application/pdf")
			w.Write([]byte("%PDF" + answer))
		case "away":
			http.Redirect(w, r, "https://elsewhere.invalid/", http.StatusFound)
		}
	}))
	defer far.Close()
	was := fetcher.Transport
	fetcher.Transport = far.Client().Transport
	defer func() { fetcher.Transport = was }()

	key := map[string]string{"": ""}
	for _, n := range []string{"ann", "mod"} {
		st.w.Exec(`insert into users values(?,'x',0)`, n)
		key[n], _ = s.newSession(n, time.Hour)
	}
	st.w.Exec(`insert into moderators values('mod')`)
	ask := func(who, method, path, form string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(form))
		if who != "" {
			r.Header.Set("Authorization", "Bearer "+key[who])
		}
		if form != "" {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String() + w.Header().Get("Location")
	}
	see := func(who, path string, want ...string) {
		t.Helper()
		_, b := ask(who, "GET", path, "")
		for _, w := range want {
			if no, ok := strings.CutPrefix(w, "!"); ok && strings.Contains(b, no) || !ok && !strings.Contains(b, w) {
				t.Errorf("%s: %q\n%s", path, w, b)
			}
		}
	}
	load := func(page, key, l string) int {
		t.Helper()
		n, left, err := st.loadListed(page, key, strings.NewReader(l))
		if err != nil || len(left) > 0 {
			t.Error(left, err)
		}
		return n
	}
	if _, _, err := st.loadListed("Eleventh", "eb11", strings.NewReader("Barley")); err == nil {
		t.Error("a list without a page")
	}
	st.save("Eleventh", "---\nkind: published\n---\n# Eleventh\n\nThe 11th edition.\n", "mod", "", 0)
	source := "---\nwork: \"Eleventh\"\nlabel: 11th Ed.\narticle: " + far.URL + "/wiki/1911/{}\nsearch: " + far.URL + "/find?q={}\ntext: " + far.URL + "/api?t={}\n---\n# Eleventh\n\nEncyclopædia, 1911.\n"
	if _, _, err := st.save("d/source/eb11", source, "ann", "", 0); err == nil && hasModule("sources") {
		t.Error("anyone can say where texts are fetched")
	}
	st.save("d/source/eb11", source, "mod", "", 0)
	if n := load("Eleventh", "eb11", "Barley\t3:405\nAALI, Mehemet\t1:2\tAali, Mehemet\nAdam & Eve\t1:9\nWheat\nBath\t3:1\t?Bath city\n"); n != 5 {
		t.Error(n)
	}

	// Listed: in the contents, in links, in the search box, in overviews.
	see("", "/w/Eleventh/Contents", "5 titles whose text is in another archive", `href="/w/Eleventh/Barley">Barley</a>`, "AALI, Mehemet")
	if have, _ := st.exist([]string{"eleventh/barley", "eleventh/rye"}, ""); !have["eleventh/barley"] || have["eleventh/rye"] {
		t.Error(have)
	}
	if l, _ := suggestListed(st, "eleventh/a"); strings.Join(l, ";") != "Eleventh/AALI, Mehemet;Eleventh/Adam & Eve" {
		t.Error(l)
	}
	see("", "/Barley", "in other archives", "/w/Eleventh/Barley")
	// Opened: nothing is stored.
	see("", "/w/Eleventh/Bath", "Look for it at", far.URL+"/find?q=Bath%20city")
	see("ann", "/w/Eleventh/Bath", "Start the page here", "!/listed/take")
	see("", "/w/Eleventh/Barley", "<h1>Barley</h1>", far.URL+"/wiki/1911/Barley", "vol. 3, p. 405", "Sign in", "!/listed/take")
	see("", "/w/Eleventh/Adam_%26_Eve", far.URL+"/wiki/1911/Adam%20%26%20Eve")
	see("ann", "/w/Eleventh/Barley", "Bring the text here")
	see("ann", "/w/Eleventh/Barley?edit", "# Barley", "[@eb11, 3:405]")
	if n := 0; st.r.QueryRow(`select count(*) from pages where title like 'Eleventh/%'`).Scan(&n) != nil || n != 0 {
		t.Error("stored", n)
	}
	// Taken up.
	take := "title=" + url.QueryEscape("Eleventh/Barley")
	if c, _ := ask("", "POST", "/listed/take", take); c != 403 {
		t.Error(c)
	}
	for _, kind = range []string{"file", "away"} {
		if c, b := ask("ann", "POST", "/listed/take", take); c != 502 {
			t.Error(kind, c, b)
		}
	}
	kind = "json"
	if c, b := ask("ann", "POST", "/listed/take", "title=Eleventh/Rye"); c != 404 {
		t.Error("not on the list", c, b)
	}
	if c, b := ask("ann", "POST", "/listed/take", take); c != 303 || !strings.HasSuffix(b, "/w/Eleventh/Barley") {
		t.Error(c, b)
	}
	see("", "/w/Eleventh/Barley?raw", "# Barley\n\n[@eb11, 3:405]\n\nBARLEY, a grain.\n\n## Use\nBeer.\n")
	see("", "/w/Eleventh/Barley", "Editors can clean it up here", far.URL+"/wiki/1911/Barley")
	see("", "/w/Eleventh/Contents", "1 pages · 4 titles")
	if _, b := ask("", "GET", "/w/Eleventh/Barley", ""); hasModule("sources") && (!strings.Contains(b, "11th Ed.</a>, vol. 3, p. 405.") || strings.Contains(b, "doc-endnotes")) {
		t.Error("no line above the title", b)
	}
	// Annotated: the text may not be copied.
	st.save("Yearbook", "# Yearbook\n", "mod", "", 0)
	st.save("d/source/yb", strings.Replace(source, "---\n", "---\ncopy: no\n", 1), "mod", "", 0)
	load("Yearbook", "yb", "Oats\t12\n")
	see("ann", "/w/Yearbook/Oats", "Write notes on it here", "!/listed/take")
	if c, b := ask("ann", "POST", "/listed/take", "title=Yearbook/Oats"); c != 303 || !strings.HasSuffix(b, "?edit") {
		t.Error("copied against the rule", c, b)
	}
	if _, _, err := st.save("Yearbook/Oats", "# Oats\n\n[@yb, 12]\n\nThe author means wild oats.\n", "ann", "", 0); err != nil {
		t.Error(err)
	}
	see("", "/w/Yearbook/Oats", "Notes on a text that is at", "wild oats")
	// A new list replaces the old one, and pages stay.
	load("Eleventh", "eb11", "Barley\t3:405\nRye\t23:950\n")
	see("", "/w/Eleventh/Contents", "Barley", "Rye", "!Wheat")
	if n, err := st.dropListed("Eleventh", 0); n != 2 || err != nil {
		t.Error(n, err)
	}
	see("", "/w/Eleventh/Barley", "a grain")
}

func TestOnlyPublicAddresses(t *testing.T) {
	if a := fill("https://a.org/w?p=Encyclopædia/{}", "Æ & b"); a != "https://a.org/w?p=Encyclop%C3%A6dia/%C3%86%20%26%20b" {
		t.Error(a)
	}
	for a, want := range map[string]bool{"127.0.0.1": false, "10.1.2.3": false, "169.254.169.254": false, "::1": false, "100.64.1.1": false, "fd00::1": false, "0.0.0.0": false, "208.80.154.224": true} {
		if isPublic(netip.MustParseAddr(a)) != want {
			t.Error(a)
		}
	}
	for l, want := range map[string]string{"http://a.org/{}": "", "https://a.org/": "", "https://{}.org/": "", "https://a.org/{}": "https://a.org/{}"} {
		if a := readArchive("---\ntext: " + l + "\n---\n"); a.Text != want {
			t.Error(l, a)
		}
	}
}

func hasModule(name string) bool {
	for _, m := range modules {
		if m.Name == name {
			return true
		}
	}
	return false
}

func TestTextOfPage(t *testing.T) {
	for page, want := range map[string]string{
		"<!DOCTYPE html><html><head><title>No</title><style>p{a<b}</style></head><body><p>One<br>two</p><script>if(a<b){}</script></body></html>":                                          "One\\\ntwo",
		`<div class="ws-noexport noprint"><a href="/x">Next <b>page</b></a></div><p><b>ALUM,</b> of the formula M<sub>2</sub>SO<sub>4</sub>, &amp;c. <a href="/y">See <i>Salt</i></a></p>`: "**ALUM,** of the formula M₂SO₄, &c. See *Salt*",
		`<h3>Use</h3><ul><li>dye</li><li>paper</li></ul><ol><li>a</li><li>b</li></ol>`:                                                                                                     "### Use\n\n- dye\n- paper\n\n1. a\n2. b",
		`<table><tr><th>Heat</th><th>Parts</th></tr><tr><td><p>0</p></td><td>&nbsp;2·62</td></tr></table>`:                                                                                 "| Heat | Parts |\n| --- | --- |\n| 0 | 2·62 |",
		`<p>Word<sup class="reference"><a href="#cite_note-1">[1]</a></sup>.</p><ol class="references"><li id="cite_note-1"><span class="mw-cite-backlink">^</span> The note.</li></ol>`:   "Word[^1].\n\n[^1]: The note.",
		`<p>1. not a list, *nor* [[this]] &lt;b&gt;</p><p># no</p>`:                                                                                                                        "1\\. not a list, \\*nor\\* \\[\\[this\\]\\] \\<b>\n\n\\# no",
		`<p>Not closed <i>at all`: "Not closed *at all*",
	} {
		if got, err := textOfPage(page); err != nil || got != want {
			t.Errorf("%q, not %q %v", got, want, err)
		}
	}
	for _, p := range []string{strings.Repeat("<div>", 200000), strings.Repeat("<b", 100000), strings.Repeat("<sup>", 400), "<p>\x02\x01"} {
		start := time.Now()
		textOfPage(p)
		if d := time.Since(start); d > 2*time.Second {
			t.Error("slow", d)
		}
	}
}
