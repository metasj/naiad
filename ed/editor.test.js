import test from "node:test"
import assert from "node:assert/strict"
import {EditorState, EditorSelection, Text} from "@codemirror/state"
import {cells, barePipe, find, IMAGE, imgWidth, INLINE_RE, INLINE_GROUPS, blocksField, cellWriteChange, delcolChanges, inline, rawToEdit, editToRaw, reorderRowLines, reorderColumnLines, serializeSelection, clearRectChanges} from "./blocks.js"
import {cut, tagSummary, wrapChange, lineChanges} from "./format.js"
import {exists, findLabelled, labelled, _resetLinkCache} from "./links.js"

// ---- blocks.js: cells, trailing backslash, pipe-less delcol

test("cells handles compact, escaped, wikilink, and trailing backslash cells", () => {
  assert.deepEqual(cells("|a|b|").map(c => c.raw), ["a", "b"])
  assert.deepEqual(cells("a | [[Page|Label]] | c\\|d").map(c => c.raw), ["a", "[[Page|Label]]", "c\\|d"])
  assert.deepEqual(cells("|a\\ |b|").map(c => c.raw), ["a\\", "b"])
  assert.deepEqual(cells("|a\\\\|b|").map(c => c.raw), ["a\\\\", "b"])
})

test("cellWriteChange protects trailing backslash in compact table cells", () => {
  const doc = Text.of(["|a|b|", "|---|---|", "|1|2|"])
  const [tbl] = find(doc)
  const ch = cellWriteChange(doc, tbl, tbl.from, 0, 0, "a\\")
  assert.ok(ch)
  const state = EditorState.create({doc}).update({changes: ch}).state
  assert.equal(state.doc.line(1).text, "|a\\ |b|")
  const [tbl2] = find(state.doc)
  assert.deepEqual(tbl2.rows[0].c.map(c => c.raw), ["a\\", "b"])

  // Even number of trailing backslashes does not escape the closing pipe.
  const ch2 = cellWriteChange(doc, tbl, tbl.from, 0, 0, "a\\\\")
  const state2 = EditorState.create({doc}).update({changes: ch2}).state
  assert.equal(state2.doc.line(1).text, "|a\\\\|b|")
  assert.deepEqual(find(state2.doc)[0].rows[0].c.map(c => c.raw), ["a\\\\", "b"])
})

test("delcolChanges preserves 2-column pipe-less tables and never eats previous newline", () => {
  for (const col of [0, 1]) {
    const doc = Text.of(["intro", "", "a | b", "- | -", "1 | 2"])
    const [tbl] = find(doc)
    assert.ok(tbl && tbl.kind == "table")
    const ch = delcolChanges(doc, tbl, tbl.from, col)
    const next = EditorState.create({doc}).update({changes: ch}).state.doc
    assert.equal(next.line(1).text, "intro")
    const after = find(next)
    assert.equal(after.length, 1, "remaining 1-column table must remain a table")
    assert.equal(after[0].rows[0].c[0].raw, col == 0 ? "b" : "a")
    assert.equal(after[0].rows[2].c[0].raw, col == 0 ? "2" : "1")
  }

  // Short row with no pipes (x.a == 0, l[x.z] != "|") must not delete prior newline.
  const doc = Text.of(["prev", "a | b | c", "- | - | -", "only"])
  const [tbl] = find(doc)
  const ch = delcolChanges(doc, tbl, tbl.from, 0)
  for (const c of ch) {
    assert.ok(c.from >= tbl.from, `change ${JSON.stringify(c)} crosses before table start ${tbl.from}`)
  }
  const next = EditorState.create({doc}).update({changes: ch}).state.doc
  assert.equal(next.line(1).text, "prev")
  assert.equal(next.lines, 4)
})

// ---- blocks.js: selection skip & incremental scanning equivalence

