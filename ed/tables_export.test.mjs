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
const { sanitizeSpreadsheetCell, formatCSVCell, formatTSVCell, serializeTable } = ctx.naiadTables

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
