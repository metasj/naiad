package sheetcalc

import (
	"fmt"
	"html"
	"math"
	"strconv"
	"strings"
)

const (
	maxSparkPoints   = 10_000
	maxSparkSVGBytes = 4096
	defaultSparkW    = 96.0
	defaultSparkH    = 22.0
	minSparkBarPx    = 1.25
	maxUnsampled     = 200
)

// SparkKind selects how a Sparkline renders.
type SparkKind uint8

const (
	SparkLine SparkKind = iota
	SparkColumn
	SparkWinLoss
)

// Sparkline holds an evaluated numeric series for toolkit-free inline SVG rendering.
// math.NaN() marks gaps (blank or non-numeric cells in the source range).
type Sparkline struct {
	Kind   SparkKind
	Values []float64
}

// ParseSparkKind parses an optional sparkline type argument ("line", "bar"/"column", "winloss").
func ParseSparkKind(s string) (SparkKind, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "line":
		return SparkLine, true
	case "bar", "column", "col":
		return SparkColumn, true
	case "winloss", "win/loss", "wl":
		return SparkWinLoss, true
	default:
		return SparkLine, false
	}
}

func (k SparkKind) label() string {
	switch k {
	case SparkColumn:
		return "Bar"
	case SparkWinLoss:
		return "Win/loss"
	default:
		return "Line"
	}
}

func (sp *Sparkline) stats() (count int, lo, hi float64) {
	if sp == nil {
		return 0, 0, 0
	}
	lo = math.Inf(1)
	hi = math.Inf(-1)
	vals := sp.Values
	if len(vals) > maxSparkPoints {
		vals = vals[:maxSparkPoints]
	}
	for _, v := range vals {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			continue
		}
		count++
		if v < lo {
			lo = v
		}
		if v > hi {
			hi = v
		}
	}
	return count, lo, hi
}

// Summary returns a concise plain-text fallback suitable for CSV/TSV export and Val.String().
func (sp *Sparkline) Summary() string {
	count, lo, hi := sp.stats()
	if count == 0 {
		return ""
	}
	if count <= 8 {
		var parts []string
		for _, v := range sp.Values {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				continue
			}
			parts = append(parts, formatSparkNum(v))
		}
		return strings.Join(parts, ", ")
	}
	return fmt.Sprintf("%d pts (%s..%s)", count, formatSparkNum(lo), formatSparkNum(hi))
}

// AriaLabel returns an accessible text description of the sparkline.
func (sp *Sparkline) AriaLabel() string {
	count, lo, hi := sp.stats()
	if count == 0 {
		return sp.Kind.label() + " sparkline: empty"
	}
	if count == 1 {
		return fmt.Sprintf("%s sparkline: 1 point (%s)", sp.Kind.label(), formatSparkNum(lo))
	}
	return fmt.Sprintf("%s sparkline: %d points, min %s, max %s",
		sp.Kind.label(), count, formatSparkNum(lo), formatSparkNum(hi))
}

func formatSparkNum(v float64) string {
	if v == 0 {
		return "0"
	}
	return strconv.FormatFloat(v, 'g', 6, 64)
}

func fmtSVGCoord(v float64) string {
	// Round to 1 decimal place and strip trailing ".0" to keep SVG compact.
	r := math.Round(v*10) / 10
	if r == 0 {
		return "0"
	}
	s := strconv.FormatFloat(r, 'f', 1, 64)
	return strings.TrimSuffix(s, ".0")
}

// SVG renders a self-contained, CSP-safe inline <svg> strictly bounded by maxSparkSVGBytes.
// Returns "" when there are no finite values, or when the picture would be larger than that.
func (sp *Sparkline) SVG() string {
	return sp.SVGWithSize(defaultSparkW, defaultSparkH, maxSparkSVGBytes)
}

