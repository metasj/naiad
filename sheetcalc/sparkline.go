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
	maxUnsampledRun  = 200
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
// Returns "" when there are no finite values.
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
	fmt.Fprintf(&b, `<svg class="sheet-spark" role="img" aria-label="%s" width="%s" height="%s" viewBox="0 0 %s %s">`,
		html.EscapeString(sp.AriaLabel()), fmtSVGCoord(w), fmtSVGCoord(h), fmtSVGCoord(w), fmtSVGCoord(h))
	if b.Len()+len(closing) > maxBytes {
		return ""
	}

	writePrim := func(frag string) bool {
		if b.Len()+len(frag)+len(closing) > maxBytes {
			return false
		}
		b.WriteString(frag)
		return true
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

		// Split on NaN/Inf gaps into contiguous runs.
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
				frag := fmt.Sprintf(`<circle cx="%s" cy="%s" r="1.75" fill="var(--link,#0969da)"/>`,
					fmtSVGCoord(fx(start)), fmtSVGCoord(fy(run[0])))
				if !writePrim(frag) {
					break
				}
				continue
			}
			pts := sampleLineRun(run, start, fx, fy)
			if len(pts) < 2 {
				continue
			}
			var pb strings.Builder
			pb.WriteString(`<polyline fill="none" stroke="var(--link,#0969da)" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" points="`)
			const suffix = `"/>`
			rem := maxBytes - b.Len() - len(closing) - len(suffix)
			written := 0
			for _, pt := range pts {
				tok := fmtSVGCoord(pt[0]) + "," + fmtSVGCoord(pt[1])
				sep := 0
				if written > 0 {
					sep = 1
				}
				if pb.Len()+sep+len(tok) > rem {
					break
				}
				if written > 0 {
					pb.WriteByte(' ')
				}
				pb.WriteString(tok)
				written++
			}
			if written >= 2 {
				pb.WriteString(suffix)
				if !writePrim(pb.String()) {
					break
				}
			}
		}

	case SparkColumn, SparkWinLoss:
		win := sp.Kind == SparkWinLoss
		slot := iw / float64(n)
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
			axis := fmt.Sprintf(`<line x1="%s" y1="%s" x2="%s" y2="%s" stroke="var(--line,#ccc)" stroke-width="0.75"/>`,
				fmtSVGCoord(x0), fmtSVGCoord(base), fmtSVGCoord(x0+iw), fmtSVGCoord(base))
			_ = writePrim(axis)
		}

		type barRect struct {
			neg        bool
			x, y, w, h float64
		}
		emitRect := func(r barRect) bool {
			fill := `var(--link,#0969da)`
			if r.neg {
				fill = `var(--red,#c01c28)`
			}
			frag := fmt.Sprintf(`<rect x="%s" y="%s" width="%s" height="%s" fill="%s"/>`,
				fmtSVGCoord(r.x), fmtSVGCoord(r.y), fmtSVGCoord(r.w), fmtSVGCoord(r.h), fill)
			return writePrim(frag)
		}

		mergeDense := slot <= minSparkBarPx
		var open [2]*barRect
		for j, raw := range vals {
			if !isFiniteSpark(raw) {
				continue
			}
			v := clampSpark(raw)
			if win {
				if v > 0 {
					v = 1
				} else if v < 0 {
					v = -1
				} else {
					continue
				}
			}
			top := fy(v)
			ry := math.Min(top, base)
			rh := math.Max(math.Abs(top-base), 0.75)
			rx := x0 + float64(j)*slot + (slot-bw)/2
			if rx < x0 {
				rx = x0
			}
			if rx+bw > x0+iw {
				rx = math.Max(x0, x0+iw-bw)
			}
			cur := barRect{neg: v < 0, x: rx, y: ry, w: bw, h: rh}
			if !mergeDense {
				if !emitRect(cur) {
					break
				}
				continue
			}
			side := 0
			if cur.neg {
				side = 1
			}
			prev := open[side]
			if prev != nil && math.Floor(prev.x) == math.Floor(cur.x) && cur.x <= prev.x+prev.w+1e-3 {
				topY := math.Min(prev.y, cur.y)
				botY := math.Max(prev.y+prev.h, cur.y+cur.h)
				prev.y = topY
				prev.w = math.Max(prev.w, cur.x+cur.w-prev.x)
				prev.h = botY - topY
			} else {
				if prev != nil && !emitRect(*prev) {
					open[side] = nil
					break
				}
				cp := cur
				open[side] = &cp
			}
		}
		if mergeDense {
			for _, r := range open {
				if r != nil {
					if !emitRect(*r) {
						break
					}
				}
			}
		}
	}

	b.WriteString(closing)
	return b.String()
}

// sampleLineRun converts a contiguous run of finite values to SVG points.
// Long runs (> maxUnsampledRun) keep [first, min, max, last] per pixel column
// so single spikes never vanish while SVG output remains bounded.
func sampleLineRun(run []float64, start int, fx func(int) float64, fy func(float64) float64) [][2]float64 {
	if len(run) <= maxUnsampledRun {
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
