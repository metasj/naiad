//go:build !no_history

package main

import (
	"bytes"
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestDatedHistory(t *testing.T) {
	s, err := open(filepath.Join(t.TempDir(), "w.db"), 8)
	if err != nil {
		t.Fatal(err)
	}
	in := func(l string) (int, int, int) {
		a, n, u, err := s.importHistory(strings.NewReader(l))
		if err != nil {
			t.Fatal(err)
		}
		return a, n, u
	}
	cur := func(want string) *Page {
		t.Helper()
		p, err := s.load("Kinross")
		if err != nil || strings.TrimSpace(p.Text) != want {
			t.Fatalf("current is %q, want %q (%v)", p.Text, want, err)
		}
		return p
	}
	second := `{"title":"Kinross","from":"1777-06-21","to":"1780-12-31","source":"EB2","text":"second zebra\n"}`
	first := `{"title":"Kinross","from":"1768-12-01","to":"1771-08-31","source":"EB1","text":"first walrus\n"}`
	in(second)
	if a, _, u := in(first); a != 1 || u != 1 {
		t.Fatal("an older text must go below", a, u)
	}
	p := cur("second zebra")
	if d := dated(s, p.Rev); d != "1780-12-31" {
		t.Error("date of the text: ", d)
	}
	if _, n, _ := in(first + "\n" + second); n != 2 {
		t.Fatal("the same file twice must add nothing")
	}
	if h, _, _ := s.search("walrus", 5, ""); len(h) != 0 {
		t.Fatal("older text is in the search index")
	}
	at := func(when string) string {
		rev, err := s.at(p.ID, when)
		if err != nil {
			return "none"
		}
		x, _, _ := s.text(rev)
		return strings.TrimSpace(x)
	}
	for when, want := range map[string]string{"1700": "none", "1771-08-30": "none", "1771": "first walrus", "1775": "first walrus", "1780-12-30": "first walrus", "1780": "second zebra", "2999": "second zebra"} {
		if g := at(when); g != want {
			t.Errorf("at %s: %q, want %q", when, g, want)
		}
	}
	// a correction keeps the date and does not change what earlier dates show
	if _, _, err := s.save("Kinross", "second zebra, mended", "ann", "", p.Rev, url.Values{"fix": {"1"}}); err != nil {
		t.Fatal(err)
	}
	p = cur("second zebra, mended")
	if at("1780") != "second zebra, mended" || at("1775") != "first walrus" {
		t.Error("correction has the wrong date")
	}
	in(`{"title":"Kinross","from":"1768-12-01","to":"1771-08-31","source":"EB1","text":"first walrus corrected\n"}`)
	if at("1775") != "first walrus corrected" {
		t.Error("corrected first edition not shown:", at("1775"))
	}
	cur("second zebra, mended")
	// modern writing stays on top of every import
	if _, _, err := s.save("Kinross", "modern", "ann", "", p.Rev); err != nil {
		t.Fatal(err)
	}
	in(`{"title":"Kinross","to":"1797-12-31","source":"EB3","text":"third\n"}`)
	p = cur("modern")
	if at("1800") != "third" {
		t.Error("third edition missing from its date")
	}
	l, _ := s.versions(p)
	if len(l) != 6 || !l[0].Current || l[1].Source != "EB3" || l[5].Source != "EB1" || l[2].Fixes == 0 {
		t.Errorf("history order: %+v", l)
	}
	// a copy made from the exported history is the same
	var b bytes.Buffer
	if n, err := s.exportHistory(&b); err != nil || n != 6 {
		t.Fatal(n, err)
	}
	c, _ := open(filepath.Join(t.TempDir(), "c.db"), 8)
	if a, _, _, err := c.importHistory(&b); err != nil || a != 6 {
		t.Fatal(a, err)
	}
	if x, _ := c.load("Kinross"); strings.TrimSpace(x.Text) != "modern" {
		t.Error("copy shows", x.Text)
	}
	if _, _, _, err := s.importHistory(strings.NewReader(`{"title":"X","to":"1784","text":"x"}`)); err == nil {
		t.Error("a bad date was accepted")
	}
	h := (&Server{Store: s, name: "t"}).handler()
	get := func(u string) (int, string) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, u, nil))
		return w.Code, w.Body.String()
	}
	for u, want := range map[string]string{"/w/Kinross?at=1775": "first walrus", "/w/Kinross?history": "EB3", "/w/Kinross": "modern"} {
		if c, b := get(u); c != 200 || !strings.Contains(b, want) {
			t.Errorf("%s: %d", u, c)
		}
	}
	if c, _ := get("/w/Kinross?at=1600"); c != 404 {
		t.Error("1600 should have nothing", c)
	}
	if g := string(diffHTML("a b <c>\n", "a x <c>\n", false)); !strings.Contains(g, "<del>b</del><ins>x</ins>") || strings.Contains(g, "<c>") {
		t.Error(g)
	}

	// a source text stays by itself; the combined text of the same date comes after it
	in(`{"id":"raaaaaaaaaa","title":"Usury","to":"1771-08-31","source":"EB1","text":"gain"}
{"id":"rbbbbbbbbbb","title":"Usury","to":"1784-09-18","source":"EB2","text":"law"}
{"id":"rcccccccccc","title":"Usury","to":"1784-09-18","combines":["raaaaaaaaaa","rbbbbbbbbbb"],"comment":"Combines raaaaaaaaaa <b> with rbbbbbbbbbb","text":"law and gain"}`)
	in(`{"title":"Usury","to":"1784-09-18","source":"EB2","text":"law, corrected"}`)
	u, _ := s.load("Usury")
	if l, _ = s.versions(u); strings.TrimSpace(u.Text) != "law and gain" || len(l) != 4 || l[0].Key != "rcccccccccc" || len(l[0].Combines) != 2 || l[0].Fixes != 0 || l[1].Fixes == 0 {
		t.Errorf("combined: %q %+v", u.Text, l)
	}
	for url, want := range map[string]string{
		"/w/Usury?at=1790":                           "Combined text. It was put together on",
		"/w/Usury?rev=raaaaaaaaaa":                   "gain",
		"/w/Usury?history":                           `Combines <a href="/v/raaaaaaaaaa">raaaaaaaaaa</a> &lt;b&gt;`,
		"/w/Usury?diff=raaaaaaaaaa&with=rcccccccccc": "the combined text of 1784",
	} {
		if c, b := get(url); c != 200 || !strings.Contains(b, want) {
			t.Errorf("%s: %d %s", url, c, b)
		}
	}
	in(`{"title":"Kinross","text":"a page without a date"}`)
	cur("modern")
	if _, b := get("/s/recent"); strings.Contains(b, "Usury") || !strings.Contains(b, "Kinross") {
		t.Error("recent changes should list edits, not imports")
	}
	if c, _ := get("/w/Kinross?rev=raaaaaaaaaa"); c != 404 {
		t.Error("another page's version was shown")
	}
	b.Reset()
	s.exportHistory(&b)
	if !strings.Contains(b.String(), `"id":"rcccccccccc","combines":["raaaaaaaaaa","rbbbbbbbbbb"]`) {
		t.Error("ids are not exported")
	}
	if _, n, _, err := s.importHistory(&b); err != nil || n != 10 {
		t.Error("its own export must add nothing", n, err)
	}
}