// SVGWithSize renders the sparkline into a w×h viewBox capped at maxBytes bytes.
func (sp *Sparkline) SVGWithSize(w, h float64, maxBytes int) string {
	if sp == nil || math.IsNaN(w) || math.IsInf(w, 0) || math.IsNaN(h) || math.IsInf(h, 0) || w < 8 || h < 6 {
		return ""
	}
	if maxBytes <= 0 || maxBytes > maxSparkSVGBytes {
		maxBytes = maxSparkSVGBytes
	}
	vals := sp.Values
	if len(vals) > maxSparkPoints {
		vals = vals[:maxSparkPoints]
	}
	count, lo, hi := sp.stats()
	if count == 0 {
		return ""
	}
	// Clamp extreme magnitudes to prevent overflow in span arithmetic.
	lo = clampSpark(lo)
	hi = clampSpark(hi)

	pad := 2.0
	x0, y0 := pad, pad
	iw := math.Max(w-2*pad, 1)
	ih := math.Max(h-2*pad, 1)
	n := len(vals)

	const closing = `</svg>`
	var b strings.Builder
	b.Grow(512)
	fmt.Fprintf(&b, `<svg class="sheet-spark" role="img" aria-label="%s" width="%s" height="%s" viewBox="0 0 %s %s" xmlns="http://www.w3.org/2000/svg">`,
		html.EscapeString(sp.AriaLabel()), fmtSVGCoord(w), fmtSVGCoord(h), fmtSVGCoord(w), fmtSVGCoord(h))
	if b.Len()+len(closing) > maxBytes {
		return ""
	}

	fits := true
	writePrim := func(frag string) {
		if b.Len()+len(frag)+len(closing) > maxBytes {
			fits = false
			return
		}
		b.WriteString(frag)
	}

	switch sp.Kind {
	case SparkLine:
		span := hi - lo
		fy := func(v float64) float64 {
			v = clampSpark(v)
			f := 0.5
			if span > 0 {
				f = (v - lo) / span
			}
			return y0 + ih - f*ih
		}
		fx := func(j int) float64 {
			if n > 1 {
				return x0 + float64(j)/float64(n-1)*iw
			}
			return x0 + iw/2
		}

		// A gap narrower than a pixel can't be seen, so the line runs on over it.
		// That keeps long series with many gaps small enough to draw in full.
		if n > 1 && iw/float64(n-1) < 1 {
			vals = bridgeThinGaps(vals, int(float64(n-1)/iw))
		}

		// Split on NaN/Inf gaps into contiguous runs: one path for all lines, one for lone points.
		var lines, dots strings.Builder
		i := 0
		for i < n {
			for i < n && !isFiniteSpark(vals[i]) {
				i++
			}
			start := i
			for i < n && isFiniteSpark(vals[i]) {
				i++
			}
			run := vals[start:i]
			if len(run) == 0 {
				continue
			}
			if len(run) == 1 {
				fmt.Fprintf(&dots, "M%s,%sh0", fmtSVGCoord(fx(start)), fmtSVGCoord(fy(run[0])))
				continue
			}
			for k, pt := range sampleLineRun(run, start, n, fx, fy) {
				sep := " "
				if k == 0 {
					sep = "M"
				}
				lines.WriteString(sep + fmtSVGCoord(pt[0]) + "," + fmtSVGCoord(pt[1]))
			}
		}
		if lines.Len() > 0 {
			writePrim(`<path fill="none" stroke="var(--link,#0969da)" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" d="` + lines.String() + `"/>`)
		}
		if dots.Len() > 0 {
			writePrim(`<path fill="none" stroke="var(--link,#0969da)" stroke-width="3.5" stroke-linecap="round" d="` + dots.String() + `"/>`)
		}

	case SparkColumn, SparkWinLoss:
		win := sp.Kind == SparkWinLoss
		// Bars thinner than minSparkBarPx share a slot, which shows its highest and lowest value.
		bars := min(n, max(1, int(iw/minSparkBarPx)))
		slot := iw / float64(bars)
		bw := math.Max(slot*0.78, minSparkBarPx)
		lo0, hi0 := math.Min(lo, 0), math.Max(hi, 0)
		if win {
			lo0, hi0 = -1, 1
		}
		span := hi0 - lo0
		fy := func(v float64) float64 {
			if span > 0 {
				return y0 + ih - (v-lo0)/span*ih
			}
			return y0 + ih
		}
		base := fy(0)
		if lo0 < 0 && hi0 > 0 {
			writePrim(fmt.Sprintf(`<line x1="%s" y1="%s" x2="%s" y2="%s" stroke="var(--line,#ccc)" stroke-width="0.75"/>`,
				fmtSVGCoord(x0), fmtSVGCoord(base), fmtSVGCoord(x0+iw), fmtSVGCoord(base)))
		}

		// One path for each colour, one vertical stroke for each bar.
		var up, down strings.Builder
		bar := func(b *strings.Builder, slotIdx int, v float64) {
			top := fy(v)
			y := math.Min(top, base)
			fmt.Fprintf(b, "M%s,%sV%s", fmtSVGCoord(x0+(float64(slotIdx)+0.5)*slot),
				fmtSVGCoord(y+math.Max(math.Abs(top-base), 0.75)), fmtSVGCoord(y))
		}
		for k := range bars {
			hasUp, hasDown := false, false
			var most, least float64
			for _, raw := range vals[k*n/bars : (k+1)*n/bars] {
				if !isFiniteSpark(raw) || (win && raw == 0) {
					continue
				}
				v := clampSpark(raw)
				if win {
					v = math.Copysign(1, v)
				}
				if v < 0 {
					hasDown, least = true, math.Min(least, v)
				} else {
					hasUp, most = true, math.Max(most, v)
				}
			}
			if hasUp {
				bar(&up, k, most)
			}
			if hasDown {
				bar(&down, k, least)
			}
		}
		if up.Len() > 0 {
			writePrim(fmt.Sprintf(`<path stroke="var(--link,#0969da)" stroke-width="%s" d="%s"/>`, fmtSVGCoord(bw), up.String()))
		}
		if down.Len() > 0 {
			writePrim(fmt.Sprintf(`<path stroke="var(--red,#c01c28)" stroke-width="%s" d="%s"/>`, fmtSVGCoord(bw), down.String()))
		}
	}
	if !fits {
		return "" // the caller shows the summary in words: never a picture that leaves values out
	}

	b.WriteString(closing)
	return b.String()
}

