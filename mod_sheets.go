//go:build !no_sheets

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
	"go.abhg.dev/goldmark/wikilink"

	"naiad/sheetcalc"
)

func init() {
	register(Module{
		Name: "sheets",
		Markdown: func(_ *Server, _ map[string]bool) []goldmark.Option {
			return []goldmark.Option{
				// Run before tableSpansTransformer (200) so formula evaluation sees the full rectangular grid.
				goldmark.WithParserOptions(parser.WithASTTransformers(util.Prioritized(sheetTableTransformer{}, 150))),
				goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(sheetBoxRenderer{}, 198))),
			}
		},
		Routes: func(_ *Server, m *http.ServeMux) {
			m.HandleFunc("/sheets/eval", handleSheetEval)
		},
	})
}

var sheetBoxKind = ast.NewNodeKind("SheetBox")

type sheetBoxNode struct {
	ast.BaseBlock
	rows     int
	cols     int
	formulas int
}

func (*sheetBoxNode) Kind() ast.NodeKind { return sheetBoxKind }
func (*sheetBoxNode) Dump([]byte, int)   {}

type sheetBoxRenderer struct{}

func (sheetBoxRenderer) RegisterFuncs(r renderer.NodeRendererFuncRegisterer) {
	r.Register(sheetBoxKind, renderSheetBox)
}

func renderSheetBox(w util.BufWriter, _ []byte, node ast.Node, enter bool) (ast.WalkStatus, error) {
	sn := node.(*sheetBoxNode)
	if enter {
		fmt.Fprintf(w, `<div class="sheet-box"><div class="sheet-bar"><span class="sheet-fx dim" aria-live="polite">%d rows × %d cols · %d formulas (click any cell to inspect; double-click for what-if edit)</span><span class="sheet-actions"><button type="button" class="sheet-btn" data-act="fx" title="Toggle formulas">fx</button><button type="button" class="sheet-btn" data-act="reset" hidden>Reset</button><button type="button" class="sheet-btn" data-act="csv" title="Download CSV">CSV</button></span></div>`,
			sn.rows, sn.cols, sn.formulas)
		return ast.WalkContinue, nil
	}
	_, _ = w.WriteString(`</div>`)
	return ast.WalkContinue, nil
}

type sheetTableTransformer struct{}

// Transform evaluates "=" formulas inside standard Markdown tables using column names
// per FORMAT.md, leaving plain Markdown tables without formulas untouched.
func (sheetTableTransformer) Transform(doc *ast.Document, reader text.Reader, _ parser.Context) {
	src := reader.Source()
	var tables []*extast.Table
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			if tbl, ok := n.(*extast.Table); ok {
				tables = append(tables, tbl)
				return ast.WalkSkipChildren, nil
			}
		}
		return ast.WalkContinue, nil
	})
	for _, tbl := range tables {
		evalMarkdownTable(tbl, src)
	}
}

func sheetRawCell(cell *extast.TableCell, src []byte) string {
	var b strings.Builder
	lines := cell.Lines()
	for i := range lines.Len() {
		seg := lines.At(i)
		b.Write(seg.Value(src))
	}
	return strings.ReplaceAll(strings.TrimSpace(b.String()), `\|`, `|`)
}

func sheetPlainCell(cell ast.Node, src []byte) string {
	var b strings.Builder
	_ = ast.Walk(cell, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch x := n.(type) {
		case *ast.Text:
			b.Write(x.Segment.Value(src))
		case *ast.String:
			b.Write(x.Value)
		case *wikilink.Node:
			if x.ChildCount() == 0 {
				b.Write(x.Target)
				return ast.WalkSkipChildren, nil
			}
		}
		return ast.WalkContinue, nil
	})
	return strings.TrimSpace(b.String())
}

func evalMarkdownTable(tbl *extast.Table, src []byte) {
	var header *extast.TableHeader
	var body []*extast.TableRow
	for row := tbl.FirstChild(); row != nil; row = row.NextSibling() {
		switch r := row.(type) {
		case *extast.TableHeader:
			header = r
		case *extast.TableRow:
			body = append(body, r)
		}
	}
	if header == nil || len(body) == 0 {
		return
	}

	var headers []string
	for c := header.FirstChild(); c != nil; c = c.NextSibling() {
		if cell, ok := c.(*extast.TableCell); ok {
			headers = append(headers, sheetPlainCell(cell, src))
		}
	}

	rows := make([][]string, 0, len(body)+1)
	rows = append(rows, headers)
	cellGrid := make([][]*extast.TableCell, len(body))
	hasFormula := false

	for r, row := range body {
		var rawRow []string
		for c := row.FirstChild(); c != nil; c = c.NextSibling() {
			cell, ok := c.(*extast.TableCell)
			if !ok {
				continue
			}
			raw := sheetRawCell(cell, src)
			if strings.HasPrefix(raw, "=") {
				hasFormula = true
			}
			rawRow = append(rawRow, raw)
			cellGrid[r] = append(cellGrid[r], cell)
		}
		rows = append(rows, rawRow)
	}
	if !hasFormula {
		return
	}

	vals, cols, fcount := sheetcalc.EvalTable(rows)
	for r, cells := range cellGrid {
		rowIdx := r + 1
		for c, cell := range cells {
			raw := rows[rowIdx][c]
			v := vals[rowIdx][c]
			a1 := sheetcalc.FormatA1(sheetcalc.CellRef{Col: c, Row: rowIdx})
			isFormula := strings.HasPrefix(raw, "=")

			var disp string
			if isFormula {
				disp = formatSheetVal(v)
				cell.RemoveChildren(cell)
				cell.AppendChild(cell, ast.NewString([]byte(disp)))
			} else {
				disp = sheetPlainCell(cell, src)
			}

			var cls []string
			if prev, ok := cell.AttributeString("class"); ok {
				if s, ok := prev.(string); ok && s != "" {
					cls = append(cls, s)
				}
			}
			switch {
			case isFormula && v.IsErr():
				cls = append(cls, "sheet-err")
			case isFormula:
				cls = append(cls, "sheet-formula")
			}
			if v.Kind == sheetcalc.ValNum {
				cls = append(cls, "tbl-num")
			}
			if len(cls) > 0 {
				cell.SetAttributeString("class", strings.Join(cls, " "))
			}
			cell.SetAttributeString("data-a1", a1)
			cell.SetAttributeString("data-r", strconv.Itoa(rowIdx))
			cell.SetAttributeString("data-c", strconv.Itoa(c))
			cell.SetAttributeString("data-raw", raw)
			cell.SetAttributeString("data-val", disp)
			if isFormula {
				cell.SetAttributeString("title", raw)
			}
		}
	}

	tbl.SetAttributeString("class", "sheet-table")
	if parent := tbl.Parent(); parent != nil {
		box := &sheetBoxNode{rows: len(body), cols: cols, formulas: fcount}
		parent.ReplaceChild(parent, tbl, box)
		box.AppendChild(box, tbl)
	}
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

// POST /sheets/eval evaluates a JSON table {rows: [[headers...], [row1...], ...]}
// with column-named formulas via sheetcalc.EvalTable for live what-if editing.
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
	vals, cols, _ := sheetcalc.EvalTable(req.Rows)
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
