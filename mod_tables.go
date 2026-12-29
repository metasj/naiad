//go:build !no_tables

package main

import (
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
)

func init() {
	register(Module{
		Name: "tables",
		Markdown: func(_ *Server, _ map[string]bool) []goldmark.Option {
			return []goldmark.Option{
				// Run after sheetTableTransformer (150) so formula evaluation sees the full grid before span cells are removed.
				goldmark.WithParserOptions(parser.WithASTTransformers(util.Prioritized(tableSpansTransformer{}, 200))),
				goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(tableFooterRenderer{}, 199))),
			}
		},
	})
}

var (
	tableFooterKind    = ast.NewNodeKind("TableFooter")
	tableFooterRowKind = ast.NewNodeKind("TableFooterRow")
	tableDivCellRe     = regexp.MustCompile(`^:?-+:?$`)
)

type tableFooterNode struct{ ast.BaseBlock }

func (*tableFooterNode) Kind() ast.NodeKind { return tableFooterKind }
func (*tableFooterNode) Dump([]byte, int)   {}

type tableFooterRowNode struct{ ast.BaseBlock }

func (*tableFooterRowNode) Kind() ast.NodeKind { return tableFooterRowKind }
func (*tableFooterRowNode) Dump([]byte, int)   {}

type tableFooterRenderer struct{}

func (tableFooterRenderer) RegisterFuncs(r renderer.NodeRendererFuncRegisterer) {
	r.Register(tableFooterKind, renderTableFooter)
	r.Register(tableFooterRowKind, renderTableFooterRow)
}

func renderTableFooter(w util.BufWriter, _ []byte, _ ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		_, _ = w.WriteString("</tbody>\n<tfoot>\n")
	} else {
		_, _ = w.WriteString("</tfoot>\n")
	}
	return ast.WalkContinue, nil
}

func renderTableFooterRow(w util.BufWriter, _ []byte, _ ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		_, _ = w.WriteString("<tr>\n")
	} else {
		_, _ = w.WriteString("</tr>\n")
	}
	return ast.WalkContinue, nil
}

type tableSpansTransformer struct{}

func rawTableCellText(cell *extast.TableCell, src []byte) string {
	var b strings.Builder
	lines := cell.Lines()
	for i := range lines.Len() {
		seg := lines.At(i)
		b.Write(seg.Value(src))
	}
	return strings.TrimSpace(b.String())
}

func isTableDividerRow(row *extast.TableRow, src []byte) bool {
	hasDash := false
	cells := 0
	for c := row.FirstChild(); c != nil; c = c.NextSibling() {
		cell, ok := c.(*extast.TableCell)
		if !ok {
			continue
		}
		cells++
		raw := rawTableCellText(cell, src)
		if raw == "" {
			continue
		}
		if !tableDivCellRe.MatchString(raw) {
			return false
		}
		if strings.Contains(raw, "---") {
			hasDash = true
		}
	}
	return cells > 0 && hasDash
}

// Transform converts a second divider row (| --- | ... |) into a <tfoot> block
// and joins Markdown table cells containing "^" (rowspan) or "<" (colspan), per FORMAT.md.
func (tableSpansTransformer) Transform(doc *ast.Document, reader text.Reader, _ parser.Context) {
	src := reader.Source()
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		tbl, ok := n.(*extast.Table)
		if !ok {
			return ast.WalkContinue, nil
		}
		splitPlainTableFooter(tbl, src)
		applyTableSpans(tbl, src)
		return ast.WalkSkipChildren, nil
	})
}

func splitPlainTableFooter(tbl *extast.Table, src []byte) {
	var divider *extast.TableRow
	for row := tbl.FirstChild(); row != nil; row = row.NextSibling() {
		if r, ok := row.(*extast.TableRow); ok && isTableDividerRow(r, src) {
			divider = r
			break
		}
	}
	if divider == nil {
		return
	}
	var footRows []*extast.TableRow
	for cur := divider.NextSibling(); cur != nil; {
		next := cur.NextSibling()
		if r, ok := cur.(*extast.TableRow); ok {
			footRows = append(footRows, r)
		}
		cur = next
	}
	tbl.RemoveChild(tbl, divider)
	if len(footRows) == 0 {
		return
	}
	foot := &tableFooterNode{}
	for _, r := range footRows {
		tbl.RemoveChild(tbl, r)
		fr := &tableFooterRowNode{}
		for c := r.FirstChild(); c != nil; {
			next := c.NextSibling()
			r.RemoveChild(r, c)
			fr.AppendChild(fr, c)
			c = next
		}
		foot.AppendChild(foot, fr)
	}
	tbl.AppendChild(tbl, foot)
}

