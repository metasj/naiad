package sheetcalc

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ColumnMap maps normalized column header names to 0-based column indices.
// Duplicate header names are recorded as ambiguous (col < 0) so formulas referencing
// them fail with #NAME? instead of silently reading the wrong column.
type ColumnMap struct {
	cols map[string]int
}

// NewColumnMap builds a case-insensitive header lookup from a table's header row.
func NewColumnMap(headers []string) ColumnMap {
	cols := make(map[string]int, len(headers))
	for i, h := range headers {
		k := normColName(h)
		if k == "" {
			continue
		}
		if _, dup := cols[k]; dup {
			cols[k] = -1 // ambiguous duplicate header
		} else {
			cols[k] = i
		}
	}
	return ColumnMap{cols: cols}
}

func normColName(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// Lookup resolves a column header name to its 0-based index.
// Returns (col, true) if uniquely matched, or (-1, false) if missing or ambiguous.
func (m ColumnMap) Lookup(name string) (int, bool) {
	c, ok := m.cols[normColName(name)]
	if !ok || c < 0 {
		return -1, false
	}
	return c, true
}

// ResolveCtx supplies row and table-section bounds for column-name resolution.
// Row 0 is the header row; data rows are 1..DataEnd; footer rows (InFooter=true)
// live below DataEnd and are excluded from all(...).
type ResolveCtx struct {
	Row          int  // 0-based row of the formula cell
	DataEnd      int  // 0-based last data row (0 if no data rows)
	SectionStart int  // 0-based first data row for above(...) (default 1)
	InFooter     bool // true inside tfoot / totals: rows (enables aggregate shorthand)
}

// isFooterRangeArg reports whether argument argIdx (0-based) of fn takes a column
// range shorthand in summary footer rows (e.g. SUM(Cost) -> SUM(D2:D3)).
func isFooterRangeArg(fn string, argIdx int) bool {
	switch fn {
	case "SUM", "AVERAGE", "COUNT", "COUNTA", "MIN", "MAX", "MEDIAN", "PRODUCT":
		return true
	case "COUNTIF":
		return argIdx == 0
	case "SUMIF":
		return argIdx == 0 || argIdx == 2
	case "COUNTIFS":
		return argIdx%2 == 0
	case "SUMIFS":
		return argIdx == 0 || argIdx%2 == 1
	case "TEXTJOIN":
		return argIdx >= 2
	case "TRIMRANGE", "SPARKLINE":
		return argIdx == 0
	}
	return false
}

type callFrame struct {
	fn     string // uppercase function name, or "" for grouping parens
	argIdx int
}

// ResolveColumns rewrites a column-named formula into A1 cell/range addresses
// using ctx. See ColumnMap.ResolveAt for exact rules.
func ResolveColumns(formula string, headers []string, ctx ResolveCtx) string {
	return NewColumnMap(headers).ResolveAt(formula, ctx)
}

// ResolveAt rewrites formula into A1 addresses for ctx:
//   - Bare/bracketed column names (Price, [Unit price]) resolve to the same row,
//     except inside footer rows where standalone args to aggregate functions
//     shorthand to all(Col).
//   - all(Col) resolves to all data rows (1..DataEnd).
//   - above(Col) resolves to data rows above Row since SectionStart (SectionStart..Row-1).
//   - prev(Col) or prev(Col, k) resolves to Row-k (data rows only).
//   - Unknown/ambiguous column names (including bare A1 like B2) resolve to #NAME?.
func (m ColumnMap) ResolveAt(formula string, ctx ResolveCtx) string {
	return m.resolve(formula, ctx, nil)
}

// UnknownColumns returns any unknown or ambiguous column names referenced by
// expr (with or without a leading '='), in order of first appearance.
func (m ColumnMap) UnknownColumns(expr string) []string {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return nil
	}
	if !strings.HasPrefix(expr, "=") {
		expr = "=" + expr
	}
	var bad []string
	seen := map[string]bool{}
	m.resolve(expr, ResolveCtx{Row: 1, DataEnd: 1, SectionStart: 1}, func(name string) {
		k := normColName(name)
		if !seen[k] {
			seen[k] = true
			bad = append(bad, name)
		}
	})
	return bad
}