// Versions saved before the module came, or by a program without it, get their ids at the start.
func TestVersionIDs(t *testing.T) {
	f := filepath.Join(t.TempDir(), "w.db")
	s, _ := open(f, 8)
	s.w.Exec(`drop trigger revision_key_new`)
	s.save("A", "one", "ann", "", 0)
	if _, err := open(f, 8); err != nil {
		t.Fatal(err)
	}
	defer func(m []Module) { modules = m }(modules)
	modules = nil
	s.save("B", "two", "ann", "", 0)
	var n int
	if s.r.QueryRow(`select count(distinct key) from revisions`).Scan(&n); n != 2 {
		t.Error(n, "ids for 2 versions")
	}
}

// Corrections have the date of their text, one second later each time.
func TestCorrections(t *testing.T) {
	s, do := setup(t)
	bob := account(t, s, "bob", false)
	load := func(want int, l ...string) {
		t.Helper()
		if a, _, _, err := s.importHistory(strings.NewReader(strings.Join(l, "\n"))); err != nil || a != want {
			t.Fatal(a, "versions added, want", want, err)
		}
	}
	line := func(id, to, source, more, text string) string {
		return `{"id":"` + id + `","title":"War","from":"1770-01-01","to":"` + to + `","source":"` + source + `",` + more + `"text":"` + text + `\n"}`
	}
	first := line("raaaaaaaaaa", "1771-08-31", "EB1", "", "ware")
	file := []string{first, line("rbbbbbbbbbb", "1784-09-18", "EB2", "", "two"), line("rcccccccccc", "1784-09-18", "", `"combines":["raaaaaaaaaa","rbbbbbbbbbb"],`, "both"),
		line("r0000000001", "1771-08-31T00:00:01", "EB1", `"author":"Claude (cleanup)","comment":"Spelling",`, "war"), line("r0000000002", "1771-08-31T00:00:02", "EB1", "", "war, whole"),
		line("r0000000003", "1784-09-18T00:00:01", "EB2", "", "two, mended")}
	load(6, file...)
	load(0, file...)
	shows := func(q, want string) {
		t.Helper()
		if _, b := do("GET", "/w/War?raw&"+q, "", ""); strings.TrimSpace(b) != want {
			t.Errorf("%s shows %q, want %q", q, b, want)
		}
	}
	shows("at=1771", "war, whole")
	shows("at=1771-08-31", "war, whole")
	shows("", "both") // a corrected part does not cover the text joined from it
	load(1, line("r0000000004", "1784-09-18T00:00:01", "", `"combines":["r0000000002","r0000000003"],`, "both, mended"))
	shows("", "both, mended")
	if _, b := do("GET", "/s/recent", "", ""); strings.Contains(b, "War") {
		t.Error("loaded corrections are among the recent edits")
	}
	if _, b := do("GET", "/w/War?history", "", ""); !strings.Contains(b, "Claude (cleanup): Spelling") || !strings.Contains(b, "1771 + 2 s") {
		t.Error(b)
	}

	// an older text is corrected on the wiki
	if _, b := do("GET", "/w/War?rev=r0000000002", bob, ""); !strings.Contains(b, `href="/s/correct/r0000000002"`) {
		t.Error("no link to correct", b)
	}
	if w, _ := do("GET", "/s/correct/raaaaaaaaaa", bob, ""); w.Header.Get("Location") != "/s/correct/r0000000002" {
		t.Error("the newest correction is where to go on")
	}
	_, b := do("GET", "/s/correct/r0000000002", bob, "")
	if !strings.Contains(b, `action="/s/correct/r0000000002"`) || !strings.Contains(b, "war, whole") || strings.Contains(b, "data-title") {
		t.Error(b)
	}
	post := func(key, text string) (int, string) {
		w, _ := do("POST", "/s/correct/"+key, bob, url.Values{"text": {text}, "comment": {"By hand"}}.Encode(), "Content-Type", "application/x-www-form-urlencoded")
		return w.StatusCode, w.Header.Get("X-Page")
	}
	if c, to := post("r0000000002", "war, by hand"); c != 303 || !strings.HasPrefix(to, "/w/War?rev=r") {
		t.Error(c, to)
	}
	if c, _ := post("r0000000002", "war, too late"); c != 409 {
		t.Error("a lost correction", c)
	}
	shows("at=1771", "war, by hand")
	shows("", "both, mended")
	if h, _, _ := s.search("hand", 5, ""); len(h) != 0 {
		t.Error("an older text is in the search index")
	}
	p, _ := s.load("War")
	l, _ := s.versions(p)
	if len(l) != 8 || l[4].Asof != "1771-08-31T00:00:03" || l[4].Author != "bob" || l[4].From != "1770-01-01" || l[4].Prev != l[5].ID || l[5].Prev != l[6].ID {
		t.Errorf("%+v", l)
	}

	// a file made without knowing of it does not cover it
	load(0, line("r0000000005", "1771-08-31T00:00:03", "EB1", "", "war, by machine"), line("r0000000006", "1771-08-31T00:00:04", "EB1", "", "war, by machine again"))
	if len(clashes) != 1 {
		t.Error(clashes)
	}
	clear(clashes)
	load(0, line("r0000000007", "1771-08-31T00:00:04", "EB1", "", "war, by machine, later")) // a later second doesn't help
	clear(clashes)
	load(1, line("r0000000007", "1771-08-31T00:00:04", "EB1", `"after":"`+l[4].Key+`",`, "war, by machine, later")) // made from bob's
	load(0, first)                                                                                                  // the text itself is there already
	load(0, `{"title":"War","to":"1771-08-31","source":"EB1","text":"no time\n"}`)
	clear(clashes)
	shows("at=1771", "war, by machine, later")
}

