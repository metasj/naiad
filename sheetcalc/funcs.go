package sheetcalc

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

func (s *Sheet) rangeBounds(r rangeExpr) (c1, r1, c2, r2 int, errCode string) {
	c1, c2 = r.a.Col, r.b.Col
	r1, r2 = r.a.Row, r.b.Row
	if c1 > c2 {
		c1, c2 = c2, c1
	}
	if r1 > r2 {
		r1, r2 = r2, r1
	}
	cells := (c2 - c1 + 1) * (r2 - r1 + 1)
	if cells > s.Limits.MaxRangeCells || s.overLimit() {
		return 0, 0, 0, 0, ErrLimit
	}
	return c1, r1, c2, r2, ""
}

// resolveRange evaluates rangeExpr or TRIMRANGE(...) arguments to 0-based inclusive bounds.
func (s *Sheet) resolveRange(node exprNode, depth int) (c1, r1, c2, r2 int, isRange bool, errCode string) {
	switch n := node.(type) {
	case rangeExpr:
		c1, r1, c2, r2, ec := s.rangeBounds(n)
		return c1, r1, c2, r2, true, ec
	case callExpr:
		if n.name == "TRIMRANGE" {
			c1, r1, c2, r2, ec := s.evalTrimRangeBounds(n.args, depth)
			return c1, r1, c2, r2, true, ec
		}
	}
	return 0, 0, 0, 0, false, ""
}

func parseTrimMode(v Val) (lead, trail bool, errCode string) {
	if v.IsErr() {
		return false, false, v.Str
	}
	f, ec := v.AsNum()
	if ec != "" {
		return false, false, ec
	}
	switch math.Trunc(f) {
	case 0:
		return false, false, ""
	case 1:
		return true, false, ""
	case 2:
		return false, true, ""
	case 3:
		return true, true, ""
	default:
		return false, false, ErrValue
	}
}

// evalTrimRangeBounds implements Excel's TRIMRANGE(range[, trim_rows[, trim_cols]])
// (0=none, 1=leading, 2=trailing, 3=both). Only the populated intersection of the
// range is scanned, so sparse whole-column-style ranges stay bounded.
func (s *Sheet) evalTrimRangeBounds(args []exprNode, depth int) (c1, r1, c2, r2 int, errCode string) {
	if len(args) < 1 || len(args) > 3 {
		return 0, 0, 0, 0, ErrValue
	}
	leadR, trailR := true, true
	leadC, trailC := true, true
	if len(args) >= 2 {
		v := s.evalExpr(args[1], depth)
		var ec string
		leadR, trailR, ec = parseTrimMode(v)
		if ec != "" {
			return 0, 0, 0, 0, ec
		}
	}
	if len(args) == 3 {
		v := s.evalExpr(args[2], depth)
		var ec string
		leadC, trailC, ec = parseTrimMode(v)
		if ec != "" {
			return 0, 0, 0, 0, ec
		}
	}

	switch first := args[0].(type) {
	case rangeExpr:
		c1, c2 = first.a.Col, first.b.Col
		r1, r2 = first.a.Row, first.b.Row
		if c1 > c2 {
			c1, c2 = c2, c1
		}
		if r1 > r2 {
			r1, r2 = r2, r1
		}
	case callExpr:
		if first.name != "TRIMRANGE" {
			return 0, 0, 0, 0, ErrValue
		}
		var ec string
		c1, r1, c2, r2, ec = s.evalTrimRangeBounds(first.args, depth)
		if ec != "" {
			return 0, 0, 0, 0, ec
		}
	default:
		return 0, 0, 0, 0, ErrValue
	}

	if !leadR && !trailR && !leadC && !trailC {
		if (c2-c1+1)*(r2-r1+1) > s.Limits.MaxRangeCells || s.overLimit() {
			return 0, 0, 0, 0, ErrLimit
		}
		return c1, r1, c2, r2, ""
	}

	uc1, ur1, uc2, ur2, ok := s.clipToUsed(c1, r1, c2, r2)
	if !ok {
		return 0, 0, 0, 0, ErrCalc
	}
	if (uc2-uc1+1)*(ur2-ur1+1) > s.Limits.MaxRangeCells || s.overLimit() {
		return 0, 0, 0, 0, ErrLimit
	}

	found := false
	minR, maxR, minC, maxC := ur2, ur1, uc2, uc1
	skipped := 0
	for r := ur1; r <= ur2; r++ {
		for c := uc1; c <= uc2; c++ {
			k := CellKey{Col: c, Row: r}
			if _, exists := s.raw[k]; !exists {
				skipped++
				if skipped&63 == 0 && !s.step(1) {
					return 0, 0, 0, 0, ErrLimit
				}
				continue
			}
			v := s.evalCell(k, depth+1)
			if v.Kind == ValErr && v.Str == ErrLimit {
				return 0, 0, 0, 0, ErrLimit
			}
			if v.Kind == ValEmpty {
				continue
			}
			if !found {
				minR, maxR, minC, maxC = r, r, c, c
				found = true
			} else {
				if r < minR {
					minR = r
				}
				if r > maxR {
					maxR = r
				}
				if c < minC {
					minC = c
				}
				if c > maxC {
					maxC = c
				}
			}
		}
	}
	if !found {
		return 0, 0, 0, 0, ErrCalc
	}

	outC1, outR1, outC2, outR2 := c1, r1, c2, r2
	if leadR {
		outR1 = minR
	}
	if trailR {
		outR2 = maxR
	}
	if leadC {
		outC1 = minC
	}
	if trailC {
		outC2 = maxC
	}
	return outC1, outR1, outC2, outR2, ""
}

