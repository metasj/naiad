//go:build !no_notes

package main

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"sort"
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

func gzipLen(s string) int {
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	gw.Write([]byte(s))
	gw.Close()
	return buf.Len()
}

func medianDur(ds []time.Duration) (median, p95 time.Duration) {
	cp := append([]time.Duration(nil), ds...)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	median = cp[len(cp)/2]
	p95 = cp[(len(cp)*95)/100]
	return
}

// TestNotes1000DiskSize measures added SQLite on-disk size (via VACUUM INTO) for
// 1,000 Hypothesis-style annotations (varying quote lengths, 32-rune prefix/suffix
// context, 1-3 sentence discussion bodies, mix of anchored roots and replies).
func TestNotes1000DiskSize(t *testing.T) {
	s, _ := setup(t)
	var b strings.Builder
	b.WriteString("# Scottish Agricultural Implements\n\n")
	topics := []string{
		"The old Scotch plough required heavy wooden beams and an iron coulter forged by the parish smith for clay ridges.",
		"Teams of eight to twelve oxen pulled the timber frame across stiff Lothian soils before two-horse swing ploughs arrived.",
		"James Small of Berwickshire redesigned the mouldboard with a curved cast-iron surface that reduced draught resistance.",
		"Farmers cut drainage furrows along sloping pastures using spadework, stone conduits, and later baked clay tiles.",
		"Harvest workers gathered oats and barley with serrated sickles before the heavy scythe became standard across lowland estates.",
		"Threshing mills driven by water wheels or horse gins separated grain rapidly and reshaped autumn barn labour.",
		"Liming acidic moorland improved clover and turnip rotations, supporting winter livestock without exhausting arable rigs.",
		"Carts with iron-shod spoked wheels replaced sledges and creels once turnpike roads linked rural parishes to market towns.",
	}
	for i := range 125 {
		fmt.Fprintf(&b, "## Section %d\n\n%s In parish record %d, local observers noted how soil texture, timber supply, and seasonal rainfall shaped estate practice.\n\n",
			i+1, topics[i%len(topics)], i+1)
	}
	doc := b.String()
	p, _, err := s.save("Scottish Agricultural Implements", doc, "ann", "", 0)
	if err != nil {
		t.Fatal(err)
	}

	tmpDir := t.TempDir()
	vacuumSize := func(name string) int64 {
		dst := filepath.Join(tmpDir, name)
		if _, err := s.w.Exec(`vacuum into ?`, dst); err != nil {
			t.Fatalf("vacuum into %s: %v", name, err)
		}
		fi, err := os.Stat(dst)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Size()
	}

	beforeBytes := vacuumSize("before.db")

	// Realistic Hypothesis-style sample: 700 anchored root annotations + 300 threaded replies
	// with realistic quote lengths (18-95 chars), 32-rune prefix/suffix, and 120-260 byte bodies.
	quotes := []string{
		"heavy wooden beams and an iron coulter",
		"Teams of eight to twelve oxen",
		"curved cast-iron surface that reduced draught resistance",
		"drainage furrows along sloping pastures",
		"serrated sickles before the heavy scythe became standard",
		"Threshing mills driven by water wheels or horse gins",
		"clover and turnip rotations",
		"iron-shod spoked wheels replaced sledges and creels",
	}
	bodies := []string{
		"Alexander Fenton (Scottish Country Life, 1976, pp. 34-37) documents 12-ox teams on the heaviest clay in East Lothian, though smaller upland farms used six or eight.",
		"Worth cross-checking the 1794 Statistical Account for Berwickshire here—Small's workshop at Blackadder Mount sold cast mouldboards well beyond the Borders.",
		"Does this phrasing distinguish between open stone drains and tile drains? Tile kilns only became common in Ayrshire after the 1820s, so the timeline could be clearer.",
		"Good catch on terminology: contemporary leases also mention 'fanners' alongside water-powered threshers. Could link directly to [[Winnowing]] or cite Sinclair's survey.",
		"Agreed with the earlier note; adding the exact parish citation from the Old Statistical Account would make this claim verifiable without lengthening the paragraph.",
	}
	authors := []string{"ann", "ed", "mara", "calum", "fiona", "rory"}

	st, sat := shown(doc)
	occ := map[string][]int{}
	tx, err := s.w.Begin()
	if err != nil {
		t.Fatal(err)
	}
	nStmt, err := tx.Prepare(`insert into notes(page,parent,time,author,suggestion,text,quote,nth,rev) values(?,?,?,?,0,?,?,?,?)`)
	if err != nil {
		t.Fatal(err)
	}
	aStmt, err := tx.Prepare(`insert into note_anchors(note,page,rev,from_pos,to_pos,nth,prefix,suffix,exact,status,was_rev) values(?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		t.Fatal(err)
	}

	var rootIDs []int64
	baseTime := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC).Unix()
	for i := range 700 {
		q := quotes[i%len(quotes)]
		nth := (i / len(quotes)) % 15
		body := fmt.Sprintf("%s (ref #%d)", bodies[i%len(bodies)], i+1)
		r, err := nStmt.Exec(p.ID, 0, baseTime+int64(i*60), authors[i%len(authors)], body, q, nth, p.Rev)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := r.LastInsertId()
		rootIDs = append(rootIDs, id)
		a := anchorFromShown(id, p.ID, p.Rev, st, sat, q, nth, "", "", occ)
		if _, err := aStmt.Exec(a.Note, a.Page, a.Rev, a.FromPos, a.ToPos, a.Nth, a.Prefix, a.Suffix, a.Exact, a.Status, a.WasRev); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 300 {
		parent := rootIDs[i%len(rootIDs)]
		body := fmt.Sprintf("%s (reply #%d)", bodies[(i+2)%len(bodies)], i+1)
		if _, err := nStmt.Exec(p.ID, parent, baseTime+int64((700+i)*60), authors[(i+1)%len(authors)], body, "", 0, p.Rev); err != nil {
			t.Fatal(err)
		}
	}
	nStmt.Close()
	aStmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	afterMixed := vacuumSize("after_1000_mixed.db")
	deltaMixed := afterMixed - beforeBytes

	// Also measure 1,000 ALL-anchored roots (upper bound where every comment has a note_anchors row).
	tx2, err := s.w.Begin()
	if err != nil {
		t.Fatal(err)
	}
	nStmt2, _ := tx2.Prepare(`insert into notes(page,parent,time,author,suggestion,text,quote,nth,rev) values(?,0,?,?,0,?,?,?,?)`)
	aStmt2, _ := tx2.Prepare(`insert into note_anchors(note,page,rev,from_pos,to_pos,nth,prefix,suffix,exact,status,was_rev) values(?,?,?,?,?,?,?,?,?,?,?)`)
	for i := range 300 {
		q := quotes[i%len(quotes)]
		nth := (i / len(quotes)) % 15
		body := fmt.Sprintf("%s (extra root #%d)", bodies[i%len(bodies)], i+1)
		r, err := nStmt2.Exec(p.ID, baseTime+int64((1000+i)*60), authors[i%len(authors)], body, q, nth, p.Rev)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := r.LastInsertId()
		a := anchorFromShown(id, p.ID, p.Rev, st, sat, q, nth, "", "", occ)
		if _, err := aStmt2.Exec(a.Note, a.Page, a.Rev, a.FromPos, a.ToPos, a.Nth, a.Prefix, a.Suffix, a.Exact, a.Status, a.WasRev); err != nil {
			t.Fatal(err)
		}
	}
	nStmt2.Close()
	aStmt2.Close()
	if err := tx2.Commit(); err != nil {
		t.Fatal(err)
	}
	// Delete the 300 replies so DB holds exactly 1,000 anchored root comments + anchors.
	if _, err := s.w.Exec(`delete from notes where page=? and parent!=0`, p.ID); err != nil {
		t.Fatal(err)
	}
	afterAllRoots := vacuumSize("after_1000_roots.db")
	deltaAllRoots := afterAllRoots - beforeBytes

	t.Logf("1,000 Hypothesis-style comments (700 anchored roots + 300 replies): +%d bytes (%.1f KB, %.1f B/comment) [before=%d, after=%d]",
		deltaMixed, float64(deltaMixed)/1024, float64(deltaMixed)/1000, beforeBytes, afterMixed)
	t.Logf("1,000 all-anchored root comments (worst case, 1,000 note_anchors rows): +%d bytes (%.1f KB, %.1f B/comment) [after=%d]",
		deltaAllRoots, float64(deltaAllRoots)/1024, float64(deltaAllRoots)/1000, afterAllRoots)

	if deltaAllRoots > 2*1024*1024 {
		t.Errorf("1,000 anchored comments added %d bytes (> 2 MB)", deltaAllRoots)
	}
}

// TestNotes50ReplyThreadRender measures server render latency and HTML size for a
// page containing a single discussion thread with 50 comments (1 root + 49 replies).
func TestNotes50ReplyThreadRender(t *testing.T) {
	s, req := setup(t)
	doc := "# Old Scotch Plough\n\n" +
		"Before the 1760s, teams of eight to twelve oxen pulled the heavy timber plough across stiff clay ridges in East Lothian.\n\n" +
		"James Small introduced a curved cast-iron mouldboard that cut draught resistance roughly in half and enabled two-horse ploughing.\n"
	p, _, err := s.save("Old Scotch Plough", doc, "ann", "", 0)
	if err != nil {
		t.Fatal(err)
	}

	st, sat := shown(doc)
	baseTime := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC).Unix()
	authors := []string{"ann", "ed", "mara", "calum", "fiona"}
	tx, err := s.w.Begin()
	if err != nil {
		t.Fatal(err)
	}
	res, err := tx.Exec(`insert into notes(page,parent,time,author,suggestion,text,quote,nth,rev) values(?,0,?,'ann',0,?,?,0,?)`,
		p.ID, baseTime, "Did teams really reach twelve oxen in Lothian, or was eight the upper limit in practice?", "teams of eight to twelve oxen", p.Rev)
	if err != nil {
		t.Fatal(err)
	}
	rootID, _ := res.LastInsertId()
	a := anchorFromShown(rootID, p.ID, p.Rev, st, sat, "teams of eight to twelve oxen", 0, "", "", nil)
	if _, err := tx.Exec(`insert into note_anchors(note,page,rev,from_pos,to_pos,nth,prefix,suffix,exact,status,was_rev) values(?,?,?,?,?,?,?,?,?,?,?)`,
		a.Note, a.Page, a.Rev, a.FromPos, a.ToPos, a.Nth, a.Prefix, a.Suffix, a.Exact, a.Status, a.WasRev); err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.Prepare(`insert into notes(page,parent,time,author,suggestion,text,quote,nth,rev) values(?,?,?,?,0,?,'',0,?)`)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < 50; i++ {
		body := fmt.Sprintf("Reply #%d: Alexander Fenton and the 1794 Statistical Account both cite twelve-ox teams on heavy clay, with a gadsman guiding the front yoke.", i)
		if _, err := stmt.Exec(p.ID, rootID, baseTime+int64(i*300), authors[i%len(authors)], body, p.Rev); err != nil {
			t.Fatal(err)
		}
	}
	stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// Warmup
	var htmlBody string
	for range 3 {
		resp, body := req(http.MethodGet, "/w/Old_Scotch_Plough", "", "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status=%d", resp.StatusCode)
		}
		htmlBody = body
	}
	if !strings.Contains(htmlBody, "Reply #49:") {
		t.Fatalf("expected 50th comment (Reply #49) in rendered HTML")
	}

	const runs = 25
	durs := make([]time.Duration, runs)
	for i := range runs {
		start := time.Now()
		resp, _ := req(http.MethodGet, "/w/Old_Scotch_Plough", "", "")
		durs[i] = time.Since(start)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status=%d", resp.StatusCode)
		}
	}
	med, p95 := medianDur(durs)
	t.Logf("50-comment single thread GET /w/Old_Scotch_Plough: median=%v p95=%v html=%d bytes (%.1f KB raw, %.1f KB gz)",
		med, p95, len(htmlBody), float64(len(htmlBody))/1024, float64(gzipLen(htmlBody))/1024)
	if med > 100*time.Millisecond {
		t.Errorf("50-comment thread render median %v > 100ms", med)
	}
}

// TestNotes200PageLoad measures server render latency and payload size for a long
// article with 200 anchored comments (HTML view and W3C JSON-LD export).
func TestNotes200PageLoad(t *testing.T) {
	s, req := setup(t)
	var b strings.Builder
	b.WriteString("# Gazetteer of Lowland Farming\n\n")
	for i := range 200 {
		if i%10 == 0 {
			fmt.Fprintf(&b, "## District %d\n\n", i/10+1)
		}
		fmt.Fprintf(&b, "Parish %d records the use of the iron plough, stone drains, and lime kilns along the river terrace near settlement %d.\n\n", i+1, i+1)
	}
	doc := b.String()
	p, _, err := s.save("Gazetteer of Lowland Farming", doc, "ann", "", 0)
	if err != nil {
		t.Fatal(err)
	}

	st, sat := shown(doc)
	occ := map[string][]int{}
	baseTime := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC).Unix()
	authors := []string{"ann", "ed", "mara", "calum", "fiona"}
	tx, err := s.w.Begin()
	if err != nil {
		t.Fatal(err)
	}
	nStmt, _ := tx.Prepare(`insert into notes(page,parent,time,author,suggestion,text,quote,nth,rev) values(?,0,?,?,?,?,?,?,?)`)
	aStmt, _ := tx.Prepare(`insert into note_anchors(note,page,rev,from_pos,to_pos,nth,prefix,suffix,exact,status,was_rev) values(?,?,?,?,?,?,?,?,?,?,?)`)
	for i := range 200 {
		sugg := 0
		body := fmt.Sprintf("Comment %d: verify parish %d dates against the 1794 Statistical Account.", i+1, i+1)
		if i%10 == 0 {
			sugg = 1
			body = "Tighten wording:\n\n~~~diff\n- iron plough\n+ cast-iron swing plough\n~~~"
		}
		r, err := nStmt.Exec(p.ID, baseTime+int64(i*120), authors[i%len(authors)], sugg, body, "iron plough", i, p.Rev)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := r.LastInsertId()
		a := anchorFromShown(id, p.ID, p.Rev, st, sat, "iron plough", i, "", "", occ)
		if _, err := aStmt.Exec(a.Note, a.Page, a.Rev, a.FromPos, a.ToPos, a.Nth, a.Prefix, a.Suffix, a.Exact, a.Status, a.WasRev); err != nil {
			t.Fatal(err)
		}
	}
	nStmt.Close()
	aStmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var htmlBody, w3cBody string
	for range 3 {
		resp, body := req(http.MethodGet, "/w/Gazetteer_of_Lowland_Farming", "", "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("html status=%d", resp.StatusCode)
		}
		htmlBody = body
		resp2, body2 := req(http.MethodGet, "/w/Gazetteer_of_Lowland_Farming?format=w3c", "", "")
		if resp2.StatusCode != http.StatusOK {
			t.Fatalf("w3c status=%d", resp2.StatusCode)
		}
		w3cBody = body2
	}

	const runs = 25
	htmlDurs := make([]time.Duration, runs)
	w3cDurs := make([]time.Duration, runs)
	for i := range runs {
		start := time.Now()
		resp, _ := req(http.MethodGet, "/w/Gazetteer_of_Lowland_Farming", "", "")
		htmlDurs[i] = time.Since(start)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("html status=%d", resp.StatusCode)
		}
		start2 := time.Now()
		resp2, _ := req(http.MethodGet, "/w/Gazetteer_of_Lowland_Farming?format=w3c", "", "")
		w3cDurs[i] = time.Since(start2)
		if resp2.StatusCode != http.StatusOK {
			t.Fatalf("w3c status=%d", resp2.StatusCode)
		}
	}
	hMed, hP95 := medianDur(htmlDurs)
	wMed, wP95 := medianDur(w3cDurs)
	t.Logf("200-comment page GET /w/Gazetteer_of_Lowland_Farming: median=%v p95=%v html=%d bytes (%.1f KB raw, %.1f KB gz)",
		hMed, hP95, len(htmlBody), float64(len(htmlBody))/1024, float64(gzipLen(htmlBody))/1024)
	t.Logf("200-comment page GET ?format=w3c: median=%v p95=%v json=%d bytes (%.1f KB raw, %.1f KB gz)",
		wMed, wP95, len(w3cBody), float64(len(w3cBody))/1024, float64(gzipLen(w3cBody))/1024)
	if hMed > 250*time.Millisecond {
		t.Errorf("200-comment page load median %v > 250ms", hMed)
	}
}
