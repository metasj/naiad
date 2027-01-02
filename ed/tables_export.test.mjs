import test from "node:test"
import assert from "node:assert/strict"
import fs from "node:fs"
import vm from "node:vm"

// Load mods/tables/page.js in a minimal DOM-free sandbox to test CSV/TSV helpers.
const src = fs.readFileSync(new URL("../mods/tables/page.js", import.meta.url), "utf8")
const ctx = vm.createContext({
  globalThis: {},
  document: { readyState: "complete", querySelectorAll: () => [], addEventListener: () => {} },
  Intl,
})
ctx.globalThis = ctx
vm.runInContext(src, ctx)
const { sanitizeSpreadsheetCell, formatCSVCell, formatTSVCell, serializeTable, detectExportLosses, cellText } = ctx.naiadTables

test("sanitizeSpreadsheetCell neutralizes CSV formula injection while keeping signed numbers", () => {
  assert.equal(sanitizeSpreadsheetCell("=SUM(A1:A5)"), "'=SUM(A1:A5)")
  assert.equal(sanitizeSpreadsheetCell("@HYPERLINK(\"http://x\")"), "'@HYPERLINK(\"http://x\")")
  assert.equal(sanitizeSpreadsheetCell("+cmd|' /C calc'!A0"), "'+cmd|' /C calc'!A0")
  assert.equal(sanitizeSpreadsheetCell("-1+1"), "'-1+1")
  assert.equal(sanitizeSpreadsheetCell("-42.5"), "-42.5")
  assert.equal(sanitizeSpreadsheetCell("+12.4%"), "+12.4%")
  assert.equal(sanitizeSpreadsheetCell("-$1,250.00"), "-$1,250.00")
  assert.equal(sanitizeSpreadsheetCell("East Lothian"), "East Lothian")
})

test("formatCSVCell and formatTSVCell quote and flatten cleanly", () => {
  assert.equal(formatCSVCell('Say "hi", pal'), '"Say ""hi"", pal"')
  assert.equal(formatCSVCell("line1\nline2"), '"line1\nline2"')
  assert.equal(formatTSVCell("a\tb\nc"), "a b c")
})

test("serializeTable respects hidden filtered rows and current row order", () => {
  const mkCell = (text) => ({
    nodeType: 1,
    tagName: "TD",
    classList: { contains: () => false },
    getAttribute: () => null,
    querySelector: () => null,
    childNodes: [{ nodeType: 3, nodeValue: text }],
  })
  const table = {
    tHead: { rows: [{ hidden: false, cells: [mkCell("County"), mkCell("Delta")] }] },
    tBodies: [{
      rows: [
        { hidden: false, cells: [mkCell("East Lothian"), mkCell("-4.5%")] },
        { hidden: true, cells: [mkCell("Filtered Out"), mkCell("99")] },
        { hidden: false, cells: [mkCell("Fife, North"), mkCell("=1+1")] },
      ],
    }],
    tFoot: null,
  }
  assert.equal(
    serializeTable(table, "csv"),
    'County,Delta\r\nEast Lothian,-4.5%\r\n"Fife, North",\'=1+1\r\n',
  )
  assert.equal(
    serializeTable(table, "tsv"),
    "County\tDelta\nEast Lothian\t-4.5%\nFife, North\t=1+1\n",
  )
})

test("detectExportLosses is silent on lossless tables and reports structured losses cleanly", () => {
  const mkCell = (text, { attrs = {}, classes = [], hasBR = false, hasSpark = false } = {}) => ({
    nodeType: 1,
    tagName: "TD",
    classList: { contains: (c) => classes.includes(c) },
    getAttribute: (k) => (k in attrs ? attrs[k] : null),
    querySelector: (sel) => {
      if (sel === "br" && hasBR) return { tagName: "BR" }
      if (sel === "svg.sheet-spark" && hasSpark) return { tagName: "SVG" }
      return null
    },
    childNodes: hasSpark
      ? [{ nodeType: 1, tagName: "SVG", childNodes: [] }]
      : [{ nodeType: 3, nodeValue: text }],
  })

  // Plain table with no formulas, merges, sparklines, <br>, hidden rows, or risky prefixes: lossless.
  const plain = {
    tHead: { rows: [{ hidden: false, cells: [mkCell("Item"), mkCell("Price")] }] },
    tBodies: [{ rows: [{ hidden: false, cells: [mkCell("Oats"), mkCell("54")] }] }],
    tFoot: null,
  }
  const clean = detectExportLosses(plain, "csv")
  assert.equal(clean.total, 0)
  assert.equal(clean.summary, "")

  // Rich table with formula, sparkline, colspan, <br>, filtered row, and CSV-sanitized cell.
  const sparkCell = mkCell("", {
    attrs: { "data-raw": "=SPARKLINE(Q1,Q2)", "data-val": "10, 25" },
    classes: ["sheet-formula", "sheet-spark-cell"],
    hasSpark: true,
  })
  assert.equal(cellText(sparkCell), "10, 25")

  const rich = {
    tHead: { rows: [{ hidden: false, cells: [mkCell("Item"), mkCell("Trend"), mkCell("Notes", { attrs: { colspan: "2" } })] }] },
    tBodies: [{
      rows: [
        {
          hidden: false,
          cells: [
            mkCell("=literal"),
            sparkCell,
            mkCell("Line 1 Line 2", { hasBR: true }),
          ],
        },
        { hidden: true, cells: [mkCell("Hidden"), mkCell("0"), mkCell("")] },
      ],
    }],
    tFoot: {
      rows: [{
        hidden: false,
        cells: [mkCell("Total"), mkCell("35", { attrs: { "data-raw": "=SUM(Q1)" }, classes: ["sheet-formula"] }), mkCell("")],
      }],
    },
  }
  const repCSV = detectExportLosses(rich, "csv")
  assert.equal(repCSV.counts.formulas, 2)
  assert.equal(repCSV.counts.sparklines, 1)
  assert.equal(repCSV.counts.merged, 1)
  assert.equal(repCSV.counts.multiline, 1)
  assert.equal(repCSV.counts.filteredOut, 1)
  assert.equal(repCSV.counts.sanitized, 1)
  assert.equal(
    repCSV.summary,
    "2 formulas saved as values; 1 sparkline saved as text; 1 merged cell flattened; 1 multi-line cell flattened; 1 filtered row omitted; 1 cell escaped for formula safety",
  )

  // TSV export does not count CSV formula-injection escaping as a loss.
  const repTSV = detectExportLosses(rich, "tsv")
  assert.equal(repTSV.counts.sanitized, 0)
  assert.ok(!repTSV.summary.includes("escaped for formula safety"))
})