// collectVals expands range arguments and evaluates scalar arguments.
// When clipEmpty is true, empty cells and trailing blank regions beyond the
// sheet's populated bounding box are skipped without burning step budget.
func (s *Sheet) collectVals(args []exprNode, depth int, ignoreTextInRange bool, clipEmpty bool) ([]Val, string) {
	var out []Val
	for _, a := range args {
		if c1, r1, c2, r2, isRng, ec := s.resolveRange(a, depth); isRng {
			if ec != "" {
				return nil, ec
			}
			if clipEmpty {
				var ok bool
				c1, r1, c2, r2, ok = s.clipToUsed(c1, r1, c2, r2)
				if !ok {
					continue
				}
			} else if (c2-c1+1)*(r2-r1+1) > s.Limits.MaxRangeCells || s.overLimit() {
				return nil, ErrLimit
			}
			skipped := 0
			for r := r1; r <= r2; r++ {
				for c := c1; c <= c2; c++ {
					k := CellKey{Col: c, Row: r}
					if clipEmpty {
						if _, exists := s.raw[k]; !exists {
							skipped++
							if skipped&63 == 0 && !s.step(1) {
								return nil, ErrLimit
							}
							continue
						}
					}
					v := s.evalCell(k, depth)
					if v.IsErr() {
						return nil, v.Str
					}
					if ignoreTextInRange && (v.Kind == ValStr || v.Kind == ValBool || v.Kind == ValEmpty) {
						continue
					}
					out = append(out, v)
				}
			}
		} else {
			v := s.evalExpr(a, depth)
			if v.IsErr() {
				return nil, v.Str
			}
			out = append(out, v)
		}
	}
	return out, ""
}

func isMemoAgg(fn string) bool {
	switch fn {
	case "SUM", "AVERAGE", "COUNT", "COUNTA", "MIN", "MAX", "MEDIAN", "PRODUCT":
		return true
	}
	return false
}

func (s *Sheet) evalCall(c callExpr, depth int) Val {
	if len(c.args) == 1 && isMemoAgg(c.name) {
		if c1, r1, c2, r2, isRng, ec := s.resolveRange(c.args[0], depth); isRng {
			if ec != "" {
				return ErrVal(ec)
			}
			ak := aggCacheKey{fn: c.name, c1: c1, r1: r1, c2: c2, r2: r2}
			if v, hit := s.aggs[ak]; hit {
				return v
			}
			v := s.evalCallBody(c, depth)
			if !s.overLimit() && !(v.Kind == ValErr && (v.Str == ErrCycle || v.Str == ErrLimit)) {
				s.aggs[ak] = v
			}
			return v
		}
	}
	return s.evalCallBody(c, depth)
}

