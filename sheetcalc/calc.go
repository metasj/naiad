// Package sheetcalc implements a compact, zero-dependency Excel-compatible
// formula engine for Naiad Spring spreadsheets. It is designed for safe
// server-side evaluation on a 2 GB RAM droplet with bounded recursion/steps,
// memoized DAG evaluation, and O(1) exact-match lookup indexing.
package sheetcalc

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// ValKind identifies the runtime type of an evaluated spreadsheet cell.
type ValKind uint8

const (
	ValEmpty ValKind = iota
	ValNum
	ValStr
	ValBool
	ValErr
	ValSpark
)

// Standard Excel-compatible error codes plus #LIMIT! for safety bounds.
const (
	ErrDiv0  = "#DIV/0!"
	ErrValue = "#VALUE!"
	ErrRef   = "#REF!"
	ErrName  = "#NAME?"
	ErrNA    = "#N/A"
	ErrNum   = "#NUM!"
	ErrCalc  = "#CALC!"
	ErrCycle = "#CYCLE!"
	ErrLimit = "#LIMIT!"
)

// Val is an immutable cell value.
type Val struct {
	Kind  ValKind
	Num   float64
	Str   string
	Bool  bool
	Spark *Sparkline
}

func NumVal(n float64) Val {
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return ErrVal(ErrNum)
	}
	return Val{Kind: ValNum, Num: n}
}
func StrVal(s string) Val        { return Val{Kind: ValStr, Str: s} }
func BoolVal(b bool) Val         { return Val{Kind: ValBool, Bool: b} }
func ErrVal(code string) Val     { return Val{Kind: ValErr, Str: code} }
func SparkVal(sp *Sparkline) Val { return Val{Kind: ValSpark, Spark: sp} }

func (v Val) IsErr() bool { return v.Kind == ValErr }

func (v Val) String() string {
	switch v.Kind {
	case ValEmpty:
		return ""
	case ValNum:
		return strconv.FormatFloat(v.Num, 'g', 12, 64)
	case ValStr, ValErr:
		return v.Str
	case ValBool:
		if v.Bool {
			return "TRUE"
		}
		return "FALSE"
	case ValSpark:
		if v.Spark == nil {
			return ""
		}
		return v.Spark.Summary()
	default:
		return ""
	}
}

func (v Val) AsNum() (float64, string) {
	switch v.Kind {
	case ValEmpty:
		return 0, ""
	case ValNum:
		return v.Num, ""
	case ValBool:
		if v.Bool {
			return 1, ""
		}
		return 0, ""
	case ValStr:
		s := strings.TrimSpace(v.Str)
		if s == "" {
			return 0, ""
		}
		if f, ok := parseNumLiteral(s); ok {
			return f, ""
		}
		return 0, ErrValue
	case ValErr:
		return 0, v.Str
	}
	return 0, ErrValue
}

// parseNumLiteral parses plain numbers and strict thousands-grouped numbers
// (e.g. 1,234 or -1,234,567.89 or Unicode minus −5).
func parseNumLiteral(s string) (float64, bool) {
	if strings.HasPrefix(s, "−") { // U+2212 Unicode minus
		s = "-" + strings.TrimPrefix(s, "−")
	}
	if !strings.ContainsRune(s, ',') {
		f, err := strconv.ParseFloat(s, 64)
		return f, err == nil
	}
	// Strip optional sign, verify strict 1..3 leading digits followed by ,ddd groups.
	sign := ""
	body := s
	if len(body) > 0 && (body[0] == '+' || body[0] == '-') {
		sign, body = body[:1], body[1:]
	}
	intPart, fracPart, hasFrac := strings.Cut(body, ".")
	parts := strings.Split(intPart, ",")
	if len(parts) < 2 || len(parts[0]) < 1 || len(parts[0]) > 3 {
		return 0, false
	}
	for i, p := range parts {
		if i > 0 && len(p) != 3 {
			return 0, false
		}
		for j := range len(p) {
			if p[j] < '0' || p[j] > '9' {
				return 0, false
			}
		}
	}
	clean := sign + strings.Join(parts, "")
	if hasFrac {
		clean += "." + fracPart
	}
	f, err := strconv.ParseFloat(clean, 64)
	return f, err == nil
}

