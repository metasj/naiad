package sheetcalc

import (
	"strconv"
	"strings"
)

// ParseA1 parses an A1 reference such as "A1", "$B12", "AA$3".
// Coordinates are 0-based (A1 -> Col=0, Row=0).
func ParseA1(s string) (CellRef, bool) {
	if len(s) < 2 {
		return CellRef{}, false
	}
	i := 0
	var ref CellRef
	if s[i] == '$' {
		ref.AbsCol = true
		i++
	}
	colStart := i
	col := 0
	for i < len(s) && ((s[i] >= 'A' && s[i] <= 'Z') || (s[i] >= 'a' && s[i] <= 'z')) {
		c := s[i]
		if c >= 'a' {
			c -= 'a' - 'A'
		}
		col = col*26 + int(c-'A'+1)
		i++
		if i-colStart > 3 {
			return CellRef{}, false
		}
	}
	if i == colStart || i >= len(s) {
		return CellRef{}, false
	}
	if s[i] == '$' {
		ref.AbsRow = true
		i++
	}
	if i >= len(s) || s[i] < '1' || s[i] > '9' {
		return CellRef{}, false
	}
	rowStart := i
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i != len(s) {
		return CellRef{}, false
	}
	row, err := strconv.Atoi(s[rowStart:])
	if err != nil || row < 1 || row > 1048576 || col < 1 || col > 16384 {
		return CellRef{}, false
	}
	ref.Col = col - 1
	ref.Row = row - 1
	return ref, true
}

// FormatA1 formats a 0-based CellRef back into A1 notation.
func FormatA1(ref CellRef) string {
	var b strings.Builder
	if ref.AbsCol {
		b.WriteByte('$')
	}
	col := ref.Col + 1
	var letters [4]byte
	n := 0
	for col > 0 {
		col--
		letters[n] = byte('A' + col%26)
		col /= 26
		n++
	}
	for i := n - 1; i >= 0; i-- {
		b.WriteByte(letters[i])
	}
	if ref.AbsRow {
		b.WriteByte('$')
	}
	b.WriteString(strconv.Itoa(ref.Row + 1))
	return b.String()
}

// ShiftKind describes a structural row/column edit on a spreadsheet.
type ShiftKind uint8

const (
	InsertRow ShiftKind = iota
	DeleteRow
	InsertCol
	DeleteCol
)

// ShiftOp shifts formula references at or after At (0-based) by Count rows/cols.
type ShiftOp struct {
	Kind  ShiftKind
	At    int // 0-based row or column index
	Count int // >= 1
}

// ShiftFormula rewrites A1 cell references in a formula after row/column insertion
// or deletion, respecting $ absolute flags and emitting #REF! for deleted targets.
func ShiftFormula(formula string, op ShiftOp) string {
	if !strings.HasPrefix(formula, "=") || op.Count <= 0 {
		return formula
	}
	src := formula[1:]
	var out strings.Builder
	out.Grow(len(formula) + 8)
	out.WriteByte('=')

	i := 0
	for i < len(src) {
		c := src[i]
		// Preserve string literals untouched.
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
			continue
		}
		if c == '$' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') {
			start := i
			for i < len(src) && (src[i] == '$' || src[i] == '_' ||
				(src[i] >= 'A' && src[i] <= 'Z') || (src[i] >= 'a' && src[i] <= 'z') ||
				(src[i] >= '0' && src[i] <= '9')) {
				i++
			}
			tok := src[start:i]
			// Do not rewrite function names followed by '('.
			if i < len(src) && src[i] == '(' {
				out.WriteString(tok)
				continue
			}
			if ref, ok := ParseA1(tok); ok {
				if shifted, alive := shiftRef(ref, op); alive {
					out.WriteString(FormatA1(shifted))
				} else {
					out.WriteString(ErrRef)
				}
				continue
			}
			out.WriteString(tok)
			continue
		}
		out.WriteByte(c)
		i++
	}
	return out.String()
}

func shiftRef(ref CellRef, op ShiftOp) (CellRef, bool) {
	switch op.Kind {
	case InsertRow:
		if !ref.AbsRow && ref.Row >= op.At {
			ref.Row += op.Count
		}
	case DeleteRow:
		if ref.Row >= op.At && ref.Row < op.At+op.Count {
			return ref, false
		}
		if !ref.AbsRow && ref.Row >= op.At+op.Count {
			ref.Row -= op.Count
		}
	case InsertCol:
		if !ref.AbsCol && ref.Col >= op.At {
			ref.Col += op.Count
		}
	case DeleteCol:
		if ref.Col >= op.At && ref.Col < op.At+op.Count {
			return ref, false
		}
		if !ref.AbsCol && ref.Col >= op.At+op.Count {
			ref.Col -= op.Count
		}
	}
	return ref, true
}
