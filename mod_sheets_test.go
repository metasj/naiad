//go:build !no_sheets

package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestMarkdownTableFormulasAndEvalAPI(t *testing.T) {
	s, req := setup(t)
	// Exact short-table example from FORMAT.md plus bracketed column name & wikilink in a non-formula cell.
	md := "# Grain Prices\n\n" +
		"| Year | Unit price | Quarters | Cost | Market |\n" +
		"| --- | --: | --: | --: | --- |\n" +
		"| 1790 | 54 | 10 | =[Unit price]*Quarters | [[Edinburgh]] |\n" +
		"| 1791 | 48 | 12 | =[Unit price]*Quarters | [[Leith]] |\n" +
		"| Total | | =SUM(Quarters) | =SUM(Cost) | |\n"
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
		`data-raw="=[Unit price]*Quarters"`,
		`data-raw="=SUM(Cost)"`,
		`>540<`,
		`>576<`,
		`>22<`,
		`>1,116<`,
		`<a href="/w/Edinburgh"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rendered formula table missing %q:\n%s", want, html)
		}
	}

	// Plain Markdown tables without formulas must NOT get wrapped in .sheet-box.
	plainMD := "| A | B |\n| --- | --- |\n| 1 | 2 |\n"
	if _, _, err := s.save("Plain Table", plainMD, "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	_, plainHTML := req(http.MethodGet, "/w/Plain_Table", "", "")
	if strings.Contains(plainHTML, `class="sheet-box"`) {
		t.Errorf("plain table without formulas should not render .sheet-box:\n%s", plainHTML)
	}

	// Test POST /sheets/eval live recalculation endpoint with column-named formulas.
	payload := `{"rows":[["Item","Qty","Unit price","Total"],["Plough","3","120","=Qty*[Unit price]"],["Scythe","10","15","=Qty*[Unit price]"],["Sum","","","=SUM(Total)"]]}`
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

func TestMarkdownFormulaEscapesAndCollisions(t *testing.T) {
	s, req := setup(t)
	// Formulas containing multiple '*', '<' / '>', '[col](...)', and escaped/code literal '=' cells.
	md := "| Price | Quarters | Bonus | Calc | Check | Literal |\n" +
		"| --: | --: | --: | --: | --- | --- |\n" +
		"| 10 | 5 | 2 | =Price*Quarters+Price*Bonus | =IF(Price<20, \"<ok>\", \"high\") | `=Price*2` |\n" +
		"| 30 | 4 | 1 | =Price*Quarters+Price*Bonus | =IF(Price<20, \"<ok>\", \"high\") | \\=Price*2 |\n"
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
		`<code>=Price*2</code>`,
		`=Price*2`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("formula edge case missing %q:\n%s", want, html)
		}
	}
	if strings.Contains(html, "<em>Quarters+Price</em>") {
		t.Errorf("Markdown emphasis mangled multiplication formula:\n%s", html)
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
