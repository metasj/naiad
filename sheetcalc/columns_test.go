package sheetcalc

import "testing"

func TestResolveColumnsL1L2(t *testing.T) {
	headers := []string{"Year", "Unit price", "Quarters", "Cost", "Market", "Q1", "Q2", "Dup", "Dup"}
	dataRow1 := ResolveCtx{Row: 1, DataEnd: 3, SectionStart: 1, InFooter: false}
	dataRow3 := ResolveCtx{Row: 3, DataEnd: 3, SectionStart: 1, InFooter: false}
	footerRow := ResolveCtx{Row: 4, DataEnd: 3, SectionStart: 1, InFooter: true}

	cases := []struct {
		name    string
		formula string
		ctx     ResolveCtx
		want    string
	}{
		{"same-row mul", "=Quarters*[Unit price]", dataRow1, "=C2*B2"},
		{"case-insensitive", "=quarters*[unit price]", dataRow3, "=C4*B4"},
		{"row-wise average stays scalar", "=AVERAGE(Q1, Q2)", dataRow1, "=AVERAGE(F2, G2)"},
		{"column-wise all() in data row", "=Cost/SUM(all(Cost))", dataRow1, "=D2/SUM(D2:D4)"},
		{"all() with bracketed name", "=AVERAGE(all([Unit price]))", dataRow1, "=AVERAGE(B2:B4)"},
		{"above() on row 3", "=SUM(above(Cost))", dataRow3, "=SUM(D2:D3)"},
		{"above() on row 1 is #REF!", "=IFERROR(SUM(above(Cost)), 0)", dataRow1, "=IFERROR(SUM(#REF!), 0)"},
		{"prev() on row 3", "=[Unit price]-prev([Unit price])", dataRow3, "=B4-B3"},
		{"prev(col, 2) on row 3", "=[Unit price]-prev([Unit price], 2)", dataRow3, "=B4-B2"},
		{"prev() on row 1 is #REF!", "=IFERROR(prev(Cost), 0)", dataRow1, "=IFERROR(#REF!, 0)"},
		{"footer aggregate shorthand", "=SUM(Cost)", footerRow, "=SUM(D2:D4)"},
		{"footer own-row division", "=Cost/Quarters", footerRow, "=D5/C5"},
		{"footer sumif shorthand", `=SUMIF(Market, "London", Cost)`, footerRow, `=SUMIF(E2:E4, "London", D2:D4)`},
		{"data row sumif explicit all()", `=SUMIF(all(Market), Market, all(Cost))`, dataRow1, `=SUMIF(E2:E4, E2, D2:D4)`},
		{"column vs function name", "=IF(Year>1790, YEAR(DATE(Year,1,1)), 0)", dataRow1, "=IF(A2>1790, YEAR(DATE(A2,1,1)), 0)"},
		{"A1-like column names win", "=Q1+Q2", dataRow1, "=F2+G2"},
		{"raw A1 rejected", "=B2*C2", dataRow1, "=#NAME?*#NAME?"},
		{"dollar A1 rejected", "=$B$2*Quarters", dataRow1, "=#NAME?*C2"},
		{"duplicate header ambiguous", "=Dup+1", dataRow1, "=#NAME?+1"},
		{"unknown bracketed col", "=[No Such Col]+1", dataRow1, "=#NAME?+1"},
		{"unclosed bracket", "=[Unit price", dataRow1, "=#VALUE!"},
		{"string literal untouched", `="Cost is "&Cost`, dataRow3, `="Cost is "&D4`},
		{"booleans untouched", `=IF(AND(TRUE, Year>1790), "ok", FALSE)`, dataRow1, `=IF(AND(TRUE, A2>1790), "ok", FALSE)`},
		{"non-formula untouched", "54", dataRow1, "54"},
	}
	for _, tc := range cases {
		if got := ResolveColumns(tc.formula, headers, tc.ctx); got != tc.want {
			t.Errorf("%s: ResolveColumns(%q) = %q, want %q", tc.name, tc.formula, got, tc.want)
		}
	}

	// Unicode headers and escaped ] inside brackets.
	uHeaders := []string{"År", "Pris [£]", "Quantité"}
	if got := ResolveColumns("=År+[Pris [£]]]*Quantité", uHeaders, dataRow1); got != "=A2+B2*C2" {
		t.Errorf("unicode/escaped bracket: got %q, want =A2+B2*C2", got)
	}
}

