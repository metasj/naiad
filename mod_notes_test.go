//go:build !no_notes

package main

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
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
	if c, _, _ := post("/s/note", "", "title", "Plough", "text", "x"); c != 401 {
		t.Error("comment without an account")
	}
	if c, _, _ := post("/s/note", ann, "title", "Plough", "text", " "); c != 400 {
		t.Error("empty comment")
	}
	_, id, _ := post("/s/note", ann, "title", "Plough", "text", "Is this <script>alert(1)</script> right?", "quote", "turns the soil")
	post("/s/note", ed, "title", "Plough", "text", "I think so", "parent", id)
	_, sug, _ := post("/s/note", ann, "title", "Plough", "kind", "suggestion", "quote", "one Horse", "words", "one Mare")
	_, b := do("GET", "/w/Plough", "", "")
	for _, x := range []string{"Is this", "I think so", `<i class="tag">correction</i>`, "Comments (2)", "<ins>"} {
		if !strings.Contains(b, x) {
			t.Errorf("page lacks %q", x)
		}
	}
	if strings.Contains(b, "<script>alert") {
		t.Error("script in a comment")
	}
	if _, b = do("GET", "/s/todo/suggestions?json", "", ""); !strings.Contains(b, `"title":"Plough"`) {
		t.Error("suggestion not listed for agents")
	}
	if _, b = do("GET", "/s/recent", "", ""); !strings.Contains(b, "correction:") || !strings.Contains(b, "1 open correction<") {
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
	if c, _, _ := post("/s/note/"+id, ed, "do", "hide"); c != 403 {
		t.Error("comment hidden by an editor")
	}
	post("/s/note/"+id, ad, "do", "hide")
	if _, b = do("GET", "/w/Plough", ed, ""); strings.Contains(b, "Is this") || strings.Contains(b, "I think so") {
		t.Error("hidden comment is shown")
	}
	if _, b = do("GET", "/s/recent", "", ""); strings.Contains(b, "Is this") {
		t.Error("hidden comment in recent changes")
	}
	post("/s/note", ann, "title", "Plough", "kind", "suggestion", "text", "Say more about oxen")
	post("/s/accounts/deleted", ad, "title", "Plough", "do", "delete")
	for _, path := range []string{"/s/recent", "/s/todo/suggestions", "/s/todo/suggestions?json", "/w/Plough"} {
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
		w, _ := do("POST", "/s/note", ann, url.Values{"title": {"Plough"}, "kind": {"suggestion"}, "quote": {"very heavy"}, "words": {"very heavy"}, "text": {text}}.Encode(), "Content-Type", "application/x-www-form-urlencoded")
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

func TestHighlightSurvival(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)
	v1 := "# Farming\n\nThe first plough was wooden and light.\n\nIn Scotland, the second plough turned heavy clay soil.\n\nA third paragraph talks about barley and oats in autumn.\n"
	w, _ := do("PUT", "/w/Farming", ann, v1)
	rev1 := strings.Trim(w.Header.Get("ETag"), `"`)

	postNote := func(quote string, nth int, text string) int64 {
		v := url.Values{"title": {"Farming"}, "quote": {quote}, "nth": {strconv.Itoa(nth)}, "text": {text}}
		w, _ := do("POST", "/s/note", ann, v.Encode(), "Content-Type", "application/x-www-form-urlencoded")
		if w.StatusCode != 303 {
			t.Fatalf("post note %q: %d", quote, w.StatusCode)
		}
		return atoi(w.Header.Get("X-Note"))
	}

	// Comment on the 2nd "plough" (nth=1), a phrase in paragraph 3, and a phrase we will partially edit.
	idSecond := postNote("plough", 1, "Which model of plough?")
	idMoved := postNote("barley and oats", 0, "Check crop list")
	idEdited := postNote("turned heavy clay soil", 0, "How deep?")

	// Edit 1: add a new sentence with "plough" at the top (the classic drift bug),
	// wrap "barley and oats" in bold and move paragraph 3 above paragraph 2,
	// and tweak "heavy" -> "dense" in the edited phrase.
	v2 := "# Farming\n\nEvery iron plough needs regular sharpening.\n\nThe first plough was wooden and light.\n\nA third paragraph talks about **barley and oats** in autumn.\n\nIn Scotland, the second plough turned dense clay soil.\n"
	w, _ = do("PUT", "/w/Farming", ann, v2, "If-Match", `"`+rev1+`"`)
	if w.StatusCode != 204 {
		t.Fatalf("save v2: %d", w.StatusCode)
	}
	rev2 := strings.Trim(w.Header.Get("ETag"), `"`)

	nSecond, _ := s.note(idSecond)
	if nSecond.Status != "ok" || nSecond.AnchorNth != 2 || v2[nSecond.FromPos:nSecond.ToPos] != "plough" || !strings.Contains(nSecond.Prefix, "second") {
		t.Errorf("2nd plough drifted: %+v slice=%q", nSecond, v2[nSecond.FromPos:nSecond.ToPos])
	}
	nMoved, _ := s.note(idMoved)
	if nMoved.Status != "ok" || nMoved.Exact != "barley and oats" || !strings.Contains(v2[nMoved.FromPos:nMoved.ToPos], "barley and oats") {
		t.Errorf("moved/bolded highlight failed: %+v", nMoved)
	}
	nEdited, _ := s.note(idEdited)
	if nEdited.Status != "edited" || nEdited.Exact != "turned dense clay soil" || nEdited.WasRev != atoi(rev1) {
		t.Errorf("edited highlight unexpected: %+v", nEdited)
	}

	// Edit 2: delete the entire paragraph containing the 2nd plough.
	// Must NOT silently jump to "plough" in another paragraph.
	v3 := "# Farming\n\nEvery iron plough needs regular sharpening.\n\nThe first plough was wooden and light.\n\nA third paragraph talks about **barley and oats** in autumn.\n"
	w, _ = do("PUT", "/w/Farming", ann, v3, "If-Match", `"`+rev2+`"`)
	if w.StatusCode != 204 {
		t.Fatalf("save v3: %d", w.StatusCode)
	}
	rev3 := strings.Trim(w.Header.Get("ETag"), `"`)

	nSecond, _ = s.note(idSecond)
	if nSecond.Status != "removed" || nSecond.WasRev != atoi(rev2) || nSecond.FromPos != 0 || nSecond.ToPos != 0 {
		t.Errorf("deleted highlight should be removed with was_rev=%s, got %+v", rev2, nSecond)
	}
	_, html := do("GET", "/w/Farming", "", "")
	if !strings.Contains(html, "The commented text was removed.") || !strings.Contains(html, "?rev="+rev2) {
		t.Errorf("page HTML lacks removed notice with rev link:\n%s", html)
	}
	if strings.Contains(html, fmt.Sprintf(`id="note-%d" data-quote=`, idSecond)) {
		t.Error("removed note still emits data-quote")
	}

	// Edit 3: revert back to v2; the removed highlight revives cleanly on the right "plough".
	w, _ = do("PUT", "/w/Farming", ann, v2, "If-Match", `"`+rev3+`"`)
	if w.StatusCode != 204 {
		t.Fatalf("save v4: %d", w.StatusCode)
	}
	nSecond, _ = s.note(idSecond)
	if nSecond.Status != "ok" || nSecond.AnchorNth != 2 || !strings.Contains(nSecond.Prefix, "second") {
		t.Errorf("revived highlight wrong: %+v", nSecond)
	}
}

func TestHighlightBackfillAndCatchUp(t *testing.T) {
	s, do := setup(t)
	v1 := "# Wheat\n\nEarly wheat ripens in July.\n\nWinter wheat survives the frost.\n"
	p1, _, err := s.save("Wheat", v1, "ann", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	// Insert a legacy comment row directly (no note_anchors row, as from an older Naiad).
	res, err := s.w.Exec(`insert into notes(page,parent,time,author,suggestion,text,quote,nth,rev) values(?,0,1,'ann',0,'Check month','wheat',1,?)`, p1.ID, p1.Rev)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()

	// Simulate an external save (e.g. Naiad Light without mod/notes) adding "wheat" above.
	v2 := "# Wheat\n\nSpring wheat is sown in March.\n\nEarly wheat ripens in July.\n\nWinter wheat survives the frost.\n"
	tx, err := s.w.Begin()
	if err != nil {
		t.Fatal(err)
	}
	r2, err := tx.Exec(`insert into revisions(page,time,author,comment,size,text) values(?,2,'ann','',?,?)`, p1.ID, len(v2), pack(v2))
	if err != nil {
		t.Fatal(err)
	}
	rev2, _ := r2.LastInsertId()
	tx.Exec(`update pages set rev=? where id=?`, rev2, p1.ID)
	tx.Commit()

	// Viewing the page catches up the legacy note without drifting onto "Early wheat".
	_, html := do("GET", "/w/Wheat", "", "")
	if !strings.Contains(html, `data-quote="wheat" data-nth="2"`) {
		t.Errorf("caught-up legacy highlight did not shift nth to 2:\n%s", html)
	}
	n, _ := s.note(id)
	if n.Status != "ok" || n.AnchorNth != 2 || !strings.Contains(n.Prefix, "Winter") {
		t.Errorf("legacy note anchor wrong: %+v", n)
	}
}

func TestNotesStage2MarkupAndAssets(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)
	do("PUT", "/w/Plough", ann, farm)
	for _, kv := range []url.Values{
		{"title": {"Plough"}, "quote": {"turns the soil"}, "text": {"Is this clay?"}},
		{"title": {"Plough"}, "kind": {"suggestion"}, "quote": {"one Horse"}, "words": {"one Mare"}, "text": {"Use Mare"}},
	} {
		w, _ := do("POST", "/s/note", ann, kv.Encode(), "Content-Type", "application/x-www-form-urlencoded")
		if w.StatusCode != 303 {
			t.Fatalf("post note: %d", w.StatusCode)
		}
	}
	_, html := do("GET", "/w/Plough", "", "")
	for _, want := range []string{
		`<div id="open">`,
		`data-kind="comment" data-author="ann" data-quote="turns the soil"`,
		`data-kind="suggestion" data-author="ann" data-quote="one Horse"`,
		`main.with-margin`,
		`#note-sheet`,
		`#note-pick`,
		`#note-bar`,
		`.note-mark`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	w, js := do("GET", "/s/static/app.js", "", "")
	if w.StatusCode != 200 {
		t.Fatalf("/s/static/app.js: %d", w.StatusCode)
	}
	for _, want := range []string{"layoutMargin", "note-sheet", "note-pick", "notes-quiet", "note-mark"} {
		if !strings.Contains(js, want) {
			t.Errorf("/s/static/app.js lacks %q", want)
		}
	}
}

func TestNotesStep3EditorMarks(t *testing.T) {
	s, do := setup(t)
	ed := account(t, s, "ed", false)
	// Page without comments should not emit #note-marks.
	do("PUT", "/w/Quiet", ed, "# Quiet\n\nNo notes here.\n")
	if _, b := do("GET", "/w/Quiet?edit", ed, ""); strings.Contains(b, `id="note-marks"`) {
		t.Error("page without comments emitted #note-marks")
	}

	// Page with YAML frontmatter and 4-byte emoji (2 UTF-16 units) before the quote.
	doc := "---\ntags: crop\n---\n# Harvest 🌾\n\nThe café plough turns soil.\n"
	do("PUT", "/w/Harvest", ed, doc)
	post := func(kv ...string) string {
		v := url.Values{}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		w, _ := do("POST", "/s/note", ed, v.Encode(), "Content-Type", "application/x-www-form-urlencoded")
		if w.StatusCode != 303 {
			t.Fatalf("post note: %d", w.StatusCode)
		}
		return w.Header.Get("X-Note")
	}
	id := post("title", "Harvest", "quote", "plough turns", "text", "Check depth")
	post("title", "Harvest", "parent", id, "text", "Will check")

	_, html := do("GET", "/w/Harvest?edit", ed, "")
	if !strings.Contains(html, `id="note-marks"`) || !strings.Contains(html, `Check depth`) {
		t.Fatalf("edit HTML lacks #note-marks:\n%s", html)
	}
	// Verify UTF-16 offsets in body ("# Harvest 🌾\n\nThe café plough turns soil.\n"):
	// "# Harvest " (10) + "🌾" (2 UTF-16 units) + "\n\nThe café " (11) = 23; len("plough turns") = 12 -> [23, 35).
	if !strings.Contains(html, `&#34;from&#34;:23,&#34;to&#34;:35`) || !strings.Contains(html, `&#34;replies&#34;:1`) {
		t.Errorf("unexpected UTF-16 offsets or reply count in #note-marks:\n%s", html)
	}
}

func TestNotesStep4InboxAndW3C(t *testing.T) {
	s, do := setup(t)
	ann, ed, bo := account(t, s, "ann", false), account(t, s, "ed", false), account(t, s, "bo", false)
	do("PUT", "/w/Field", ed, "# Field\n\nFirst words sit at start, then clay soil follows.\n")

	post := func(who string, kv ...string) string {
		v := url.Values{}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		w, _ := do("POST", "/s/note", who, v.Encode(), "Content-Type", "application/x-www-form-urlencoded")
		if w.StatusCode != 303 {
			t.Fatalf("post note: %d", w.StatusCode)
		}
		return w.Header.Get("X-Note")
	}

	// ann starts thread on first word (tests TextPositionSelector start:0) and suggestion on clay soil.
	t1 := post(ann, "title", "Field", "quote", "Field", "text", "Title check")
	t2 := post(ann, "title", "Field", "kind", "suggestion", "quote", "clay soil", "text", "Specify wet clay")
	// ed replies to t1, then bo joins t1 after ed (ed should see bo's reply, not his own; ann sees both).
	post(ed, "title", "Field", "parent", t1, "text", "Looks right to me")
	post(bo, "title", "Field", "parent", t1, "text", "Agreed with ed")
	// ann replies to herself (should NOT appear in ann's replies-to-you).
	post(ann, "title", "Field", "parent", t1, "text", "Thanks both")

	// Anonymous /s/mine/replies redirects to login; anonymous /s/mine/replies?json returns 400; /s/mine/replies?user=ann&json works publicly.
	if w, _ := do("GET", "/s/mine/replies", "", ""); w.StatusCode != 303 {
		t.Errorf("anon /s/mine/replies status=%d, want 303", w.StatusCode)
	}
	if w, _ := do("GET", "/s/mine/replies?json", "", ""); w.StatusCode != 400 {
		t.Errorf("anon /s/mine/replies?json status=%d, want 400", w.StatusCode)
	}
	w, body := do("GET", "/s/mine/replies?user=ann&json", "", "")
	if w.StatusCode != 200 || !strings.Contains(body, `"Looks right to me"`) || !strings.Contains(body, `"Agreed with ed"`) || strings.Contains(body, `"Thanks both"`) {
		t.Errorf("ann inbox JSON unexpected (%d):\n%s", w.StatusCode, body)
	}
	for _, want := range []string{`"/w/Field?raw"`, `"/w/Field?edit&note=` + t2 + `"`, `"/w/Field?format=w3c"`, `"/s/note/` + t1 + `"`, `"reply":"/s/note"`} {
		if !strings.Contains(body, want) {
			t.Errorf("inbox JSON lacks actionable link %q:\n%s", want, body)
		}
	}
	// ed joined t1 before bo replied, so ed's inbox includes bo's reply and ann's follow-up, not ed's own reply.
	_, edJSON := do("GET", "/s/mine/replies?json", ed, "")
	if !strings.Contains(edJSON, `"Agreed with ed"`) || !strings.Contains(edJSON, `"Thanks both"`) || strings.Contains(edJSON, `"Looks right to me"`) {
		t.Errorf("ed inbox JSON unexpected:\n%s", edJSON)
	}
	// HTML inbox renders cleanly for signed-in user.
	w, html := do("GET", "/s/mine/replies", ann, "")
	if w.StatusCode != 200 || !strings.Contains(html, "Replies for ann") || !strings.Contains(html, "Threads you follow") || !strings.Contains(html, "Looks right to me") {
		t.Errorf("ann inbox HTML unexpected (%d):\n%s", w.StatusCode, html)
	}

	// W3C Web Annotation JSON-LD export on /w/Field?format=w3c.
	w, w3c := do("GET", "/w/Field?format=w3c", "", "")
	if w.StatusCode != 200 || !strings.Contains(w.Header.Get("Content-Type"), "application/ld+json") {
		t.Fatalf("w3c export status=%d ct=%q", w.StatusCode, w.Header.Get("Content-Type"))
	}
	for _, want := range []string{
		`"@context":["http://www.w3.org/ns/anno.jsonld",{"naiad":"https://github.com/metasj/naiad/blob/main/FORMAT.md#"}]`,
		`"type":"AnnotationCollection"`,
		`"type":"AnnotationPage"`,
		`"total":5`,
		`"type":"TextQuoteSelector"`,
		`"type":"TextPositionSelector","start":0,"end":5`,
		`"motivation":"editing"`,
		`"motivation":"replying"`,
		`#note-` + t1,
		`#note-` + t2,
	} {
		if !strings.Contains(w3c, want) {
			t.Errorf("w3c JSON-LD lacks %q:\n%s", want, w3c)
		}
	}
}

func TestNotesReviewRegressions(t *testing.T) {
	s, do := setup(t)
	ed, ad := account(t, s, "ed", false), account(t, s, "ad", true)
	post := func(who string, kv ...string) *Note {
		t.Helper()
		v := url.Values{}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		w, b := do("POST", "/s/note", who, v.Encode(), "Content-Type", "application/x-www-form-urlencoded")
		if w.StatusCode != 303 {
			t.Fatalf("post note: %d %s", w.StatusCode, b)
		}
		n, err := s.note(atoi(w.Header.Get("X-Note")))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}

	// 1. Hidden revision must not leak via comment anchor status.
	w, _ := do("PUT", "/w/Mill", ed, "# Mill\n\nThe owner lives at 12 Elm Street near the old mill.\n")
	hid := strings.Trim(w.Header.Get("ETag"), `"`)
	do("PUT", "/w/Mill", ed, "# Mill\n\nThe owner lives at some place near the old mill.\n", "If-Match", `"`+hid+`"`)
	v := url.Values{"title": {"Mill"}, "do": {"hide"}, "rev": {hid}}
	if w, _ := do("POST", "/s/accounts/deleted", ad, v.Encode(), "Content-Type", "application/x-www-form-urlencoded"); w.StatusCode != 303 {
		t.Fatalf("hide rev: %d", w.StatusCode)
	}
	right := post(ed, "title", "Mill", "quote", "lives at 12 Elm Street near the old mill", "text", "x", "rev", hid)
	wrong := post(ed, "title", "Mill", "quote", "lives at 13 Oak Street near the old mill", "text", "x", "rev", hid)
	if right.Status != wrong.Status {
		t.Errorf("hidden rev leak: right=%q wrong=%q", right.Status, wrong.Status)
	}

	// 2. A revision belonging to another page must not be taken as base.
	w1, _ := do("PUT", "/w/One", ed, "# One\n\nFirst.\n")
	do("PUT", "/w/Two", ed, "# Two\n\nSecond words.\n")
	if n := post(ed, "title", "Two", "quote", "Second words", "text", "x", "rev", strings.Trim(w1.Header.Get("ETag"), `"`)); n.Status != "ok" {
		t.Errorf("other page rev broke anchor: status=%q", n.Status)
	}

	// 3. A suggestion created against an older rev must edit the tracked sentence, not an inserted one.
	wp, _ := do("PUT", "/w/P", ed, "# P\n\nThe old plough is small.\n\nThe new plough is large.\n")
	base := strings.Trim(wp.Header.Get("ETag"), `"`)
	do("PUT", "/w/P", ed, "# P\n\nA plough is a tool.\n\nThe old plough is small.\n\nThe new plough is large.\n", "If-Match", `"`+base+`"`)
	ns := post(ed, "title", "P", "quote", "plough", "nth", "1", "prefix", "The old plough is small. The new ", "suffix", " is large.",
		"kind", "suggestion", "words", "tractor", "rev", base)
	p, _ := s.load("P")
	if got, _ := apply(p.Text, ns.Edits); !strings.Contains(got, "The new tractor is large.") {
		t.Errorf("suggestion changed wrong sentence:\n%s", got)
	}
}

// Someone who comments can tick "a correction", "a bug report", both or neither.
func TestNoteTags(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)
	do("PUT", "/w/Plough", ann, "The plough turns the soil.\n")
	post := func(kv ...string) string {
		f := url.Values{"title": {"Plough"}}
		for i := 0; i < len(kv); i += 2 {
			f.Set(kv[i], kv[i+1])
		}
		w, b := do("POST", "/s/note", ann, f.Encode(), "Content-Type", "application/x-www-form-urlencoded")
		if w.StatusCode != 303 {
			t.Fatal(w.StatusCode, b)
		}
		return w.Header.Get("X-Note")
	}
	first := post("text", "plain words")
	post("text", "wrong soil", "correction", "1")
	post("text", "page looks odd", "bug", "1")
	post("text", "both at once", "bug", "1", "correction", "1")
	post("text", "a reply is neither", "bug", "1", "parent", first)
	for path, want := range map[string][2][]string{
		"/s/todo/suggestions":           {{"wrong soil", "both at once"}, {"plain words", "looks odd", "a reply"}},
		"/s/todo/suggestions?bugs":      {{"looks odd", "both at once"}, {"plain words", "wrong soil", "a reply"}},
		"/s/todo/suggestions?json":      {{"wrong soil", "both at once"}, {"looks odd"}},
		"/s/todo/suggestions?bugs&json": {{"looks odd", "both at once"}, {"wrong soil"}},
		"/s/recent":                     {{"2 open corrections", "2 open bug reports", "<i>bug report:</i>"}, nil},
		"/w/Plough":                     {{`id="comments"`, "Comments (4)", `name="bug"`, `name="correction"`}, nil},
		"/w/Plough?history":             {nil, {`id="comments"`}},
		"/w/Plough?edit":                {nil, {`id="comments"`}},
	} {
		w, b := do("GET", path, ann, "")
		if w.StatusCode != 200 || !strings.Contains(b, "</html>") && !strings.Contains(path, "json") {
			t.Error(path, w.StatusCode)
		}
		for _, x := range want[0] {
			if !strings.Contains(b, x) {
				t.Errorf("%s lacks %q", path, x)
			}
		}
		for _, x := range want[1] {
			if strings.Contains(b, x) {
				t.Errorf("%s has %q", path, x)
			}
		}
	}
}

// A wiki file from before the tags keeps its comments.
func TestNoteTagsOldFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite3", file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(noteSchema + `insert into notes(page,time,author,text) values(1,1,'ann','kept')`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	for range 2 {
		s, err := open(file, 4)
		if err != nil {
			t.Fatal(err)
		}
		var text string
		if err = s.r.QueryRow(`select text from notes where bug=0`).Scan(&text); err != nil || text != "kept" {
			t.Error(text, err)
		}
		s.r.Close()
		s.w.Close()
	}
}