func (s *Sheet) evalCallBody(c callExpr, depth int) Val {
	switch c.name {
	// ---- Logic & Errors (short-circuiting!) ----
	case "IF":
		if len(c.args) < 2 || len(c.args) > 3 {
			return ErrVal(ErrValue)
		}
		cond := s.evalExpr(c.args[0], depth)
		if cond.IsErr() {
			return cond
		}
		b, ec := cond.AsBool()
		if ec != "" {
			return ErrVal(ec)
		}
		if b {
			return s.evalExpr(c.args[1], depth)
		}
		if len(c.args) == 3 {
			return s.evalExpr(c.args[2], depth)
		}
		return BoolVal(false)

	case "IFS":
		if len(c.args) < 2 || len(c.args)%2 != 0 {
			return ErrVal(ErrValue)
		}
		for i := 0; i < len(c.args); i += 2 {
			cond := s.evalExpr(c.args[i], depth)
			if cond.IsErr() {
				return cond
			}
			b, ec := cond.AsBool()
			if ec != "" {
				return ErrVal(ec)
			}
			if b {
				return s.evalExpr(c.args[i+1], depth)
			}
		}
		return ErrVal(ErrNA)

	case "IFERROR":
		if len(c.args) != 2 {
			return ErrVal(ErrValue)
		}
		v := s.evalExpr(c.args[0], depth)
		if v.IsErr() {
			return s.evalExpr(c.args[1], depth)
		}
		return v

	case "IFNA":
		if len(c.args) != 2 {
			return ErrVal(ErrValue)
		}
		v := s.evalExpr(c.args[0], depth)
		if v.IsErr() && v.Str == ErrNA {
			return s.evalExpr(c.args[1], depth)
		}
		return v

	case "AND", "OR":
		if len(c.args) == 0 {
			return ErrVal(ErrValue)
		}
		vals, ec := s.collectVals(c.args, depth, false, true)
		if ec != "" {
			return ErrVal(ec)
		}
		seen := false
		for _, v := range vals {
			if v.Kind == ValEmpty || v.Kind == ValStr {
				continue
			}
			b, bec := v.AsBool()
			if bec != "" {
				return ErrVal(bec)
			}
			seen = true
			if c.name == "AND" && !b {
				return BoolVal(false)
			}
			if c.name == "OR" && b {
				return BoolVal(true)
			}
		}
		if !seen {
			return ErrVal(ErrValue)
		}
		return BoolVal(c.name == "AND")

	case "NOT":
		if len(c.args) != 1 {
			return ErrVal(ErrValue)
		}
		v := s.evalExpr(c.args[0], depth)
		if v.IsErr() {
			return v
		}
		b, ec := v.AsBool()
		if ec != "" {
			return ErrVal(ec)
		}
		return BoolVal(!b)

	// ---- Aggregates & Stats ----
	case "SUM":
		vals, ec := s.collectVals(c.args, depth, true, true)
		if ec != "" {
			return ErrVal(ec)
		}
		var sum snappedSum
		for _, v := range vals {
			f, nec := v.AsNum()
			if nec != "" {
				return ErrVal(nec)
			}
			sum.add(f)
		}
		return NumVal(sum.result())

	case "AVERAGE":
		vals, ec := s.collectVals(c.args, depth, true, true)
		if ec != "" {
			return ErrVal(ec)
		}
		var sum snappedSum
		n := 0
		for _, v := range vals {
			if v.Kind == ValEmpty {
				continue
			}
			f, nec := v.AsNum()
			if nec != "" {
				return ErrVal(nec)
			}
			sum.add(f)
			n++
		}
		if n == 0 {
			return ErrVal(ErrDiv0)
		}
		return NumVal(sum.result() / float64(n))

	case "COUNT":
		n := 0
		for _, a := range c.args {
			if c1, r1, c2, r2, isRng, ec := s.resolveRange(a, depth); isRng {
				if ec != "" {
					return ErrVal(ec)
				}
				c1, r1, c2, r2, ok := s.clipToUsed(c1, r1, c2, r2)
				if !ok {
					continue
				}
				skipped := 0
				for r := r1; r <= r2; r++ {
					for col := c1; col <= c2; col++ {
						k := CellKey{Col: col, Row: r}
						if _, exists := s.raw[k]; !exists {
							skipped++
							if skipped&63 == 0 && !s.step(1) {
								return ErrVal(ErrLimit)
							}
							continue
						}
						v := s.evalCell(k, depth)
						if v.Kind == ValErr && v.Str == ErrLimit {
							return v
						}
						if v.Kind == ValNum {
							n++
						}
					}
				}
			} else {
				v := s.evalExpr(a, depth)
				if v.Kind == ValErr && v.Str == ErrLimit {
					return v
				}
				if v.Kind == ValNum {
					n++
				}
			}
		}
		return NumVal(float64(n))

	case "COUNTA":
		n := 0
		for _, a := range c.args {
			if c1, r1, c2, r2, isRng, ec := s.resolveRange(a, depth); isRng {
				if ec != "" {
					return ErrVal(ec)
				}
				c1, r1, c2, r2, ok := s.clipToUsed(c1, r1, c2, r2)
				if !ok {
					continue
				}
				skipped := 0
				for r := r1; r <= r2; r++ {
					for col := c1; col <= c2; col++ {
						k := CellKey{Col: col, Row: r}
						if _, exists := s.raw[k]; !exists {
							skipped++
							if skipped&63 == 0 && !s.step(1) {
								return ErrVal(ErrLimit)
							}
							continue
						}
						v := s.evalCell(k, depth)
						if v.Kind == ValErr && v.Str == ErrLimit {
							return v
						}
						if v.Kind != ValEmpty {
							n++
						}
					}
				}
			} else {
				v := s.evalExpr(a, depth)
				if v.Kind == ValErr && v.Str == ErrLimit {
					return v
				}
				if v.Kind != ValEmpty {
					n++
				}
			}
		}
		return NumVal(float64(n))

	case "MIN", "MAX":
		vals, ec := s.collectVals(c.args, depth, true, true)
		if ec != "" {
			return ErrVal(ec)
		}
		has := false
		best := 0.0
		for _, v := range vals {
			if v.Kind == ValEmpty {
				continue
			}
			f, nec := v.AsNum()
			if nec != "" {
				return ErrVal(nec)
			}
			if !has || (c.name == "MIN" && f < best) || (c.name == "MAX" && f > best) {
				best = f
				has = true
			}
		}
		return NumVal(best)

	case "MEDIAN":
		vals, ec := s.collectVals(c.args, depth, true, true)
		if ec != "" {
			return ErrVal(ec)
		}
		var nums []float64
		for _, v := range vals {
			if v.Kind == ValEmpty {
				continue
			}
			f, nec := v.AsNum()
			if nec != "" {
				return ErrVal(nec)
			}
			nums = append(nums, f)
		}
		if len(nums) == 0 {
			return ErrVal(ErrNum)
		}
		sort.Float64s(nums)
		m := len(nums) / 2
		if len(nums)%2 == 1 {
			return NumVal(nums[m])
		}
		return NumVal((nums[m-1] + nums[m]) / 2)

	case "PRODUCT":
		vals, ec := s.collectVals(c.args, depth, true, true)
		if ec != "" {
			return ErrVal(ec)
		}
		prod, seen := 1.0, false
		for _, v := range vals {
			if v.Kind == ValEmpty {
				continue
			}
			f, nec := v.AsNum()
			if nec != "" {
				return ErrVal(nec)
			}
			prod *= f
			seen = true
		}
		if !seen {
			return NumVal(0)
		}
		return NumVal(prod)

	// ---- Math ----
	case "ABS":
		return s.unaryMath(c.args, depth, math.Abs)
	case "INT":
		return s.unaryMath(c.args, depth, math.Floor)
	case "SQRT":
		return s.unaryMath(c.args, depth, func(x float64) float64 {
			if x < 0 {
				return math.NaN()
			}
			return math.Sqrt(x)
		})
	case "SIGN":
		return s.unaryMath(c.args, depth, func(x float64) float64 {
			if x > 0 {
				return 1
			}
			if x < 0 {
				return -1
			}
			return 0
		})
	case "ROUND", "ROUNDUP", "ROUNDDOWN":
		if len(c.args) != 2 {
			return ErrVal(ErrValue)
		}
		x, ec := s.evalNumArg(c.args[0], depth)
		if ec != "" {
			return ErrVal(ec)
		}
		digits, ec2 := s.evalNumArg(c.args[1], depth)
		if ec2 != "" {
			return ErrVal(ec2)
		}
		pow := math.Pow(10, math.Trunc(digits))
		scaled := x * pow
		switch c.name {
		case "ROUND":
			return NumVal(math.Round(scaled) / pow)
		case "ROUNDUP":
			if scaled >= 0 {
				return NumVal(math.Ceil(scaled) / pow)
			}
			return NumVal(math.Floor(scaled) / pow)
		case "ROUNDDOWN":
			return NumVal(math.Trunc(scaled) / pow)
		}
	case "MOD":
		if len(c.args) != 2 {
			return ErrVal(ErrValue)
		}
		x, ec := s.evalNumArg(c.args[0], depth)
		if ec != "" {
			return ErrVal(ec)
		}
		y, ec2 := s.evalNumArg(c.args[1], depth)
		if ec2 != "" {
			return ErrVal(ec2)
		}
		if y == 0 {
			return ErrVal(ErrDiv0)
		}
		// Excel MOD keeps sign of divisor: x - y*floor(x/y).
		return NumVal(x - y*math.Floor(x/y))
	case "POWER":
		if len(c.args) != 2 {
			return ErrVal(ErrValue)
		}
		x, ec := s.evalNumArg(c.args[0], depth)
		if ec != "" {
			return ErrVal(ec)
		}
		y, ec2 := s.evalNumArg(c.args[1], depth)
		if ec2 != "" {
			return ErrVal(ec2)
		}
		return NumVal(math.Pow(x, y))

	// ---- Lookup & Reference (with O(1) exact-match index) ----
	case "VLOOKUP":
		return s.fnVLookup(c.args, depth)
	case "XLOOKUP":
		return s.fnXLookup(c.args, depth)
	case "INDEX":
		return s.fnIndex(c.args, depth)
	case "MATCH":
		return s.fnMatch(c.args, depth)

	// ---- Conditional Aggregates ----
	case "COUNTIF":
		return s.fnCondAgg(c.args, depth, false, false)
	case "SUMIF":
		return s.fnCondAgg(c.args, depth, true, false)
	case "COUNTIFS":
		return s.fnCondAgg(c.args, depth, false, true)
	case "SUMIFS":
		return s.fnCondAgg(c.args, depth, true, true)

	// ---- Text ----
	case "LEN":
		if len(c.args) != 1 {
			return ErrVal(ErrValue)
		}
		v := s.evalExpr(c.args[0], depth)
		if v.IsErr() {
			return v
		}
		return NumVal(float64(len([]rune(v.String()))))
	case "LOWER":
		if len(c.args) != 1 {
			return ErrVal(ErrValue)
		}
		v := s.evalExpr(c.args[0], depth)
		if v.IsErr() {
			return v
		}
		return StrVal(strings.ToLower(v.String()))
	case "UPPER":
		if len(c.args) != 1 {
			return ErrVal(ErrValue)
		}
		v := s.evalExpr(c.args[0], depth)
		if v.IsErr() {
			return v
		}
		return StrVal(strings.ToUpper(v.String()))
	case "TRIM":
		if len(c.args) != 1 {
			return ErrVal(ErrValue)
		}
		v := s.evalExpr(c.args[0], depth)
		if v.IsErr() {
			return v
		}
		return StrVal(strings.Join(strings.Fields(v.String()), " "))
	case "LEFT", "RIGHT":
		if len(c.args) < 1 || len(c.args) > 2 {
			return ErrVal(ErrValue)
		}
		v := s.evalExpr(c.args[0], depth)
		if v.IsErr() {
			return v
		}
		n := 1
		if len(c.args) == 2 {
			f, ec := s.evalNumArg(c.args[1], depth)
			if ec != "" {
				return ErrVal(ec)
			}
			if f < 0 {
				return ErrVal(ErrValue)
			}
			n = int(f)
		}
		rs := []rune(v.String())
		if n >= len(rs) {
			return StrVal(v.String())
		}
		if c.name == "LEFT" {
			return StrVal(string(rs[:n]))
		}
		return StrVal(string(rs[len(rs)-n:]))
	case "MID":
		if len(c.args) != 3 {
			return ErrVal(ErrValue)
		}
		v := s.evalExpr(c.args[0], depth)
		if v.IsErr() {
			return v
		}
		startF, ec1 := s.evalNumArg(c.args[1], depth)
		numF, ec2 := s.evalNumArg(c.args[2], depth)
		if ec1 != "" {
			return ErrVal(ec1)
		}
		if ec2 != "" {
			return ErrVal(ec2)
		}
		if startF < 1 || numF < 0 {
			return ErrVal(ErrValue)
		}
		rs := []rune(v.String())
		st := int(startF) - 1
		if st >= len(rs) {
			return StrVal("")
		}
		end := min(st+int(numF), len(rs))
		return StrVal(string(rs[st:end]))
	case "CONCAT":
		vals, ec := s.collectVals(c.args, depth, false, true)
		if ec != "" {
			return ErrVal(ec)
		}
		var sb strings.Builder
		for _, v := range vals {
			str := v.String()
			if sb.Len()+len(str) > maxText {
				return ErrVal(ErrLimit)
			}
			sb.WriteString(str)
		}
		return StrVal(sb.String())
	case "TEXTJOIN":
		if len(c.args) < 3 {
			return ErrVal(ErrValue)
		}
		delim := s.evalExpr(c.args[0], depth)
		if delim.IsErr() {
			return delim
		}
		ign := s.evalExpr(c.args[1], depth)
		if ign.IsErr() {
			return ign
		}
		ignoreEmpty, ec := ign.AsBool()
		if ec != "" {
			return ErrVal(ec)
		}
		vals, ec2 := s.collectVals(c.args[2:], depth, false, ignoreEmpty)
		if ec2 != "" {
			return ErrVal(ec2)
		}
		var parts []string
		sep, size := delim.String(), 0
		for _, v := range vals {
			str := v.String()
			if ignoreEmpty && str == "" {
				continue
			}
			if size += len(str) + len(sep); size-len(sep) > maxText {
				return ErrVal(ErrLimit)
			}
			parts = append(parts, str)
		}
		return StrVal(strings.Join(parts, sep))
	case "TRIMRANGE":
		c1, r1, c2, r2, ec := s.evalTrimRangeBounds(c.args, depth)
		if ec != "" {
			return ErrVal(ec)
		}
		if c1 == c2 && r1 == r2 {
			return s.evalCell(CellKey{Col: c1, Row: r1}, depth+1)
		}
		return ErrVal(ErrValue)
	case "SPARKLINE":
		return s.fnSparkline(c.args, depth)
	case "SUBSTITUTE":
		if len(c.args) < 3 || len(c.args) > 4 {
			return ErrVal(ErrValue)
		}
		text := s.evalExpr(c.args[0], depth)
		oldV := s.evalExpr(c.args[1], depth)
		newV := s.evalExpr(c.args[2], depth)
		for _, v := range []Val{text, oldV, newV} {
			if v.IsErr() {
				return v
			}
		}
		if len(c.args) == 3 {
			t, o, n := text.String(), oldV.String(), newV.String()
			if len(t)+strings.Count(t, o)*(len(n)-len(o)) > maxText {
				return ErrVal(ErrLimit)
			}
			return StrVal(strings.ReplaceAll(t, o, n))
		}
		instF, ec := s.evalNumArg(c.args[3], depth)
		if ec != "" || instF < 1 {
			return ErrVal(ErrValue)
		}
		target := int(instF)
		src, oldS, newS := text.String(), oldV.String(), newV.String()
		if oldS == "" {
			return StrVal(src)
		}
		off, count := 0, 0
		for {
			idx := strings.Index(src[off:], oldS)
			if idx < 0 {
				return StrVal(src)
			}
			count++
			if count == target {
				if len(src)+len(newS)-len(oldS) > maxText {
					return ErrVal(ErrLimit)
				}
				pos := off + idx
				return StrVal(src[:pos] + newS + src[pos+len(oldS):])
			}
			off += idx + len(oldS)
		}

	// ---- Dates (Excel 1900 serial epoch: 1899-12-30 == 0 for >= 1900-03-01) ----
	case "DATE":
		if len(c.args) != 3 {
			return ErrVal(ErrValue)
		}
		y, ec1 := s.evalNumArg(c.args[0], depth)
		m, ec2 := s.evalNumArg(c.args[1], depth)
		d, ec3 := s.evalNumArg(c.args[2], depth)
		if ec1 != "" {
			return ErrVal(ec1)
		}
		if ec2 != "" {
			return ErrVal(ec2)
		}
		if ec3 != "" {
			return ErrVal(ec3)
		}
		yr := int(y)
		if yr >= 0 && yr < 1900 {
			yr += 1900
		}
		dt := time.Date(yr, time.Month(int(m)), int(d), 0, 0, 0, 0, time.UTC)
		epoch := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
		return NumVal(math.Floor(dt.Sub(epoch).Hours() / 24))
	case "YEAR", "MONTH", "DAY":
		if len(c.args) != 1 {
			return ErrVal(ErrValue)
		}
		serial, ec := s.evalNumArg(c.args[0], depth)
		if ec != "" {
			return ErrVal(ec)
		}
		if serial < 0 {
			return ErrVal(ErrNum)
		}
		epoch := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
		dt := epoch.AddDate(0, 0, int(math.Floor(serial)))
		switch c.name {
		case "YEAR":
			return NumVal(float64(dt.Year()))
		case "MONTH":
			return NumVal(float64(dt.Month()))
		case "DAY":
			return NumVal(float64(dt.Day()))
		}
	}
	return ErrVal(ErrName)
}