func (v Val) AsBool() (bool, string) {
	switch v.Kind {
	case ValEmpty:
		return false, ""
	case ValBool:
		return v.Bool, ""
	case ValNum:
		return v.Num != 0, ""
	case ValStr:
		switch strings.ToUpper(strings.TrimSpace(v.Str)) {
		case "TRUE":
			return true, ""
		case "FALSE":
			return false, ""
		}
		return false, ErrValue
	case ValErr:
		return false, v.Str
	}
	return false, ErrValue
}

// CellKey identifies a 0-based (Col, Row) coordinate (A1 == {0, 0}).
type CellKey struct {
	Col, Row int
}

// CellRef is an A1 reference with optional $ absolute flags.
type CellRef struct {
	Col, Row       int
	AbsCol, AbsRow bool
}

// Limits guards evaluation against adversarial or cyclic sheets.
type Limits struct {
	MaxDepth      int // default 2048 (supports 1000-row running totals while catching cycles immediately)
	MaxSteps      int // default 500_000
	MaxRangeCells int // default 200_000
}

func DefaultLimits() Limits {
	return Limits{MaxDepth: 2048, MaxSteps: 500_000, MaxRangeCells: 200_000}
}

// Budget bounds total formula work (expression evaluations and cell reads)
// across all tables and embeds rendered on one page.
type Budget struct {
	Used  int
	Limit int
}

// Consume charges n units of work and reports whether the budget is still within Limit.
func (b *Budget) Consume(n int) bool {
	if b == nil || b.Limit <= 0 {
		return true
	}
	b.Used += n
	return b.Used <= b.Limit
}

// Exceeded reports whether the budget has passed its Limit.
func (b *Budget) Exceeded() bool {
	return b != nil && b.Limit > 0 && b.Used > b.Limit
}

type evalState uint8

const (
	stateNone evalState = iota
	stateVisiting
	stateDone
)

type lookupIndexKey struct {
	col, r1, r2 int
	skipEmpty   bool
}

type aggCacheKey struct {
	fn             string
	c1, r1, c2, r2 int
}

type lookupNormKey struct {
	kind ValKind
	num  float64
	str  string
	b    bool
}

func normLookupKey(v Val) lookupNormKey {
	switch v.Kind {
	case ValStr:
		return lookupNormKey{kind: ValStr, str: strings.ToLower(v.Str)}
	case ValNum:
		// Normalize -0 to +0.
		n := v.Num
		if n == 0 {
			n = 0
		}
		return lookupNormKey{kind: ValNum, num: n}
	case ValBool:
		return lookupNormKey{kind: ValBool, b: v.Bool}
	default:
		return lookupNormKey{kind: v.Kind}
	}
}

// Sheet holds raw cell inputs, cached parsed ASTs, memoized values, and lookup indexes.
type Sheet struct {
	Limits  Limits
	Budget  *Budget
	raw     map[CellKey]string
	parsed  map[CellKey]parsedCell
	cache   map[CellKey]Val
	state   map[CellKey]evalState
	lookups map[lookupIndexKey]map[lookupNormKey]int // first matching row (0-based)
	aggs    map[aggCacheKey]Val                      // memoized single-range aggregates (e.g. SUM(all(Cost)))
	maxRow  int
	maxCol  int
	steps   int
	dirty   bool
}

type parsedCell struct {
	isFormula bool
	expr      exprNode
	parseErr  string
	literal   Val
}

// NewSheet creates an empty Sheet with DefaultLimits.
func NewSheet() *Sheet {
	return &Sheet{
		Limits:  DefaultLimits(),
		raw:     make(map[CellKey]string),
		parsed:  make(map[CellKey]parsedCell),
		cache:   make(map[CellKey]Val),
		state:   make(map[CellKey]evalState),
		lookups: make(map[lookupIndexKey]map[lookupNormKey]int),
		aggs:    make(map[aggCacheKey]Val),
	}
}

