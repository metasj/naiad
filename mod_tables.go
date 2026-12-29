//go:build !no_tables

package main

import (
	"strconv"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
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
			}
		},
	})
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

// Transform joins Markdown table cells containing "^" with the cell above (rowspan)
// and "<" with the cell on the left (colspan), per FORMAT.md.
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
		applyTableSpans(tbl, src)
		return ast.WalkSkipChildren, nil
	})
}

func applyTableSpans(tbl *extast.Table, src []byte) {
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

	if len(body) == 0 {
		return
	}

	type spanInfo struct {
		cell            *extast.TableCell
		r0, c0          int
		rowspan, colspan int
	}

	grid := make([][]*extast.TableCell, len(body))
	raws := make([][]string, len(body))
	maxCols := 0
	for r, row := range body {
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

	owners := make([][]*spanInfo, len(body))
	for r := range body {
		owners[r] = make([]*spanInfo, maxCols)
	}

	var all []*spanInfo
	var toRemove []struct {
		row  *extast.TableRow
		cell *extast.TableCell
	}

	for r := range body {
		for c := range len(grid[r]) {
			cell := grid[r][c]
			raw := raws[r][c]
			switch {
			case raw == "<" && c > 0 && owners[r][c-1] != nil:
				left := owners[r][c-1]
				if left.r0 == r {
					// Extending a single-row cell horizontally.
					left.colspan++
					owners[r][c] = left
					toRemove = append(toRemove, struct {
						row  *extast.TableRow
						cell *extast.TableCell
					}{body[r], cell})
					continue
				}
				// Completing a rectangular multi-row span if the cell above belongs to the same owner.
				if r > 0 && owners[r-1][c] == left {
					owners[r][c] = left
					toRemove = append(toRemove, struct {
						row  *extast.TableRow
						cell *extast.TableCell
					}{body[r], cell})
					continue
				}
			case raw == "^" && r > 0 && owners[r-1][c] != nil:
				up := owners[r-1][c]
				if up.c0 == c {
					// Verify all spanned columns of up in this row are also "^" or "<" so the block stays rectangular.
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
							row  *extast.TableRow
							cell *extast.TableCell
						}{body[r], cell})
						continue
					}
				} else if c > 0 && owners[r][c-1] == up {
					// Continuing a rectangular multi-column span downward.
					owners[r][c] = up
					toRemove = append(toRemove, struct {
						row  *extast.TableRow
						cell *extast.TableCell
					}{body[r], cell})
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