func (m ColumnMap) resolve(formula string, ctx ResolveCtx, onUnknown func(string)) string {
	if !strings.HasPrefix(formula, "=") {
		return formula
	}
	src := formula[1:]
	var out strings.Builder
	out.Grow(len(formula) + 16)
	out.WriteByte('=')

	var stack []callFrame
	prevTok := byte(0)

	emitCol := func(name string, afterPos int) {
		col, ok := m.Lookup(name)
		if !ok {
			if onUnknown != nil {
				onUnknown(name)
			}
			out.WriteString(ErrName)
			return
		}
		if ctx.Row < 1 {
			out.WriteString(ErrRef)
			return
		}
		if ctx.InFooter && len(stack) > 0 && (prevTok == '(' || prevTok == ',') {
			next := nextNonSpace(src, afterPos)
			if next == ',' || next == ')' {
				top := stack[len(stack)-1]
				if isFooterRangeArg(top.fn, top.argIdx) {
					if ctx.DataEnd < 1 {
						out.WriteString(ErrRef)
						return
					}
					out.WriteString(FormatA1(CellRef{Col: col, Row: 1}))
					out.WriteByte(':')
					out.WriteString(FormatA1(CellRef{Col: col, Row: ctx.DataEnd}))
					return
				}
			}
		}
		out.WriteString(FormatA1(CellRef{Col: col, Row: ctx.Row}))
	}

	i := 0
	for i < len(src) {
		c := src[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			out.WriteByte(c)
			i++
			continue
		}
		// String literal: preserve verbatim.
		if c == '"' {
			out.WriteByte(c)
			i++
			for i < len(src) {
				out.WriteByte(src[i])
				if src[i] == '"' {
					i++
					if i < len(src) && src[i] == '"' {
						out.WriteByte('"')
						i++
						continue
					}
					break
				}
				i++
			}
			prevTok = '"'
			continue
		}
		// Error literal (#REF!, #N/A, etc.): preserve verbatim.
		if c == '#' {
			start := i
			i++
			for i < len(src) && (unicode.IsLetter(rune(src[i])) || unicode.IsDigit(rune(src[i])) || src[i] == '/' || src[i] == '!' || src[i] == '?') {
				ch := src[i]
				i++
				if ch == '!' || ch == '?' {
					break
				}
			}
			out.WriteString(src[start:i])
			prevTok = '#'
			continue
		}
		// Bracketed column name: [Unit price] (escaped ]] becomes ]).
		if c == '[' {
			name, end, ok := readBracketName(src, i)
			if !ok {
				out.WriteString(ErrValue)
				return out.String()
			}
			i = end
			emitCol(name, i)
			prevTok = 'x'
			continue
		}
		// Numbers (including scientific notation).
		if (c >= '0' && c <= '9') || (c == '.' && i+1 < len(src) && src[i+1] >= '0' && src[i+1] <= '9') {
			start := i
			for i < len(src) && ((src[i] >= '0' && src[i] <= '9') || src[i] == '.') {
				i++
			}
			if i < len(src) && (src[i] == 'e' || src[i] == 'E') {
				i++
				if i < len(src) && (src[i] == '+' || src[i] == '-') {
					i++
				}
				for i < len(src) && src[i] >= '0' && src[i] <= '9' {
					i++
				}
			}
			out.WriteString(src[start:i])
			prevTok = '0'
			continue
		}
		// Bare identifier (Unicode letters / '_') or $-prefixed A1 attempt.
		r, size := utf8.DecodeRuneInString(src[i:])
		if c == '$' || c == '_' || unicode.IsLetter(r) {
			start := i
			i += size
			for i < len(src) {
				r2, sz := utf8.DecodeRuneInString(src[i:])
				if r2 == '$' || r2 == '_' || r2 == '.' || unicode.IsLetter(r2) || unicode.IsDigit(r2) {
					i += sz
				} else {
					break
				}
			}
			tok := src[start:i]
			if nextNonSpace(src, i) == '(' {
				up := strings.ToUpper(tok)
				// Column selectors: all(Col), above(Col), prev(Col[, k]).
				if up == "ALL" || up == "ABOVE" || up == "PREV" {
					j := i
					for j < len(src) && (src[j] == ' ' || src[j] == '\t') {
						j++
					}
					if rep, end, ok := m.resolveSelector(up, src, j, ctx, onUnknown); ok {
						out.WriteString(rep)
						i = end
						prevTok = 'x'
						continue
					}
				}
				out.WriteString(tok)
				for i < len(src) && (src[i] == ' ' || src[i] == '\t') {
					out.WriteByte(src[i])
					i++
				}
				out.WriteByte('(')
				i++
				stack = append(stack, callFrame{fn: up, argIdx: 0})
				prevTok = '('
				continue
			}
			if strings.EqualFold(tok, "TRUE") || strings.EqualFold(tok, "FALSE") {
				out.WriteString(tok)
				prevTok = 'x'
				continue
			}
			emitCol(tok, i)
			prevTok = 'x'
			continue
		}
		switch c {
		case '(':
			stack = append(stack, callFrame{fn: "", argIdx: 0})
		case ',':
			if len(stack) > 0 {
				stack[len(stack)-1].argIdx++
			}
		case ')':
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
		out.WriteByte(c)
		prevTok = c
		i++
	}
	return out.String()
}

// resolveSelector parses all(Col), above(Col), or prev(Col[, k]) starting at '('.
func (m ColumnMap) resolveSelector(kind, src string, lparen int, ctx ResolveCtx, onUnknown func(string)) (string, int, bool) {
	if lparen >= len(src) || src[lparen] != '(' {
		return "", lparen, false
	}
	i := skipSpaces(src, lparen+1)
	if i >= len(src) {
		return ErrValue, i, true
	}
	var colName string
	if src[i] == '[' {
		var ok bool
		colName, i, ok = readBracketName(src, i)
		if !ok {
			return ErrValue, len(src), true
		}
	} else {
		r, sz := utf8.DecodeRuneInString(src[i:])
		if !unicode.IsLetter(r) && r != '_' {
			return ErrValue, lparen, false
		}
		start := i
		i += sz
		for i < len(src) {
			r2, sz2 := utf8.DecodeRuneInString(src[i:])
			if r2 == '_' || r2 == '.' || unicode.IsLetter(r2) || unicode.IsDigit(r2) {
				i += sz2
			} else {
				break
			}
		}
		colName = src[start:i]
	}

	i = skipSpaces(src, i)
	offset := 1
	if kind == "PREV" && i < len(src) && src[i] == ',' {
		i = skipSpaces(src, i+1)
		start := i
		for i < len(src) && src[i] >= '0' && src[i] <= '9' {
			i++
		}
		if i == start {
			return ErrValue, i, true
		}
		n, err := strconv.Atoi(src[start:i])
		if err != nil || n < 1 {
			return ErrValue, i, true
		}
		offset = n
		i = skipSpaces(src, i)
	}
	if i >= len(src) || src[i] != ')' {
		return ErrValue, i, true
	}
	end := i + 1

	col, ok := m.Lookup(colName)
	if !ok {
		if onUnknown != nil {
			onUnknown(colName)
		}
		return ErrName, end, true
	}
	switch kind {
	case "ALL":
		if ctx.DataEnd < 1 {
			return ErrRef, end, true
		}
		return FormatA1(CellRef{Col: col, Row: 1}) + ":" + FormatA1(CellRef{Col: col, Row: ctx.DataEnd}), end, true
	case "ABOVE":
		sec := max(1, ctx.SectionStart)
		hi := ctx.Row - 1
		if ctx.InFooter && ctx.DataEnd < hi {
			hi = ctx.DataEnd
		}
		if hi < sec {
			return ErrRef, end, true
		}
		return FormatA1(CellRef{Col: col, Row: sec}) + ":" + FormatA1(CellRef{Col: col, Row: hi}), end, true
	case "PREV":
		if ctx.InFooter || ctx.Row-offset < 1 {
			return ErrRef, end, true
		}
		return FormatA1(CellRef{Col: col, Row: ctx.Row - offset}), end, true
	}
	return ErrValue, end, true
}

func readBracketName(src string, start int) (string, int, bool) {
	i := start + 1
	var name strings.Builder
	for i < len(src) {
		if src[i] == ']' {
			if i+1 < len(src) && src[i+1] == ']' {
				name.WriteByte(']')
				i += 2
				continue
			}
			return name.String(), i + 1, true
		}
		name.WriteByte(src[i])
		i++
	}
	return "", i, false
}

func skipSpaces(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
		i++
	}
	return i
}