// bridgeThinGaps returns a copy of vals in which gaps of at most width values, with a
// value on both sides, repeat the value before them.
func bridgeThinGaps(vals []float64, width int) []float64 {
	out := append([]float64(nil), vals...)
	last := -1
	for i, v := range out {
		if !isFiniteSpark(v) {
			continue
		}
		if last >= 0 && i-last-1 <= width {
			for k := last + 1; k < i; k++ {
				out[k] = out[last]
			}
		}
		last = i
	}
	return out
}

// sampleLineRun converts a contiguous run of finite values to SVG points.
// Runs of a long series (n > maxUnsampled) keep [first, min, max, last] per pixel column
// so single spikes never vanish while SVG output remains bounded.
func sampleLineRun(run []float64, start, n int, fx func(int) float64, fy func(float64) float64) [][2]float64 {
	if n <= maxUnsampled {
		pts := make([][2]float64, len(run))
		for k, v := range run {
			pts[k] = [2]float64{fx(start + k), fy(v)}
		}
		return pts
	}
	var pts [][2]float64
	k := 0
	for k < len(run) {
		colPx := math.Floor(fx(start + k))
		firstIdx, firstVal := k, run[k]
		minIdx, minVal := k, run[k]
		maxIdx, maxVal := k, run[k]
		lastIdx, lastVal := k, run[k]
		end := k + 1
		for end < len(run) && math.Floor(fx(start+end)) == colPx {
			v := run[end]
			if v < minVal {
				minIdx, minVal = end, v
			}
			if v > maxVal {
				maxIdx, maxVal = end, v
			}
			lastIdx, lastVal = end, v
			end++
		}
		// Sort the 4 candidate points by index and deduplicate.
		cands := [4]struct {
			idx int
			val float64
		}{
			{firstIdx, firstVal},
			{minIdx, minVal},
			{maxIdx, maxVal},
			{lastIdx, lastVal},
		}
		for a := 1; a < 4; a++ {
			for b := a; b > 0 && cands[b-1].idx > cands[b].idx; b-- {
				cands[b-1], cands[b] = cands[b], cands[b-1]
			}
		}
		prevIdx := -1
		for _, c := range cands {
			if c.idx != prevIdx {
				pts = append(pts, [2]float64{fx(start + c.idx), fy(c.val)})
				prevIdx = c.idx
			}
		}
		k = end
	}
	return pts
}

func isFiniteSpark(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func clampSpark(v float64) float64 {
	if v > 1e300 {
		return 1e300
	}
	if v < -1e300 {
		return -1e300
	}
	return v
}
