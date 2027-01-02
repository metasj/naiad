package sheetcalc

import (
	"math"
	"strconv"
	"strings"
	"testing"
)

func TestSparklineTypesGapsAndDownsampling(t *testing.T) {
	s := NewSheet()
	// Row-wise quarterly values in A1:D1 with a gap in B2
	for c, v := range []string{"10", "25", "15", "40"} {
		s.Set(c, 0, v)
	}
	s.Set(0, 1, "5")
	s.Set(1, 1, "") // gap
	s.Set(2, 1, "-10")
	s.Set(3, 1, "20")

	// Line sparkline (default)
	v := s.EvalFormula("=SPARKLINE(A1:D1)")
	if v.Kind != ValSpark || v.Spark == nil {
		t.Fatalf("expected ValSpark, got %+v", v)
	}
	if got := v.String(); got != "10, 25, 15, 40" {
		t.Errorf("summary = %q, want %q", got, "10, 25, 15, 40")
	}
	svg := v.Spark.SVG()
	for _, want := range []string{`<svg class="sheet-spark"`, `role="img"`, `aria-label="Line sparkline: 4 points, min 10, max 40"`, `<polyline`, `</svg>`} {
		if !strings.Contains(svg, want) {
			t.Errorf("line SVG missing %q:\n%s", want, svg)
		}
	}

	// Gap breaks line into single-point circle + 2-point polyline
	vGap := s.EvalFormula("=SPARKLINE(A2:D2)")
	svgGap := vGap.Spark.SVG()
	if !strings.Contains(svgGap, `<circle`) || !strings.Contains(svgGap, `<polyline`) {
		t.Errorf("gap line SVG should contain circle + polyline:\n%s", svgGap)
	}

	// Bar/column sparkline with negative value gets zero baseline + red bar
	vBar := s.EvalFormula(`=SPARKLINE(A2:D2,"bar")`)
	svgBar := vBar.Spark.SVG()
	for _, want := range []string{`<line`, `<rect`, `var(--link,#0969da)`, `var(--red,#c01c28)`} {
		if !strings.Contains(svgBar, want) {
			t.Errorf("bar SVG missing %q:\n%s", want, svgBar)
		}
	}

	// Win/loss sparkline skips 0 and draws positive/negative equal-height bars
	vWL := s.EvalFormula(`=SPARKLINE(10, 0, -5, 3, "winloss")`)
	svgWL := vWL.Spark.SVG()
	if strings.Count(svgWL, `<rect`) != 3 {
		t.Errorf("winloss SVG expected 3 rects (0 skipped), got:\n%s", svgWL)
	}
	if !strings.Contains(svgWL, `var(--red,#c01c28)`) {
		t.Errorf("winloss SVG missing negative bar color:\n%s", svgWL)
	}

	// Variadic row-wise cells (column-formula style: SPARKLINE(Q1, Q2, Q3, Q4))
	vVar := s.EvalFormula(`=SPARKLINE(A1, B1, C1, D1)`)
	if vVar.Kind != ValSpark || vVar.String() != "10, 25, 15, 40" {
		t.Errorf("variadic SPARKLINE got %+v (%q)", vVar, vVar.String())
	}

	// Flat constant series renders cleanly without NaN coordinates
	vFlat := s.EvalFormula(`=SPARKLINE(7, 7, 7)`)
	svgFlat := vFlat.Spark.SVG()
	if !strings.Contains(svgFlat, `<polyline`) || strings.Contains(svgFlat, "NaN") {
		t.Errorf("flat line SVG invalid:\n%s", svgFlat)
	}

	// Unknown chart type returns #VALUE!
	assertErr(t, "bad type range", s.EvalFormula(`=SPARKLINE(A1:D1,"pie")`), ErrValue)
	assertErr(t, "bad type variadic", s.EvalFormula(`=SPARKLINE(1,2,"pie")`), ErrValue)
	assertErr(t, "no args", s.EvalFormula(`=SPARKLINE()`), ErrValue)
}

func TestSparklineDownsamplingAndByteBudget(t *testing.T) {
	// 5,000-point series with a single sharp spike at index 2500.
	vals := make([]float64, 5000)
	for i := range vals {
		vals[i] = 10
	}
	vals[2500] = 1000

	sp := &Sparkline{Kind: SparkLine, Values: vals}
	svg := sp.SVG()
	if len(svg) == 0 || len(svg) > maxSparkSVGBytes {
		t.Fatalf("downsampled line SVG size=%d, want 1..%d", len(svg), maxSparkSVGBytes)
	}
	if !strings.HasSuffix(svg, `</svg>`) {
		t.Fatalf("SVG not properly closed: %s", svg)
	}
	// Top of inner box is y0 = 2.0; spike (1000 == hi) MUST reach y="2" in the polyline!
	if !strings.Contains(svg, ",2 ") && !strings.Contains(svg, `,2"`) {
		t.Errorf("downsampling dropped the peak spike at y=2:\n%s", svg)
	}
	if got := sp.Summary(); got != "5000 pts (10..1000)" {
		t.Errorf("long summary = %q", got)
	}

	// Dense column sparkline (2,000 bars) merges pixel columns and stays strictly under byte cap.
	barVals := make([]float64, 2000)
	for i := range barVals {
		if i%2 == 0 {
			barVals[i] = float64(i%50 + 1)
		} else {
			barVals[i] = -float64(i%30 + 1)
		}
	}
	spBar := &Sparkline{Kind: SparkColumn, Values: barVals}
	barSVG := spBar.SVG()
	if len(barSVG) == 0 || len(barSVG) > maxSparkSVGBytes || !strings.HasSuffix(barSVG, `</svg>`) {
		t.Fatalf("dense bar SVG invalid: len=%d", len(barSVG))
	}

	// Pathological alternating-gap series stays closed and under cap.
	gapVals := make([]float64, 2000)
	for i := range gapVals {
		if i%2 == 0 {
			gapVals[i] = float64(i)
		} else {
			gapVals[i] = math.NaN()
		}
	}
	spGaps := &Sparkline{Kind: SparkLine, Values: gapVals}
	gapSVG := spGaps.SVG()
	if len(gapSVG) == 0 || len(gapSVG) > maxSparkSVGBytes || !strings.HasSuffix(gapSVG, `</svg>`) {
		t.Fatalf("fragmented gap SVG invalid: len=%d", len(gapSVG))
	}

	// Sparse range clipping in SPARKLINE(A1:A50000) stays within tight step budget.
	s := NewSheet()
	for r := range 12 {
		s.Set(0, r, strconv.Itoa((r+1)*5))
	}
	s.Budget = &Budget{Limit: 300}
	v := s.EvalFormula("=SPARKLINE(A1:A50000)")
	if v.Kind != ValSpark || len(v.Spark.Values) != 12 {
		t.Fatalf("sparse SPARKLINE got %+v (len=%d)", v, len(v.Spark.Values))
	}
}
