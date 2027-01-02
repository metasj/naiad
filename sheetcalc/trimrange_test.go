package sheetcalc

import "testing"

func TestNonEmptyRangeClippingSavesBudget(t *testing.T) {
	s := NewSheet()
	for r := range 10 {
		s.Set(0, r, "item")
		s.Set(1, r, "10")
	}
	s.Set(0, 4, "target")
	s.Set(1, 4, "42")

	// Tight budget (500 steps): scanning 50,000 rows without clipping would hit #LIMIT!.
	s.Budget = &Budget{Limit: 500}

	assertNum(t, "SUM clipped", s.EvalFormula("=SUM(B1:B50000)"), 132)
	assertNum(t, "COUNT clipped", s.EvalFormula("=COUNT(B1:B50000)"), 10)
	assertNum(t, "COUNTA clipped", s.EvalFormula("=COUNTA(A1:A50000)"), 10)
	assertNum(t, "AVERAGE clipped", s.EvalFormula("=AVERAGE(B1:B50000)"), 13.2)
	assertNum(t, "VLOOKUP clipped", s.EvalFormula(`=VLOOKUP("target",A1:B50000,2,FALSE)`), 42)
	assertNum(t, "XLOOKUP clipped", s.EvalFormula(`=XLOOKUP("target",A1:A50000,B1:B50000,0)`), 42)
	assertNum(t, "MATCH clipped", s.EvalFormula(`=MATCH("target",A1:A50000,0)`), 5)
	assertNum(t, "SUMIF clipped", s.EvalFormula(`=SUMIF(A1:A50000,"target",B1:B50000)`), 42)
	assertNum(t, "COUNTIF clipped", s.EvalFormula(`=COUNTIF(A1:A50000,"item")`), 9)

	// Empty-matching COUNTIF must NOT clip away trailing empty cells.
	s2 := NewSheet()
	s2.Set(0, 0, "x")
	s2.Set(0, 1, "y")
	assertNum(t, "COUNTIF blank", s2.EvalFormula(`=COUNTIF(A1:A10,"")`), 8)

	// TEXTJOIN with ignoreEmpty=FALSE must NOT clip away trailing empty cells.
	assertStr(t, "TEXTJOIN keep empty", s2.EvalFormula(`=TEXTJOIN("-",FALSE,A1:A4)`), "x-y--")
	// TEXTJOIN with ignoreEmpty=TRUE skips empty cells cleanly even on a huge range.
	s2.Budget = &Budget{Limit: 200}
	assertStr(t, "TEXTJOIN skip empty", s2.EvalFormula(`=TEXTJOIN("-",TRUE,A1:A50000)`), "x-y")
}

func TestTrimRangeAndDotSyntax(t *testing.T) {
	s := NewSheet()
	// A1 empty, A2="x", A3 empty, A4="y", A5 empty
	_ = s.SetA1("A2", "x")
	_ = s.SetA1("A4", "y")

	// Modes: 0=none, 1=leading, 2=trailing, 3=both (default)
	assertStr(t, "mode 3 default", s.EvalFormula(`=TEXTJOIN("-",FALSE,TRIMRANGE(A1:A5))`), "x--y")
	assertStr(t, "mode 1 leading", s.EvalFormula(`=TEXTJOIN("-",FALSE,TRIMRANGE(A1:A5,1))`), "x--y-")
	assertStr(t, "mode 2 trailing", s.EvalFormula(`=TEXTJOIN("-",FALSE,TRIMRANGE(A1:A5,2))`), "-x--y")
	assertStr(t, "mode 0 none", s.EvalFormula(`=TEXTJOIN("-",FALSE,TRIMRANGE(A1:A5,0,0))`), "-x--y-")

	// Dot-trim syntax (.: leading, :. trailing, .:. both)
	assertStr(t, "dot both", s.EvalFormula(`=TEXTJOIN("-",FALSE,A1.:.A5)`), "x--y")
	assertStr(t, "dot leading", s.EvalFormula(`=TEXTJOIN("-",FALSE,A1.:A5)`), "x--y-")
	assertStr(t, "dot trailing", s.EvalFormula(`=TEXTJOIN("-",FALSE,A1:.A5)`), "-x--y")

	// Whole-column-style sparse range above MaxRangeCells succeeds with TRIMRANGE / :.
	s.Limits.MaxRangeCells = 100
	assertStr(t, "trim beyond MaxRangeCells", s.EvalFormula(`=TEXTJOIN("-",FALSE,A1:.A500000)`), "-x--y")
	assertNum(t, "COUNTA trim beyond cap", s.EvalFormula(`=COUNTA(TRIMRANGE(A1:A500000))`), 2)

	// 1x1 trimmed range evaluates as scalar.
	_ = s.SetA1("C3", "99")
	assertNum(t, "1x1 scalar trim", s.EvalFormula(`=TRIMRANGE(C1:C10)`), 99)

	// Blank-only range returns #CALC! (unless mode 0,0).
	assertErr(t, "all blank", s.EvalFormula(`=TRIMRANGE(D1:D10)`), ErrCalc)
	assertErr(t, "invalid mode", s.EvalFormula(`=TRIMRANGE(A1:A5,4)`), ErrValue)

	// 2D trim across rows & columns with INDEX.
	_ = s.SetA1("F3", "top-left")
	_ = s.SetA1("G4", "bot-right")
	assertStr(t, "2D trim INDEX(1,1)", s.EvalFormula(`=INDEX(E1.:.H10,1,1)`), "top-left")
	assertStr(t, "2D trim INDEX(2,2)", s.EvalFormula(`=INDEX(E1.:.H10,2,2)`), "bot-right")
}