func (s *Sheet) evalNumArg(node exprNode, depth int) (float64, string) {
	v := s.evalExpr(node, depth)
	if v.IsErr() {
		return 0, v.Str
	}
	return v.AsNum()
}

func (s *Sheet) unaryMath(args []exprNode, depth int, fn func(float64) float64) Val {
	if len(args) != 1 {
		return ErrVal(ErrValue)
	}
	x, ec := s.evalNumArg(args[0], depth)
	if ec != "" {
		return ErrVal(ec)
	}
	return NumVal(fn(x))
}

func (s *Sheet) fnVLookup(args []exprNode, depth int) Val {
	if len(args) < 3 || len(args) > 4 {
		return ErrVal(ErrValue)
	}
	key := s.evalExpr(args[0], depth)
	if key.IsErr() {
		return key
	}
	c1, r1, c2, r2, ok, ec := s.resolveRange(args[1], depth)
	if !ok {
		return ErrVal(ErrValue)
	}
	if ec != "" {
		return ErrVal(ec)
	}
	colIdxF, ec2 := s.evalNumArg(args[2], depth)
	if ec2 != "" {
		return ErrVal(ec2)
	}
	colIdx := int(colIdxF)
	if colIdx < 1 || c1+colIdx-1 > c2 {
		return ErrVal(ErrRef)
	}
	approx := true
	if len(args) == 4 {
		av := s.evalExpr(args[3], depth)
		if av.IsErr() {
			return av
		}
		b, bec := av.AsBool()
		if bec != "" {
			return ErrVal(bec)
		}
		approx = b
	}
	if !approx {
		idx, iec := s.getLookupIndex(c1, r1, r2, depth, key.Kind != ValEmpty)
		if iec != "" {
			return ErrVal(iec)
		}
		row, found := idx[normLookupKey(key)]
		if !found {
			return ErrVal(ErrNA)
		}
		return s.evalCell(CellKey{Col: c1 + colIdx - 1, Row: row}, depth+1)
	}
	// Approximate match on sorted ascending column.
	scanEnd := r2
	if key.Kind != ValEmpty {
		if len(s.raw) == 0 || c1 > s.maxCol || r1 > s.maxRow {
			return ErrVal(ErrNA)
		}
		if scanEnd > s.maxRow {
			scanEnd = s.maxRow
		}
	}
	bestRow := -1
	for r := r1; r <= scanEnd; r++ {
		v := s.evalCell(CellKey{Col: c1, Row: r}, depth+1)
		if v.Kind == ValErr && v.Str == ErrLimit {
			return v
		}
		if v.Kind == key.Kind && compareVals(v, key) <= 0 {
			bestRow = r
		} else if v.Kind == key.Kind && compareVals(v, key) > 0 {
			break
		}
	}
	if bestRow < 0 {
		return ErrVal(ErrNA)
	}
	return s.evalCell(CellKey{Col: c1 + colIdx - 1, Row: bestRow}, depth+1)
}

