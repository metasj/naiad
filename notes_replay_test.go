//go:build !no_notes

package main

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"
)

// Stress and replay tests for highlight anchoring, kept separate from core mod_notes_test.go.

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
		phrase string
		alive  bool
		anchor noteAnchor
	}
	sh, sat := shown(doc)
	var items []tracked
	for i := 0; i < 18; i++ {
		p := ps[i+2]
		phrase := fmt.Sprintf("in %s %s fields", adjs[(p.id*7)%len(adjs)], words[(p.id*5+2)%len(words)])
		if i%3 == 0 {
			phrase = words[p.id%len(words)]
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
		case 0:
			nextID++
			np := makePara(nextID)
			at := rng.Intn(len(ps) + 1)
			ps = append(ps[:at], append([]para{np}, ps[at:]...)...)
		case 1:
			if len(ps) > 2 {
				from, to := rng.Intn(len(ps)), rng.Intn(len(ps))
				p := ps[from]
				ps = append(ps[:from], ps[from+1:]...)
				if to > len(ps) {
					to = len(ps)
				}
				ps = append(ps[:to], append([]para{p}, ps[to:]...)...)
			}
		case 2:
			k := rng.Intn(len(ps))
			ps[k].text = strings.Replace(ps[k].text, "describes how", "explains how", 1)
			if strings.Contains(ps[k].text, "explains how") && rng.Intn(2) == 0 {
				ps[k].text = strings.Replace(ps[k].text, "explains how", "records how", 1)
			}
		case 3:
			k := rng.Intn(len(ps))
			if !strings.Contains(ps[k].text, "[[") {
				ps[k].text = strings.Replace(ps[k].text, "tools.", "[[Tools|tools]].", 1)
			} else {
				ps[k].text = strings.Replace(ps[k].text, "[[Tools|tools]].", "*tools*.", 1)
			}
		case 4:
			if len(ps) > 3 {
				from := rng.Intn(len(ps))
				p := ps[from]
				p.text = strings.Replace(p.text, "valley with", "region with", 1)
				ps = append(ps[:from], ps[from+1:]...)
				to := rng.Intn(len(ps) + 1)
				ps = append(ps[:to], append([]para{p}, ps[to:]...)...)
			}
		case 5:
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
		case 6:
			k := rng.Intn(len(ps))
			if len(ps[k].text) < 260 {
				ps[k].text += fmt.Sprintf(" Added note %d about plough and wheat.", step)
			}
		}

		doc = renderDoc(ps)
		tm := buildTextMap(oldDoc, doc)
		ns, na := shown(doc)
		occ := map[string][]int{}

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

func TestHighlight5000CleanUpSpeed(t *testing.T) {
	var b strings.Builder
	for i := range 5000 {
		fmt.Fprintf(&b, "Paragraph %d about the town of N%d and its trade in wool, corn and iron, with the number %d of houses, which is told at some length.\n\n", i, i, i*7)
	}
	old := b.String()
	now := strings.ReplaceAll(old, "told", "described")
	start := time.Now()
	tm := buildTextMap(old, now)
	elapsed := time.Since(start)
	t.Logf("buildTextMap for 5,000 changed paragraphs took %v (segs=%d)", elapsed, len(tm.segs))
	if elapsed > time.Second {
		t.Errorf("5,000-paragraph clean-up took %v (> 1s)", elapsed)
	}
}

func TestHighlightGazetteerSimilarEntries(t *testing.T) {
	names := []string{"Aberdeen", "Berwick", "Carlisle", "Dunbar", "Elgin", "Forfar", "Glasgow", "Hawick", "Inverness", "Jedburgh"}
	line := func(n, verb string) string {
		return fmt.Sprintf("%s, a town of Scotland, %s a market for corn and wool every week in summer, and the plough is made there.", n, verb)
	}
	var a, b []string
	b = append(b, line("Aberfeldy", "holds"))
	for _, n := range names {
		a, b = append(a, line(n, "has")), append(b, line(n, "holds"))
	}
	old, now := strings.Join(a, "\n\n")+"\n", strings.Join(b, "\n\n")+"\n"
	tm := buildTextMap(old, now)
	osh, oat := shown(old)
	nsh, nat := shown(now)
	for i, n := range names {
		x := anchorFromShown(int64(i+1), 1, 1, osh, oat, "plough", i, "", "", nil)
		x = advanceAnchor(x, tm, nsh, nat, 2, nil)
		if x.Status != "ok" {
			t.Fatalf("%s: got status %q, want ok", n, x.Status)
		}
		start := strings.LastIndex(now[:x.FromPos], "\n") + 1
		if !strings.HasPrefix(now[start:], n) {
			t.Errorf("%s landed on %q", n, now[start:start+12])
		}
	}

	// Near-equal repeated entries edited together must warn "edited", not silently stay "ok".
	dupOld := "A small burgh has a weekly market for corn and the plough is made there.\n\nA small burgh has a weekly market for corn and the plough is made there.\n"
	dupNew := "A small burgh holds a weekly market for corn and the plough is made there.\n\nA small burgh holds a weekly market for corn and the plough is made there.\n"
	dtm := buildTextMap(dupOld, dupNew)
	dosh, doat := shown(dupOld)
	dnsh, dnat := shown(dupNew)
	ax := anchorFromShown(1, 1, 1, dosh, doat, "plough", 0, "", "", nil)
	ax = advanceAnchor(ax, dtm, dnsh, dnat, 2, nil)
	if ax.Status != "edited" {
		t.Errorf("ambiguous tie got status %q, want edited", ax.Status)
	}
}
