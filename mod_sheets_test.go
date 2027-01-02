//go:build !no_sheets

package main

import (
	"encoding/json"
	"net/http"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestLevel1MarkdownFormulaTableAndFooter(t *testing.T) {
	s, req := setup(t)
	// Exact Level 1 example from FORMAT.md: backtick formulas, all(), prev(), and | --- | tfoot divider.
	md := "# Grain Prices\n\n" +
		"| Year | Unit price | Quarters | Cost | Share | Delta | Market |\n" +
		"| --- | --: | --: | --: | --: | --: | --- |\n" +
		"| 1790 | 54 | 10 | `=[Unit price]*Quarters` | `=ROUND(Cost/SUM(all(Cost))*100, 1)` | `=IFERROR([Unit price]-prev([Unit price]), 0)` | [[Edinburgh]] |\n" +
		"| 1791 | 48 | 12 | `=[Unit price]*Quarters` | `=ROUND(Cost/SUM(all(Cost))*100, 1)` | `=IFERROR([Unit price]-prev([Unit price]), 0)` | [[Leith]] |\n" +
		"| --- | --- | --- | --- | --- | --- | --- |\n" +
		"| Total | `=ROUND(Cost/Quarters, 2)` | `=SUM(Quarters)` | `=SUM(Cost)` | `=SUM(Share)` | | |\n"
	if _, _, err := s.save("Grain Prices", md, "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	resp, html := req(http.MethodGet, "/w/Grain_Prices", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /w/Grain_Prices status=%d", resp.StatusCode)
	}
	for _, want := range []string{
		`class="sheet-box"`,
		`class="sheet-table"`,
		`data-footer-start="3"`,
		`data-raw="=[Unit price]*Quarters"`,
		`data-raw="=SUM(Cost)"`,
		`<tfoot>`,
		`</tfoot>`,
		`>540<`,
		`>576<`,
		`>48.4<`,
		`>51.6<`,
		`>−6<`,
		`>50.73<`,
		`>22<`,
		`>1,116<`,
		`<a href="/w/Edinburgh"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rendered L1 formula table missing %q:\n%s", want, html)
		}
	}

	// Plain Markdown tables without backtick formulas must NOT get wrapped in .sheet-box.
	plainMD := "| Operator | Meaning |\n| --- | --- |\n| = | equals |\n| =Price*2 | bare literal |\n"
	if _, _, err := s.save("Plain Table", plainMD, "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	_, plainHTML := req(http.MethodGet, "/w/Plain_Table", "", "")
	if strings.Contains(plainHTML, `class="sheet-box"`) {
		t.Errorf("plain table with bare '=' should not render .sheet-box:\n%s", plainHTML)
	}

	// Test POST /s/sheets/eval live recalculation endpoint with footerStart.
	payload := `{"footerStart":3,"rows":[["Item","Qty","Unit price","Total"],["Plough","3","120","=Qty*[Unit price]"],["Scythe","10","15","=Qty*[Unit price]"],["Sum","","","=SUM(Total)"]]}`
	eResp, eBody := req(http.MethodPost, "/s/sheets/eval", "", payload, "Content-Type", "application/json")
	if eResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /s/sheets/eval status=%d body=%s", eResp.StatusCode, eBody)
	}
	var out struct {
		Values [][]string `json:"values"`
	}
	if err := json.Unmarshal([]byte(eBody), &out); err != nil {
		t.Fatal(err)
	}
	if out.Values[1][3] != "360" || out.Values[2][3] != "150" || out.Values[3][3] != "510" {
		t.Errorf("unexpected eval values: %+v", out.Values)
	}
}

func TestLevel1BacktickSafetyAndLiterals(t *testing.T) {
	s, req := setup(t)
	// Multiple '*', '<'/'>', and '[...](...)' inside backtick formulas stay intact;
	// bare '=...' and leading-space '` =...' stay literal.
	md := "| Price | Quarters | Bonus | Calc | Check | Bare | SpacedCode |\n" +
		"| --: | --: | --: | --: | --- | --- | --- |\n" +
		"| 10 | 5 | 2 | `=Price*Quarters+Price*Bonus` | `=IF(Price<20, \"<ok>\", \"high\")` | =Price*2 | ` =Price*2` |\n" +
		"| 30 | 4 | 1 | `=Price*Quarters+Price*Bonus` | `=IF(Price<20, \"<ok>\", \"high\")` | = | ` =` |\n"
	if _, _, err := s.save("Formula Edges", md, "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	resp, html := req(http.MethodGet, "/w/Formula_Edges", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	for _, want := range []string{
		`>70<`,
		`>150<`,
		`&lt;ok&gt;`,
		`>high<`,
		`>=Price*2<`,
		`<code> =Price*2</code>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("formula edge case missing %q:\n%s", want, html)
		}
	}
	if strings.Contains(html, "<em>Quarters+Price</em>") {
		t.Errorf("Markdown emphasis mangled multiplication formula:\n%s", html)
	}
}

func TestLevel2DataPageAndEmbedViews(t *testing.T) {
	s, req := setup(t)
	// Create linked target page so Edinburgh is blue and Leith is red.
	if _, _, err := s.save("Edinburgh", "Capital of Scotland.", "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	dataMD := strings.Join([]string{
		"---",
		"columns:",
		"  Year: year",
		"  Price: number, shillings",
		"  Quarters: number",
		"  Cost: = Price * Quarters",
		"  Market: page",
		"  Crop: item",
		"totals:",
		"  Quarters: = SUM(Quarters)",
		"  Cost: = SUM(Cost)",
		"---",
		"",
		"| Year | Price | Quarters | Market | Crop |",
		"| --- | --: | --: | --- | --- |",
		"| 1790 | 54 | 10 | Edinburgh | Q11577 |",
		"| 1791 | 48 | 12 | Leith | Q11577 |",
		"| 1792 | 60 | 20 | [[Edinburgh]] | Q11577 |",
		"",
	}, "\n")
	if _, _, err := s.save("d:prices", dataMD, "ann", "", 0); err != nil {
		t.Fatal(err)
	}

	// Direct view of /d/prices: columns ordered with calculated Cost, unit in header,
	// no comma in Year, typed page/item links, and dynamic totals footer.
	resp, html := req(http.MethodGet, "/d/prices", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /d/prices status=%d", resp.StatusCode)
	}
	for _, want := range []string{
		`data-col="Price"`,
		`(shillings)`,
		`data-col="Cost"`,
		`>1790<`,
		`>540<`,
		`>576<`,
		`>1,200<`,
		`<a href="/w/Edinburgh">Edinburgh</a>`,
		`<a href="/w/Leith" class="new">Leith</a>`,
		`<a href="/d/wikidata/Q11577" class="new">Q11577</a>`,
		`<tfoot>`,
		`>42<`,
		`>2,316<`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("GET /d/prices missing %q:\n%s", want, html)
		}
	}
	// Column order check: Cost header appears between Quarters and Market.
	qPos := strings.Index(html, `data-col="Quarters"`)
	cPos := strings.Index(html, `data-col="Cost"`)
	mPos := strings.Index(html, `data-col="Market"`)
	if !(qPos > 0 && cPos > qPos && mPos > cPos) {
		t.Errorf("column order wrong: Quarters=%d Cost=%d Market=%d", qPos, cPos, mPos)
	}

	// Embed view with columns=, where= (including calculated Cost), sort=-Price, rows=1.
	articleMD := "# Grain Trade\n\n" +
		"![[d:prices|columns=Year, Price, Cost|where=Year > 1790|sort=-Price|rows=1]]\n\n" +
		"Missing embed fallback: ![[d:no_such_table|rows=5]]\n"
	if _, _, err := s.save("Grain Trade", articleMD, "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	aResp, aHTML := req(http.MethodGet, "/w/Grain_Trade", "", "")
	if aResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /w/Grain_Trade status=%d", aResp.StatusCode)
	}
	for _, want := range []string{
		`data-readonly="1"`,
		`<a href="/d/prices">d:prices</a>`,
		`>1792<`,
		`>60<`,
		`>1,200<`, // Cost for 1792 AND recomputed filtered total!
		`<a href="/d/no_such_table" class="new">d:no_such_table</a>`,
	} {
		if !strings.Contains(aHTML, want) {
			t.Errorf("embed view missing %q:\n%s", want, aHTML)
		}
	}
	// Filtered-out rows (1790, 1791) and unselected columns (Market, Quarters) must be absent.
	for _, nope := range []string{`>1790<`, `>1791<`, `data-col="Market"`, `data-col="Quarters"`, `>2,316<`} {
		if strings.Contains(aHTML, nope) {
			t.Errorf("embed view should not contain %q:\n%s", nope, aHTML)
		}
	}
}

func TestLegacySheetFenceDropped(t *testing.T) {
	s, req := setup(t)
	md := ":::sheet Old\nA,B\n1,2\n:::\n"
	if _, _, err := s.save("Old Sheet", md, "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	_, html := req(http.MethodGet, "/w/Old_Sheet", "", "")
	if strings.Contains(html, `class="sheet-box"`) {
		t.Errorf(":::sheet should no longer render as a spreadsheet:\n%s", html)
	}
}

const sheetReviewTable = "---\ncolumns:\n  Code: text\n  Rate: number\n  Note: text\n  Market: page\n---\n" +
	"| Code | Rate | Note | Market |\n|---|---|---|---|\n" +
	"| 007 | 0.0035 | see [[Barley]] and **x** | Leith |\n| 1e5 | | 54.125 | Perth |\n| a | 7 | y | Ayr |\n"

func TestSheetEvalMemoryBound(t *testing.T) {
	_, req := setup(t)
	body := `{"rows":[[` + strings.TrimSuffix(strings.Repeat(`"",`, 5000), ",") + `]` + strings.Repeat(`,[]`, 1999) + `]}`
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	resp, _ := req(http.MethodPost, "/s/sheets/eval", "", body)
	runtime.ReadMemStats(&b)
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("expected 413 for oversized grid, got %d", resp.StatusCode)
	}
	if mb := (b.TotalAlloc - a.TotalAlloc) >> 20; mb > 50 {
		t.Errorf("a request of %d bytes took %d MB", len(body), mb)
	}
}

func TestSheetWhereAndRepeatedEmbedBudget(t *testing.T) {
	s, _ := setup(t)
	if _, _, err := s.save("d:big", "---\ncolumns:\n  A: number\n---\n| A |\n|---|\n"+strings.Repeat("| 1 |\n", 5000), "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	// setAside() must route both embedded data tables and formula tables to the second process.
	if !setAside("![[d:big|where=SUM(all(A)) > 0|rows=1]]\n") {
		t.Error("setAside() missed ![[d:big]] embed")
	}
	if !setAside("| A | B |\n|---|---|\n| 1 | `=A*2` |\n") {
		t.Error("setAside() missed inline formula table")
	}

	at := time.Now()
	if _, err := s.render("![[d:big|where=SUM(all(A)) > 0|rows=1]]\n"); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(at); d > time.Second {
		t.Errorf("where=SUM(all(A)) > 0 took %v", d)
	}

	at = time.Now()
	if _, err := s.render(strings.Repeat("![[d:big]]\n", 30)); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(at); d > time.Second {
		t.Errorf("30 repeated embeds took %v", d)
	}
}

func TestSheetValuesPreservedAndInlineMarkup(t *testing.T) {
	s, _ := setup(t)
	if _, _, err := s.save("d:p", sheetReviewTable, "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	h, err := s.render("![[d:p]]\n")
	if err != nil {
		t.Fatal(err)
	}
	hs := string(h)
	for _, want := range []string{">007</td>", ">0.0035</td>", ">1e5</td>", ">54.125</td>", ">Barley</a>", "<strong>x</strong>", `data-val="007"`, `data-val="0.0035"`, `data-val="1e5"`} {
		if !strings.Contains(hs, want) {
			t.Errorf("not shown: %q in:\n%s", want, hs)
		}
	}
	h2, err := s.render("| A | B |\n|---|---|\n| 1 | `=A/1000` |\n")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(h2), ">0</td>") || !strings.Contains(string(h2), ">0.001</td>") {
		t.Errorf("1/1000 rendered wrong:\n%s", h2)
	}
}

func TestSheetSortDownEmptyLast(t *testing.T) {
	s, _ := setup(t)
	if _, _, err := s.save("d:p", sheetReviewTable, "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	h, err := s.render("![[d:p|sort=-Rate]]\n")
	if err != nil {
		t.Fatal(err)
	}
	hs := string(h)
	if strings.Index(hs, "Perth") < strings.Index(hs, "Leith") {
		t.Errorf("the row without a rate comes first:\n%s", hs)
	}
}

func TestSheetOptionMistakesNamed(t *testing.T) {
	s, _ := setup(t)
	if _, _, err := s.save("d:p", sheetReviewTable, "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	for _, o := range []string{"where=Nope > 1", "sort=Nope", "columns=Nope"} {
		h, err := s.render("![[d:p|" + o + "]]\n")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(h), "Nope") {
			t.Errorf("no word about the unknown column in %s:\n%s", o, h)
		}
	}
}

func TestSheetPageColumnIndexedAsLinks(t *testing.T) {
	s, _ := setup(t)
	if _, _, err := s.save("Leith", "# Leith\n", "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.save("d:p", sheetReviewTable, "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	n := 0
	if err := s.r.QueryRow(`select count(*) from links where name=(select id from names where name=?)`, fold("Leith")).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Error("the table does not count as a link to Leith")
	}
}

func TestSheetSparklinesAndSnapToZero(t *testing.T) {
	s, req := setup(t)

	// Level 1 inline Markdown table with row-wise sparkline, footer bar sparkline, and snap-to-zero balance.
	md := "# Quarterly Trends\n\n" +
		"| Item | Q1 | Q2 | Q3 | Q4 | Trend | Balance |\n" +
		"| --- | --: | --: | --: | --: | --- | --: |\n" +
		"| Oats | 10 | 25 | 15 | 40 | `=SPARKLINE(Q1, Q2, Q3, Q4)` | `=0.1+0.2-0.3` |\n" +
		"| Barley | -5 | 12 | 8 | 20 | `=SPARKLINE(Q1, Q2, Q3, Q4, \"bar\")` | `=SUM(10.1, -10.1)` |\n" +
		"| --- | --- | --- | --- | --- | --- | --- |\n" +
		"| Summary | `=SPARKLINE(Q1, \"winloss\")` | `=SUM(Q2)` | `=SUM(Q3)` | `=SUM(Q4)` | | `=SUM(Balance)` |\n"
	if _, _, err := s.save("Quarterly Trends", md, "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	resp, html := req(http.MethodGet, "/w/Quarterly_Trends", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /w/Quarterly_Trends status=%d", resp.StatusCode)
	}
	for _, want := range []string{
		`class="sheet-formula sheet-spark-cell"`,
		`<svg class="sheet-spark" role="img" aria-label="Line sparkline: 4 points, min 10, max 40"`,
		`data-val="10, 25, 15, 40"`,
		`aria-label="Bar sparkline: 4 points, min -5, max 20"`,
		`aria-label="Win/loss sparkline: 2 points, min -5, max 10"`,
		`<path fill="none" stroke="var(--link,#0969da)"`,
		`<path stroke="var(--red,#c01c28)"`,
		`xmlns="http://www.w3.org/2000/svg"`, // without it page.js can't show the picture again after an edit
		`data-raw="=0.1+0.2-0.3" data-val="0"`,
		`data-raw="=SUM(10.1, -10.1)" data-val="0"`,
		`>0<`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rendered L1 sparkline table missing %q:\n%s", want, html)
		}
	}
	if strings.Contains(html, "e-17") || strings.Contains(html, "e-16") {
		t.Errorf("snap-to-zero failed; residual float noise leaked:\n%s", html)
	}

	// Level 2 schema table with calculated sparkline column and footer sparkline.
	dataMD := strings.Join([]string{
		"---",
		"columns:",
		"  Crop: text",
		"  Q1: number",
		"  Q2: number",
		"  Q3: number",
		"  Trend: = SPARKLINE(Q1, Q2, Q3)",
		"totals:",
		"  Q1: = SPARKLINE(Q1, \"bar\")",
		"---",
		"",
		"| Crop | Q1 | Q2 | Q3 |",
		"| --- | --: | --: | --: |",
		"| Wheat | 12 | 18 | 30 |",
		"| Rye | 8 | 4 | 15 |",
		"",
	}, "\n")
	if _, _, err := s.save("d:crops", dataMD, "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	dResp, dHTML := req(http.MethodGet, "/d/crops", "", "")
	if dResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /d/crops status=%d", dResp.StatusCode)
	}
	for _, want := range []string{
		`class="sheet-formula sheet-spark-cell"`,
		`aria-label="Line sparkline: 3 points, min 12, max 30"`,
		`data-val="12, 18, 30"`,
		`aria-label="Bar sparkline: 2 points, min 8, max 12"`,
	} {
		if !strings.Contains(dHTML, want) {
			t.Errorf("GET /d/crops missing %q:\n%s", want, dHTML)
		}
	}

	// POST /s/sheets/eval returns svgs alongside plain-text values for live what-if editing.
	payload := `{"footerStart":0,"rows":[["Item","Q1","Q2","Q3","Trend"],["Oats","10","25","40","=SPARKLINE(Q1, Q2, Q3)"]]}`
	eResp, eBody := req(http.MethodPost, "/s/sheets/eval", "", payload, "Content-Type", "application/json")
	if eResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /s/sheets/eval status=%d body=%s", eResp.StatusCode, eBody)
	}
	var out struct {
		Values [][]string `json:"values"`
		SVGs   [][]string `json:"svgs"`
	}
	if err := json.Unmarshal([]byte(eBody), &out); err != nil {
		t.Fatal(err)
	}
	if out.Values[1][4] != "10, 25, 40" {
		t.Errorf("eval sparkline text value = %q, want %q", out.Values[1][4], "10, 25, 40")
	}
	if len(out.SVGs) < 2 || !strings.HasPrefix(out.SVGs[1][4], `<svg class="sheet-spark"`) {
		t.Errorf("eval sparkline svg missing: %+v", out.SVGs)
	}
}
