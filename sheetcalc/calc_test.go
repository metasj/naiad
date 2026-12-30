package sheetcalc

import (
	"fmt"
	"math"
	"strconv"
	"testing"
)

func assertNum(t *testing.T, label string, got Val, want float64) {
	t.Helper()
	if got.Kind != ValNum || math.Abs(got.Num-want) > 1e-9 {
		t.Errorf("%s: got %+v, want Num(%g)", label, got, want)
	}
}

func assertStr(t *testing.T, label string, got Val, want string) {
	t.Helper()
	if got.Kind != ValStr || got.Str != want {
		t.Errorf("%s: got %+v, want Str(%q)", label, got, want)
	}
}

func assertBool(t *testing.T, label string, got Val, want bool) {
	t.Helper()
	if got.Kind != ValBool || got.Bool != want {
		t.Errorf("%s: got %+v, want Bool(%v)", label, got, want)
	}
}

func assertErr(t *testing.T, label string, got Val, want string) {
	t.Helper()
	if got.Kind != ValErr || got.Str != want {
		t.Errorf("%s: got %+v, want Err(%s)", label, got, want)
	}
}

func TestAccuracy25Formulas(t *testing.T) {
	s := NewSheet()
	// Sample ledger in A1:D6
	rows := [][]string{
		{"Item", "Region", "Qty", "Price"},
		{"Plough", "Lothian", "10", "12.5"},
		{"Scythe", "Fife", "25", "4.0"},
		{"Plough", "Fife", "15", "12.5"},
		{"Harrow", "Lothian", "5", "30.0"},
		{"Cart", "Borders", "", "80.0"},
	}
	for r, row := range rows {
		for c, v := range row {
			s.Set(c, r, v)
		}
	}

	// 1-4: Arithmetic, %, power right-associativity, string concat
	assertNum(t, "arith", s.EvalFormula("=(10+5)*2-4/2"), 28)
	assertNum(t, "percent", s.EvalFormula("=250*12.5%"), 31.25)
	assertNum(t, "power", s.EvalFormula("=2^3^2"), 512)
	assertStr(t, "concat", s.EvalFormula(`=A2&" ("&B2&")"`), "Plough (Lothian)")

	// 5-10: Aggregates & stats
	assertNum(t, "SUM", s.EvalFormula("=SUM(C2:C6)"), 55)
	assertNum(t, "AVERAGE", s.EvalFormula("=AVERAGE(C2:C6)"), 13.75)
	assertNum(t, "COUNT", s.EvalFormula("=COUNT(C2:C6)"), 4)
	assertNum(t, "COUNTA", s.EvalFormula("=COUNTA(A2:A6)"), 5)
	assertNum(t, "MIN/MAX", s.EvalFormula("=MAX(D2:D6)-MIN(D2:D6)"), 76)
	assertNum(t, "MEDIAN/PRODUCT", s.EvalFormula("=MEDIAN(C2:C5)+PRODUCT(2,3,4)"), 12.5+24)

	// 11-15: Logic & error handling (short-circuit)
	assertStr(t, "IF", s.EvalFormula(`=IF(C2>=10,"bulk","single")`), "bulk")
	assertStr(t, "IFS", s.EvalFormula(`=IFS(C5>20,"high",C5>=5,"mid",TRUE,"low")`), "mid")
	assertNum(t, "IFERROR", s.EvalFormula("=IFERROR(10/0, 99)"), 99)
	assertStr(t, "IFNA", s.EvalFormula(`=IFNA(VLOOKUP("Missing",A2:D6,4,FALSE),"none")`), "none")
	assertBool(t, "AND/OR/NOT", s.EvalFormula(`=AND(OR(C2=10,C2=0),NOT(A2="Scythe"))`), true)

	// 16-18: Math functions
	assertNum(t, "ROUND/UP/DOWN", s.EvalFormula("=ROUND(3.14159,2)+ROUNDUP(1.21,1)+ROUNDDOWN(1.29,1)"), 3.14+1.3+1.2)
	assertNum(t, "MOD", s.EvalFormula("=MOD(-7, 3)"), 2) // Excel MOD(-7, 3) == 2
	assertNum(t, "ABS/INT/SQRT/POWER", s.EvalFormula("=ABS(-4)+INT(-2.3)+SQRT(16)+POWER(2,3)"), 4+(-3)+4+8)

	// 19-21: Lookups (VLOOKUP, XLOOKUP, INDEX+MATCH)
	assertNum(t, "VLOOKUP exact", s.EvalFormula(`=VLOOKUP("scythe",A2:D6,4,FALSE)`), 4.0)
	assertNum(t, "XLOOKUP exact", s.EvalFormula(`=XLOOKUP("Harrow",A2:A6,D2:D6,0)`), 30.0)
	assertStr(t, "INDEX+MATCH", s.EvalFormula(`=INDEX(B2:B6,MATCH(30,D2:D6,0))`), "Lothian")

	// 22-23: Conditional aggregates (COUNTIF/SUMIF/COUNTIFS/SUMIFS with operators & wildcards)
	assertNum(t, "COUNTIF wildcard", s.EvalFormula(`=COUNTIF(A2:A6,"P*")`), 2)
	assertNum(t, "SUMIF", s.EvalFormula(`=SUMIF(A2:A6,"Plough",C2:C6)`), 25)
	assertNum(t, "COUNTIFS", s.EvalFormula(`=COUNTIFS(B2:B6,"Fife",C2:C6,">=15")`), 2)
	assertNum(t, "SUMIFS", s.EvalFormula(`=SUMIFS(C2:C6,A2:A6,"Plough",B2:B6,"Lothian")`), 10)

	// 24: Text functions
	assertStr(t, "TEXT", s.EvalFormula(`=TEXTJOIN("-",TRUE,UPPER(LEFT(TRIM("  old  scotch "),3)),MID("Lothian",3,3),SUBSTITUTE("a_b_c","_","/",2))`), "OLD-thi-a_b/c")
	assertNum(t, "LEN", s.EvalFormula(`=LEN(LOWER("Naiad"))`), 5)

	// 25: Date serial parity (2026-12-29 == Excel serial 46385)
	assertNum(t, "DATE", s.EvalFormula("=DATE(2026,12,29)"), 46385)
	assertNum(t, "YEAR/MONTH/DAY", s.EvalFormula("=YEAR(DATE(2026,12,29))*10000+MONTH(DATE(2026,12,29))*100+DAY(DATE(2026,12,29))"), 20261229)
}

