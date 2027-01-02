//go:build !no_sheets

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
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
		Name:  "sheets",
		Heavy: sheetWork,
		Sends: map[string]Sent{"/s/sheets/eval": Quiet},
		Index: indexDataTableLinks,
		Markdown: func(s *Server, _ map[string]bool) []goldmark.Option {
			return []goldmark.Option{
				// Data embeds (140) and formula/data tables (150) run before tableSpansTransformer (200).
				goldmark.WithParserOptions(parser.WithASTTransformers(
					util.Prioritized(dataEmbedTransformer{s: s}, 140),
					util.Prioritized(sheetTableTransformer{s: s}, 150),
				)),
				goldmark.WithRendererOptions(renderer.WithNodeRenderers(
					util.Prioritized(sheetBoxRenderer{}, 198),
				)),
			}
		},
		Routes: func(_ *Server, m *http.ServeMux) {
			m.HandleFunc("/s/sheets/eval", handleSheetEval)
		},
	})
}

// sheetWork finds formulas and described tables. Working them out is left to the second process.
func sheetWork(text string) bool {
	if strings.Contains(text, "![[d:") {
		return true
	}
	if head, _ := split(text); strings.Contains(head, "columns:") {
		return true
	}
	if !strings.Contains(text, "`=") {
		return false
	}
	for line := range strings.Lines(text) {
		if strings.Contains(line, "`=") && strings.Contains(line, "|") {
			return true
		}
	}
	return false
}

const (
	pageSheetBudget = 200_000 // cell reads + expression steps across one whole page
	pageSparkCap    = 64 << 10
	evalMaxRows     = 2000
	evalMaxCols     = 50
	evalMaxCells    = 50_000
)

var (
	sheetBudgetKey = parser.NewContextKey()
	sparkBudgetKey = parser.NewContextKey()
)

func pageBudget(pc parser.Context) *sheetcalc.Budget {
	if pc != nil {
		if b, ok := pc.Get(sheetBudgetKey).(*sheetcalc.Budget); ok && b != nil {
			return b
		}
	}
	b := &sheetcalc.Budget{Limit: pageSheetBudget}
	if pc != nil {
		pc.Set(sheetBudgetKey, b)
	}
	return b
}

func pageSparkBudget(pc parser.Context) *int {
	if pc != nil {
		if rem, ok := pc.Get(sparkBudgetKey).(*int); ok && rem != nil {
			return rem
		}
	}
	rem := pageSparkCap
	if pc != nil {
		pc.Set(sparkBudgetKey, &rem)
	}
	return &rem
}

func renderSparkSVG(v sheetcalc.Val, rem *int) string {
	if v.Kind != sheetcalc.ValSpark || v.Spark == nil {
		return ""
	}
	if rem != nil && *rem <= 0 {
		return ""
	}
	svg := v.Spark.SVG()
	if svg == "" {
		return ""
	}
	if rem != nil {
		if len(svg) > *rem {
			return ""
		}
		*rem -= len(svg)
	}
	return svg
}

var (
	sheetBoxKind       = ast.NewNodeKind("SheetBox")
	sheetFooterKind    = ast.NewNodeKind("SheetFooter")
	sheetFooterRowKind = ast.NewNodeKind("SheetFooterRow")
	dataTableKind      = ast.NewNodeKind("DataTable")
	sparklineKind      = ast.NewNodeKind("Sparkline")
	sheetDivCellRe     = regexp.MustCompile(`^:?-+:?$`)
)

type sheetBoxNode struct {
	ast.BaseBlock
	rows     int
	cols     int
	formulas int
}

func (*sheetBoxNode) Kind() ast.NodeKind { return sheetBoxKind }
func (*sheetBoxNode) Dump([]byte, int)   {}

type sheetFooterNode struct{ ast.BaseBlock }

func (*sheetFooterNode) Kind() ast.NodeKind { return sheetFooterKind }
func (*sheetFooterNode) Dump([]byte, int)   {}

type sheetFooterRowNode struct{ ast.BaseBlock }