func (s *Sheet) step(n int) bool {
	s.steps += n
	if s.Limits.MaxSteps > 0 && s.steps > s.Limits.MaxSteps {
		return false
	}
	return s.Budget.Consume(n)
}

// maxText is the longest text a formula may make, in bytes; as in Excel.
const maxText = 32_767

// text reports whether a formula may make a text of n bytes, and charges its length as work.
func (s *Sheet) text(n int) bool {
	return n <= maxText && s.step(n/16)
}

func (s *Sheet) overLimit() bool {
	return (s.Limits.MaxSteps > 0 && s.steps > s.Limits.MaxSteps) || s.Budget.Exceeded()
}

// Set stores a raw cell string (formula starting with '=' or literal) at 0-based (col, row).
func (s *Sheet) Set(col, row int, input string) {
	k := CellKey{Col: col, Row: row}
	if input == "" {
		delete(s.raw, k)
		delete(s.parsed, k)
	} else {
		s.raw[k] = input
		s.parsed[k] = parseRawCell(input)
		if col > s.maxCol {
			s.maxCol = col
		}
		if row > s.maxRow {
			s.maxRow = row
		}
	}
	s.dirty = true
}

// SetString stores a literal text cell without numeric or boolean coercion (for typed text columns).
func (s *Sheet) SetString(col, row int, input string) {
	k := CellKey{Col: col, Row: row}
	if strings.TrimSpace(input) == "" {
		delete(s.raw, k)
		delete(s.parsed, k)
	} else {
		s.raw[k] = input
		s.parsed[k] = parsedCell{literal: StrVal(input)}
		if col > s.maxCol {
			s.maxCol = col
		}
		if row > s.maxRow {
			s.maxRow = row
		}
	}
	s.dirty = true
}

// Cached returns the already-evaluated value at (col, row) after Recalc without consuming steps.
func (s *Sheet) Cached(col, row int) Val {
	k := CellKey{Col: col, Row: row}
	if s.state[k] == stateDone {
		return s.cache[k]
	}
	if pc, ok := s.parsed[k]; ok && !pc.isFormula {
		return pc.literal
	}
	return Val{Kind: ValEmpty}
}

// SetA1 stores a raw cell value at an A1 coordinate like "B12".
func (s *Sheet) SetA1(a1, input string) error {
	ref, ok := ParseA1(a1)
	if !ok {
		return fmt.Errorf("sheetcalc: invalid cell ref %q", a1)
	}
	s.Set(ref.Col, ref.Row, input)
	return nil
}

// Raw returns the raw input string for (col, row).
func (s *Sheet) Raw(col, row int) string {
	return s.raw[CellKey{Col: col, Row: row}]
}

func parseRawCell(input string) parsedCell {
	if strings.HasPrefix(input, "=") {
		expr, errCode := parseFormula(input[1:])
		if errCode != "" {
			return parsedCell{isFormula: true, parseErr: errCode}
		}
		return parsedCell{isFormula: true, expr: expr}
	}
	t := strings.TrimSpace(input)
	if t == "" {
		return parsedCell{literal: Val{Kind: ValEmpty}}
	}
	if strings.EqualFold(t, "TRUE") {
		return parsedCell{literal: BoolVal(true)}
	}
	if strings.EqualFold(t, "FALSE") {
		return parsedCell{literal: BoolVal(false)}
	}
	if strings.HasPrefix(t, "#") {
		switch strings.ToUpper(t) {
		case ErrDiv0, ErrValue, ErrRef, ErrName, ErrNA, ErrNum, ErrCalc, ErrCycle, ErrLimit:
			return parsedCell{literal: ErrVal(strings.ToUpper(t))}
		}
	}
	if f, ok := parseNumLiteral(t); ok {
		return parsedCell{literal: NumVal(f)}
	}
	return parsedCell{literal: StrVal(input)}
}

