//go:build !no_notes

package main

import (
	"fmt"
	"math/rand"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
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

func TestHighlightSurvival(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)
	v1 := "# Farming\n\nThe first plough was wooden and light.\n\nIn Scotland, the second plough turned heavy clay soil.\n\nA third paragraph talks about barley and oats in autumn.\n"
	w, _ := do("PUT", "/w/Farming", ann, v1)
	rev1 := strings.Trim(w.Header.Get("ETag"), `"`)

	postNote := func(quote string, nth int, text string) int64 {
		v := url.Values{"title": {"Farming"}, "quote": {quote}, "nth": {strconv.Itoa(nth)}, "text": {text}}
		w, _ := do("POST", "/note", ann, v.Encode(), "Content-Type", "application/x-www-form-urlencoded")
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

func TestHighlightReplay1000(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	type para struct {
		id   int
		text string
	}
	words := []string{"plough", "wheat", "barley", "soil", "harvest", "autumn", "meadow", "orchard", "miller", "threshing", "furrow", "granary", "scythe", "pasture", "clover", "oats", "rye", "cattle", "wagon", "hedgerow"}
	places := []string{"Lothian", "Fife", "Berwick", "Ayrshire", "Perth", "Lanark", "Stirling", "Moray", "Angus", "Galloway", "Borders", "Orkney", "Shetland", "Argyll", "Bute", "Caithness", "Kintyre", "Nithsdale", "Teviotdale"}
	adjs := []string{"heavy", "sandy", "loamy", "stony", "damp", "sloping", "sheltered", "coastal", "upland", "fertile", "drained", "fallow", "terraced"}
	makePara := func(id int) para {
		var b strings.Builder
		fmt.Fprintf(&b, "Section %d in %s describes how the %s and the %s work together in %s %s fields across the %s valley with %s tools.",
			id, places[(id*5)%len(places)], words[id%len(words)], words[(id*3+1)%len(words)], adjs[(id*7)%len(adjs)], words[(id*5+2)%len(words)], places[(id*11+3)%len(places)], words[(id*13+4)%len(words)])
		return para{id: id, text: b.String()}
	}
	renderDoc := func(ps []para) string {
		var b strings.Builder
		b.WriteString("# Agriculture\n\n")
		for _, p := range ps {
			b.WriteString(p.text)
			b.WriteString("\n\n")
		}
		return b.String()
	}

	ps := make([]para, 30)
	for i := range ps {
		ps[i] = makePara(i + 1)
	}
	doc := renderDoc(ps)

	type tracked struct {
		paraID int
		phrase string // expected surviving phrase inside that paragraph
		alive  bool
		anchor noteAnchor
	}
	sh, sat := shown(doc)
	var items []tracked
	// Attach 18 highlights across paragraphs, including repeated single words and multi-word phrases.
	for i := 0; i < 18; i++ {
		p := ps[i+2]
		phrase := fmt.Sprintf("in %s %s fields", adjs[(p.id*7)%len(adjs)], words[(p.id*5+2)%len(words)])
		if i%3 == 0 {
			phrase = words[p.id%len(words)] // repeated word across paragraphs
		}
		pos := strings.Index(doc, p.text)
		rel := strings.Index(p.text, phrase)
		from, to := pos+rel, pos+rel+len(phrase)
		ex, pre, suf, nth, ok := spanToShown(sh, sat, from, to, nil)
		if !ok {
			t.Fatalf("init span %d failed", i)
		}
		items = append(items, tracked{
			paraID: p.id, phrase: phrase, alive: true,
			anchor: noteAnchor{
				Note: int64(i + 1), Page: 1, Rev: 1, FromPos: int64(from), ToPos: int64(to),
				Nth: nth, Prefix: pre, Suffix: suf, Exact: ex, OrigQuote: ex, Status: "ok", WasRev: 1,
			},
		})
	}

	nextID := 100
	survivedChecks, survivedRight, silentWrong := 0, 0, 0
	for step := 2; step <= 1001; step++ {
		oldDoc := doc
		switch rng.Intn(7) {
		case 0: // insert a new paragraph with repeated words at a random spot
			nextID++
			np := makePara(nextID)
			at := rng.Intn(len(ps) + 1)
			ps = append(ps[:at], append([]para{np}, ps[at:]...)...)
		case 1: // move a random paragraph to another location
			if len(ps) > 2 {
				from := rng.Intn(len(ps))
				to := rng.Intn(len(ps))
				p := ps[from]
				ps = append(ps[:from], ps[from+1:]...)
				if to > len(ps) {
					to = len(ps)
				}
				ps = append(ps[:to], append([]para{p}, ps[to:]...)...)
			}
		case 2: // edit words outside the highlighted phrase in a random paragraph
			k := rng.Intn(len(ps))
			ps[k].text = strings.Replace(ps[k].text, "describes how", "explains how", 1)
			if strings.Contains(ps[k].text, "explains how") && rng.Intn(2) == 0 {
				ps[k].text = strings.Replace(ps[k].text, "explains how", "records how", 1)
			}
		case 3: // add Markdown emphasis/wikilink around a word at the end of a paragraph
			k := rng.Intn(len(ps))
			if !strings.Contains(ps[k].text, "[[") {
				ps[k].text = strings.Replace(ps[k].text, "tools.", "[[Tools|tools]].", 1)
			} else {
				ps[k].text = strings.Replace(ps[k].text, "[[Tools|tools]].", "*tools*.", 1)
			}
		case 4: // move a paragraph AND edit its opening words simultaneously
			if len(ps) > 3 {
				from := rng.Intn(len(ps))
				p := ps[from]
				p.text = strings.Replace(p.text, "valley with", "region with", 1)
				ps = append(ps[:from], ps[from+1:]...)
				to := rng.Intn(len(ps) + 1)
				ps = append(ps[:to], append([]para{p}, ps[to:]...)...)
			}
		case 5: // delete an untracked paragraph (or occasionally a tracked one)
			if len(ps) > 15 {
				k := rng.Intn(len(ps))
				delID := ps[k].id
				ps = append(ps[:k], ps[k+1:]...)
				for i := range items {
					if items[i].paraID == delID {
						items[i].alive = false
					}
				}
			}
		case 6: // append an extra sentence to a random paragraph
			k := rng.Intn(len(ps))
			if len(ps[k].text) < 260 {
				ps[k].text += fmt.Sprintf(" Added note %d about plough and wheat.", step)
			}
		}

		doc = renderDoc(ps)
		tm := buildTextMap(oldDoc, doc)
		ns, na := shown(doc)
		occ := map[string][]int{}

		// Map paragraph ID -> byte span in doc for ground-truth verification.
		paraBounds := make(map[int][2]int, len(ps))
		cur := len("# Agriculture\n\n")
		for _, p := range ps {
			paraBounds[p.id] = [2]int{cur, cur + len(p.text)}
			cur += len(p.text) + 2
		}

		for i := range items {
			items[i].anchor = advanceAnchor(items[i].anchor, tm, ns, na, int64(step), occ)
			a := items[i].anchor
			if items[i].alive {
				survivedChecks++
				b := paraBounds[items[i].paraID]
				if a.Status == "ok" && int(a.FromPos) >= b[0] && int(a.ToPos) <= b[1] && doc[a.FromPos:a.ToPos] == items[i].phrase {
					survivedRight++
				} else if a.Status == "ok" {
					silentWrong++
				}
			} else if a.Status == "ok" {
				// Deleted paragraph must NEVER silently report "ok" on another paragraph.
				silentWrong++
			}
		}
	}

	rate := float64(survivedRight) / float64(survivedChecks)
	t.Logf("1000-edit replay: %d/%d survived accurately (%.2f%%), silentWrong=%d", survivedRight, survivedChecks, rate*100, silentWrong)
	if rate < 0.99 {
		t.Errorf("survival rate %.2f%% < 99%%", rate*100)
	}
	if silentWrong != 0 {
		t.Errorf("got %d silent mis-anchored highlights, want 0", silentWrong)
	}
}

func TestHighlight500Speed(t *testing.T) {
	s, _ := setup(t)
	var b strings.Builder
	b.WriteString("# Large Article\n\n")
	for i := range 500 {
		fmt.Fprintf(&b, "Paragraph %d discusses the iron plough and harvest practices in district %d.\n\n", i, i)
	}
	v1 := b.String()
	p, _, err := s.save("Large Article", v1, "ann", "", 0)
	if err != nil {
		t.Fatal(err)
	}

	// Insert 500 anchored highlights across the page.
	st, sat := shown(v1)
	initCache := map[string][]int{}
	tx, err := s.w.Begin()
	if err != nil {
		t.Fatal(err)
	}
	nStmt, _ := tx.Prepare(`insert into notes(page,parent,time,author,suggestion,text,quote,nth,rev) values(?,0,1,'ann',0,'note','iron plough',?,?)`)
	aStmt, _ := tx.Prepare(`insert into note_anchors(note,page,rev,from_pos,to_pos,nth,prefix,suffix,exact,status,was_rev) values(?,?,?,?,?,?,?,?,?,?,?)`)
	for i := range 500 {
		r, err := nStmt.Exec(p.ID, i, p.Rev)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := r.LastInsertId()
		a := anchorFromShown(id, p.ID, p.Rev, st, sat, "iron plough", i, "", "", initCache)
		if _, err := aStmt.Exec(a.Note, a.Page, a.Rev, a.FromPos, a.ToPos, a.Nth, a.Prefix, a.Suffix, a.Exact, a.Status, a.WasRev); err != nil {
			t.Fatal(err)
		}
	}
	nStmt.Close()
	aStmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// Edit near the top (shifting all 500 highlights' byte offsets and nth values) and time movePageAnchors inside a save.
	v2 := strings.Replace(v1, "# Large Article\n\n", "# Large Article\n\nA new opening about an iron plough.\n\n", 1)
	tx2, err := s.w.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx2.Rollback()
	start := time.Now()
	if err := movePageAnchors(tx2, &Page{ID: p.ID, Rev: p.Rev + 1, Text: v2}, p.Rev); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	t.Logf("movePageAnchors for 500 highlights took %v", elapsed)
	if err := tx2.Commit(); err != nil {
		t.Fatal(err)
	}

	// Spot-check first and last highlights shifted cleanly.
	var okCount int
	s.r.QueryRow(`select count(*) from note_anchors where page=? and status='ok'`, p.ID).Scan(&okCount)
	if okCount != 500 {
		t.Errorf("got %d/500 ok anchors", okCount)
	}
	n500, _ := s.note(500)
	if n500.AnchorNth != 500 || v2[n500.FromPos:n500.ToPos] != "iron plough" {
		t.Errorf("500th highlight drifted: %+v", n500)
	}
}