// A correction made on the wiki stays in every newer text of a file, unless both changed the same words.
func TestKeptCorrections(t *testing.T) {
	const was = "One ])*ari passu* with tbis.\n\n## Next\n\nThe fecond part.\n"
	fixed := strings.Replace(was, "])*ari", "*pari", 1)
	clean := strings.Replace(strings.Replace(was, "tbis", "this", 1), "fecond", "second", 1)
	both := strings.Replace(clean, "])*ari", "*pari", 1)
	put := func(to, text string) string {
		b, _ := json.Marshal(Dated{Title: "Mind", From: "1886-01-01", To: to, Source: "EB9", Text: text, Comment: "Clean-up."})
		return string(b)
	}
	for name, x := range map[string]struct {
		file  []string
		added int
		want  string
	}{
		"no time":        {[]string{put("1886-12-31", clean)}, 1, both},
		"same second":    {[]string{put("1886-12-31T00:00:01", clean)}, 1, both},
		"later second":   {[]string{put("1886-12-31T00:00:02", clean)}, 1, both},
		"two steps":      {[]string{put("1886-12-31T00:00:01", strings.Replace(was, "tbis", "this", 1)), put("1886-12-31T00:00:02", clean)}, 2, both},
		"has it already": {[]string{put("1886-12-31T00:00:01", both)}, 1, both},
		"the old text":   {[]string{put("1886-12-31", was)}, 0, fixed},
		"same words":     {[]string{put("1886-12-31T00:00:02", strings.Replace(clean, "])*ari", "[*ari", 1))}, 0, fixed},
	} {
		t.Run(name, func(t *testing.T) {
			clear(clashes)
			clear(kept)
			defer clear(clashes)
			defer clear(kept)
			s, do := setup(t)
			bob := account(t, s, "bob", false)
			load := func() int {
				n, _, _, err := s.importHistory(strings.NewReader(strings.Join(x.file, "\n")))
				if err != nil {
					t.Fatal(err)
				}
				return n
			}
			s.importHistory(strings.NewReader(put("1886-12-31", was)))
			if w, b := do("PUT", "/w/Mind?fix=1", bob, fixed, "If-Match", revOf(s, "Mind")); w.StatusCode >= 300 {
				t.Fatal(w.Status, b)
			}
			if n := load(); n != x.added {
				t.Error(n, "added, want", x.added)
			}
			if _, b := do("GET", "/w/Mind?raw", "", ""); b != x.want {
				t.Errorf("shows %q", b)
			}
			if (len(clashes) == 1) != (name == "same words") {
				t.Error("clashes", clashes)
			}
			clear(clashes)
			if n := load(); n != 0 {
				t.Error("the same file again added", n)
			}
			clear(clashes)
			// another correction by hand, and the file's maker goes on without knowing of either
			p, _ := s.load("Mind")
			do("PUT", "/w/Mind?fix=1", bob, strings.Replace(p.Text, "One", "First", 1), "If-Match", revOf(s, "Mind"))
			x.file = []string{put("1886-12-31", strings.Replace(clean, "part.", "part, whole.", 1))}
			if n := load(); n != 1 {
				t.Error("second clean-up:", n)
			}
			if _, b := do("GET", "/w/Mind?raw", "", ""); b != strings.Replace(strings.Replace(both, "One", "First", 1), "part.", "part, whole.", 1) {
				t.Errorf("then shows %q", b)
			}
		})
	}
}

