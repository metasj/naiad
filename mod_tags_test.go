//go:build !no_tags

package main

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestTags(t *testing.T) {
	s, do := setup(t)
	ed, ad := account(t, s, "ed", false), account(t, s, "ad", true)
	put := func(title, text string) {
		if w, b := do("PUT", pageURL(title), ed, text, "If-Match", tagRev(s, title)); w.StatusCode != 204 {
			t.Fatalf("%s: %d %s", title, w.StatusCode, b)
		}
	}
	put("Wheat", "---\ntags: [grain, Old_crops]\n---\nx [[tag:grain]] [[tag:nothing]]\n")
	put("Rye", "---\ntags: grain\n---\nx\n")
	put("Pea", "---\ntags: pulse\n---\nx\n")
	put("tag:grain", "---\ntags: crops\n---\n# Grain\n")
	put("tag:pulse", "---\ntags: crops\n---\n# Pulse\n")
	put("tag:crops", "---\ntags: farming\n---\n# Crops\n")
	_, b := do("GET", "/w/tag:grain", "", "")
	for _, x := range []string{`<a href="/w/tag:farming">farming</a> ›`, `<a href="/w/tag:crops">crops</a> <span class="dim"><`, `<b>grain</b> <span class="dim">2`, `<a href="/w/tag:pulse">pulse</a> <span class="dim">1`, ">Rye<", ">Wheat<"} {
		if !strings.Contains(b, x) {
			t.Errorf("tag page lacks %s", x)
		}
	}
	if _, b = do("GET", "/w/Wheat", "", ""); !strings.Contains(b, `<a href="/w/tag:grain">grain</a> (2)`) || !strings.Contains(b, `Old crops</a> (1)`) ||
		!strings.Contains(b, `href="/w/tag:nothing" class="new"`) || strings.Contains(b, `href="/w/tag:grain" class="new"`) {
		t.Error("tags at the foot of a page")
	}
	do("POST", "/admin", ad, "title=Rye&do=delete", "Content-Type", "application/x-www-form-urlencoded")
	put("Pea", "")
	for tag, n := range map[string]int{"grain": 1, "pulse": 0, "old crops": 1} {
		if x, err := s.tag(tag); err != nil || x.N != n {
			t.Errorf("%s counts %d, want %d (%v)", tag, x.N, n, err)
		}
	}
	put("tag:farming", "---\ntags: grain\n---\n") // a circle must not hang
	if w, _ := do("GET", "/w/tag:grain", "", ""); w.StatusCode != 200 {
		t.Error("tags in a circle")
	}
}

func TestStructuralTags(t *testing.T) {
	s, do := setup(t)
	ed := account(t, s, "ed", false)
	put := func(title, text string) {
		if w, b := do("PUT", pageURL(title), ed, text, "If-Match", tagRev(s, title)); w.StatusCode != 204 {
			t.Fatalf("%s: %d %s", title, w.StatusCode, b)
		}
	}
	put("tag:eb-1801", "---\ntags: structural\n---\n")
	put("tag:redirect", "---\ntags: [structural, not an article]\n---\n")
	put("Lyon", "---\ntags: [towns, France, EB-1801]\n---\nx\n")
	put("Lost", "---\ntags: [EB-1801]\n---\nx\n")
	put("Bare", "x\n")
	put("Lions", "---\ntags: redirect\n---\nSee [[Lyon]].\n")
	put("Book.pdf/3", "scan\n")
	if _, b := do("GET", "/w/Lyon", "", ""); !strings.Contains(b, `">France</a> (1)`) || strings.Contains(b, "eb-1801") || strings.Contains(b, "EB-1801") {
		t.Error("a reader sees the structural tag, or not the topic")
	}
	if _, b := do("GET", "/w/Lyon", ed, ""); !strings.Contains(b, `>eb-1801</a>`) {
		t.Error("an editor cannot find the structural tag")
	}
	if _, b := do("GET", "/tags", "", ""); strings.Contains(b, "eb-1801") || !strings.Contains(b, ">towns<") || !strings.Contains(b, "2 tags.") {
		t.Error("list of tags")
	}
	if _, b := do("GET", "/w/tag:eb-1801", "", ""); !strings.Contains(b, ">Lyon<") {
		t.Error("the page of a structural tag lists nothing")
	}
	_, b := do("GET", "/tags/orphans", "", "")
	for title, want := range map[string]bool{"Lost": true, "Bare": true, "Lyon": false, "Lions": false, "Book.pdf/3": false, "tag:eb-1801": false} {
		if strings.Contains(b, ">"+title+"<") != want {
			t.Errorf("orphans: %s should be there: %v", title, want)
		}
	}
}

func TestTagsOfOlderWiki(t *testing.T) {
	f := filepath.Join(t.TempDir(), "t.db")
	st, err := open(f, 8)
	if err != nil {
		t.Fatal(err)
	}
	st.save("A", "---\ntags: x\n---\n", "a", "", 0)
	st.save("tag:x", "---\ntags: up\n---\n", "a", "", 0)
	for _, q := range []string{`drop table tagcounts`, `drop table tagtree`, `drop trigger tags_in`, `drop trigger tags_out`, `drop trigger tagtree_out`,
		`update tags set tag='X'`, `insert into tags values('up',2)`} {
		if _, err := st.w.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	st.w.Close()
	st.r.Close()
	if st, err = open(f, 8); err != nil {
		t.Fatal(err)
	}
	v, err := st.tagView("x", 0)
	if err != nil || v.Tag.N != 1 || len(v.Pages) != 1 || v.Trees[0].Name != "up" || v.Trees[0].N != 0 {
		t.Errorf("after the upgrade: %+v %v", v, err)
	}
}

// What the basic program saves is put right when the module comes back.
func TestTagsAfterAbsence(t *testing.T) {
	f := filepath.Join(t.TempDir(), "t.db")
	st, _ := open(f, 8)
	p, _, _ := st.save("tag:x", "---\ntags: up\n---\n", "a", "", 0)
	all := modules
	modules = nil
	if _, _, err := st.save("tag:x", "---\ntags: other\n---\n", "a", "", p.Rev); err != nil {
		t.Fatal(err)
	}
	modules = all
	if err := st.startTags(); err != nil {
		t.Fatal(err)
	}
	v, err := st.tagView("x", 0)
	if err != nil || len(v.Trees) != 1 || v.Trees[0].Name != "other" {
		t.Errorf("%+v %v", v, err)
	}
	if x, _ := st.tag("other"); x.N != 0 {
		t.Error("a parent counted as a page")
	}
}

func tagRev(s *Server, title string) string {
	if p, err := s.find(title); err == nil {
		return strconv.FormatInt(p.Rev, 10)
	}
	return "0"
}