func TestSafetyGuardsAndErrors(t *testing.T) {
	s := NewSheet()
	_ = s.SetA1("A1", "=B1+1")
	_ = s.SetA1("B1", "=A1+1")
	assertErr(t, "cycle", s.EvalA1("A1"), ErrCycle)

	_ = s.SetA1("C1", "=1/0")
	assertErr(t, "div0", s.EvalA1("C1"), ErrDiv0)

	_ = s.SetA1("D1", "=NO_SUCH_FN(1)")
	assertErr(t, "name", s.EvalA1("D1"), ErrName)

	// Range cap guard
	s.Limits.MaxRangeCells = 100
	assertErr(t, "range limit", s.EvalFormula("=SUM(A1:Z100)"), ErrLimit)

	// Step cap guard
	s.Limits = DefaultLimits()
	s.Limits.MaxSteps = 5
	_ = s.SetA1("E1", "=1+2+3+4+5+6+7+8")
	assertErr(t, "step limit", s.EvalA1("E1"), ErrLimit)
}

func TestShiftFormula(t *testing.T) {
	cases := []struct {
		in   string
		op   ShiftOp
		want string
	}{
		{
			in:   "=SUM(A2:A10)+$B$5+B5",
			op:   ShiftOp{Kind: InsertRow, At: 3, Count: 2},
			want: "=SUM(A2:A12)+$B$5+B7",
		},
		{
			in:   `=IF(C4>0, B4, "C4 stays text")`,
			op:   ShiftOp{Kind: DeleteRow, At: 3, Count: 1}, // deletes row 4 (0-based 3)
			want: `=IF(#REF!>0, #REF!, "C4 stays text")`,
		},
		{
			in:   "=VLOOKUP(A2,$B$1:$D$50,3,FALSE)+E2",
			op:   ShiftOp{Kind: InsertCol, At: 1, Count: 1},
			want: "=VLOOKUP(A2,$B$1:$D$50,3,FALSE)+F2",
		},
		{
			in:   "=A1+B1+C1",
			op:   ShiftOp{Kind: DeleteCol, At: 1, Count: 1},
			want: "=A1+#REF!+B1",
		},
	}
	for _, tc := range cases {
		if got := ShiftFormula(tc.in, tc.op); got != tc.want {
			t.Errorf("ShiftFormula(%q, %+v) = %q, want %q", tc.in, tc.op, got, tc.want)
		}
	}
}