func revOf(s *Server, title string) string {
	p, _ := s.load(title)
	return strconv.FormatInt(p.Rev, 10)
}

func TestDiffPage(t *testing.T) {
	s, do := setup(t)
	bob := account(t, s, "bob", false)
	long := strings.Repeat("Many words stand here. ", 100)
	was := "---\ntags: [x]\n---\n# Mind\n\nFirst.\n\n## Senses\n\n" + long + "Here ])*ari passu* it is. " + long + "\n\n## Later\n\nLast words.\n"
	b, _ := json.Marshal(Dated{Title: "Mind", From: "1886-01-01", To: "1886-12-31", Source: "Ninth edition", Text: was})
	s.importHistory(strings.NewReader(string(b)))
	do("PUT", "/w/Mind?fix=1&comment=Typo", bob, strings.Replace(was, "])*ari", "*pari", 1), "If-Match", revOf(s, "Mind"))
	do("PUT", "/w/Plain", bob, "A page.\n")
	has := func(b string, want bool, l ...string) {
		t.Helper()
		for _, x := range l {
			if strings.Contains(b, x) != want {
				t.Errorf("%q: want %v in %s", x, want, b)
			}
		}
	}
	_, r := do("GET", "/s/recent", "", "")
	has(r, true, "Ninth edition, 1886</a>", ">changes</a>", "new page")
	m := regexp.MustCompile(`href="(/w/Mind\?diff=[^"]+)"`).FindStringSubmatch(r)
	if m == nil {
		t.Fatal(r)
	}
	at := html.UnescapeString(m[1])
	_, d := do("GET", at, "", "")
	has(d, true, "<b>bob</b>", " UTC", "In Ninth edition, 1886", "<del>])*ari</del><ins>*pari</ins>", "Under “Senses”")
	has(d, false, "First.", "Last words", "Older", "Tags and details")
	if n := strings.Count(d, "Many words"); n < 10 || n > 30 {
		t.Error(n, "sentences around the change")
	}
	_, d = do("GET", at+"&whole", "", "")
	has(d, true, "First.", "Last words", "Only the changes")

	p, _ := s.load("Mind")
	do("PUT", "/w/Mind", bob, strings.Replace(p.Text, "[x]", "[x, y]", 1), "If-Match", revOf(s, "Mind"))
	_, r = do("GET", "/s/recent", "", "")
	at = html.UnescapeString(regexp.MustCompile(`href="(/w/Mind\?diff=[^"]+)"`).FindStringSubmatch(r)[1])
	_, d = do("GET", at, "", "")
	has(d, true, "Tags and details", "y]", "Older text: Ninth edition, 1886")
	has(d, false, `<article class="edits">`)
}