func (s *Sheet) fnXLookup(args []exprNode, depth int) Val {
	if len(args) < 3 || len(args) > 5 {
		return ErrVal(ErrValue)
	}
	key := s.evalExpr(args[0], depth)
	if key.IsErr() {
		return key
	}
	lc1, lr1, lc2, lr2, ok1, ec1 := s.resolveRange(args[1], depth)
	rc1, rr1, rc2, rr2, ok2, ec2 := s.resolveRange(args[2], depth)
	if !ok1 || !ok2 {
		return ErrVal(ErrValue)
	}
	if ec1 != "" {
		return ErrVal(ec1)
	}
	if ec2 != "" {
		return ErrVal(ec2)
	}
	if lc1 == lc2 && rc1 == rc2 && (lr2-lr1) == (rr2-rr1) {
		idx, iec := s.getLookupIndex(lc1, lr1, lr2, depth, key.Kind != ValEmpty)
		if iec != "" {
			return ErrVal(iec)
		}
		if row, found := idx[normLookupKey(key)]; found {
			return s.evalCell(CellKey{Col: rc1, Row: rr1 + (row - lr1)}, depth+1)
		}
	} else if lr1 == lr2 && rr1 == rr2 && (lc2-lc1) == (rc2-rc1) {
		nk := normLookupKey(key)
		scanEnd := lc2
		if key.Kind != ValEmpty {
			if len(s.raw) == 0 || lr1 > s.maxRow || lc1 > s.maxCol {
				scanEnd = lc1 - 1
			} else if scanEnd > s.maxCol {
				scanEnd = s.maxCol
			}
		}
		for c := lc1; c <= scanEnd; c++ {
			v := s.evalCell(CellKey{Col: c, Row: lr1}, depth+1)
			if v.Kind == ValErr && v.Str == ErrLimit {
				return v
			}
			if normLookupKey(v) == nk {
				return s.evalCell(CellKey{Col: rc1 + (c - lc1), Row: rr1}, depth+1)
			}
		}
	} else {
		return ErrVal(ErrValue)
	}
	if len(args) >= 4 {
		return s.evalExpr(args[3], depth)
	}
	return ErrVal(ErrNA)
}