func applyTableSpans(tbl *extast.Table, src []byte) {
	var header *extast.TableHeader
	var body []ast.Node
	var foot []ast.Node
	for row := tbl.FirstChild(); row != nil; row = row.NextSibling() {
		switch r := row.(type) {
		case *extast.TableHeader:
			header = r
		case *extast.TableRow:
			body = append(body, r)
		default:
			// Footer container (tableFooterNode or sheetFooterNode).
			if r.Kind() == tableFooterKind || r.Kind().String() == "SheetFooter" {
				for fr := r.FirstChild(); fr != nil; fr = fr.NextSibling() {
					foot = append(foot, fr)
				}
			}
		}
	}

	// Header row supports leftward "<" colspan joins.
	if header != nil {
		var anchor *extast.TableCell
		span := 1
		var remove []*extast.TableCell
		for c := header.FirstChild(); c != nil; c = c.NextSibling() {
			cell, ok := c.(*extast.TableCell)
			if !ok {
				continue
			}
			if rawTableCellText(cell, src) == "<" && anchor != nil {
				span++
				anchor.SetAttributeString("colspan", strconv.Itoa(span))
				remove = append(remove, cell)
			} else {
				anchor = cell
				span = 1
			}
		}
		for _, cell := range remove {
			header.RemoveChild(header, cell)
		}
	}

	applySectionSpans(body, src)
	applySectionSpans(foot, src)
}

func applySectionSpans(rows []ast.Node, src []byte) {
	if len(rows) == 0 {
		return
	}

	type spanInfo struct {
		cell             *extast.TableCell
		r0, c0           int
		rowspan, colspan int
	}

	grid := make([][]*extast.TableCell, len(rows))
	raws := make([][]string, len(rows))
	maxCols := 0
	for r, row := range rows {
		for c := row.FirstChild(); c != nil; c = c.NextSibling() {
			if cell, ok := c.(*extast.TableCell); ok {
				grid[r] = append(grid[r], cell)
				raws[r] = append(raws[r], rawTableCellText(cell, src))
			}
		}
		if len(grid[r]) > maxCols {
			maxCols = len(grid[r])
		}
	}

	owners := make([][]*spanInfo, len(rows))
	for r := range rows {
		owners[r] = make([]*spanInfo, maxCols)
	}

	var all []*spanInfo
	var toRemove []struct {
		row  ast.Node
		cell *extast.TableCell
	}

	for r := range rows {
		for c := range len(grid[r]) {
			cell := grid[r][c]
			raw := raws[r][c]
			switch {
			case raw == "<" && c > 0 && owners[r][c-1] != nil:
				left := owners[r][c-1]
				if left.r0 == r {
					left.colspan++
					owners[r][c] = left
					toRemove = append(toRemove, struct {
						row  ast.Node
						cell *extast.TableCell
					}{rows[r], cell})
					continue
				}
				if r > 0 && owners[r-1][c] == left {
					owners[r][c] = left
					toRemove = append(toRemove, struct {
						row  ast.Node
						cell *extast.TableCell
					}{rows[r], cell})
					continue
				}
			case raw == "^" && r > 0 && owners[r-1][c] != nil:
				up := owners[r-1][c]
				if up.c0 == c {
					rect := true
					for k := 1; k < up.colspan; k++ {
						if c+k >= len(raws[r]) || (raws[r][c+k] != "^" && raws[r][c+k] != "<") {
							rect = false
							break
						}
					}
					if rect {
						up.rowspan++
						owners[r][c] = up
						toRemove = append(toRemove, struct {
							row  ast.Node
							cell *extast.TableCell
						}{rows[r], cell})
						continue
					}
				} else if c > 0 && owners[r][c-1] == up {
					owners[r][c] = up
					toRemove = append(toRemove, struct {
						row  ast.Node
						cell *extast.TableCell
					}{rows[r], cell})
					continue
				}
			}
			info := &spanInfo{cell: cell, r0: r, c0: c, rowspan: 1, colspan: 1}
			owners[r][c] = info
			all = append(all, info)
		}
	}

	for _, rm := range toRemove {
		rm.row.RemoveChild(rm.row, rm.cell)
	}
	for _, info := range all {
		if info.rowspan > 1 {
			info.cell.SetAttributeString("rowspan", strconv.Itoa(info.rowspan))
		}
		if info.colspan > 1 {
			info.cell.SetAttributeString("colspan", strconv.Itoa(info.colspan))
		}
	}
}