// Whatever is left out, the pieces shown stay in order, and every tag closes.
func TestDiffPieces(t *testing.T) {
	gap := strings.Repeat("É stays as it was; ", 60)
	for _, x := range [][2]string{{"", "new\n"}, {"old\n", ""}, {"a\n" + gap, "b\n" + gap}, {gap + "\na\n", gap + "\nb\n"},
		{"a " + gap + " c " + gap + "\n\n## H\n\n" + gap + "e", "b " + gap + " d " + gap + "\n\n## H\n\n" + gap + "f"}, {strings.Repeat("漢", 900) + " a", strings.Repeat("漢", 900) + " b"}} {
		for _, whole := range []bool{true, false} {
			h := string(diffHTML(x[0], x[1], whole))
			for _, tag := range []string{"div", "span", "del", "ins", "p"} {
				if a, b := len(regexp.MustCompile("<"+tag+"[ >]").FindAllString(h, -1)), strings.Count(h, "</"+tag+">"); a != b {
					t.Errorf("%d <%s>, %d closed: %s", a, tag, b, h)
				}
			}
			if !utf8.ValidString(h) || !strings.Contains(h, "<del>") && !strings.Contains(h, "<ins>") {
				t.Error(h)
			}
			if whole && strings.Contains(h, "…") {
				t.Error("the whole page has gaps")
			}
		}
	}
	if h := diffHTML("same\n", "same\n", false); h != "" {
		t.Error(h)
	}
}

