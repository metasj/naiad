//go:build !no_sheets

package main

import (
	"bytes"
	"database/sql"
	"fmt"
	"html/template"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
	"go.abhg.dev/goldmark/wikilink"

	"naiad/sheetcalc"
)

// Level 2 typed data tables (d:NAME at /d/NAME with columns: and optional totals: in frontmatter)
// and filtered/sorted embed views (![[d:NAME|columns=...|where=...|sort=...|rows=...]]).

type colDef struct {
	Name    string
	Type    string // text, number, year, date, page, item
	Unit    string
	Formula string // non-empty for calculated columns (starts with '=')
}

type tableSchema struct {
	Kind    string
	Columns []colDef
	Totals  map[string]string // normalized col name -> formula or static label
}

func parseTableSchema(head string) *tableSchema {
	if head == "" {
		return nil
	}
	sc := &tableSchema{Totals: map[string]string{}}
	section := ""
	for _, rawLine := range strings.Split(head, "\n") {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indented := len(rawLine) > 0 && (rawLine[0] == ' ' || rawLine[0] == '\t')
		if !indented {
			k, v, ok := strings.Cut(trimmed, ":")
			if !ok {
				section = ""
				continue
			}
			key := strings.ToLower(strings.TrimSpace(k))
			val := strings.TrimSpace(v)
			switch key {
			case "kind":
				sc.Kind = strings.ToLower(trimYAMLQuotes(val))
				section = ""
			case "columns":
				section = "columns"
			case "totals":
				section = "totals"
			default:
				section = ""
			}
			continue
		}
		if section != "columns" && section != "totals" {
			continue
		}
		k, v, ok := strings.Cut(trimmed, ":")
		if !ok {
			continue
		}
		name := trimYAMLQuotes(strings.TrimSpace(k))
		val := trimYAMLQuotes(strings.TrimSpace(v))
		if name == "" {
			continue
		}
		if section == "columns" {
			col := colDef{Name: name, Type: "text"}
			if strings.HasPrefix(val, "=") {
				col.Formula = val
			} else if val != "" {
				typ, unit, _ := strings.Cut(val, ",")
				if t := strings.ToLower(strings.TrimSpace(typ)); t != "" {
					col.Type = t
				}
				col.Unit = strings.TrimSpace(unit)
			}
			sc.Columns = append(sc.Columns, col)
		} else {
			sc.Totals[strings.ToLower(name)] = val
		}
	}
	if len(sc.Columns) == 0 {
		return nil
	}
	return sc
}

func trimYAMLQuotes(s string) string {
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1]
	}
	return s
}

type sortSpec struct {
	Col  string
	Desc bool
}

type embedOpts struct {
	Columns []string
	Where   string
	Sort    []sortSpec
	Rows    int
}

func parseEmbedOpts(raw string) embedOpts {
	var o embedOpts
	if strings.TrimSpace(raw) == "" {
		return o
	}
	for _, part := range strings.Split(raw, "|") {
		part = strings.TrimSpace(part)
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.TrimSpace(v)
		switch key {
		case "columns":
			for _, c := range strings.Split(val, ",") {
				if c = strings.TrimSpace(c); c != "" {
					o.Columns = append(o.Columns, c)
				}
			}
		case "where":
			o.Where = val
		case "sort":
			for _, s := range strings.Split(val, ",") {
				s = strings.TrimSpace(s)
				if s == "" {
					continue
				}
				desc := false
				if strings.HasPrefix(s, "-") {
					desc = true
					s = strings.TrimSpace(s[1:])
				} else if strings.HasPrefix(s, "+") {
					s = strings.TrimSpace(s[1:])
				}
				if s != "" {
					o.Sort = append(o.Sort, sortSpec{Col: s, Desc: desc})
				}
			}
		case "rows":
			if n, err := strconv.Atoi(val); err == nil && n > 0 {
				o.Rows = n
			}
		}
	}
	return o
}

