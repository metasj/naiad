//go:build !no_sheets

package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestSheetsBlockAndEvalAPI(t *testing.T) {
	s, req := setup(t)
	md := "# Budget\n\n:::sheet Harvest 2026\nParish,Acres,Yield,Revenue\nLothian,100,40,=B2*C2\nFife,50,30,=B3*C3\nTotal,=SUM(B2:B3),=AVERAGE(C2:C3),=SUM(D2:D3)\n:::\n"
	if _, _, err := s.save("Budget", md, "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	resp, html := req(http.MethodGet, "/w/Budget", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /w/Budget status=%d", resp.StatusCode)
	}
	for _, want := range []string{
		`class="sheet-box"`,
		`Harvest 2026`,
		`data-a1="D2"`,
		`data-raw="=B2*C2"`,
		`>4,000<`,
		`>1,500<`,
		`>5,500<`,
		`>150<`,
		`>35<`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rendered sheet missing %q:\n%s", want, html)
		}
	}

	// Test POST /sheets/eval live recalculation endpoint.
	payload := `{"rows":[["Item","Qty","Price","Total"],["Plough","3","120","=B2*C2"],["Scythe","10","15","=B3*C3"],["Sum","","","=SUM(D2:D3)"]]}`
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

func TestParseSheetCSVFormulas(t *testing.T) {
	raw := strings.Join([]string{
		`Parish,Acres,Share,Status`,
		`East Lothian,420,=ROUND(B2/$B$4*100,1),=IF(B2>=300,"Above avg","Below avg")`,
		`"Cupar, Fife",180,"=ROUND(B3/$B$4*100,1)","=IF(B3>=300,""Above, avg"",""Below avg"")"`,
		`Total,=SUM(B2:B3),=SUM(C2:C3),`,
	}, "\n")
	rows := parseSheetCSV(raw)
	if len(rows) != 4 {
		t.Fatalf("got %d rows, want 4: %+v", len(rows), rows)
	}
	if rows[1][2] != "=ROUND(B2/$B$4*100,1)" {
		t.Errorf("row 1 share = %q", rows[1][2])
	}
	if rows[1][3] != `=IF(B2>=300,"Above avg","Below avg")` {
		t.Errorf("row 1 status = %q", rows[1][3])
	}
	if rows[2][0] != "Cupar, Fife" || rows[2][3] != `=IF(B3>=300,"Above, avg","Below avg")` {
		t.Errorf("row 2 quoted fields = %+v", rows[2])
	}
	vals, cols, fcount := evalSheetRows(rows)
	if cols != 4 || fcount != 6 {
		t.Fatalf("cols=%d fcount=%d", cols, fcount)
	}
	if got := formatSheetVal(vals[1][2]); got != "70" {
		t.Errorf("East Lothian share = %q, want 70", got)
	}
	if got := formatSheetVal(vals[1][3]); got != "Above avg" {
		t.Errorf("East Lothian status = %q, want Above avg", got)
	}
	if got := formatSheetVal(vals[2][3]); got != "Below avg" {
		t.Errorf("Cupar status = %q, want Below avg", got)
	}
	if got := formatSheetVal(vals[3][1]); got != "600" {
		t.Errorf("Total acres = %q, want 600", got)
	}
}