func TestEarlierPictures(t *testing.T) {
	s, do := setup(t)
	line := func(to, text string) string {
		return `{"title":"Eye","from":"1768-12-01","to":"` + to + `","source":"EB","text":"` + text + `"}` + "\n"
	}
	if _, _, _, err := s.importHistory(strings.NewReader(
		line("1771-08-31", `Old eye.\n\n![[iris.jpg|440]]\n*[[iris|The *iris*]]* ([[Plate I]], fig. 2)\n\n![[lens.png]]\n\n![[iris.jpg]]`) +
			line("1779-01-01", "Newer eye, no pictures.") + line("1797-01-01", "Newest eye."))); err != nil {
		t.Fatal(err)
	}
	_, b := do("GET", "/w/Eye", "", "")
	for _, x := range []string{"Newest eye.", "text of 1771</a>", "all 2 pictures", "Pictures from the text of 1771", "lens.png", "fig. 2"} {
		if !strings.Contains(b, x) {
			t.Error("missing", x)
		}
	}
	if strings.Contains(b, "Old eye") {
		t.Error("the older text shows")
	}
	for _, q := range []string{"?at=1771", "?at=1779", "?history"} {
		if _, b = do("GET", "/w/Eye"+q, "", ""); strings.Contains(b, `class="earlier"`) {
			t.Error("only the current version shows earlier pictures", q)
		}
	}
	if _, _, _, err := s.importHistory(strings.NewReader(line("1801-01-01", `Last eye.\n\n![[own.jpg]]`))); err != nil {
		t.Fatal(err)
	}
	if _, b = do("GET", "/w/Eye", "", ""); strings.Contains(b, `class="earlier"`) || !strings.Contains(b, "own.jpg") {
		t.Error("a text with its own pictures needs no others")
	}
}

func TestHistoryKeepsRules(t *testing.T) {
	t.Cleanup(func() { clear(leftOut) })
	s, _ := setup(t)
	line := func(title, text string) string {
		b, _ := json.Marshal(Dated{Title: title, To: "1771-12-31", Source: "Britannica", Text: text})
		return string(b) + "\n"
	}
	load := func(file string, added, same int) {
		t.Helper()
		if a, n, _, err := s.importHistory(strings.NewReader(file)); err != nil || a != added || n != same {
			t.Errorf("%d added, %d not, %v; want %d, %d", a, n, err, added, same)
		}
	}
	long := strings.Repeat("a line of Scotland\n", 70000) // 1.3 MB
	file := line("Plough", "---\r\ntags: farm\r\n---") + line("Too long", strings.Repeat("a", mostText)) + line("Scotland", long)
	load(file, 2, 1)
	load(file, 0, 3)
	if p, _ := s.load("Plough"); p.Text != "---\ntags: farm\n---\n" {
		t.Errorf("stored as %q", p.Text)
	}
	if _, err := s.load("Too long"); err == nil || leftOut["Too long, 1771-12-31"] != "a page can hold 2 MB of text" {
		t.Errorf("a text that is too long: %v, %v", err, leftOut)
	}

	// A text that an older load stored without its last line end is still the same text.
	load(line("Sap", "# Sap\nmoisture"), 1, 0)
	s.w.Exec(`update revisions set text=? where page=(select id from pages where title='Sap')`, pack("# Sap\nmoisture"))
	load(line("Sap", "# Sap\nmoisture"), 0, 1)
}

// Texts with many equal lines or words took minutes.
func TestAgainEqualLines(t *testing.T) {
	at := time.Now()
	for _, row := range []string{"| - |\n", "same "} {
		same := strings.Repeat(row, 3000)
		got, ok := again("a\n"+same+"\nz\n", "b\n"+same+"\nz\n", "a\n"+same+"\ny\n")
		if want := "b\n" + same + "\ny\n"; !ok || got != want {
			t.Errorf("%q: %v, %d bytes, not %d", row, ok, len(got), len(want))
		}
		old := strings.Repeat(row, 6000)
		again(old, "x"+old, old+"y")
	}
	if d := time.Since(at); d > 3*time.Second {
		t.Error("took", d)
	}
}
