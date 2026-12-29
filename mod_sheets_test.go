//go:build !no_sheets

package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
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

	// Test POST /sheets/eval live recalculation endpoint with footerStart.
	payload := `{"footerStart":3,"rows":[["Item","Qty","Unit price","Total"],["Plough","3","120","=Qty*[Unit price]"],["Scythe","10","15","=Qty*[Unit price]"],["Sum","","","=SUM(Total)"]]}`
	eResp, eBody := req(http.MethodPost, "/sheets/eval", "", payload, "Content-Type", "application/json")
	if eResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /sheets/eval status=%d body=%s", eResp.StatusCode, eBody)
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

	// Direct view of /w/d:prices: columns ordered with calculated Cost, unit in header,
	// no comma in Year, typed page/item links, and dynamic totals footer.
	resp, html := req(http.MethodGet, "/w/d:prices", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /w/d:prices status=%d", resp.StatusCode)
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
		`<a href="/w/d:wikidata/Q11577" class="new">Q11577</a>`,
		`<tfoot>`,
		`>42<`,
		`>2,316<`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("GET /w/d:prices missing %q:\n%s", want, html)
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
		`<a href="/w/d:prices">d:prices</a>`,
		`>1792<`,
		`>60<`,
		`>1,200<`, // Cost for 1792 AND recomputed filtered total!
		`<a href="/w/d:no_such_table" class="new">d:no_such_table</a>`,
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

func TestDataPageKindGate(t *testing.T) {
	s, req := setup(t)
	// Explicit kind: sheet or unknown kind: must fail closed: neither Level 2 schema rendering
	// nor Level 1 formula evaluation should run, and ![[d:...]] falls back to a plain link.
	for _, tc := range []struct {
		title string
		kind  string
	}{
		{"d:budget", "sheet"},
		{"d:mapdata", "geojson"},
	} {
		md := "---\nkind: " + tc.kind + "\ncolumns:\n  A: number\n  B: = A * 2\n---\n\n| A | B |\n| --- | --- |\n| 10 | `=A*2` |\n"
		if _, _, err := s.save(tc.title, md, "ann", "", 0); err != nil {
			t.Fatal(err)
		}
		_, html := req(http.MethodGet, "/w/"+tc.title, "", "")
		if strings.Contains(html, `class="sheet-box"`) || strings.Contains(html, `class="sheet-table"`) {
			t.Errorf("kind:%s page %s should fail closed without sheet-box:\n%s", tc.kind, tc.title, html)
		}
		if !strings.Contains(html, `<code>=A*2</code>`) {
			t.Errorf("kind:%s page %s should preserve literal formula code span:\n%s", tc.kind, tc.title, html)
		}
	}
	host := "Sheet embed: ![[d:budget]]\n\nUnknown embed: ![[d:mapdata]]\n"
	if _, _, err := s.save("Gate Host", host, "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	_, hostHTML := req(http.MethodGet, "/w/Gate_Host", "", "")
	if strings.Contains(hostHTML, `class="sheet-box"`) {
		t.Errorf("kind:sheet / unknown kind embeds must not expand:\n%s", hostHTML)
	}
	for _, want := range []string{`<a href="/w/d:budget">d:budget</a>`, `<a href="/w/d:mapdata">d:mapdata</a>`} {
		if !strings.Contains(hostHTML, want) {
			t.Errorf("embed fallback missing %q:\n%s", want, hostHTML)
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
