//go:build !no_sheets

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"

	"naiad/sheetcalc"
)

func init() {
	prevPlainBoxes := plainBoxes
	plainBoxes = func(s string) string {
		if !strings.Contains(s, ":::sheet") {
			return prevPlainBoxes(s)
		}
		return keepSheetBoxes(s, prevPlainBoxes)
	}
	register(Module{
		Name: "sheets",
		Markdown: func(_ *Server, _ map[string]bool) []goldmark.Option {
			return []goldmark.Option{
				goldmark.WithParserOptions(parser.WithBlockParsers(util.Prioritized(sheetParser{}, 640))),
				goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(sheetRenderer{}, 198))),
			}
		},
		Routes: func(_ *Server, m *http.ServeMux) {
			m.HandleFunc("/sheets/eval", handleSheetEval)
		},
	})
}

// keepSheetBoxes passes non-sheet text through prev while preserving :::sheet blocks intact for Goldmark.
func keepSheetBoxes(s string, prev func(string) string) string {
	lines := strings.Split(s, "\n")
	var out []string
	var buf []string
	flush := func() {
		if len(buf) > 0 {
			out = append(out, prev(strings.Join(buf, "\n")))
			buf = buf[:0]
		}
	}
	inSheet := false
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if !inSheet && sheetOpen.MatchString(l) {
			flush()
			inSheet = true
			out = append(out, l)
			continue
		}
		if inSheet {
			out = append(out, l)
			if t == ":::" {
				inSheet = false
			}
			continue
		}
		buf = append(buf, l)
	}
	flush()
	return strings.Join(out, "\n")
}

var (
	sheetOpen = regexp.MustCompile(`^ {0,3}:::[ \t]*sheet(?:[ \t]+([^\r\n]+))?[ \t]*\r?\n?$`)
	sheetEnd  = regexp.MustCompile(`^ {0,3}:::[ \t]*\r?\n?$`)
	sheetKind = ast.NewNodeKind("Sheet")
)

type sheetNode struct {
	ast.BaseBlock
	title string
	raw   string
}

func (*sheetNode) Kind() ast.NodeKind { return sheetKind }
func (*sheetNode) Dump([]byte, int)   {}

type sheetParser struct{}

func (sheetParser) Trigger() []byte { return []byte{':'} }

func advanceLine(r text.Reader, line []byte) {
	n := len(line)
	if n > 0 && line[n-1] == '\n' {
		n--
	}
	r.Advance(n)
}

func (sheetParser) Open(_ ast.Node, r text.Reader, _ parser.Context) (ast.Node, parser.State) {
	line, _ := r.PeekLine()
	m := sheetOpen.FindSubmatch(line)
	if m == nil {
		return nil, parser.NoChildren
	}
	advanceLine(r, line)
	return &sheetNode{title: strings.TrimSpace(string(m[1]))}, parser.NoChildren
}

func (sheetParser) Continue(node ast.Node, r text.Reader, _ parser.Context) parser.State {
	line, _ := r.PeekLine()
	if sheetEnd.Match(line) {
		advanceLine(r, line)
		return parser.Close
	}
	sn := node.(*sheetNode)
	sn.raw += string(line)
	advanceLine(r, line)
	return parser.Continue | parser.NoChildren
}

func (sheetParser) Close(ast.Node, text.Reader, parser.Context) {}
func (sheetParser) CanInterruptParagraph() bool                 { return true }
func (sheetParser) CanAcceptIndentedLine() bool                 { return true }

type sheetRenderer struct{}

func (sheetRenderer) RegisterFuncs(r renderer.NodeRendererFuncRegisterer) {
	r.Register(sheetKind, renderSheet)
}