func (s *Sheet) fnIndex(args []exprNode, depth int) Val {
	if len(args) < 2 || len(args) > 3 {
		return ErrVal(ErrValue)
	}
	c1, r1, c2, r2, ok, ec := s.resolveRange(args[0], depth)
	if !ok {
		return ErrVal(ErrValue)
	}
	if ec != "" {
		return ErrVal(ec)
	}
	rowF, ec1 := s.evalNumArg(args[1], depth)
	if ec1 != "" {
		return ErrVal(ec1)
	}
	colIdx := 1
	if len(args) == 3 {
		colF, ec2 := s.evalNumArg(args[2], depth)
		if ec2 != "" {
			return ErrVal(ec2)
		}
		colIdx = int(colF)
	}
	rowIdx := int(rowF)
	// Handle 1-row range indexed with single argument: INDEX(A1:E1, 3)
	if len(args) == 2 && r1 == r2 && c2 > c1 {
		colIdx = rowIdx
		rowIdx = 1
	}
	if rowIdx < 1 || r1+rowIdx-1 > r2 || colIdx < 1 || c1+colIdx-1 > c2 {
		return ErrVal(ErrRef)
	}
	return s.evalCell(CellKey{Col: c1 + colIdx - 1, Row: r1 + rowIdx - 1}, depth+1)
}