// Recalc clears memoized values and evaluates all cells in the sheet in row order.
func (s *Sheet) Recalc() {
	clear(s.cache)
	clear(s.state)
	clear(s.lookups)
	clear(s.aggs)
	s.steps = 0
	s.dirty = false
	keys := make([]CellKey, 0, len(s.raw))
	for k := range s.raw {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b CellKey) int {
		if a.Row != b.Row {
			return a.Row - b.Row
		}
		return a.Col - b.Col
	})
	for _, k := range keys {
		if s.overLimit() {
			return
		}
		if s.state[k] != stateDone {
			s.evalCell(k, 0)
		}
	}
}

// Eval evaluates and returns the value of 0-based (col, row).
func (s *Sheet) Eval(col, row int) Val {
	if s.dirty {
		clear(s.cache)
		clear(s.state)
		clear(s.lookups)
		clear(s.aggs)
		s.steps = 0
		s.dirty = false
	}
	return s.evalCell(CellKey{Col: col, Row: row}, 0)
}

// EvalA1 evaluates an A1 coordinate like "D10".
func (s *Sheet) EvalA1(a1 string) Val {
	ref, ok := ParseA1(a1)
	if !ok {
		return ErrVal(ErrRef)
	}
	return s.Eval(ref.Col, ref.Row)
}

// EvalFormula evaluates a standalone formula string against the current sheet without storing it.
func (s *Sheet) EvalFormula(formula string) Val {
	if s.dirty {
		clear(s.cache)
		clear(s.state)
		clear(s.lookups)
		clear(s.aggs)
		s.steps = 0
		s.dirty = false
	}
	if s.overLimit() {
		return ErrVal(ErrLimit)
	}
	src := strings.TrimPrefix(formula, "=")
	expr, errCode := parseFormula(src)
	if errCode != "" {
		return ErrVal(errCode)
	}
	return s.evalRoot(expr, 0)
}

func (s *Sheet) evalCell(k CellKey, depth int) Val {
	if !s.step(1) {
		return ErrVal(ErrLimit)
	}
	if st := s.state[k]; st == stateDone {
		return s.cache[k]
	} else if st == stateVisiting {
		return ErrVal(ErrCycle)
	}
	pc, ok := s.parsed[k]
	if !ok {
		return Val{Kind: ValEmpty}
	}
	if !pc.isFormula {
		s.state[k] = stateDone
		s.cache[k] = pc.literal
		return pc.literal
	}
	if depth > s.Limits.MaxDepth {
		return ErrVal(ErrLimit)
	}
	if pc.parseErr != "" {
		v := ErrVal(pc.parseErr)
		s.state[k] = stateDone
		s.cache[k] = v
		return v
	}
	s.state[k] = stateVisiting
	v := s.evalRoot(pc.expr, depth+1)
	s.state[k] = stateDone
	s.cache[k] = v
	return v
}

// clipToUsed intersects [c1..c2] × [r1..r2] with the sheet's populated bounding
// box [0..s.maxCol] × [0..s.maxRow]. Returns ok=false when no populated cell can fall inside.
func (s *Sheet) clipToUsed(c1, r1, c2, r2 int) (int, int, int, int, bool) {
	if len(s.raw) == 0 || c1 > s.maxCol || r1 > s.maxRow {
		return 0, 0, -1, -1, false
	}
	if c2 > s.maxCol {
		c2 = s.maxCol
	}
	if r2 > s.maxRow {
		r2 = s.maxRow
	}
	if c1 > c2 || r1 > r2 {
		return 0, 0, -1, -1, false
	}
	return c1, r1, c2, r2, true
}

