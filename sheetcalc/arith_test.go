package sheetcalc

import (
	"math"
	"testing"
)

func TestSnapAddAndSumSnapped(t *testing.T) {
	const ulp1 = 2.220446049250313e-16 // 2^-52

	// Snaps below 2^(e-49) of the left operand's binade.
	if got := snapAdd(1.0, -(1.0 + ulp1)); got != 0 {
		t.Errorf("snapAdd(1, -(1+ulp)) = %g, want 0", got)
	}
	if got := snapAdd(1.0, -(1.0 + 7*ulp1)); got != 0 {
		t.Errorf("snapAdd(1, -(1+7*ulp)) = %g, want 0", got)
	}
	// Exactly 2^-49 (8 ulps of 1.0) does NOT snap.
	if got := snapAdd(1.0, -(1.0 + 8*ulp1)); got != -8*ulp1 {
		t.Errorf("snapAdd(1, -(1+8*ulp)) = %g, want %g", got, -8*ulp1)
	}
	// Left operand's binade decides (Excel boundary behavior).
	if got := snapAdd(0.4999999999999998, -0.5000000000000002); got != -4.440892098500626e-16 {
		t.Errorf("left binade 0.25: got %g", got)
	}
	if got := snapAdd(0.5000000000000002, -0.4999999999999998); got != 0 {
		t.Errorf("left binade 0.5: got %g, want 0", got)
	}

	// Never snaps same-sign, zero, subnormal, or non-finite operands.
	a, b := 1e-20, 2e-20
	if got := snapAdd(a, b); got != a+b {
		t.Errorf("same sign snapped: %g", got)
	}
	if got := snapAdd(3.0, 0.0); got != 3.0 {
		t.Errorf("zero rhs: %g", got)
	}
	if got := snapAdd(0.0, -1e-300); got != -1e-300 {
		t.Errorf("zero lhs: %g", got)
	}
	if got := snapAdd(5e-324, -1e-323); got != -5e-324 {
		t.Errorf("subnormal snapped: %g", got)
	}
	if !math.IsNaN(snapAdd(math.Inf(1), math.Inf(-1))) {
		t.Errorf("Inf - Inf should be NaN")
	}
	if got := snapAdd(-1.0, 1.0+ulp1); got != 0 {
		t.Errorf("negative lhs: got %g, want 0", got)
	}

	// sumSnapped snaps only its final addition.
	if got := sumSnapped(nil); got != 0 {
		t.Errorf("sumSnapped(nil) = %g", got)
	}
	if got := sumSnapped([]float64{1.0, -(1.0 + ulp1)}); got != 0 {
		t.Errorf("sumSnapped cancel = %g, want 0", got)
	}
	if got := sumSnapped([]float64{1.0, -(1.0 + ulp1), 0.0}); got != 1.0-(1.0+ulp1) {
		t.Errorf("sumSnapped trailing 0 should keep residue, got %g", got)
	}
}

func TestSnapToZeroInFormulas(t *testing.T) {
	s := NewSheet()
	_ = s.SetA1("A1", "0.1")
	_ = s.SetA1("A2", "0.2")
	_ = s.SetA1("A3", "-0.3")
	_ = s.SetA1("B1", "10.1")
	_ = s.SetA1("B2", "-10.1")
	_ = s.SetA1("C1", "a")
	_ = s.SetA1("C2", "a")
	_ = s.SetA1("C3", "a")

	for _, tc := range []struct {
		name, formula string
	}{
		{"root sub", "=0.1+0.2-0.3"},
		{"root cell sub", "=A1+A2+A3"},
		{"SUM cancel", "=SUM(A1:A3)"},
		{"SUM pair cancel", "=SUM(B1:B2)"},
		{"AVERAGE cancel", "=AVERAGE(A1:A3)"},
		{"SUMIF cancel", `=SUMIF(C1:C3,"a",A1:A3)`},
	} {
		v := s.EvalFormula(tc.formula)
		if v.Kind != ValNum || v.Num != 0 || math.Signbit(v.Num) {
			t.Errorf("%s (%s): got %+v (exact %g), want exact +0", tc.name, tc.formula, v, v.Num)
		}
	}

	// Non-root subtraction inside a comparison keeps IEEE residue (same as Excel).
	v := s.EvalFormula("=(0.1+0.2-0.3)=0")
	if v.Kind != ValBool || v.Bool {
		t.Errorf("non-root comparison =(0.1+0.2-0.3)=0 should be FALSE, got %+v", v)
	}
	// Stored root cell snaps, so comparing the cell to 0 is TRUE.
	_ = s.SetA1("D1", "=0.1+0.2-0.3")
	v2 := s.EvalFormula("=D1=0")
	if v2.Kind != ValBool || !v2.Bool {
		t.Errorf("=D1=0 after root snap should be TRUE, got %+v", v2)
	}
}