test("blocksField skips DecorationSet rebuild on selection moves outside images", () => {
  const doc = "intro text\n\n| A | B |\n| - | - |\n| 1 | 2 |\n\n![[pic.jpg|200]]\n\ntrailing words"
  let s = EditorState.create({doc, extensions: [blocksField]})
  const v0 = s.field(blocksField)

  // Moving selection within prose or across table must reuse the exact same state object.
  s = s.update({selection: {anchor: 5}}).state
  assert.strictEqual(s.field(blocksField), v0)
  s = s.update({selection: {anchor: doc.length - 3}}).state
  assert.strictEqual(s.field(blocksField), v0)

  // Entering the image line DOES rebuild deco to reveal its Markdown.
  const imgPos = doc.indexOf("![[pic.jpg") + 4
  s = s.update({selection: {anchor: imgPos}}).state
  assert.notStrictEqual(s.field(blocksField).deco, v0.deco)
  const vIn = s.field(blocksField)

  // Moving inside the same image line does not rebuild again.
  s = s.update({selection: {anchor: imgPos + 2}}).state
  assert.strictEqual(s.field(blocksField), vIn)

  // Leaving the image line rebuilds deco to restore the widget.
  s = s.update({selection: {anchor: 0}}).state
  assert.notStrictEqual(s.field(blocksField).deco, vIn.deco)
})

test("incremental blocksField scanning matches full find() across randomized edits", () => {
  const initial = [
    "# Title",
    "",
    "| A | B |",
    "| --- | ---: |",
    "| [[Horse|Steed]] | 1 |",
    "| 2 | 3 |",
    "",
    "![[up.jpg|440|right]]",
    "",
    "```md",
    "| fake | table |",
    "| --- | --- |",
    "```",
    "",
    "x | y",
    "- | -",
    "p | q",
    "",
    "![alt](sub/pic.png)",
    "",
    "tail paragraph",
  ].join("\n")

  let s = EditorState.create({doc: initial, extensions: [blocksField]})
  assert.deepEqual(s.field(blocksField).list, find(s.doc))

  // Deterministic pseudo-random edits covering inserts, deletes, pipes, blank lines, and fences.
  let seed = 42
  const rnd = n => { seed = (seed * 1664525 + 1013904223) >>> 0; return seed % n }
  const snippets = ["x", "\n", "\n\n", "| a | b |\n| - | - |\n| 1 | 2 |\n", "|", "![[a.png]]\n", "```\n", "~~~\n", "--- | ---\n", "# H\n"]

  const ranges = set => {
    const out = []
    for (let it = set.iter(); it.value; it.next()) out.push([it.from, it.to, it.value.spec?.widget?.constructor?.name ?? "mark"])
    return out
  }
  for (let i = 0; i < 120; i++) {
    const len = s.doc.length
    const from = rnd(len + 1)
    const to = Math.min(len, from + rnd(20))
    const insert = rnd(3) == 0 ? "" : snippets[rnd(snippets.length)]
    s = s.update({changes: {from, to, insert}}).state
    assert.deepEqual(s.field(blocksField).list, find(s.doc), `mismatch after edit #${i}`)
    const fresh = EditorState.create({doc: s.doc, selection: s.selection, extensions: [blocksField]}).field(blocksField)
    assert.deepEqual(ranges(s.field(blocksField).deco), ranges(fresh.deco), `deco mismatch after edit #${i}`)
    assert.deepEqual(ranges(s.field(blocksField).atomic), ranges(fresh.atomic), `atomic mismatch after edit #${i}`)
  }
})

test("blocksField maps decorations in place on prose edits outside blocks", () => {
  const doc = "intro paragraph\n\n| A | B |\n| - | - |\n| 1 | 2 |\n\n![[pic.jpg|200]]\n\ntrailing words"
  let s = EditorState.create({doc, extensions: [blocksField]})
  const widgets = set => {
    const out = []
    for (let it = set.iter(); it.value; it.next()) out.push([it.from, it.to, it.value.spec.widget])
    return out
  }
  const w0 = widgets(s.field(blocksField).deco)
  assert.equal(w0.length, 2)

  // Typing in prose before the table shifts decoration ranges without rebuilding widget instances.
  s = s.update({changes: {from: 5, insert: " hello"}}).state
  const w1 = widgets(s.field(blocksField).deco)
  assert.equal(w1.length, 2)
  assert.strictEqual(w1[0][2], w0[0][2], "table widget should be reused via deco.map")
  assert.strictEqual(w1[1][2], w0[1][2], "image widget should be reused via deco.map")
  assert.equal(w1[0][0], w0[0][0] + 6)
  assert.equal(w1[1][0], w0[1][0] + 6)

  // Editing inside the table rebuilds its widget with the updated text.
  const cellPos = s.doc.toString().indexOf("| 1 |") + 2
  s = s.update({changes: {from: cellPos, to: cellPos + 1, insert: "99"}}).state
  const w2 = widgets(s.field(blocksField).deco)
  assert.notStrictEqual(w2[0][2], w1[0][2], "edited table must rebuild its widget")
})