func (s *Sheet) getLookupIndex(col, r1, r2, depth int, skipTrailingEmpty bool) (map[lookupNormKey]int, string) {
	if r1 > r2 {
		r1, r2 = r2, r1
	}
	if r2-r1+1 > s.Limits.MaxRangeCells || s.overLimit() {
		return nil, ErrLimit
	}
	if skipTrailingEmpty {
		if len(s.raw) == 0 || col > s.maxCol || r1 > s.maxRow {
			return map[lookupNormKey]int{}, ""
		}
		if r2 > s.maxRow {
			r2 = s.maxRow
		}
	}
	lk := lookupIndexKey{col: col, r1: r1, r2: r2, skipEmpty: skipTrailingEmpty}
	if idx, ok := s.lookups[lk]; ok {
		return idx, ""
	}
	idx := make(map[lookupNormKey]int, r2-r1+1)
	for r := r1; r <= r2; r++ {
		k := CellKey{Col: col, Row: r}
		if skipTrailingEmpty {
			if _, ok := s.raw[k]; !ok {
				continue
			}
		}
		v := s.evalCell(k, depth+1)
		if v.Kind == ValErr {
			if v.Str == ErrLimit {
				return nil, ErrLimit
			}
			continue
		}
		nk := normLookupKey(v)
		if _, exists := idx[nk]; !exists {
			idx[nk] = r
		}
	}
	s.lookups[lk] = idx
	return idx, ""
}

// ---------- Lexer & Recursive-Descent Parser ----------

type tokKind uint8

const (
	tokEOF tokKind = iota
	tokNum
	tokStr
	tokIdent
	tokErr
	tokLParen
	tokRParen
	tokComma
	tokColon
	tokDotColon
	tokColonDot
	tokDotColonDot
	tokPlus
	tokMinus
	tokStar
	tokSlash
	tokCaret
	tokAmp
	tokPct
	tokEq
	tokNEq
	tokLT
	tokLE
	tokGT
	tokGE
)

type token struct {
	kind tokKind
	text string
}