func (s *Sheet) fnMatch(args []exprNode, depth int) Val {
	if len(args) < 2 || len(args) > 3 {
		return ErrVal(ErrValue)
	}
	key := s.evalExpr(args[0], depth)
	if key.IsErr() {
		return key
	}
	c1, r1, c2, r2, ok, ec := s.resolveRange(args[1], depth)
	if !ok {
		return ErrVal(ErrValue)
	}
	if ec != "" {
		return ErrVal(ec)
	}
	matchType := 1
	if len(args) == 3 {
		mf, mec := s.evalNumArg(args[2], depth)
		if mec != "" {
			return ErrVal(mec)
		}
		matchType = int(mf)
	}
	if c1 == c2 && matchType == 0 {
		idx, iec := s.getLookupIndex(c1, r1, r2, depth, key.Kind != ValEmpty)
		if iec != "" {
			return ErrVal(iec)
		}
		if row, found := idx[normLookupKey(key)]; found {
			return NumVal(float64(row - r1 + 1))
		}
		return ErrVal(ErrNA)
	}
	// Linear scan for row vector or approx match.
	var seq []Val
	if c1 == c2 {
		scanEnd := r2
		if key.Kind != ValEmpty {
			if len(s.raw) == 0 || c1 > s.maxCol || r1 > s.maxRow {
				return ErrVal(ErrNA)
			}
			if scanEnd > s.maxRow {
				scanEnd = s.maxRow
			}
		}
		for r := r1; r <= scanEnd; r++ {
			v := s.evalCell(CellKey{Col: c1, Row: r}, depth+1)
			if v.Kind == ValErr && v.Str == ErrLimit {
				return v
			}
			seq = append(seq, v)
		}
	} else if r1 == r2 {
		scanEnd := c2
		if key.Kind != ValEmpty {
			if len(s.raw) == 0 || r1 > s.maxRow || c1 > s.maxCol {
				return ErrVal(ErrNA)
			}
			if scanEnd > s.maxCol {
				scanEnd = s.maxCol
			}
		}
		for c := c1; c <= scanEnd; c++ {
			v := s.evalCell(CellKey{Col: c, Row: r1}, depth+1)
			if v.Kind == ValErr && v.Str == ErrLimit {
				return v
			}
			seq = append(seq, v)
		}
	} else {
		return ErrVal(ErrNA)
	}
	switch matchType {
	case 0:
		nk := normLookupKey(key)
		for i, v := range seq {
			if normLookupKey(v) == nk {
				return NumVal(float64(i + 1))
			}
		}
	case 1:
		best := -1
		for i, v := range seq {
			if v.Kind == key.Kind && compareVals(v, key) <= 0 {
				best = i
			} else if v.Kind == key.Kind && compareVals(v, key) > 0 {
				break
			}
		}
		if best >= 0 {
			return NumVal(float64(best + 1))
		}
	case -1:
		best := -1
		for i, v := range seq {
			if v.Kind == key.Kind && compareVals(v, key) >= 0 {
				best = i
			} else if v.Kind == key.Kind && compareVals(v, key) < 0 {
				break
			}
		}
		if best >= 0 {
			return NumVal(float64(best + 1))
		}
	}
	return ErrVal(ErrNA)
}

func matchCriteria(v Val, crit Val) bool {
	if crit.Kind != ValStr {
		return compareVals(v, crit) == 0
	}
	cs := crit.Str
	op := "="
	valStr := cs
	for _, pfx := range []string{">=", "<=", "<>", ">", "<", "="} {
		if strings.HasPrefix(cs, pfx) {
			op = pfx
			valStr = cs[len(pfx):]
			break
		}
	}
	if op == "=" && (strings.ContainsAny(valStr, "*?")) {
		return wildcardMatch(strings.ToLower(valStr), strings.ToLower(v.String()))
	}
	var target Val
	if f, err := strconv.ParseFloat(strings.TrimSpace(valStr), 64); err == nil {
		target = NumVal(f)
	} else {
		target = StrVal(valStr)
	}
	cmp := compareVals(v, target)
	switch op {
	case "=":
		return cmp == 0
	case "<>":
		return cmp != 0
	case ">":
		return v.Kind == target.Kind && cmp > 0
	case ">=":
		return v.Kind == target.Kind && cmp >= 0
	case "<":
		return v.Kind == target.Kind && cmp < 0
	case "<=":
		return v.Kind == target.Kind && cmp <= 0
	}
	return false
}

func wildcardMatch(pat, s string) bool {
	pi, si, star, match := 0, 0, -1, 0
	for si < len(s) {
		if pi < len(pat) && (pat[pi] == '?' || pat[pi] == s[si]) {
			pi++
			si++
		} else if pi < len(pat) && pat[pi] == '*' {
			star = pi
			match = si
			pi++
		} else if star != -1 {
			pi = star + 1
			match++
			si = match
		} else {
			return false
		}
	}
	for pi < len(pat) && pat[pi] == '*' {
		pi++
	}
	return pi == len(pat)
}