func nextNonSpace(s string, i int) byte {
	i = skipSpaces(s, i)
	if i < len(s) {
		return s[i]
	}
	return 0
}

// EvalTable evaluates a 2D table (row 0 = headers, rows 1.. = data) with column-named formulas.
func EvalTable(rows [][]string) (vals [][]Val, cols int, formulaCount int) {
	_, vals, cols, formulaCount = EvalTableFooter(rows, len(rows))
	return vals, cols, formulaCount
}

// EvalTableFooter evaluates a 2D table whose data rows are 1..footerStart-1 and
// whose summary footer rows are footerStart..len(rows)-1. Display span markers
// ("^", "<") evaluate as empty so aggregates never double-count.
func EvalTableFooter(rows [][]string, footerStart int) (sc *Sheet, vals [][]Val, cols int, formulaCount int) {
	return EvalTableFooterWith(rows, footerStart, nil, nil)
}

// EvalTableFooterWith evaluates a 2D table like EvalTableFooter, keeping cells
// in textCols as literal strings (no numeric coercion) and charging all work to budget.
func EvalTableFooterWith(rows [][]string, footerStart int, textCols map[int]bool, budget *Budget) (sc *Sheet, vals [][]Val, cols int, formulaCount int) {
	for _, r := range rows {
		if len(r) > cols {
			cols = len(r)
		}
	}
	sc = NewSheet()
	sc.Budget = budget
	if len(rows) == 0 {
		return sc, nil, 0, 0
	}
	if footerStart <= 0 || footerStart > len(rows) {
		footerStart = len(rows)
	}
	dataEnd := footerStart - 1
	cm := NewColumnMap(rows[0])
	for r, row := range rows {
		inFooter := r >= footerStart
		for c, cell := range row {
			if r > 0 {
				if cell == "^" || cell == "<" {
					cell = ""
				} else if strings.HasPrefix(cell, "=") {
					formulaCount++
					cell = cm.ResolveAt(cell, ResolveCtx{
						Row:          r,
						DataEnd:      dataEnd,
						SectionStart: 1,
						InFooter:     inFooter,
					})
					sc.Set(c, r, cell)
					continue
				}
				if textCols[c] {
					sc.SetString(c, r, cell)
					continue
				}
			}
			sc.Set(c, r, cell)
		}
	}
	sc.Recalc()
	vals = make([][]Val, len(rows))
	for r := range rows {
		vals[r] = make([]Val, cols)
		for c := range cols {
			vals[r][c] = sc.Cached(c, r)
		}
	}
	return sc, vals, cols, formulaCount
}

// EvalWhere evaluates a column-named boolean filter expression (such as
// "Year > 1790" or `AND(Year > 1790, Cost >= 500)`) against row (1..dataEnd)
// of an already-populated Sheet.
func (m ColumnMap) EvalWhere(sc *Sheet, expr string, row, dataEnd int) bool {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return true
	}
	formula := expr
	if !strings.HasPrefix(formula, "=") {
		formula = "=" + formula
	}
	resolved := m.ResolveAt(formula, ResolveCtx{
		Row:          row,
		DataEnd:      dataEnd,
		SectionStart: 1,
		InFooter:     false,
	})
	v := sc.EvalFormula(resolved)
	if v.IsErr() {
		return false
	}
	b, ec := v.AsBool()
	return ec == "" && b
}