func (*sheetFooterRowNode) Kind() ast.NodeKind { return sheetFooterRowKind }
func (*sheetFooterRowNode) Dump([]byte, int)   {}

type dataTableNode struct {
	ast.BaseBlock
	html string
}

func (*dataTableNode) Kind() ast.NodeKind { return dataTableKind }
func (*dataTableNode) Dump([]byte, int)   {}

type sparklineNode struct {
	ast.BaseInline
	svg string
}

func (*sparklineNode) Kind() ast.NodeKind { return sparklineKind }
func (*sparklineNode) Dump([]byte, int)   {}

type sheetBoxRenderer struct{}

func (sheetBoxRenderer) RegisterFuncs(r renderer.NodeRendererFuncRegisterer) {
	r.Register(sheetBoxKind, renderSheetBox)
	r.Register(sheetFooterKind, renderSheetFooter)
	r.Register(sheetFooterRowKind, renderSheetFooterRow)
	r.Register(dataTableKind, renderDataTableNode)
	r.Register(sparklineKind, renderSparklineNode)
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

func renderSheetFooter(w util.BufWriter, _ []byte, _ ast.Node, enter bool) (ast.WalkStatus, error) {
	if enter {
		_, _ = w.WriteString("</tbody>\n<tfoot>\n")
	} else {
		_, _ = w.WriteString("</tfoot>\n")
	}
	return ast.WalkContinue, nil
}

func renderSheetFooterRow(w util.BufWriter, _ []byte, _ ast.Node, enter bool) (ast.WalkStatus, error) {
	if enter {
		_, _ = w.WriteString("<tr>\n")
	} else {
		_, _ = w.WriteString("</tr>\n")
	}
	return ast.WalkContinue, nil
}

func renderDataTableNode(w util.BufWriter, _ []byte, node ast.Node, enter bool) (ast.WalkStatus, error) {
	if enter {
		_, _ = w.WriteString(node.(*dataTableNode).html)
	}
	return ast.WalkSkipChildren, nil
}

func renderSparklineNode(w util.BufWriter, _ []byte, node ast.Node, enter bool) (ast.WalkStatus, error) {
	if enter {
		_, _ = w.WriteString(node.(*sparklineNode).svg)
	}
	return ast.WalkSkipChildren, nil
}

type sheetTableTransformer struct{ s *Server }

// Transform evaluates Level 2 typed data pages (frontmatter columns:) and Level 1
// inline Markdown tables containing `=...` formula cells.
func (t sheetTableTransformer) Transform(doc *ast.Document, reader text.Reader, pc parser.Context) {
	src := reader.Source()
	head, _ := pc.Get(headKey).(string)
	schema := parseTableSchema(head)
	budget := pageBudget(pc)
	sparkRem := pageSparkBudget(pc)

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
	for i, tbl := range tables {
		if i == 0 && schema != nil && schema.Kind != "sheet" {
			if html := t.s.renderSchemaTable(schema, tbl, src, embedOpts{}, "", budget, sparkRem); html != "" {
				if parent := tbl.Parent(); parent != nil {
					parent.ReplaceChild(parent, tbl, &dataTableNode{html: html})
				}
				continue
			}
		}
		evalMarkdownTable(tbl, src, budget, sparkRem)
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

// formulaCodeSpan extracts a Level 1 formula from a cell whose sole child is a
// code span starting with '=' (e.g. `=Price*Quarters`). A leading space like
// ` =literal` stays a literal code span.
func formulaCodeSpan(cell *extast.TableCell, src []byte) (string, bool) {
	if cell.ChildCount() != 1 {
		return "", false
	}
	cs, ok := cell.FirstChild().(*ast.CodeSpan)
	if !ok {
		return "", false
	}
	var b strings.Builder
	for c := cs.FirstChild(); c != nil; c = c.NextSibling() {
		if t, ok := c.(*ast.Text); ok {
			b.Write(t.Segment.Value(src))
		}
	}
	s := strings.TrimRight(b.String(), " \t")
	if !strings.HasPrefix(s, "=") {
		return "", false
	}
	return s, true
}

func isSheetDividerRow(row *extast.TableRow, src []byte) bool {
	hasDash := false
	cells := 0
	for c := row.FirstChild(); c != nil; c = c.NextSibling() {
		cell, ok := c.(*extast.TableCell)
		if !ok {
			continue
		}
		cells++
		raw := sheetRawCell(cell, src)
		if raw == "" {
			continue
		}
		if !sheetDivCellRe.MatchString(raw) {
			return false
		}
		if strings.Contains(raw, "---") {
			hasDash = true
		}
	}
	return cells > 0 && hasDash
}

func sheetPlainCell(cell ast.Node, src []byte) string {
	var b strings.Builder
	_ = ast.Walk(cell, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch x := n.(type) {
		case *extast.FootnoteLink:
			return ast.WalkSkipChildren, nil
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

func evalMarkdownTable(tbl *extast.Table, src []byte, budget *sheetcalc.Budget, sparkRem *int) {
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
	var headerCells []*extast.TableCell
	for c := header.FirstChild(); c != nil; c = c.NextSibling() {
		if cell, ok := c.(*extast.TableCell); ok {
			h := sheetPlainCell(cell, src)
			headers = append(headers, h)
			headerCells = append(headerCells, cell)
		}
	}

	// Split at an optional second divider row (| --- | ... |) separating tbody and tfoot.
	dividerIdx := -1
	for i, r := range body {
		if isSheetDividerRow(r, src) {
			dividerIdx = i
			break
		}
	}
	var dataAST, footAST []*extast.TableRow
	if dividerIdx >= 0 {
		dataAST = body[:dividerIdx]
		footAST = body[dividerIdx+1:]
	} else {
		dataAST = body
	}
	allRowsAST := make([]*extast.TableRow, 0, len(dataAST)+len(footAST))
	allRowsAST = append(allRowsAST, dataAST...)
	allRowsAST = append(allRowsAST, footAST...)
	if len(allRowsAST) == 0 {
		return
	}

	rows := make([][]string, 0, len(allRowsAST)+1)
	rows = append(rows, headers)
	cellGrid := make([][]*extast.TableCell, len(allRowsAST))
	isFormulaGrid := make([][]bool, len(allRowsAST))
	hasFormula := false

	for r, row := range allRowsAST {
		var rawRow []string
		var fRow []bool
		for c := row.FirstChild(); c != nil; c = c.NextSibling() {
			cell, ok := c.(*extast.TableCell)
			if !ok {
				continue
			}
			if formula, ok := formulaCodeSpan(cell, src); ok {
				hasFormula = true
				rawRow = append(rawRow, formula)
				fRow = append(fRow, true)
			} else {
				rawRow = append(rawRow, sheetRawCell(cell, src))
				fRow = append(fRow, false)
			}
			cellGrid[r] = append(cellGrid[r], cell)
		}
		rows = append(rows, rawRow)
		isFormulaGrid[r] = fRow
	}
	if !hasFormula {
		return
	}
	for i, cell := range headerCells {
		cell.SetAttributeString("data-col", headers[i])
	}

	footerStart := 1 + len(dataAST)
	_, vals, cols, fcount := sheetcalc.EvalTableFooterWith(rows, footerStart, nil, budget)

	for r, cells := range cellGrid {
		rowIdx := r + 1
		for c, cell := range cells {
			raw := rows[rowIdx][c]
			isFormula := isFormulaGrid[r][c]
			v := vals[rowIdx][c]
			a1 := sheetcalc.FormatA1(sheetcalc.CellRef{Col: c, Row: rowIdx})

			var disp string
			hasSparkSVG := false
			if isFormula {
				disp = formatSheetVal(v)
				cell.RemoveChildren(cell)
				if svg := renderSparkSVG(v, sparkRem); svg != "" {
					cell.AppendChild(cell, &sparklineNode{svg: svg})
					hasSparkSVG = true
				} else {
					cell.AppendChild(cell, ast.NewString([]byte(disp)))
				}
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
			if hasSparkSVG {
				cls = append(cls, "sheet-spark-cell")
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

	// Convert divider + footer rows into a real <tfoot> node.
	if dividerIdx >= 0 {
		tbl.RemoveChild(tbl, body[dividerIdx])
		if len(footAST) > 0 {
			foot := &sheetFooterNode{}
			for _, r := range footAST {
				tbl.RemoveChild(tbl, r)
				fr := &sheetFooterRowNode{}
				for c := r.FirstChild(); c != nil; {
					next := c.NextSibling()
					r.RemoveChild(r, c)
					fr.AppendChild(fr, c)
					c = next
				}
				foot.AppendChild(foot, fr)
			}
			tbl.AppendChild(tbl, foot)
			tbl.SetAttributeString("data-footer-start", strconv.Itoa(footerStart))
		}
	}

	tbl.SetAttributeString("class", "sheet-table")
	if parent := tbl.Parent(); parent != nil {
		box := &sheetBoxNode{rows: len(dataAST), cols: cols, formulas: fcount}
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
	case sheetcalc.ValSpark:
		return v.String()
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
		// Preserve full formula precision (no forced 2-decimal rounding) while trimming
		// binary float representation noise such as 0.1+0.2 = 0.30000000000000004.
		s = strconv.FormatFloat(abs, 'g', 10, 64)
	}
	if strings.ContainsAny(s, "eE") {
		if neg {
			return "−" + s
		}
		return s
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

// POST /s/sheets/eval evaluates a JSON table {rows: [[headers...], ...], footerStart?: N}
// with column-named formulas via sheetcalc.EvalTableFooterWith for live what-if editing.
func handleSheetEval(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Rows        [][]string `json:"rows"`
		FooterStart int        `json:"footerStart"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if len(req.Rows) > evalMaxRows {
		http.Error(w, "too many rows (max 2000)", http.StatusRequestEntityTooLarge)
		return
	}
	maxCols := 0
	for _, row := range req.Rows {
		if len(row) > maxCols {
			maxCols = len(row)
		}
	}
	if maxCols > evalMaxCols {
		http.Error(w, "too many columns (max 50)", http.StatusRequestEntityTooLarge)
		return
	}
	if len(req.Rows)*maxCols > evalMaxCells {
		http.Error(w, "too many cells (max 50000)", http.StatusRequestEntityTooLarge)
		return
	}
	budget := &sheetcalc.Budget{Limit: pageSheetBudget}
	sparkRem := pageSparkCap
	_, vals, cols, _ := sheetcalc.EvalTableFooterWith(req.Rows, req.FooterStart, nil, budget)
	outVals := make([][]string, len(vals))
	outErrs := make([][]bool, len(vals))
	outNums := make([][]bool, len(vals))
	var outSVGs [][]string
	for r := range vals {
		outVals[r] = make([]string, cols)
		outErrs[r] = make([]bool, cols)
		outNums[r] = make([]bool, cols)
		for c := range cols {
			raw := ""
			if c < len(req.Rows[r]) {
				raw = req.Rows[r][c]
			}
			if strings.HasPrefix(raw, "=") {
				outVals[r][c] = formatSheetVal(vals[r][c])
				if svg := renderSparkSVG(vals[r][c], &sparkRem); svg != "" {
					if outSVGs == nil {
						outSVGs = make([][]string, len(vals))
					}
					if outSVGs[r] == nil {
						outSVGs[r] = make([]string, cols)
					}
					outSVGs[r][c] = svg
				}
			} else {
				outVals[r][c] = raw
			}
			outErrs[r][c] = vals[r][c].IsErr()
			outNums[r][c] = vals[r][c].Kind == sheetcalc.ValNum
		}
	}
	resp := map[string]any{
		"values": outVals,
		"errors": outErrs,
		"nums":   outNums,
	}
	if outSVGs != nil {
		resp["svgs"] = outSVGs
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}
