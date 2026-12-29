package sheetcalc

import (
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

// isRangeArg reports whether argument argIdx (0-based) of fn expects a column range
// ("rows above") when given a standalone column name.
func isRangeArg(fn string, argIdx int) bool {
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
	case "INDEX":
		return argIdx == 0
	case "MATCH":
		return argIdx == 1
	case "XLOOKUP":
		return argIdx == 1 || argIdx == 2
	case "TEXTJOIN":
		return argIdx >= 2
	}
	return false
}

type callFrame struct {
	fn     string // uppercase function name, or "" for grouping parens
	argIdx int
}

// ResolveColumns rewrites a column-named formula (such as "=Price*Quarters",
// "=[Unit price]*Quarters", or "=SUM(Cost)") into A1 cell/range addresses for
// the given headers and 0-based row (row 0 is the header row; data starts at row 1).
//
// In scalar context a column name resolves to the cell in the same row (e.g. B2).
// As a standalone argument to a range-accepting function (e.g. SUM(Cost)) it
// resolves to the rows above in that column (D2:D{row}), or #REF! if row < 2.
// Unknown or ambiguous column names (including bare A1 addresses like B2 that do
// not match a header) resolve to #NAME?.
func ResolveColumns(formula string, headers []string, row int) string {
	return NewColumnMap(headers).Resolve(formula, row)
}

// Resolve rewrites formula into A1 addresses for 0-based row using this ColumnMap.
func (m ColumnMap) Resolve(formula string, row int) string {
	if !strings.HasPrefix(formula, "=") {
		return formula
	}
	src := formula[1:]
	var out strings.Builder
	out.Grow(len(formula) + 16)
	out.WriteByte('=')

	var stack []callFrame
	prev := byte(0) // previous non-whitespace punctuation/token marker

	emitCol := func(name string, afterPos int) {
		col, ok := m.Lookup(name)
		if !ok {
			out.WriteString(ErrName)
			return
		}
		if row < 1 {
			out.WriteString(ErrRef)
			return
		}
		// Standalone argument to a range-accepting function -> rows above (1 .. row-1).
		next := nextNonSpace(src, afterPos)
		if len(stack) > 0 && (prev == '(' || prev == ',') && (next == ',' || next == ')') {
			top := stack[len(stack)-1]
			if isRangeArg(top.fn, top.argIdx) {
				if row < 2 {
					out.WriteString(ErrRef)
					return
				}
				out.WriteString(FormatA1(CellRef{Col: col, Row: 1}))
				out.WriteByte(':')
				out.WriteString(FormatA1(CellRef{Col: col, Row: row - 1}))
				return
			}
		}
		out.WriteString(FormatA1(CellRef{Col: col, Row: row}))
	}

	i := 0
	for i < len(src) {
		c := src[i]
		// Preserve whitespace.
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
			prev = '"'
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
			prev = '#'
			continue
		}
		// Bracketed column name: [Unit price] (escaped ]] becomes ]).
		if c == '[' {
			i++
			var name strings.Builder
			closed := false
			for i < len(src) {
				if src[i] == ']' {
					if i+1 < len(src) && src[i+1] == ']' {
						name.WriteByte(']')
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				name.WriteByte(src[i])
				i++
			}
			if !closed {
				out.WriteString(ErrValue)
				return out.String()
			}
			emitCol(name.String(), i)
			prev = 'x'
			continue
		}
		// Numbers (including scientific notation like 1e5 or 2.5e-3): preserve verbatim.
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
			prev = '0'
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
			// Function call if immediately followed by '(' (ignoring spaces).
			if nextNonSpace(src, i) == '(' {
				out.WriteString(tok)
				for i < len(src) && (src[i] == ' ' || src[i] == '\t') {
					out.WriteByte(src[i])
					i++
				}
				out.WriteByte('(')
				i++ // consume '('
				stack = append(stack, callFrame{fn: strings.ToUpper(tok), argIdx: 0})
				prev = '('
				continue
			}
			if strings.EqualFold(tok, "TRUE") || strings.EqualFold(tok, "FALSE") {
				out.WriteString(tok)
				prev = 'x'
				continue
			}
			emitCol(tok, i)
			prev = 'x'
			continue
		}
		// Parentheses and commas update call stack.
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
		prev = c
		i++
	}
	return out.String()
}

func nextNonSpace(s string, i int) byte {
	for i < len(s) {
		c := s[i]
		if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
			return c
		}
		i++
	}
	return 0
}

// EvalTable evaluates a 2D table whose row 0 is column headers and whose formula
// cells name columns (per FORMAT.md). It resolves each formula via ColumnMap.Resolve
// into A1 addresses, evaluates the sheet, and returns the evaluated grid, column count,
// and formula count.
func EvalTable(rows [][]string) (vals [][]Val, cols int, formulaCount int) {
	for _, r := range rows {
		if len(r) > cols {
			cols = len(r)
		}
	}
	if len(rows) == 0 {
		return nil, 0, 0
	}
	cm := NewColumnMap(rows[0])
	sc := NewSheet()
	for r, row := range rows {
		for c, cell := range row {
			if r > 0 && strings.HasPrefix(cell, "=") {
				formulaCount++
				cell = cm.Resolve(cell, r)
			}
			sc.Set(c, r, cell)
		}
	}
	sc.Recalc()
	vals = make([][]Val, len(rows))
	for r := range rows {
		vals[r] = make([]Val, cols)
		for c := range cols {
			vals[r][c] = sc.Eval(c, r)
		}
	}
	return vals, cols, formulaCount
}