// ---------- Benchmarks (for side-by-side comparison vs Excelize & IronCalc) ----------

func build10kArithSheet() *Sheet {
	s := NewSheet()
	s.Limits.MaxSteps = 2_000_000
	for r := range 10000 {
		s.Set(0, r, strconv.Itoa(r+1))
		s.Set(1, r, "1.25")
		s.Set(2, r, strconv.Itoa(r%17))
		s.Set(3, r, fmt.Sprintf("=A%d*B%d+C%d", r+1, r+1, r+1))
	}
	s.Set(4, 0, "=SUM(D1:D10000)")
	s.Set(4, 1, "=AVERAGE(D1:D10000)")
	return s
}

func BenchmarkEval10kArith(b *testing.B) {
	s := build10kArithSheet()
	s.Recalc()
	if v := s.Eval(4, 0); v.Kind != ValNum || v.Num <= 0 {
		b.Fatalf("unexpected SUM: %+v", v)
	}
	b.ResetTimer()
	for range b.N {
		s.Recalc()
	}
}

func BenchmarkParseAndEval10kArith(b *testing.B) {
	for range b.N {
		s := build10kArithSheet()
		s.Recalc()
	}
}

func BenchmarkEval10kVLookup(b *testing.B) {
	s := NewSheet()
	s.Limits.MaxSteps = 2_000_000
	for r := range 10000 {
		key := fmt.Sprintf("KEY-%05d", r)
		s.Set(0, r, key)
		s.Set(1, r, strconv.Itoa(r*3))
		// Look up keys in reverse order to defeat trivial sequential locality.
		s.Set(2, r, fmt.Sprintf("KEY-%05d", 9999-r))
		s.Set(3, r, fmt.Sprintf("=VLOOKUP(C%d,$A$1:$B$10000,2,FALSE)", r+1))
	}
	s.Recalc()
	if v := s.Eval(3, 0); v.Kind != ValNum || v.Num != 9999*3 {
		b.Fatalf("unexpected VLOOKUP result: %+v", v)
	}
	b.ResetTimer()
	for range b.N {
		s.Recalc()
	}
}

func BenchmarkEvalChain1000(b *testing.B) {
	s := NewSheet()
	s.Set(0, 0, "1")
	for r := 1; r < 1000; r++ {
		s.Set(0, r, fmt.Sprintf("=A%d+1", r))
	}
	s.Recalc()
	if v := s.Eval(0, 999); v.Kind != ValNum || v.Num != 1000 {
		b.Fatalf("unexpected chain end: %+v", v)
	}
	b.ResetTimer()
	for range b.N {
		s.Recalc()
	}
}

func BenchmarkEvalSumifs1000(b *testing.B) {
	s := NewSheet()
	s.Limits.MaxSteps = 2_000_000
	regions := []string{"Lothian", "Fife", "Borders", "Ayrshire", "Angus"}
	for r := range 1000 {
		s.Set(0, r, regions[r%len(regions)])
		s.Set(1, r, strconv.Itoa((r%12)+1))
		s.Set(2, r, strconv.Itoa((r*7)%100))
	}
	for q := range 100 {
		reg := regions[q%len(regions)]
		s.Set(4, q, fmt.Sprintf(`=SUMIFS(C1:C1000,A1:A1000,"%s",B1:B1000,">=%d")`, reg, (q%6)+1))
	}
	s.Recalc()
	b.ResetTimer()
	for range b.N {
		s.Recalc()
	}
}
