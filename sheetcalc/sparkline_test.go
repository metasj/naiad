package sheetcalc

import (
	"math"
	"regexp"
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
	for _, want := range []string{`<svg class="sheet-spark"`, `role="img"`, `aria-label="Line sparkline: 4 points, min 10, max 40"`, ` d="M2,`, `xmlns="http://www.w3.org/2000/svg"`, `</svg>`} {
		if !strings.Contains(svg, want) {
			t.Errorf("line SVG missing %q:\n%s", want, svg)
		}
	}

	// Gap breaks line into a lone point + a 2-point line
	vGap := s.EvalFormula("=SPARKLINE(A2:D2)")
	svgGap := vGap.Spark.SVG()
	if strings.Count(svgGap, `<path`) != 2 || !strings.Contains(svgGap, `h0"`) {
		t.Errorf("gap line SVG should hold one path for lines and one for lone points:\n%s", svgGap)
	}

	// Bar/column sparkline with negative value gets zero baseline + red bar
	vBar := s.EvalFormula(`=SPARKLINE(A2:D2,"bar")`)
	svgBar := vBar.Spark.SVG()
	for _, want := range []string{`<line`, `<path`, `var(--link,#0969da)`, `var(--red,#c01c28)`} {
		if !strings.Contains(svgBar, want) {
			t.Errorf("bar SVG missing %q:\n%s", want, svgBar)
		}
	}

	// Win/loss sparkline skips 0 and draws positive/negative equal-height bars
	vWL := s.EvalFormula(`=SPARKLINE(10, 0, -5, 3, "winloss")`)
	svgWL := vWL.Spark.SVG()
	if len(barX(svgWL)) != 3 {
		t.Errorf("winloss SVG expected 3 bars (0 skipped), got:\n%s", svgWL)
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
	if !strings.Contains(svgFlat, `<path`) || strings.Contains(svgFlat, "NaN") {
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
	// Top of inner box is y0 = 2.0; spike (1000 == hi) MUST reach y=2 in the line!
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

// barX gives the places of the bars in a bar or win/loss sparkline, from left to right by path.
func barX(svg string) []float64 {
	var xs []float64
	for _, m := range regexp.MustCompile(`M([0-9.]+),[0-9.]+V`).FindAllStringSubmatch(svg, -1) {
		x, _ := strconv.ParseFloat(m[1], 64)
		xs = append(xs, x)
	}
	return xs
}

// A sparkline shows every value it was given: the last one stands at the right edge,
// and the highest and lowest reach the top and the bottom, however long the series is.
func TestSparklineShowsTheWholeSeries(t *testing.T) {
	for _, n := range []int{1, 2, 40, 52, 73, 74, 75, 100, 145, 147, 200, 365, 2000, maxSparkPoints} {
		rising, turns := make([]float64, n), make([]float64, n)
		for i := range n {
			rising[i] = float64(i + 1)
			turns[i] = float64(1 - i%2*2)
		}
		for _, kind := range []SparkKind{SparkColumn, SparkWinLoss} {
			for name, vals := range map[string][]float64{"rising": rising, "turns": turns} {
				svg := (&Sparkline{Kind: kind, Values: vals}).SVG()
				xs := barX(svg)
				if len(xs) == 0 || len(svg) > maxSparkSVGBytes {
					t.Errorf("%s %s of %d: %d bars in %d bytes", kind.label(), name, n, len(xs), len(svg))
					continue
				}
				slot := 92 / float64(min(n, 73))
				lo, hi := xs[0], xs[0]
				for _, x := range xs {
					lo, hi = min(lo, x), max(hi, x)
				}
				if lo > 2+slot || hi < 94-slot {
					t.Errorf("%s %s of %d: bars stand from %g to %g, want the whole width 2 to 94", kind.label(), name, n, lo, hi)
				}
				if n <= 73 && len(xs) != n {
					t.Errorf("%s %s of %d: %d bars", kind.label(), name, n, len(xs))
				}
				if !strings.Contains(svg, "V2M") && !strings.Contains(svg, `V2"`) {
					t.Errorf("%s %s of %d: the highest value doesn't reach the top", kind.label(), name, n)
				}
			}
		}
		// Lines with gaps: none, every seventh and sixth day, and every second value.
		for name, gap := range map[string]func(int) bool{
			"no gaps":  func(int) bool { return false },
			"weekends": func(i int) bool { return i%7 > 4 },
			"every 2":  func(i int) bool { return i%2 == 1 },
		} {
			vals := append([]float64(nil), rising...)
			last := 0
			for i := range vals {
				if gap(i) {
					vals[i] = math.NaN()
				} else {
					last = i
				}
			}
			svg := (&Sparkline{Values: vals}).SVG()
			x := 48.0
			if n > 1 {
				x = 2 + float64(last)/float64(n-1)*92
			}
			y := "2"
			if last == 0 { // a single value stands halfway up
				y = "11"
			}
			at := "[M ]" + regexp.QuoteMeta(fmtSVGCoord(x)) + "," + y + "[^0-9.]"
			if len(svg) > maxSparkSVGBytes || !regexp.MustCompile(at).MatchString(svg) {
				t.Errorf("line of %d, %s: last value not at the right edge (%d bytes):\n%.300s", n, name, len(svg), svg)
			}
		}
	}
	// A picture that doesn't fit is left out; the cell then shows the summary in words.
	if svg := (&Sparkline{Values: []float64{1, 2, 3}}).SVGWithSize(96, 22, 250); svg != "" {
		t.Errorf("cut picture: %s", svg)
	}
}