// ---- blocks.js: inline preview parity

test("inline renders strikethrough and missing wikilinks, and leaves pictures and footnotes as Markdown", async () => {
  // Minimal DOM mock sufficient for inline()
  class Node {
    constructor(tag) { this.tag = tag; this.children = []; this.className = ""; this.classList = {add: c => { this.className += (this.className ? " " : "") + c }} }
    append(...xs) { this.children.push(...xs) }
    appendChild(x) { this.children.push(x); return x }
    set textContent(v) { this.children = [v] }
    get textContent() { return this.children.map(c => typeof c == "string" ? c : c.textContent).join("") }
  }
  const prevDoc = globalThis.document
  globalThis.document = {createElement: tag => new Node(tag)}
  try {
    const root = new Node("td")
    inline("~~old~~ ![alt](sub/my%20pic.png) ![ext](https://example.org/a.png) ![[a.jpg|60]] word[^a] [[Missing|lbl]]", root, async t => t != "Missing")
    await new Promise(r => setTimeout(r, 0))
    const els = root.children.filter(c => c instanceof Node)
    assert.equal(els[0].tag, "del")
    assert.equal(els[0].textContent, "old")
    assert.equal(els[1].textContent, "lbl")
    assert.ok(els[1].className.includes("missing"))
    assert.ok(root.children.includes(" ![alt](sub/my%20pic.png) ![ext](https://example.org/a.png) ![[a.jpg|60]] word[^a] "))

    await import("../mods/images/cells.js") // the module images draws the pictures
    const more = new Node("td")
    inline("![alt](sub/my%20pic.png) ![ext](https://example.org/a.png) ![[a b.jpg|60]] [[Horse]]", more, async () => true)
    const [plain, ext, own, link] = more.children.filter(c => c instanceof Node)
    assert.deepEqual([plain.tag, plain.src, plain.alt], ["img", "/f/my%20pic.png", "alt"])
    assert.deepEqual([ext.tag, ext.src], ["img", "https://example.org/a.png"])
    assert.deepEqual([own.tag, own.src, own.width], ["img", "/f/a%20b.jpg", 60])
    assert.equal(link.textContent, "Horse")
  } finally {
    globalThis.document = prevDoc
  }
})

// ---- format.js: tagSummary, wrapChange, lineChanges

test("tagSummary parses inline, quoted, commented, and multi-line YAML tags", () => {
  assert.equal(tagSummary("tags: [farm, Old_tools]"), "farm, Old_tools")
  assert.equal(tagSummary("tags: [farm, tools] # keep"), "farm, tools")
  assert.equal(tagSummary("tags:\n  - farmer's tools\n  - a - b\n  - \"c, d\""), "farmer's tools, a - b, c, d")
  assert.equal(tagSummary("id: 7\ntags: redirect\n"), "redirect")
  assert.equal(tagSummary("id: 7\n"), "")
  assert.deepEqual(cut("---\ntags: a\n---\nbody"), ["---\ntags: a\n---\n", "body"])
})

test("INLINE_GROUPS matches INLINE_RE capture group count", () => {
  const m = "[a](https://example.org)".match(new RegExp(INLINE_RE.source, "i"))
  assert.ok(m)
  assert.equal(m.length - 1, INLINE_GROUPS)
})