func (s *Sheet) fnCondAgg(args []exprNode, depth int, isSum, multi bool) Val {
	var sumRng exprNode
	hasSumRng := false
	type pair struct {
		rng  exprNode
		crit Val
	}
	var pairs []pair

	if !multi {
		// COUNTIF(range, crit) | SUMIF(range, crit, [sum_range])
		if (!isSum && len(args) != 2) || (isSum && (len(args) < 2 || len(args) > 3)) {
			return ErrVal(ErrValue)
		}
		cv := s.evalExpr(args[1], depth)
		if cv.IsErr() {
			return cv
		}
		pairs = append(pairs, pair{rng: args[0], crit: cv})
		if isSum {
			hasSumRng = true
			if len(args) == 3 {
				sumRng = args[2]
			} else {
				sumRng = args[0]
			}
		}
	} else {
		// COUNTIFS(r1, c1, ...) | SUMIFS(sum_range, r1, c1, ...)
		start := 0
		if isSum {
			if len(args) < 3 || (len(args)-1)%2 != 0 {
				return ErrVal(ErrValue)
			}
			sumRng = args[0]
			hasSumRng = true
			start = 1
		} else if len(args) < 2 || len(args)%2 != 0 {
			return ErrVal(ErrValue)
		}
		for i := start; i < len(args); i += 2 {
			cv := s.evalExpr(args[i+1], depth)
			if cv.IsErr() {
				return cv
			}
			pairs = append(pairs, pair{rng: args[i], crit: cv})
		}
	}

	c1, r1, c2, r2, ok, ec := s.resolveRange(pairs[0].rng, depth)
	if !ok {
		return ErrVal(ErrValue)
	}
	if ec != "" {
		return ErrVal(ec)
	}
	rows, cols := r2-r1+1, c2-c1+1
	type bounds struct{ c1, r1 int }
	bs := make([]bounds, len(pairs))
	bs[0] = bounds{c1: c1, r1: r1}
	for i := 1; i < len(pairs); i++ {
		pc1, pr1, pc2, pr2, pok, pec := s.resolveRange(pairs[i].rng, depth)
		if !pok {
			return ErrVal(ErrValue)
		}
		if pec != "" {
			return ErrVal(pec)
		}
		if (pr2-pr1+1) != rows || (pc2-pc1+1) != cols {
			return ErrVal(ErrValue)
		}
		bs[i] = bounds{c1: pc1, r1: pr1}
	}
	var sc1, sr1 int
	if hasSumRng {
		var sc2, sr2 int
		var sok bool
		var sec string
		sc1, sr1, sc2, sr2, sok, sec = s.resolveRange(sumRng, depth)
		if !sok {
			return ErrVal(ErrValue)
		}
		if sec != "" {
			return ErrVal(sec)
		}
		if (sr2-sr1+1) != rows || (sc2-sc1+1) != cols {
			return ErrVal(ErrValue)
		}
	}

	// Clip trailing empty rows/columns whenever empty cells cannot contribute to the result.
	clipExtent := func(baseR, baseC int) {
		if len(s.raw) == 0 {
			rows, cols = 0, 0
			return
		}
		maxR := s.maxRow - baseR + 1
		if maxR < rows {
			rows = max(0, maxR)
		}
		maxC := s.maxCol - baseC + 1
		if maxC < cols {
			cols = max(0, maxC)
		}
	}
	if isSum {
		clipExtent(sr1, sc1)
	}
	for i, p := range pairs {
		if !matchCriteria(Val{Kind: ValEmpty}, p.crit) {
			clipExtent(bs[i].r1, bs[i].c1)
		}
	}

	var total float64
	var sum snappedSum
	for dr := range rows {
		for dc := range cols {
			ok := true
			for i, p := range pairs {
				v := s.evalCell(CellKey{Col: bs[i].c1 + dc, Row: bs[i].r1 + dr}, depth+1)
				if v.Kind == ValErr && v.Str == ErrLimit {
					return v
				}
				if !matchCriteria(v, p.crit) {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
			if !isSum {
				total++
			} else {
				sv := s.evalCell(CellKey{Col: sc1 + dc, Row: sr1 + dr}, depth+1)
				if sv.Kind == ValErr && sv.Str == ErrLimit {
					return sv
				}
				if sv.Kind == ValNum {
					sum.add(sv.Num)
				}
			}
		}
	}
	if isSum {
		return NumVal(sum.result())
	}
	return NumVal(total)
}

func isRangeNode(n exprNode) bool {
	if _, ok := n.(rangeExpr); ok {
		return true
	}
	if c, ok := n.(callExpr); ok && c.name == "TRIMRANGE" {
		return true
	}
	return false
}

// fnSparkline evaluates SPARKLINE(range[, type]) or SPARKLINE(v1, v2, ..., [type]).
// Supported types are "line" (default), "bar"/"column", and "winloss".
func (s *Sheet) fnSparkline(args []exprNode, depth int) Val {
	if len(args) == 0 {
		return ErrVal(ErrValue)
	}
	kind := SparkLine
	dataArgs := args
	if len(args) == 2 && isRangeNode(args[0]) {
		tv := s.evalExpr(args[1], depth)
		if tv.IsErr() {
			return tv
		}
		if tv.Kind != ValStr {
			return ErrVal(ErrValue)
		}
		k, ok := ParseSparkKind(tv.Str)
		if !ok {
			return ErrVal(ErrValue)
		}
		kind = k
		dataArgs = args[:1]
	} else if len(args) >= 2 {
		if lit, ok := args[len(args)-1].(litExpr); ok && lit.val.Kind == ValStr {
			k, ok := ParseSparkKind(lit.val.Str)
			if !ok {
				return ErrVal(ErrValue)
			}
			kind = k
			dataArgs = args[:len(args)-1]
		}
	}

	var values []float64
	for _, a := range dataArgs {
		if c1, r1, c2, r2, isRng, ec := s.resolveRange(a, depth); isRng {
			if ec != "" {
				return ErrVal(ec)
			}
			c1, r1, c2, r2, ok := s.clipToUsed(c1, r1, c2, r2)
			if !ok {
				continue
			}
			skipped := 0
			for r := r1; r <= r2 && len(values) < maxSparkPoints; r++ {
				for c := c1; c <= c2 && len(values) < maxSparkPoints; c++ {
					k := CellKey{Col: c, Row: r}
					if _, exists := s.raw[k]; !exists {
						skipped++
						if skipped&63 == 0 && !s.step(1) {
							return ErrVal(ErrLimit)
						}
						values = append(values, math.NaN())
						continue
					}
					v := s.evalCell(k, depth+1)
					if v.IsErr() {
						return v
					}
					if v.Kind == ValNum {
						values = append(values, v.Num)
					} else {
						values = append(values, math.NaN())
					}
				}
			}
		} else {
			if len(values) >= maxSparkPoints {
				break
			}
			v := s.evalExpr(a, depth)
			if v.IsErr() {
				return v
			}
			switch v.Kind {
			case ValNum:
				values = append(values, v.Num)
			case ValStr:
				if f, ok := parseNumLiteral(strings.TrimSpace(v.Str)); ok {
					values = append(values, f)
				} else {
					values = append(values, math.NaN())
				}
			default:
				values = append(values, math.NaN())
			}
		}
	}
	return SparkVal(&Sparkline{Kind: kind, Values: values})
}
