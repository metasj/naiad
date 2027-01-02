package sheetcalc

import "math"

// snapThreshold is 2^-49, matching Excel's cancellation snap-to-zero threshold
// relative to the left operand's binade (inspired by GridCraft's arith.rs).
const snapThreshold = 1.0 / 562_949_953_421_312.0

// binade returns the power of two at the bottom of x's binade (mantissa bits cleared),
// or 0 for zero, subnormal, and non-finite values.
func binade(x float64) float64 {
	if math.IsInf(x, 0) || math.IsNaN(x) {
		return 0
	}
	return math.Float64frombits(math.Float64bits(x) & 0x7FF0_0000_0000_0000)
}

// snapAdd computes x + y with Excel's snap-to-zero rule for opposite-sign
// near-cancellations: when |x + y| < binade(x) * 2^-49, it returns 0.
// Subtraction passes -y.
func snapAdd(x, y float64) float64 {
	s := x + y
	opposite := (x > 0 && y < 0) || (x < 0 && y > 0)
	if opposite && math.Abs(s) < binade(x)*snapThreshold {
		return 0
	}
	return s
}

// snappedSum accumulates values left to right and applies snapAdd only to the
// final addition, avoiding heap allocations in SUM / AVERAGE / SUMIF / SUMIFS.
type snappedSum struct {
	acc     float64
	last    float64
	hasLast bool
}

func (s *snappedSum) add(x float64) {
	if s.hasLast {
		s.acc += s.last
	}
	s.last = x
	s.hasLast = true
}

func (s snappedSum) result() float64 {
	if !s.hasLast {
		return 0
	}
	return snapAdd(s.acc, s.last)
}

// sumSnapped sums values left to right, applying snapAdd only to the final
// addition (matching Excel's SUM semantics: SUM(a, -b) snaps, while
// SUM(a, -b, 0) keeps the residue because the final addition is residue + 0).
func sumSnapped(values []float64) float64 {
	var s snappedSum
	for _, v := range values {
		s.add(v)
	}
	return s.result()
}
