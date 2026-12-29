package sheetcalc

import "testing"

func TestResolveColumns(t *testing.T) {
	headers := []string{"Year", "Unit price", "Quarters", "Cost", "Market", "Q1", "Q2", "Dup", "Dup"}
	cases := []struct {
		name    string
		formula string
		row     int
		want    string
	}{
		{"same-row mul", "=Quarters*[Unit price]", 1, "=C2*B2"},
		{"case-insensitive", "=quarters*[unit price]", 2, "=C3*B3"},
		{"bracketed space", "=[Unit price]*Quarters", 1, "=B2*C2"},
		{"sum rows above", "=SUM(Cost)", 3, "=SUM(D2:D3)"},
		{"sum single row above", "=SUM(Cost)", 2, "=SUM(D2:D2)"},
		{"sum on first data row", "=SUM(Cost)", 1, "=SUM(#REF!)"},
		{"iferror catches row1 sum", "=IFERROR(SUM(Cost), 0)", 1, "=IFERROR(SUM(#REF!), 0)"},
		{"nested aggregate and scalar", "=ROUND(SUM(Cost)/SUM(Quarters), 2)", 3, "=ROUND(SUM(D2:D3)/SUM(C2:C3), 2)"},
		{"expr inside sum stays scalar", "=SUM(Quarters*[Unit price])", 3, "=SUM(C4*B4)"},
		{"column vs function name", "=IF(Year>1790, YEAR(DATE(Year,1,1)), 0)", 1, "=IF(A2>1790, YEAR(DATE(A2,1,1)), 0)"},
		{"A1-like column names win", "=Q1+Q2", 1, "=F2+G2"},
		{"raw A1 rejected", "=B2*C2", 1, "=#NAME?*#NAME?"},
		{"dollar A1 rejected", "=$B$2*Quarters", 1, "=#NAME?*C2"},
		{"duplicate header ambiguous", "=Dup+1", 1, "=#NAME?+1"},
		{"unknown bracketed col", "=[No Such Col]+1", 1, "=#NAME?+1"},
		{"unclosed bracket", "=[Unit price", 1, "=#VALUE!"},
		{"string literal untouched", `="Cost is "&Cost`, 2, `="Cost is "&D3`},
		{"booleans untouched", `=IF(AND(TRUE, Year>1790), "ok", FALSE)`, 1, `=IF(AND(TRUE, A2>1790), "ok", FALSE)`},
		{"sumif range and scalar args", `=SUMIF(Market, "London", Cost)`, 3, `=SUMIF(E2:E3, "London", D2:D3)`},
		{"sumif same-row criterion", `=SUMIF(Market, Market, Cost)`, 3, `=SUMIF(E2:E3, E4, D2:D3)`},
		{"countifs pairs", `=COUNTIFS(Market, "London", Year, ">1790")`, 3, `=COUNTIFS(E2:E3, "London", A2:A3, ">1790")`},
		{"sumifs pairs", `=SUMIFS(Cost, Market, "London", Year, ">1790")`, 3, `=SUMIFS(D2:D3, E2:E3, "London", A2:A3, ">1790")`},
		{"xlookup scalar and ranges", `=XLOOKUP(Market, Market, Cost, 0)`, 3, `=XLOOKUP(E4, E2:E3, D2:D3, 0)`},
		{"index match", `=INDEX(Cost, MATCH("London", Market, 0))`, 3, `=INDEX(D2:D3, MATCH("London", E2:E3, 0))`},
		{"textjoin range", `=TEXTJOIN(", ", TRUE, Market)`, 3, `=TEXTJOIN(", ", TRUE, E2:E3)`},
		{"non-formula untouched", "54", 1, "54"},
	}
	for _, tc := range cases {
		if got := ResolveColumns(tc.formula, headers, tc.row); got != tc.want {
			t.Errorf("%s: ResolveColumns(%q, row=%d) = %q, want %q", tc.name, tc.formula, tc.row, got, tc.want)
		}
	}

	// Unicode headers and escaped ] inside brackets.
	uHeaders := []string{"År", "Pris [£]", "Quantité"}
	if got := ResolveColumns("=År+[Pris [£]]]*Quantité", uHeaders, 1); got != "=A2+B2*C2" {
		t.Errorf("unicode/escaped bracket: got %q, want =A2+B2*C2", got)
	}
}

func TestEvalTableFormatProposalExample(t *testing.T) {
	rows := [][]string{
		{"Year", "Price", "Quarters", "Cost"},
		{"1790", "54", "10", "=Price*Quarters"},
		{"1791", "48", "12", "=Price*Quarters"},
		{"Total", "", "=SUM(Quarters)", "=SUM(Cost)"},
	}
	vals, cols, fcount := EvalTable(rows)
	if cols != 4 || fcount != 4 {
		t.Fatalf("cols=%d fcount=%d, want 4, 4", cols, fcount)
	}
	assertNum(t, "1790 Cost", vals[1][3], 540)
	assertNum(t, "1791 Cost", vals[2][3], 576)
	assertNum(t, "Total Quarters", vals[3][2], 22)
	assertNum(t, "Total Cost", vals[3][3], 1116)
}