func tokenize(src string) ([]token, string) {
	var toks []token
	i := 0
	for i < len(src) {
		c := src[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			i++
			continue
		}
		switch c {
		case '(':
			toks = append(toks, token{kind: tokLParen, text: "("})
			i++
		case ')':
			toks = append(toks, token{kind: tokRParen, text: ")"})
			i++
		case ',':
			toks = append(toks, token{kind: tokComma, text: ","})
			i++
		case ':':
			if i+1 < len(src) && src[i+1] == '.' {
				toks = append(toks, token{kind: tokColonDot, text: ":."})
				i += 2
			} else {
				toks = append(toks, token{kind: tokColon, text: ":"})
				i++
			}
		case '+':
			toks = append(toks, token{kind: tokPlus, text: "+"})
			i++
		case '-':
			toks = append(toks, token{kind: tokMinus, text: "-"})
			i++
		case '*':
			toks = append(toks, token{kind: tokStar, text: "*"})
			i++
		case '/':
			toks = append(toks, token{kind: tokSlash, text: "/"})
			i++
		case '^':
			toks = append(toks, token{kind: tokCaret, text: "^"})
			i++
		case '&':
			toks = append(toks, token{kind: tokAmp, text: "&"})
			i++
		case '%':
			toks = append(toks, token{kind: tokPct, text: "%"})
			i++
		case '=':
			toks = append(toks, token{kind: tokEq, text: "="})
			i++
		case '<':
			if i+1 < len(src) && src[i+1] == '=' {
				toks = append(toks, token{kind: tokLE, text: "<="})
				i += 2
			} else if i+1 < len(src) && src[i+1] == '>' {
				toks = append(toks, token{kind: tokNEq, text: "<>"})
				i += 2
			} else {
				toks = append(toks, token{kind: tokLT, text: "<"})
				i++
			}
		case '>':
			if i+1 < len(src) && src[i+1] == '=' {
				toks = append(toks, token{kind: tokGE, text: ">="})
				i += 2
			} else {
				toks = append(toks, token{kind: tokGT, text: ">"})
				i++
			}
		case '"':
			i++
			var sb strings.Builder
			closed := false
			for i < len(src) {
				if src[i] == '"' {
					if i+1 < len(src) && src[i+1] == '"' {
						sb.WriteByte('"')
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				sb.WriteByte(src[i])
				i++
			}
			if !closed {
				return nil, ErrValue
			}
			toks = append(toks, token{kind: tokStr, text: sb.String()})
		case '#':
			start := i
			i++
			for i < len(src) && (unicode.IsLetter(rune(src[i])) || unicode.IsDigit(rune(src[i])) || src[i] == '/' || src[i] == '!' || src[i] == '?') {
				ch := src[i]
				i++
				if ch == '!' || ch == '?' {
					break
				}
			}
			toks = append(toks, token{kind: tokErr, text: strings.ToUpper(src[start:i])})
		default:
			if c == '.' && i+1 < len(src) && src[i+1] == ':' {
				if i+2 < len(src) && src[i+2] == '.' {
					toks = append(toks, token{kind: tokDotColonDot, text: ".:."})
					i += 3
				} else {
					toks = append(toks, token{kind: tokDotColon, text: ".:"})
					i += 2
				}
			} else if (c >= '0' && c <= '9') || (c == '.' && i+1 < len(src) && src[i+1] >= '0' && src[i+1] <= '9') {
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
				toks = append(toks, token{kind: tokNum, text: src[start:i]})
			} else if c == '$' || c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') {
				start := i
				for i < len(src) {
					ch := src[i]
					if ch == '.' && i+1 < len(src) && src[i+1] == ':' {
						break
					}
					if ch == '$' || ch == '_' || ch == '.' ||
						(ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') ||
						(ch >= '0' && ch <= '9') {
						i++
					} else {
						break
					}
				}
				toks = append(toks, token{kind: tokIdent, text: src[start:i]})
			} else {
				return nil, ErrValue
			}
		}
	}
	toks = append(toks, token{kind: tokEOF})
	return toks, ""
}

// AST nodes
type exprNode interface{ isExpr() }

type litExpr struct{ val Val }
type refExpr struct{ ref CellRef }
type rangeExpr struct{ a, b CellRef }
type unaryExpr struct {
	op   tokKind
	expr exprNode
}
type binExpr struct {
	op          tokKind
	left, right exprNode
}
type callExpr struct {
	name string
	args []exprNode
}

func (litExpr) isExpr()   {}
func (refExpr) isExpr()   {}
func (rangeExpr) isExpr() {}
func (unaryExpr) isExpr() {}
func (binExpr) isExpr()   {}
func (callExpr) isExpr()  {}

type parser struct {
	toks []token
	pos  int
	err  string
}

func (p *parser) peek() token { return p.toks[p.pos] }
func (p *parser) next() token {
	t := p.toks[p.pos]
	if p.pos < len(p.toks)-1 {
		p.pos++
	}
	return t
}

func parseFormula(src string) (exprNode, string) {
	toks, errCode := tokenize(src)
	if errCode != "" {
		return nil, errCode
	}
	p := &parser{toks: toks}
	e := p.parseCompare()
	if p.err != "" {
		return nil, p.err
	}
	if p.peek().kind != tokEOF {
		return nil, ErrValue
	}
	return e, ""
}

func (p *parser) parseCompare() exprNode {
	left := p.parseConcat()
	for p.err == "" {
		k := p.peek().kind
		if k == tokEq || k == tokNEq || k == tokLT || k == tokLE || k == tokGT || k == tokGE {
			p.next()
			right := p.parseConcat()
			left = binExpr{op: k, left: left, right: right}
		} else {
			break
		}
	}
	return left
}

func (p *parser) parseConcat() exprNode {
	left := p.parseAddSub()
	for p.err == "" && p.peek().kind == tokAmp {
		p.next()
		left = binExpr{op: tokAmp, left: left, right: p.parseAddSub()}
	}
	return left
}

func (p *parser) parseAddSub() exprNode {
	left := p.parseMulDiv()
	for p.err == "" {
		k := p.peek().kind
		if k == tokPlus || k == tokMinus {
			p.next()
			left = binExpr{op: k, left: left, right: p.parseMulDiv()}
		} else {
			break
		}
	}
	return left
}

func (p *parser) parseMulDiv() exprNode {
	left := p.parsePower()
	for p.err == "" {
		k := p.peek().kind
		if k == tokStar || k == tokSlash {
			p.next()
			left = binExpr{op: k, left: left, right: p.parsePower()}
		} else {
			break
		}
	}
	return left
}

func (p *parser) parsePower() exprNode {
	left := p.parseUnary()
	if p.err == "" && p.peek().kind == tokCaret {
		p.next()
		// Right-associative: 2^3^2 == 2^(3^2)
		right := p.parsePower()
		left = binExpr{op: tokCaret, left: left, right: right}
	}
	return left
}

func (p *parser) parseUnary() exprNode {
	k := p.peek().kind
	if k == tokPlus || k == tokMinus {
		p.next()
		return unaryExpr{op: k, expr: p.parseUnary()}
	}
	return p.parsePostfix()
}

func (p *parser) parsePostfix() exprNode {
	e := p.parsePrimary()
	for p.err == "" && p.peek().kind == tokPct {
		p.next()
		e = unaryExpr{op: tokPct, expr: e}
	}
	return e
}

func (p *parser) parsePrimary() exprNode {
	t := p.next()
	switch t.kind {
	case tokNum:
		f, err := strconv.ParseFloat(t.text, 64)
		if err != nil {
			p.err = ErrValue
			return nil
		}
		return litExpr{val: NumVal(f)}
	case tokStr:
		return litExpr{val: StrVal(t.text)}
	case tokErr:
		return litExpr{val: ErrVal(t.text)}
	case tokLParen:
		e := p.parseCompare()
		if p.peek().kind != tokRParen {
			p.err = ErrValue
			return nil
		}
		p.next()
		return e
	case tokIdent:
		up := strings.ToUpper(t.text)
		if p.peek().kind == tokLParen {
			p.next()
			var args []exprNode
			if p.peek().kind != tokRParen {
				for {
					args = append(args, p.parseCompare())
					if p.peek().kind == tokComma {
						p.next()
						continue
					}
					break
				}
			}
			if p.peek().kind != tokRParen {
				p.err = ErrValue
				return nil
			}
			p.next()
			return callExpr{name: up, args: args}
		}
		if up == "TRUE" {
			return litExpr{val: BoolVal(true)}
		}
		if up == "FALSE" {
			return litExpr{val: BoolVal(false)}
		}
		if ref, ok := ParseA1(t.text); ok {
			switch k := p.peek().kind; k {
			case tokColon, tokDotColon, tokColonDot, tokDotColonDot:
				p.next()
				t2 := p.next()
				if t2.kind != tokIdent {
					p.err = ErrRef
					return nil
				}
				ref2, ok2 := ParseA1(t2.text)
				if !ok2 {
					p.err = ErrRef
					return nil
				}
				rng := rangeExpr{a: ref, b: ref2}
				if k == tokColon {
					return rng
				}
				mode := 3.0
				if k == tokDotColon {
					mode = 1.0
				} else if k == tokColonDot {
					mode = 2.0
				}
				return callExpr{
					name: "TRIMRANGE",
					args: []exprNode{rng, litExpr{val: NumVal(mode)}, litExpr{val: NumVal(mode)}},
				}
			}
			return refExpr{ref: ref}
		}
		p.err = ErrName
		return nil
	default:
		p.err = ErrValue
		return nil
	}
}

// ---------- Evaluator ----------

func (s *Sheet) evalRoot(node exprNode, depth int) Val {
	if b, ok := node.(binExpr); ok && (b.op == tokPlus || b.op == tokMinus) {
		if !s.step(1) {
			return ErrVal(ErrLimit)
		}
		return s.evalBin(b, depth, true)
	}
	return s.evalExpr(node, depth)
}

func (s *Sheet) evalExpr(node exprNode, depth int) Val {
	if !s.step(1) {
		return ErrVal(ErrLimit)
	}
	switch n := node.(type) {
	case litExpr:
		return n.val
	case refExpr:
		return s.evalCell(CellKey{Col: n.ref.Col, Row: n.ref.Row}, depth)
	case rangeExpr:
		// A bare range in scalar context returns #VALUE!.
		return ErrVal(ErrValue)
	case unaryExpr:
		v := s.evalExpr(n.expr, depth)
		if v.IsErr() {
			return v
		}
		f, ec := v.AsNum()
		if ec != "" {
			return ErrVal(ec)
		}
		switch n.op {
		case tokMinus:
			return NumVal(-f)
		case tokPct:
			return NumVal(f / 100)
		default:
			return NumVal(f)
		}
	case binExpr:
		return s.evalBin(n, depth, false)
	case callExpr:
		v := s.evalCall(n, depth)
		if v.Kind == ValStr && !s.text(len(v.Str)) { // LOWER, TRIM, LEFT and others copy a text
			return ErrVal(ErrLimit)
		}
		return v
	default:
		return ErrVal(ErrValue)
	}
}

func compareVals(a, b Val) int {
	// Excel ordering: numbers < strings < booleans; empty coerces to 0 / "" / false against other type.
	if a.Kind == ValEmpty && b.Kind == ValEmpty {
		return 0
	}
	if a.Kind == ValEmpty {
		switch b.Kind {
		case ValNum:
			return compareFloat(0, b.Num)
		case ValStr:
			return strings.Compare("", strings.ToLower(b.Str))
		case ValBool:
			if !b.Bool {
				return 0
			}
			return -1
		}
	}
	if b.Kind == ValEmpty {
		return -compareVals(b, a)
	}
	if a.Kind == b.Kind {
		switch a.Kind {
		case ValNum:
			return compareFloat(a.Num, b.Num)
		case ValStr:
			return strings.Compare(strings.ToLower(a.Str), strings.ToLower(b.Str))
		case ValBool:
			if a.Bool == b.Bool {
				return 0
			}
			if a.Bool {
				return 1
			}
			return -1
		}
	}
	rank := func(k ValKind) int {
		switch k {
		case ValNum:
			return 1
		case ValStr:
			return 2
		case ValBool:
			return 3
		}
		return 0
	}
	if rank(a.Kind) < rank(b.Kind) {
		return -1
	}
	return 1
}

func compareFloat(a, b float64) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func (s *Sheet) evalBin(n binExpr, depth int, snap bool) Val {
	lv := s.evalExpr(n.left, depth)
	if lv.IsErr() {
		return lv
	}
	rv := s.evalExpr(n.right, depth)
	if rv.IsErr() {
		return rv
	}
	switch n.op {
	case tokAmp:
		l, r := lv.String(), rv.String()
		if !s.text(len(l) + len(r)) {
			return ErrVal(ErrLimit)
		}
		return StrVal(l + r)
	case tokEq:
		return BoolVal(compareVals(lv, rv) == 0)
	case tokNEq:
		return BoolVal(compareVals(lv, rv) != 0)
	case tokLT:
		return BoolVal(compareVals(lv, rv) < 0)
	case tokLE:
		return BoolVal(compareVals(lv, rv) <= 0)
	case tokGT:
		return BoolVal(compareVals(lv, rv) > 0)
	case tokGE:
		return BoolVal(compareVals(lv, rv) >= 0)
	}
	lf, lc := lv.AsNum()
	if lc != "" {
		return ErrVal(lc)
	}
	rf, rc := rv.AsNum()
	if rc != "" {
		return ErrVal(rc)
	}
	switch n.op {
	case tokPlus:
		if snap {
			return NumVal(snapAdd(lf, rf))
		}
		return NumVal(lf + rf)
	case tokMinus:
		if snap {
			return NumVal(snapAdd(lf, -rf))
		}
		return NumVal(lf - rf)
	case tokStar:
		return NumVal(lf * rf)
	case tokSlash:
		if rf == 0 {
			return ErrVal(ErrDiv0)
		}
		return NumVal(lf / rf)
	case tokCaret:
		return NumVal(math.Pow(lf, rf))
	}
	return ErrVal(ErrValue)
}