// parseSheetCSV parses RFC 4180 CSV (or TSV when tabs delimit the header) and
// also tolerates unquoted spreadsheet formulas containing commas and string
// literals (e.g. =IF(F2>=AVERAGE($F$2:$F$7),"Above","Below")).
func parseSheetCSV(raw string) [][]string {
	s := strings.ReplaceAll(strings.TrimSpace(raw), "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	if s == "" {
		return nil
	}
	firstLine, _, _ := strings.Cut(s, "\n")
	sep := byte(',')
	if strings.ContainsRune(firstLine, '\t') && !strings.ContainsRune(firstLine, ',') {
		sep = '\t'
	}
	var rows [][]string
	var row []string
	i, n := 0, len(s)
	for i < n {
		// Skip leading spaces before a field (unless separator is tab).
		for i < n && s[i] == ' ' {
			i++
		}
		var cell strings.Builder
		switch {
		case i < n && s[i] == '"':
			// RFC 4180 quoted field.
			i++
			for i < n {
				if s[i] == '"' {
					if i+1 < n && s[i+1] == '"' {
						cell.WriteByte('"')
						i += 2
						continue
					}
					i++
					break
				}
				cell.WriteByte(s[i])
				i++
			}
			for i < n && s[i] == ' ' {
				i++
			}
		case i < n && s[i] == '=':
			// Unquoted formula: keep commas inside (...) or "..." within this cell.
			depth := 0
			inStr := false
			for i < n && s[i] != '\n' {
				ch := s[i]
				if ch == '"' {
					inStr = !inStr
					cell.WriteByte(ch)
					i++
					continue
				}
				if !inStr {
					if ch == '(' {
						depth++
					} else if ch == ')' && depth > 0 {
						depth--
					} else if ch == sep && depth == 0 {
						break
					}
				}
				cell.WriteByte(ch)
				i++
			}
		default:
			for i < n && s[i] != sep && s[i] != '\n' {
				cell.WriteByte(s[i])
				i++
			}
		}
		field := strings.TrimSpace(cell.String())
		if i < n && s[i] == sep {
			row = append(row, field)
			i++
			if i == n {
				row = append(row, "")
			}
			continue
		}
		row = append(row, field)
		// Drop completely blank lines.
		if len(row) > 1 || row[0] != "" {
			rows = append(rows, row)
		}
		row = nil
		if i < n && s[i] == '\n' {
			i++
		}
	}
	if len(row) > 0 && (len(row) > 1 || row[0] != "") {
		rows = append(rows, row)
	}
	return rows
}

func formatSheetVal(v sheetcalc.Val) string {
	switch v.Kind {
	case sheetcalc.ValEmpty:
		return ""
	case sheetcalc.ValErr, sheetcalc.ValStr:
		return v.Str
	case sheetcalc.ValBool:
		if v.Bool {
			return "TRUE"
		}
		return "FALSE"
	case sheetcalc.ValNum:
		return formatNumber(v.Num)
	default:
		return ""
	}
}

func formatNumber(n float64) string {
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return sheetcalc.ErrNum
	}
	if n == 0 {
		return "0"
	}
	neg := n < 0
	abs := math.Abs(n)
	var s string
	if abs == math.Trunc(abs) && abs < 1e15 {
		s = strconv.FormatInt(int64(abs), 10)
	} else {
		s = strconv.FormatFloat(abs, 'f', 2, 64)
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	// Add thousands commas for integer part >= 1000.
	intPart, fracPart, hasFrac := strings.Cut(s, ".")
	if len(intPart) > 3 {
		var b strings.Builder
		rem := len(intPart) % 3
		if rem > 0 {
			b.WriteString(intPart[:rem])
		}
		for i := rem; i < len(intPart); i += 3 {
			if b.Len() > 0 {
				b.WriteByte(',')
			}
			b.WriteString(intPart[i : i+3])
		}
		intPart = b.String()
	}
	out := intPart
	if hasFrac {
		out += "." + fracPart
	}
	if neg {
		return "−" + out
	}
	return out
}

func evalSheetRows(rows [][]string) (vals [][]sheetcalc.Val, cols int, formulaCount int) {
	for _, r := range rows {
		if len(r) > cols {
			cols = len(r)
		}
	}
	sc := sheetcalc.NewSheet()
	for r, row := range rows {
		for c, cell := range row {
			if strings.HasPrefix(cell, "=") {
				formulaCount++
			}
			sc.Set(c, r, cell)
		}
	}
	sc.Recalc()
	vals = make([][]sheetcalc.Val, len(rows))
	for r := range rows {
		vals[r] = make([]sheetcalc.Val, cols)
		for c := range cols {
			vals[r][c] = sc.Eval(c, r)
		}
	}
	return vals, cols, formulaCount
}