func TestNotesStep5MediaTargets(t *testing.T) {
	// 1. Parser normalization & validation.
	good := [][4]string{
		{"plough.jpg#xywh=pixel:120,80,300,200", "Plough", "plough.jpg", "xywh=pixel:120,80,300,200"},
		{"plough.jpg#xywh=120,80,300,200", "Plough", "plough.jpg", "xywh=pixel:120,80,300,200"},
		{"plough.jpg#xywh=percent:12.5,20,30,40", "Plough", "plough.jpg", "xywh=percent:12.5,20,30,40"},
		{"#xywh=pixel:5,5,40,30", "plough.jpg", "plough.jpg", "xywh=pixel:5,5,40,30"},
		{"talk.webm#t=95", "Plough", "talk.webm", "t=95"},
		{"talk.webm#t=95,120", "Plough", "talk.webm", "t=95,120"},
		{"talk.webm#t=npt:12.5,30", "Plough", "talk.webm", "t=12.5,30"},
	}
	for _, tc := range good {
		m, f, ok := parseMediaTarget(tc[0], tc[1])
		if !ok || m != tc[2] || f != tc[3] {
			t.Errorf("parseMediaTarget(%q) = (%q, %q, %v), want (%q, %q, true)", tc[0], m, f, ok, tc[2], tc[3])
		}
	}
	for _, bad := range []string{
		"plough.jpg", "plough.jpg#", "plough.jpg#foo=bar",
		"plough.jpg#xywh=pixel:10,10,0,50", "plough.jpg#xywh=percent:80,0,40,10",
		"talk.webm#t=-5", "talk.webm#t=120,95", "talk.webm#t=1,2,3",
	} {
		if m, f, ok := parseMediaTarget(bad, "Plough"); ok {
			t.Errorf("parseMediaTarget(%q) unexpectedly succeeded: (%q, %q)", bad, m, f)
		}
	}

	// 2. End-to-end HTTP, HTML rendering, W3C FragmentSelector, and inbox/suggestions JSON.
	s, do := setup(t)
	ann, ed := account(t, s, "ann", false), account(t, s, "ed", false)
	do("PUT", "/w/Plough", ed, "# Plough\n\n![[plough.jpg|440]]\n\n![[talk.webm]]\n")
	post := func(who string, kv ...string) (int, string) {
		v := url.Values{}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		w, _ := do("POST", "/s/note", who, v.Encode(), "Content-Type", "application/x-www-form-urlencoded")
		return w.StatusCode, w.Header.Get("X-Note")
	}

	if code, _ := post(ann, "title", "Plough", "target", "plough.jpg#bad=1", "text", "oops"); code != 400 {
		t.Fatalf("invalid target returned %d, want 400", code)
	}
	code, idImg := post(ann, "title", "Plough", "target", "plough.jpg#xywh=pixel:120,80,300,200", "kind", "suggestion", "text", "Crop tighter on the mouldboard")
	if code != 303 {
		t.Fatalf("image note status=%d", code)
	}
	code, idVid := post(ann, "title", "Plough", "target", "talk.webm#t=95,120", "text", "Check date mentioned here")
	if code != 303 {
		t.Fatalf("video note status=%d", code)
	}
	if code, _ := post(ed, "title", "Plough", "parent", idVid, "text", "Confirmed 1763"); code != 303 {
		t.Fatalf("reply status=%d", code)
	}

	_, html := do("GET", "/w/Plough", ann, "")
	for _, want := range []string{
		`name="target"`,
		`data-media="plough.jpg"`, `data-frag="xywh=pixel:120,80,300,200"`, `plough.jpg (region)`,
		`data-media="talk.webm"`, `data-frag="t=95,120"`, `talk.webm (1:35–2:00)`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("page HTML lacks %q:\n%s", want, html)
		}
	}

	_, w3c := do("GET", "/w/Plough?format=w3c", "", "")
	for _, want := range []string{
		`"type":"FragmentSelector"`,
		`"conformsTo":"http://www.w3.org/TR/media-frags/"`,
		`/f/plough.jpg"`,
		`"value":"xywh=pixel:120,80,300,200"`,
		`/f/talk.webm"`,
		`"value":"t=95,120"`,
		`#note-` + idImg,
		`#note-` + idVid,
	} {
		if !strings.Contains(w3c, want) {
			t.Errorf("w3c export lacks %q:\n%s", want, w3c)
		}
	}

	_, inboxJSON := do("GET", "/s/mine/replies?user=ann&json", "", "")
	if !strings.Contains(inboxJSON, `"target":"talk.webm#t=95,120"`) || !strings.Contains(inboxJSON, `"target":"plough.jpg#xywh=pixel:120,80,300,200"`) {
		t.Errorf("inbox JSON lacks media target:\n%s", inboxJSON)
	}
	_, sugJSON := do("GET", "/s/todo/suggestions?json", "", "")
	if !strings.Contains(sugJSON, `"target":"plough.jpg#xywh=pixel:120,80,300,200"`) {
		t.Errorf("suggestions JSON lacks media target:\n%s", sugJSON)
	}
}
