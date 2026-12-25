//go:build !no_notes

package main

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

const farm = "---\nid: 7\ntags: farm\n---\n# Plough\nThe [[Scots plough|old plough]] turns the soil, and the soil is *very* heavy.\n\n- one [[Horse]]\n- two horses pull the soil\n\n| Crop | Page |\n| --- | --- |\n| Wheat | [[Seeds]] |\n"

func TestWording(t *testing.T) {
	for _, c := range []struct{ quote, words, want string }{
		{"The old plough turns the soil", "The ancient plough turns the soil", "[[Scots plough|ancient plough]] turns"},
		{"the soil is very heavy", "the soil is quite heavy", "*quite* heavy"},
		{"one Horse", "one Mare", "one [[Horse|Mare]]"},
		{"two horses pull", "two strong horses pull", "- two strong horses pull"},
		{"Wheat Seeds", "Rye Seeds", "| Rye | [[Seeds]] |"},
		{"and the soil is very heavy.", "and is very heavy.", "soil, and is *very* heavy."},
	} {
		e, ok := wording(farm, c.quote, c.words, 0)
		got, err := apply(farm, []Edit{e})
		if !ok || err != nil || !strings.Contains(got, c.want) || !strings.HasPrefix(got, "---\nid: 7\ntags: farm\n---\n") {
			t.Errorf("%q to %q: %v %v %+v", c.quote, c.words, ok, err, e)
		}
	}
	if e, ok := wording(farm, "the soil", "the earth", 2); !ok || !strings.Contains(e.New, "pull the earth") && !strings.Contains(e.New, "earth") {
		t.Errorf("third place: %+v", e)
	} else if got, _ := apply(farm, []Edit{e}); !strings.Contains(got, "horses pull the earth") {
		t.Errorf("third place changed the wrong words: %+v", e)
	}
	for _, c := range [][2]string{{"not on the page", "x"}, {"the soil", "the soil"}, {"", "x"}} {
		if _, ok := wording(farm, c[0], c[1], 0); ok {
			t.Errorf("%q should not give an edit", c)
		}
	}
}

func TestNotes(t *testing.T) {
	s, do := setup(t)
	ed, ann, ad := account(t, s, "ed", false), account(t, s, "ann", false), account(t, s, "ad", true)
	do("PUT", "/w/Plough", ed, farm)
	post := func(path, who string, kv ...string) (int, string, string) {
		v := url.Values{}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		w, b := do("POST", path, who, v.Encode(), "Content-Type", "application/x-www-form-urlencoded")
		return w.StatusCode, w.Header.Get("X-Note"), b
	}
	if c, _, _ := post("/note", "", "title", "Plough", "text", "x"); c != 401 {
		t.Error("comment without an account")
	}
	if c, _, _ := post("/note", ann, "title", "Plough", "text", " "); c != 400 {
		t.Error("empty comment")
	}
	_, id, _ := post("/note", ann, "title", "Plough", "text", "Is this <script>alert(1)</script> right?", "quote", "turns the soil")
	post("/note", ed, "title", "Plough", "text", "I think so", "parent", id)
	_, sug, _ := post("/note", ann, "title", "Plough", "kind", "suggestion", "quote", "one Horse", "words", "one Mare")
	_, b := do("GET", "/w/Plough", "", "")
	for _, x := range []string{"Is this", "I think so", "suggests a change", "Comments (2)", "<ins>"} {
		if !strings.Contains(b, x) {
			t.Errorf("page lacks %q", x)
		}
	}
	if strings.Contains(b, "<script>alert") {
		t.Error("script in a comment")
	}
	if _, b = do("GET", "/suggestions?json", "", ""); !strings.Contains(b, `"title":"Plough"`) {
		t.Error("suggestion not listed for agents")
	}
	if _, b = do("GET", "/recent", "", ""); !strings.Contains(b, "suggestion:") || !strings.Contains(b, "1 open suggestion<") {
		t.Error("recent changes lacks the suggestion")
	}
	_, b = do("GET", "/w/Plough?edit&note="+sug, ed, "")
	if !strings.Contains(b, "[[Horse|Mare]]") || !strings.Contains(b, "Suggestion by ann") {
		t.Error("the editor does not open with the edit made")
	}
	p, _ := s.load("Plough")
	text, _ := apply(p.Text, []Edit{{"[[Horse]]", "[[Horse|Mare]]"}})
	post("/w/Plough", ed, "text", text, "base", itoa(p.Rev), "note", sug)
	n, _ := s.note(atoi(sug))
	if n.State != "done" || n.ClosedBy != "ed" || n.Rev == p.Rev {
		t.Errorf("suggestion after the edit: %+v", n)
	}
	if c, _, _ := post("/note/"+id, ed, "do", "hide"); c != 403 {
		t.Error("comment hidden by an editor")
	}
	post("/note/"+id, ad, "do", "hide")
	if _, b = do("GET", "/w/Plough", ed, ""); strings.Contains(b, "Is this") || strings.Contains(b, "I think so") {
		t.Error("hidden comment is shown")
	}
	if _, b = do("GET", "/recent", "", ""); strings.Contains(b, "Is this") {
		t.Error("hidden comment in recent changes")
	}
	post("/note", ann, "title", "Plough", "kind", "suggestion", "text", "Say more about oxen")
	post("/admin", ad, "title", "Plough", "do", "delete")
	for _, path := range []string{"/recent", "/suggestions", "/suggestions?json", "/w/Plough"} {
		if _, b = do("GET", path, ed, ""); strings.Contains(b, "oxen") {
			t.Errorf("%s shows a comment on a deleted page", path)
		}
	}
}

func TestSameWording(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)
	do("PUT", "/w/Plough", ann, farm)
	leave := func(text string) *http.Response {
		w, _ := do("POST", "/note", ann, url.Values{"title": {"Plough"}, "kind": {"suggestion"}, "quote": {"very heavy"}, "words": {"very heavy"}, "text": {text}}.Encode(), "Content-Type", "application/x-www-form-urlencoded")
		return w
	}
	n, err := s.note(atoi(leave("How heavy is that?").Header.Get("X-Note")))
	if err != nil || n.Text != "How heavy is that?" || len(n.Edits) != 0 {
		t.Errorf("%+v %v", n, err)
	}
	if w := leave(""); w.StatusCode != 400 {
		t.Error("nothing said, yet kept", w.StatusCode)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
func atoi(s string) int64 { n, _ := strconv.ParseInt(s, 10, 64); return n }