test("wrapChange clamps bounds at doc edges and unwraps selections containing markers", () => {
  // Position 0: no negative sliceDoc error.
  let s = EditorState.create({doc: "hello", selection: {anchor: 0}})
  s = s.update(s.changeByRange(r => wrapChange(s, r, "**"))).state
  assert.equal(s.doc.toString(), "**hello**")

  // Selecting **hello** including the markers unwraps instead of creating ****hello****.
  s = s.update({selection: EditorSelection.range(0, 9)}).state
  s = s.update(s.changeByRange(r => wrapChange(s, r, "**"))).state
  assert.equal(s.doc.toString(), "hello")

  // Bold selected, applying italic wraps to ***hello***, then italic again unwraps to **hello**.
  s = EditorState.create({doc: "**hello**", selection: EditorSelection.range(0, 9)})
  s = s.update(s.changeByRange(r => wrapChange(s, r, "*"))).state
  assert.equal(s.doc.toString(), "***hello***")
  s = s.update({selection: EditorSelection.range(0, 11)}).state
  s = s.update(s.changeByRange(r => wrapChange(s, r, "*"))).state
  assert.equal(s.doc.toString(), "**hello**")
})

test("lineChanges toggles multi-line numbered lists on and off cleanly", () => {
  let s = EditorState.create({doc: "one\ntwo\nthree", selection: EditorSelection.range(0, 13)})
  s = s.update({changes: lineChanges(s, "1. ")}).state
  assert.equal(s.doc.toString(), "1. one\n2. two\n3. three")

  // Toggling off strips 1., 2., and 3.
  s = s.update({selection: EditorSelection.range(0, s.doc.length)}).state
  s = s.update({changes: lineChanges(s, "1. ")}).state
  assert.equal(s.doc.toString(), "one\ntwo\nthree")
})

// ---- links.js: embeds, transient fetch errors, multi-view dispatch

test("findLabelled skips image/media embeds and matches labelled wikilinks", () => {
  const doc = Text.of(["![[up.jpg|440]] and [[Plough|a plough]] and ![[talk.webm|400]]"])
  assert.deepEqual(findLabelled(doc, 0, doc.length), [{title: "Plough", from: 29, to: 37}])
  // Even if visibleRange starts right at [[ after !, it must still skip the embed.
  assert.deepEqual(findLabelled(doc, 1, 15), [])
})

test("exists does not permanently cache transient /exists failures", async () => {
  _resetLinkCache()
  const prevFetch = globalThis.fetch
  let calls = 0
  globalThis.fetch = async () => {
    calls++
    if (calls == 1) return {ok: false, status: 503}
    return {ok: true, json: async () => ["MissingPage"]}
  }
  try {
    // First attempt fails transiently -> optimistic true, but NOT cached.
    assert.equal(await exists("MissingPage"), true)
    // Second attempt retries and gets real missing status.
    assert.equal(await exists("MissingPage"), false)
    assert.equal(calls, 2)
  } finally {
    globalThis.fetch = prevFetch
    _resetLinkCache()
  }
})

test("labelled broadcasts /exists resolution to surviving views when requesting view closes", async () => {
  _resetLinkCache()
  const prevFetch = globalThis.fetch
  let resolveFetch
  globalThis.fetch = () => new Promise(r => { resolveFetch = () => r({ok: true, json: async () => ["Ghost"]}) })
  try {
    const doc = Text.of(["See [[Ghost|a ghost]]"])
    const makeMockView = () => ({
      state: {doc},
      visibleRanges: [{from: 0, to: doc.length}],
      dispatched: [],
      dispatch(tr) { this.dispatched.push(tr) },
    })
    const cellView = makeMockView()
    const mainView = makeMockView()

    const cellPlugin = labelled.create(cellView)
    const mainPlugin = labelled.create(mainView)

    // Cell editor closes before /exists resolves.
    cellPlugin.destroy()
    await new Promise(r => setTimeout(r, 40)) // wait for 30ms batch timer
    resolveFetch()
    await new Promise(r => setTimeout(r, 10))

    assert.equal(cellView.dispatched.length, 0)
    assert.equal(mainView.dispatched.length, 1, "main view must receive update after cell closes")
    mainPlugin.destroy()
  } finally {
    globalThis.fetch = prevFetch
    _resetLinkCache()
  }
})