func renderSheet(w util.BufWriter, _ []byte, node ast.Node, enter bool) (ast.WalkStatus, error) {
	if !enter {
		return ast.WalkContinue, nil
	}
	sn := node.(*sheetNode)
	rows := parseSheetCSV(sn.raw)
	if len(rows) == 0 {
		return ast.WalkSkipChildren, nil
	}
	vals, cols, formulaCount := evalSheetRows(rows)

	var b bytes.Buffer
	b.WriteString(`<div class="sheet-box">`)
	b.WriteString(`<div class="sheet-bar">`)
	if sn.title != "" {
		fmt.Fprintf(&b, `<strong class="sheet-title">%s</strong>`, template.HTMLEscapeString(sn.title))
	}
	fmt.Fprintf(&b, `<span class="sheet-fx dim" aria-live="polite">%d rows × %d cols · %d formulas (click any cell to inspect; double-click for what-if edit)</span>`,
		max(0, len(rows)-1), cols, formulaCount)
	b.WriteString(`<span class="sheet-actions">`)
	b.WriteString(`<button type="button" class="sheet-btn" data-act="fx" title="Toggle formulas">fx</button>`)
	b.WriteString(`<button type="button" class="sheet-btn" data-act="reset" hidden>Reset</button>`)
	b.WriteString(`<button type="button" class="sheet-btn" data-act="csv" title="Download CSV">CSV</button>`)
	b.WriteString(`</span></div>`)

	b.WriteString(`<table class="sheet-table"><thead><tr>`)
	for c := range cols {
		h := ""
		if c < len(rows[0]) {
			h = rows[0][c]
		}
		fmt.Fprintf(&b, `<th>%s</th>`, template.HTMLEscapeString(h))
	}
	b.WriteString(`</tr></thead><tbody>`)
	for r := 1; r < len(rows); r++ {
		b.WriteString(`<tr>`)
		for c := range cols {
			raw := ""
			if c < len(rows[r]) {
				raw = rows[r][c]
			}
			v := vals[r][c]
			disp := formatSheetVal(v)
			a1 := sheetcalc.FormatA1(sheetcalc.CellRef{Col: c, Row: r})
			cls := ""
			switch {
			case v.IsErr():
				cls = "sheet-err"
			case strings.HasPrefix(raw, "="):
				cls = "sheet-formula"
			}
			if v.Kind == sheetcalc.ValNum {
				if cls != "" {
					cls += " "
				}
				cls += "tbl-num"
			}
			b.WriteString(`<td`)
			if cls != "" {
				fmt.Fprintf(&b, ` class="%s"`, cls)
			}
			fmt.Fprintf(&b, ` data-a1="%s" data-r="%d" data-c="%d" data-raw="%s" data-val="%s"`,
				a1, r, c, template.HTMLEscapeString(raw), template.HTMLEscapeString(disp))
			if strings.HasPrefix(raw, "=") {
				fmt.Fprintf(&b, ` title="%s"`, template.HTMLEscapeString(raw))
			}
			fmt.Fprintf(&b, `>%s</td>`, template.HTMLEscapeString(disp))
		}
		b.WriteString(`</tr>`)
	}
	b.WriteString(`</tbody></table></div>`)
	_, _ = w.Write(b.Bytes())
	return ast.WalkSkipChildren, nil
}

// POST /sheets/eval evaluates a JSON grid {rows: [[...]]} with sheetcalc for live what-if editing.
func handleSheetEval(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Rows [][]string `json:"rows"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if len(req.Rows) > 2000 {
		http.Error(w, "too many rows (max 2000)", http.StatusRequestEntityTooLarge)
		return
	}
	vals, cols, _ := evalSheetRows(req.Rows)
	if cols > 50 {
		http.Error(w, "too many columns (max 50)", http.StatusRequestEntityTooLarge)
		return
	}
	outVals := make([][]string, len(vals))
	outErrs := make([][]bool, len(vals))
	outNums := make([][]bool, len(vals))
	for r := range vals {
		outVals[r] = make([]string, cols)
		outErrs[r] = make([]bool, cols)
		outNums[r] = make([]bool, cols)
		for c := range cols {
			outVals[r][c] = formatSheetVal(vals[r][c])
			outErrs[r][c] = vals[r][c].IsErr()
			outNums[r][c] = vals[r][c].Kind == sheetcalc.ValNum
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"values": outVals,
		"errors": outErrs,
		"nums":   outNums,
	})
}