func TestEvalTableFooterAndShare(t *testing.T) {
	rows := [][]string{
		{"Year", "Price", "Quarters", "Cost", "Share", "Delta"},
		{"1790", "54", "10", "=Price*Quarters", "=ROUND(Cost/SUM(all(Cost))*100, 1)", "=IFERROR(Price-prev(Price), 0)"},
		{"1791", "48", "12", "=Price*Quarters", "=ROUND(Cost/SUM(all(Cost))*100, 1)", "=IFERROR(Price-prev(Price), 0)"},
		{"Total", "=ROUND(Cost/Quarters, 2)", "=SUM(Quarters)", "=SUM(Cost)", "=SUM(Share)", ""},
	}
	sc, vals, cols, fcount := EvalTableFooter(rows, 3)
	if cols != 6 || fcount != 10 {
		t.Fatalf("cols=%d fcount=%d, want 6, 10", cols, fcount)
	}
	assertNum(t, "1790 Cost", vals[1][3], 540)
	assertNum(t, "1791 Cost", vals[2][3], 576)
	assertNum(t, "1790 Share", vals[1][4], 48.4)
	assertNum(t, "1791 Share", vals[2][4], 51.6)
	assertNum(t, "1790 Delta", vals[1][5], 0)
	assertNum(t, "1791 Delta", vals[2][5], -6)
	assertNum(t, "Total Quarters", vals[3][2], 22)
	assertNum(t, "Total Cost", vals[3][3], 1116)
	assertNum(t, "Total Weighted Price", vals[3][1], 50.73)
	assertNum(t, "Total Share", vals[3][4], 100)

	// EvalWhere works against both stored and calculated columns + all() aggregates!
	cm := NewColumnMap(rows[0])
	if cm.EvalWhere(sc, "Year > 1790", 1, 2) || !cm.EvalWhere(sc, "Year > 1790", 2, 2) {
		t.Errorf("EvalWhere Year > 1790 failed")
	}
	if cm.EvalWhere(sc, "Cost > AVERAGE(all(Cost))", 1, 2) || !cm.EvalWhere(sc, "Cost > AVERAGE(all(Cost))", 2, 2) {
		t.Errorf("EvalWhere Cost > AVERAGE(all(Cost)) failed")
	}
}

func TestCommaNumbersAndSpanMarkers(t *testing.T) {
	rows := [][]string{
		{"Group", "Qty", "Price", "Cost"},
		{"Grain", "1,000", "2.5", "=Qty*Price"},
		{"^", "2,500", "−1", "=Qty*Price"},
		{"Total", "=SUM(Qty)", "", "=SUM(Cost)"},
	}
	_, vals, _, _ := EvalTableFooter(rows, 3)
	assertNum(t, "row1 cost", vals[1][3], 2500)
	assertNum(t, "row2 cost (unicode minus)", vals[2][3], -2500)
	assertNum(t, "total qty", vals[3][1], 3500)
	assertNum(t, "total cost", vals[3][3], 0)
	if vals[2][0].Kind != ValEmpty {
		t.Errorf("span marker ^ should evaluate as ValEmpty, got %+v", vals[2][0])
	}

	// Malformed commas stay strings, not numbers.
	s := NewSheet()
	s.Set(0, 0, "1,2")
	assertStr(t, "malformed comma", s.Eval(0, 0), "1,2")
}