test("imgWidth skips only left/right/thumb and ignores numbers in captions", () => {
  assert.equal(imgWidth("440|right"), 440)
  assert.equal(imgWidth("right|440px"), 440)
  assert.equal(imgWidth("thumb|left|220|Plate 4"), 220)
  assert.equal(imgWidth("Plate 4|1808"), 0)
  assert.equal(imgWidth("Figure|3|440"), 0)
  assert.equal(imgWidth("left|Plate 4|1808"), 0)
  const blocks = find(Text.of([
    "![[up.jpg|right|440px]]",
    "![[up.jpg|Plate 4|1808]]",
    "![[up.jpg|Figure|3|440]]",
  ]))
  assert.deepEqual(blocks.map(b => b.px), [440, 0, 0])
})

test("Obsidian table polish: multi-line <br> editing round-trips cleanly with pipe escaping", () => {
  assert.equal(rawToEdit("Line 1<br>Line 2<br/>Line 3"), "Line 1\nLine 2\nLine 3")
  assert.equal(editToRaw("Line 1\nLine 2 | pipe\n[[Page|Label]]"), "Line 1<br>Line 2 \\| pipe<br>[[Page|Label]]")
  const doc = Text.of(["| A | B |", "| --- | --- |", "| one | two |"])
  const [t] = find(doc)
  const ch = cellWriteChange(doc, t, 0, 2, 0, "first\nsecond")
  const next = EditorState.create({doc}).update({changes: ch}).state.doc.toString()
  assert.equal(next, "| A | B |\n| --- | --- |\n| first<br>second | two |")
})

test("Obsidian table polish: reorderRowLines and reorderColumnLines preserve alignment and footer rows", () => {
  const doc = Text.of([
    "| Name | Score | Notes |",
    "| --- | ---: | :---: |",
    "| Ann | 10 | a |",
    "| Bob | 20 | b |",
    "| Carol | 30 | c |",
    "| --- | --- | --- |",
    "| Total | 60 | |",
  ])
  const [t] = find(doc)
  // Move Carol (row 4) above Ann (row 2); footer (rows 5..6) stays pinned!
  const rr = reorderRowLines(t, 4, 2)
  assert.equal(rr.first, 2)
  assert.equal(rr.last, 4)
  assert.equal(rr.insert, "| Carol | 30 | c |\n| Ann | 10 | a |\n| Bob | 20 | b |")
  // Refuses to move footer rows
  assert.equal(reorderRowLines(t, 6, 2), null)

  // Move Notes (col 2, center-aligned) to col 0 -> alignment delimiter moves too!
  const rc = reorderColumnLines(t, 2, 0)
  const lines = rc.split("\n")
  assert.equal(lines[0], "| Notes | Name | Score |")
  assert.equal(lines[1], "| :---: | --- | ---: |")
  assert.equal(lines[2], "| a | Ann | 10 |")
})

test("Obsidian table polish: serializeSelection (TSV + HTML) and atomic clearRectChanges", () => {
  const doc = Text.of([
    "| Crop | Price | Note |",
    "| --- | ---: | --- |",
    "| Oats | 12 | dry<br>good |",
    "| Barley | 18 | wet |",
  ])
  const [t] = find(doc)
  const {tsv, html} = serializeSelection(t, 0, 0, 3, 2)
  assert.equal(tsv, "Crop\tPrice\tNote\nOats\t12\tdry good\nBarley\t18\twet")
  assert.ok(html.includes("<th>Crop</th>") && html.includes("<td>dry<br>good</td>"))

  // Clear body rectangle (rows 2..3, cols 1..2) atomically without touching delimiter row or col 0.
  const ch = clearRectChanges(doc, t, 0, 2, 1, 3, 2)
  const s = EditorState.create({doc}).update({changes: ch}).state
  assert.equal(s.doc.toString(), "| Crop | Price | Note |\n| --- | ---: | --- |\n| Oats |  |  |\n| Barley |  |  |")
})


test("rows and columns stay where they are in a table with joined cells", () => {
  const [t] = find(Text.of(["| A | B | C |", "| --- | --- | --- |", "| 1 | < | 2 |", "| 3 | 4 | 5 |"]))
  assert.equal(reorderColumnLines(t, 2, 1), null)
  assert.equal(reorderRowLines(t, 2, 3), null)
})