// dataEmbedTransformer expands ![[d:NAME|...]] embeds referencing pages with
// columns: frontmatter. Unknown or non-table targets are left alone for linkRenderer.
type dataEmbedTransformer struct{ s *Server }

var dataTableOnlyMD = goldmark.New(
	goldmark.WithExtensions(extension.Table, extension.Strikethrough),
	goldmark.WithParserOptions(parser.WithInlineParsers(util.Prioritized(&wikilink.Parser{}, 199))),
)

func firstMarkdownTable(body string) (*extast.Table, []byte) {
	bodySrc := []byte(ready(body, false))
	subDoc := dataTableOnlyMD.Parser().Parse(text.NewReader(bodySrc))
	var tbl *extast.Table
	_ = ast.Walk(subDoc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering && tbl == nil {
			if x, ok := n.(*extast.Table); ok {
				tbl = x
				return ast.WalkStop, nil
			}
		}
		return ast.WalkContinue, nil
	})
	return tbl, bodySrc
}

func (t dataEmbedTransformer) Transform(doc *ast.Document, reader text.Reader, pc parser.Context) {
	if t.s == nil || t.s.Store == nil {
		return
	}
	src := reader.Source()
	var embeds []*wikilink.Node
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			if wl, ok := n.(*wikilink.Node); ok && wl.Embed {
				target := string(bytes.TrimSuffix(wl.Target, []byte(`\`)))
				if strings.HasPrefix(target, "d:") {
					embeds = append(embeds, wl)
				}
			}
		}
		return ast.WalkContinue, nil
	})
	if len(embeds) == 0 {
		return
	}
	budget := pageBudget(pc)
	sparkRem := pageSparkBudget(pc)
	type cachedPage struct {
		title   string
		schema  *tableSchema
		tbl     *extast.Table
		bodySrc []byte
	}
	cache := map[string]*cachedPage{}

	for _, wl := range embeds {
		target := cleanTitle(string(bytes.TrimSuffix(wl.Target, []byte(`\`))))
		key := fold(target)
		cp, ok := cache[key]
		if !ok {
			p, err := t.s.load(target)
			if err != nil || p.Deleted {
				cache[key] = nil
				continue
			}
			head, body := split(p.Text)
			schema := parseTableSchema(head)
			if schema == nil || schema.Kind == "sheet" {
				cache[key] = nil
				continue
			}
			tbl, bodySrc := firstMarkdownTable(body)
			if tbl == nil {
				cache[key] = nil
				continue
			}
			cp = &cachedPage{title: p.Title, schema: schema, tbl: tbl, bodySrc: bodySrc}
			cache[key] = cp
		}
		if cp == nil {
			continue
		}
		optText := strings.ReplaceAll(string(wl.Text(src)), `\|`, `|`)
		if optText == string(wl.Target) {
			optText = ""
		}
		opts := parseEmbedOpts(optText)
		html := t.s.renderSchemaTable(cp.schema, cp.tbl, cp.bodySrc, opts, cp.title, budget, sparkRem)
		if html == "" {
			continue
		}
		node := &dataTableNode{html: html}
		parent := wl.Parent()
		if para, ok := parent.(*ast.Paragraph); ok && para.ChildCount() == 1 && para.Parent() != nil {
			para.Parent().ReplaceChild(para.Parent(), para, node)
		} else if parent != nil {
			parent.ReplaceChild(parent, wl, node)
		}
	}
}

// indexDataTableLinks records targets named in columns of type page or item so
// "What links here" includes data tables that reference them.
func indexDataTableLinks(tx *sql.Tx, page int64, _ string, text string) error {
	head, body := split(text)
	if !strings.Contains(head, "columns:") {
		return nil
	}
	schema := parseTableSchema(head)
	if schema == nil || schema.Kind == "sheet" {
		return nil
	}
	colType := map[string]string{}
	hasLinkCol := false
	for _, cd := range schema.Columns {
		if cd.Formula == "" && (cd.Type == "page" || cd.Type == "item") {
			colType[strings.ToLower(cd.Name)] = cd.Type
			hasLinkCol = true
		}
	}
	if !hasLinkCol {
		return nil
	}
	tbl, bodySrc := firstMarkdownTable(body)
	if tbl == nil {
		return nil
	}
	var header *extast.TableHeader
	var bodyRows []*extast.TableRow
	for row := tbl.FirstChild(); row != nil; row = row.NextSibling() {
		switch r := row.(type) {
		case *extast.TableHeader:
			header = r
		case *extast.TableRow:
			if isSheetDividerRow(r, bodySrc) {
				goto done
			}
			bodyRows = append(bodyRows, r)
		}
	}
done:
	if header == nil || len(bodyRows) == 0 {
		return nil
	}
	var typesByCol []string
	for c := header.FirstChild(); c != nil; c = c.NextSibling() {
		if cell, ok := c.(*extast.TableCell); ok {
			typesByCol = append(typesByCol, colType[strings.ToLower(sheetPlainCell(cell, bodySrc))])
		}
	}
	seen := map[string]bool{}
	for _, row := range bodyRows {
		colIdx := 0
		for c := row.FirstChild(); c != nil; c = c.NextSibling() {
			cell, ok := c.(*extast.TableCell)
			if !ok {
				continue
			}
			if colIdx < len(typesByCol) && typesByCol[colIdx] != "" {
				raw := sheetRawCell(cell, bodySrc)
				var tgt string
				switch typesByCol[colIdx] {
				case "page":
					tgt, _ = parsePageCell(raw)
				case "item":
					if qid := strings.TrimSpace(raw); qidRe.MatchString(qid) {
						tgt = "d:wikidata/" + qid
					}
				}
				if f := fold(tgt); f != "" && len(f) <= 250 && !seen[f] {
					seen[f] = true
					n, err := nameID(tx, f)
					if err != nil {
						return err
					}
					if _, err := tx.Exec(`insert or ignore into links values(?,?)`, n, page); err != nil {
						return err
					}
				}
			}
			colIdx++
		}
	}
	return nil
}

var (
	wikiCellRe = regexp.MustCompile(`^\[\[([^\[\]|#\n]+)(?:\|([^\[\]\n]+))?\]\]$`)
	qidRe      = regexp.MustCompile(`^Q[1-9]\d*$`)
)

func parsePageCell(raw string) (target, label string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", ""
	}
	if m := wikiCellRe.FindStringSubmatch(raw); m != nil {
		target = cleanTitle(m[1])
		label = strings.TrimSpace(m[2])
		if label == "" {
			label = target
		}
		return target, label
	}
	return cleanTitle(raw), raw
}

// limitRows is how many rows a table shows once its page is over the formula limit.
const limitRows = 1000

func sheetLimitMsg(sourceTitle string) string {
	name := sourceTitle
	if name == "" {
		name = "table"
	}
	return fmt.Sprintf(`<p class="sheet-msg dim">Table %s exceeded the formula limit for this page.</p>`, template.HTMLEscapeString(name))
}

func renderCellInline(md goldmark.Markdown, raw string) string {
	var b bytes.Buffer
	if err := md.Convert([]byte(raw), &b); err != nil {
		return template.HTMLEscapeString(raw)
	}
	out := strings.TrimSpace(b.String())
	if strings.HasPrefix(out, "<p>") && strings.HasSuffix(out, "</p>") {
		out = out[3 : len(out)-4]
	}
	return out
}

func (s *Server) renderSchemaTable(schema *tableSchema, tbl *extast.Table, src []byte, opts embedOpts, sourceTitle string, budget *sheetcalc.Budget, sparkRem *int) string {
	var header *extast.TableHeader
	var bodyRows []*extast.TableRow
	for row := tbl.FirstChild(); row != nil; row = row.NextSibling() {
		switch r := row.(type) {
		case *extast.TableHeader:
			header = r
		case *extast.TableRow:
			if isSheetDividerRow(r, src) {
				// Stored rows of a schema table end at any divider; totals: drives the footer.
				goto doneRows
			}
			bodyRows = append(bodyRows, r)
		}
	}
doneRows:
	if header == nil {
		return ""
	}

	// Map stored Markdown column headers -> index.
	var storedHeaders []string
	storedIdx := map[string]int{}
	for c := header.FirstChild(); c != nil; c = c.NextSibling() {
		if cell, ok := c.(*extast.TableCell); ok {
			h := sheetPlainCell(cell, src)
			storedIdx[strings.ToLower(h)] = len(storedHeaders)
			storedHeaders = append(storedHeaders, h)
		}
	}

	// Output columns follow schema.Columns order, plus any unlisted stored columns as text.
	cols := make([]colDef, 0, len(schema.Columns)+len(storedHeaders))
	declared := map[string]bool{}
	for _, cd := range schema.Columns {
		cols = append(cols, cd)
		declared[strings.ToLower(cd.Name)] = true
	}
	for _, sh := range storedHeaders {
		if !declared[strings.ToLower(sh)] && sh != "" {
			cols = append(cols, colDef{Name: sh, Type: "text"})
		}
	}
	if len(cols) == 0 {
		return ""
	}

	allHeaders := make([]string, len(cols))
	textCols := map[int]bool{}
	for i, cd := range cols {
		allHeaders[i] = cd.Name
		if cd.Formula == "" && cd.Type == "text" {
			textCols[i] = true
		}
	}
	cm := sheetcalc.NewColumnMap(allHeaders)

	// Validate column names in embed options (columns=, sort=, where=) and report mistakes.
	var badCols []string
	seenBad := map[string]bool{}
	addBad := func(name string) {
		k := strings.ToLower(strings.TrimSpace(name))
		if k != "" && !seenBad[k] {
			seenBad[k] = true
			badCols = append(badCols, name)
		}
	}
	for _, name := range opts.Columns {
		if _, ok := cm.Lookup(name); !ok {
			addBad(name)
		}
	}
	for _, sp := range opts.Sort {
		if _, ok := cm.Lookup(sp.Col); !ok {
			addBad(sp.Col)
		}
	}
	for _, name := range cm.UnknownColumns(opts.Where) {
		addBad(name)
	}
	if len(badCols) > 0 {
		label := sourceTitle
		if label == "" {
			label = "table"
		}
		return fmt.Sprintf(`<p class="sheet-msg dim">Unknown column in %s: %s (columns: %s).</p>`,
			template.HTMLEscapeString(label),
			template.HTMLEscapeString(strings.Join(badCols, ", ")),
			template.HTMLEscapeString(strings.Join(allHeaders, ", ")))
	}

	// Charge table size against the page-wide budget before evaluating formulas.
	limitHit := !budget.Consume(len(bodyRows) * max(1, len(cols)))
	if limitHit && budget != nil && budget.Used > budget.Limit+100_000 {
		return sheetLimitMsg(sourceTitle)
	}

	// Extract stored raw cells and plain text per body row.
	storedGrid := make([][]string, len(bodyRows))
	storedPlain := make([][]string, len(bodyRows))
	hasCellFormula := false
	for r, row := range bodyRows {
		for c := row.FirstChild(); c != nil; c = c.NextSibling() {
			if cell, ok := c.(*extast.TableCell); ok {
				if f, ok := formulaCodeSpan(cell, src); ok {
					hasCellFormula = true
					storedGrid[r] = append(storedGrid[r], f)
					storedPlain[r] = append(storedPlain[r], f)
				} else {
					storedGrid[r] = append(storedGrid[r], sheetRawCell(cell, src))
					storedPlain[r] = append(storedPlain[r], sheetPlainCell(cell, src))
				}
			}
		}
	}

	// Build evaluation grid with all declared + extra columns so formulas and where= can see every column.
	evalGrid := make([][]string, 0, len(bodyRows)+1)
	evalGrid = append(evalGrid, allHeaders)
	rawCells := make([][]string, len(bodyRows))
	plainCells := make([][]string, len(bodyRows))
	hasSchemaFormula := false
	for _, cd := range cols {
		if cd.Formula != "" {
			hasSchemaFormula = true
			break
		}
	}
	for r := range bodyRows {
		rowVals := make([]string, len(cols))
		rawRow := make([]string, len(cols))
		plainRow := make([]string, len(cols))
		for c, cd := range cols {
			if cd.Formula != "" {
				rowVals[c] = cd.Formula
				rawRow[c] = cd.Formula
			} else if si, ok := storedIdx[strings.ToLower(cd.Name)]; ok && si < len(storedGrid[r]) {
				raw := storedGrid[r][si]
				rawRow[c] = raw
				plainRow[c] = storedPlain[r][si]
				if cd.Type == "page" {
					tgt, _ := parsePageCell(raw)
					rowVals[c] = tgt
				} else {
					rowVals[c] = raw
				}
			}
		}
		evalGrid = append(evalGrid, rowVals)
		rawCells[r] = rawRow
		plainCells[r] = plainRow
	}

	hasTotals := len(schema.Totals) > 0
	needEval := hasSchemaFormula || hasCellFormula || opts.Where != "" || len(opts.Sort) > 0 || hasTotals
	var sc *sheetcalc.Sheet
	var vals [][]sheetcalc.Val
	fcount := 0
	if !limitHit && needEval {
		sc, vals, _, fcount = sheetcalc.EvalTableFooterWith(evalGrid, len(evalGrid), textCols, budget)
		if budget.Exceeded() {
			limitHit = true
		}
	}

	// Filter rows with where= (if set). If the limit is hit, keep all stored rows and show the note above them.
	kept := make([]int, 0, len(bodyRows))
	if limitHit || opts.Where == "" {
		for r := 1; r <= len(bodyRows); r++ {
			kept = append(kept, r)
		}
	} else {
		for r := 1; r <= len(bodyRows); r++ {
			if cm.EvalWhere(sc, opts.Where, r, len(bodyRows)) {
				kept = append(kept, r)
			}
			if budget.Exceeded() {
				limitHit = true
				kept = kept[:0]
				for k := 1; k <= len(bodyRows); k++ {
					kept = append(kept, k)
				}
				break
			}
		}
	}

	unfiltered := limitHit && (opts.Where != "" || len(opts.Sort) > 0)

	// Sort kept rows with sort= (if set); empty cells always sort last.
	if !limitHit && len(opts.Sort) > 0 && len(kept) > 1 && vals != nil {
		type resolvedSort struct {
			col  int
			desc bool
		}
		var specs []resolvedSort
		for _, sp := range opts.Sort {
			if c, ok := cm.Lookup(sp.Col); ok {
				specs = append(specs, resolvedSort{col: c, desc: sp.Desc})
			}
		}
		if len(specs) > 0 {
			slices.SortStableFunc(kept, func(ra, rb int) int {
				for _, sp := range specs {
					if cmp := compareSheetCell(vals[ra][sp.col], vals[rb][sp.col], sp.desc); cmp != 0 {
						return cmp
					}
				}
				return 0
			})
		}
	}

	// Cap row count with rows= (if set).
	if opts.Rows > 0 && len(kept) > opts.Rows {
		kept = kept[:opts.Rows]
	}

	// Recompute evaluated grid + optional totals: footer over the kept rows so totals match filtered views.
	footerStart := len(kept) + 1
	var totalRawRow []string
	var subVals [][]sheetcalc.Val
	if hasTotals {
		totalRawRow = make([]string, len(cols))
		for c, cd := range cols {
			if tv, ok := schema.Totals[strings.ToLower(cd.Name)]; ok {
				totalRawRow[c] = tv
			}
		}
	}
	if limitHit || !needEval {
		subVals = nil
	} else if !hasTotals && opts.Where == "" && len(opts.Sort) == 0 && len(kept) == len(bodyRows) {
		subVals = vals
	} else {
		subGrid := make([][]string, 0, len(kept)+2)
		subGrid = append(subGrid, allHeaders)
		for _, r := range kept {
			subGrid = append(subGrid, evalGrid[r])
		}
		if hasTotals {
			subGrid = append(subGrid, totalRawRow)
		}
		_, subVals, _, fcount = sheetcalc.EvalTableFooterWith(subGrid, footerStart, textCols, budget)
		if budget.Exceeded() {
			limitHit = true
		}
	}

	// A page over its limit stays readable: long tables are cut, and the note says what is missing.
	note := ""
	if limitHit {
		if unfiltered {
			note = " It is shown without its filter and sorting."
		}
		if len(kept) > limitRows {
			kept, subVals = kept[:limitRows], nil
			note += fmt.Sprintf(" Only the first %d rows are shown.", limitRows)
		}
	}

	// Select visible columns (all columns, or opts.Columns subset in requested order).
	visCols := make([]int, 0, len(cols))
	if len(opts.Columns) > 0 {
		for _, name := range opts.Columns {
			if c, ok := cm.Lookup(name); ok {
				visCols = append(visCols, c)
			}
		}
	}
	if len(visCols) == 0 {
		for i := range cols {
			visCols = append(visCols, i)
		}
	}

	// Batch-check link existence for page columns, item columns, and inline [[links]] in stored cells.
	var linkNames []string
	seenLinks := map[string]bool{}
	hasRichCell := false
	addLink := func(title string) {
		f := fold(title)
		if f != "" && !seenLinks[f] {
			seenLinks[f] = true
			linkNames = append(linkNames, f)
		}
	}
	for _, origR := range kept {
		for _, c := range visCols {
			cd := cols[c]
			raw := rawCells[origR-1][c]
			if cd.Formula != "" || strings.HasPrefix(raw, "=") {
				continue
			}
			switch cd.Type {
			case "page":
				if tgt, _ := parsePageCell(raw); tgt != "" {
					addLink(tgt)
				}
			case "item":
				if qid := strings.TrimSpace(raw); qidRe.MatchString(qid) {
					addLink("d:wikidata/" + qid)
				}
			default:
				if strings.ContainsAny(raw, "[*_~`<\\") {
					hasRichCell = true
					if strings.Contains(raw, "[[") {
						for _, ln := range linksOf(raw) {
							addLink(ln)
						}
					}
				}
			}
		}
	}
	var exist map[string]bool
	var to map[string]string
	if len(linkNames) > 0 && s != nil && s.Store != nil {
		exist, to, _ = leadOn(s, linkNames)
	}
	var cellMD goldmark.Markdown
	if hasRichCell {
		cellMD = goldmark.New(
			goldmark.WithExtensions(extension.Strikethrough),
			goldmark.WithParserOptions(parser.WithInlineParsers(
				util.Prioritized(&wikilink.Parser{}, 199),
				util.Prioritized(lineBreak{}, 250),
			)),
			goldmark.WithRendererOptions(renderer.WithNodeRenderers(
				util.Prioritized(linkRenderer{s, exist, to}, 199),
			)),
		)
	}

	var b bytes.Buffer
	if limitHit {
		b.WriteString(strings.Replace(sheetLimitMsg(sourceTitle), "</p>", note+"</p>", 1))
	}
	b.WriteString(`<div class="sheet-box">`)
	b.WriteString(`<div class="sheet-bar">`)
	if sourceTitle != "" {
		fmt.Fprintf(&b, `<strong class="sheet-title"><a href="%s">%s</a></strong>`,
			template.HTMLEscapeString(pageURL(sourceTitle)), template.HTMLEscapeString(sourceTitle))
	}
	fmt.Fprintf(&b, `<span class="sheet-fx dim" aria-live="polite">%d rows × %d cols`, len(kept), len(visCols))
	if fcount > 0 {
		fmt.Fprintf(&b, ` · %d formulas`, fcount)
	}
	b.WriteString(`</span><span class="sheet-actions">`)
	if fcount > 0 {
		b.WriteString(`<button type="button" class="sheet-btn" data-act="fx" title="Toggle formulas">fx</button>`)
		b.WriteString(`<button type="button" class="sheet-btn" data-act="reset" hidden>Reset</button>`)
	}
	b.WriteString(`<button type="button" class="sheet-btn" data-act="csv" title="Download CSV">CSV</button>`)
	b.WriteString(`</span></div>`)

	b.WriteString(`<table class="sheet-table"`)
	if hasTotals {
		fmt.Fprintf(&b, ` data-footer-start="%d"`, footerStart)
	}
	if len(opts.Columns) > 0 && len(visCols) < len(cols) {
		b.WriteString(` data-readonly="1"`)
	}
	b.WriteString(`><thead><tr>`)
	for _, c := range visCols {
		cd := cols[c]
		align := ""
		if cd.Type == "number" || cd.Type == "year" || cd.Formula != "" {
			align = ` style="text-align:right"`
		}
		fmt.Fprintf(&b, `<th data-col="%s"%s>%s`, template.HTMLEscapeString(cd.Name), align, template.HTMLEscapeString(cd.Name))
		if cd.Unit != "" {
			fmt.Fprintf(&b, ` <span class="dim">(%s)</span>`, template.HTMLEscapeString(cd.Unit))
		}
		b.WriteString(`</th>`)
	}
	b.WriteString(`</tr></thead><tbody>`)

	for idx, origR := range kept {
		rowIdx := idx + 1
		b.WriteString(`<tr>`)
		for vc, c := range visCols {
			cd := cols[c]
			raw := rawCells[origR-1][c]
			isFormula := cd.Formula != "" || strings.HasPrefix(raw, "=")
			var v sheetcalc.Val
			if subVals != nil && rowIdx < len(subVals) && c < len(subVals[rowIdx]) {
				v = subVals[rowIdx][c]
			} else if isFormula {
				v = sheetcalc.ErrVal(sheetcalc.ErrLimit)
			}
			var disp string
			switch {
			case isFormula:
				disp = formatSheetVal(v)
			case cd.Type == "page":
				_, lbl := parsePageCell(raw)
				disp = lbl
			case cd.Type == "item":
				disp = strings.TrimSpace(raw)
			default:
				// Stored cells preserve what the editor wrote verbatim (both on screen and in CSV).
				disp = plainCells[origR-1][c]
				if disp == "" && raw != "" {
					disp = raw
				}
			}
			a1 := sheetcalc.FormatA1(sheetcalc.CellRef{Col: vc, Row: rowIdx})

			var cls []string
			sparkSVG := ""
			if isFormula {
				if v.IsErr() {
					cls = append(cls, "sheet-err")
				} else {
					cls = append(cls, "sheet-formula")
					sparkSVG = renderSparkSVG(v, sparkRem)
					if sparkSVG != "" {
						cls = append(cls, "sheet-spark-cell")
					}
				}
			}
			if (isFormula && v.Kind == sheetcalc.ValNum) || cd.Type == "number" || cd.Type == "year" {
				cls = append(cls, "tbl-num")
			}

			b.WriteString(`<td`)
			if len(cls) > 0 {
				fmt.Fprintf(&b, ` class="%s"`, strings.Join(cls, " "))
			}
			fmt.Fprintf(&b, ` data-a1="%s" data-r="%d" data-c="%d" data-raw="%s" data-val="%s"`,
				a1, rowIdx, vc, template.HTMLEscapeString(raw), template.HTMLEscapeString(disp))
			if isFormula {
				fmt.Fprintf(&b, ` title="%s"`, template.HTMLEscapeString(raw))
			}
			b.WriteString(`>`)

			switch {
			case sparkSVG != "":
				b.WriteString(sparkSVG)
			case !isFormula && cd.Type == "page":
				tgt, lbl := parsePageCell(raw)
				if tgt != "" {
					lcls := ""
					if !exist[fold(tgt)] {
						lcls = ` class="new"`
					}
					fmt.Fprintf(&b, `<a href="%s"%s>%s</a>`,
						template.HTMLEscapeString(pageURL(tgt)), lcls, template.HTMLEscapeString(lbl))
				}
			case !isFormula && cd.Type == "item":
				qid := strings.TrimSpace(raw)
				if qidRe.MatchString(qid) {
					tgt := "d:wikidata/" + qid
					lcls := ""
					if !exist[fold(tgt)] {
						lcls = ` class="new"`
					}
					fmt.Fprintf(&b, `<a href="%s"%s>%s</a>`,
						template.HTMLEscapeString(pageURL(tgt)), lcls, template.HTMLEscapeString(qid))
				} else {
					b.WriteString(template.HTMLEscapeString(qid))
				}
			case !isFormula && cellMD != nil && strings.ContainsAny(raw, "[*_~`<\\"):
				b.WriteString(renderCellInline(cellMD, raw))
			default:
				b.WriteString(template.HTMLEscapeString(disp))
			}
			b.WriteString(`</td>`)
		}
		b.WriteString(`</tr>`)
	}
	b.WriteString(`</tbody>`)

	if hasTotals {
		b.WriteString(`<tfoot><tr>`)
		for vc, c := range visCols {
			raw := totalRawRow[c]
			if vc == 0 && raw == "" && cols[c].Type != "number" && cols[c].Formula == "" {
				raw = "Total"
			}
			isFormula := strings.HasPrefix(raw, "=")
			var v sheetcalc.Val
			if subVals != nil && footerStart < len(subVals) && c < len(subVals[footerStart]) {
				v = subVals[footerStart][c]
			} else if isFormula {
				v = sheetcalc.ErrVal(sheetcalc.ErrLimit)
			}
			disp := raw
			if isFormula {
				disp = formatSheetVal(v)
			}
			a1 := sheetcalc.FormatA1(sheetcalc.CellRef{Col: vc, Row: footerStart})
			var cls []string
			sparkSVG := ""
			if isFormula {
				if v.IsErr() {
					cls = append(cls, "sheet-err")
				} else {
					cls = append(cls, "sheet-formula")
					sparkSVG = renderSparkSVG(v, sparkRem)
					if sparkSVG != "" {
						cls = append(cls, "sheet-spark-cell")
					}
				}
			}
			if v.Kind == sheetcalc.ValNum {
				cls = append(cls, "tbl-num")
			}
			b.WriteString(`<td`)
			if len(cls) > 0 {
				fmt.Fprintf(&b, ` class="%s"`, strings.Join(cls, " "))
			}
			fmt.Fprintf(&b, ` data-a1="%s" data-r="%d" data-c="%d" data-raw="%s" data-val="%s"`,
				a1, footerStart, vc, template.HTMLEscapeString(raw), template.HTMLEscapeString(disp))
			if isFormula {
				fmt.Fprintf(&b, ` title="%s"`, template.HTMLEscapeString(raw))
			}
			if sparkSVG != "" {
				fmt.Fprintf(&b, `>%s</td>`, sparkSVG)
			} else {
				fmt.Fprintf(&b, `>%s</td>`, template.HTMLEscapeString(disp))
			}
		}
		b.WriteString(`</tr></tfoot>`)
	}

	b.WriteString(`</table></div>`)
	return b.String()
}

func compareSheetCell(a, b sheetcalc.Val, desc bool) int {
	// Empty cells always sort last, whether ascending or descending.
	if a.Kind == sheetcalc.ValEmpty && b.Kind == sheetcalc.ValEmpty {
		return 0
	}
	if a.Kind == sheetcalc.ValEmpty {
		return 1
	}
	if b.Kind == sheetcalc.ValEmpty {
		return -1
	}
	var cmp int
	if a.Kind == sheetcalc.ValNum && b.Kind == sheetcalc.ValNum {
		if a.Num < b.Num {
			cmp = -1
		} else if a.Num > b.Num {
			cmp = 1
		}
	} else {
		cmp = strings.Compare(strings.ToLower(a.String()), strings.ToLower(b.String()))
	}
	if desc {
		return -cmp
	}
	return cmp
}
