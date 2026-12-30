import test from "node:test"
import assert from "node:assert/strict"
import {
  parseTransformOptions,
  formatTransformOptions,
  transformedSize,
  clampCrop,
  isFullCrop,
  suggestDerivedName,
  formatDerivedPage, updateDerivedPage,
} from "../mods/images/imgedit.js"

test("parseTransformOptions and formatTransformOptions preserve canonical order and unknown options", () => {
  const parsed = parseTransformOptions(["crop=120,80,900,600", "foo=bar", "flip=h", "turn=90", "Plate 4"])
  assert.deepEqual(parsed, {
    turn: 90,
    flip: "h",
    crop: [120, 80, 900, 600],
    other: ["foo=bar", "Plate 4"],
  })
  assert.deepEqual(formatTransformOptions(parsed), [
    "turn=90",
    "flip=h",
    "crop=120,80,900,600",
    "foo=bar",
    "Plate 4",
  ])
  // Defaults (turn=0, flip="", full crop=null) are omitted.
  assert.deepEqual(formatTransformOptions({ turn: 0, flip: "", crop: null, other: ["Plate 4"] }), ["Plate 4"])
})

test("parseTransformOptions ignores invalid turns, flips, and negative/zero crops", () => {
  const parsed = parseTransformOptions(["turn=45", "flip=x", "crop=-1,0,10,10", "crop=0,0,0,10"])
  assert.deepEqual(parsed, { turn: 0, flip: "", crop: null, other: [] })
})

test("transformedSize swaps dimensions on 90/270 and keeps on 0/180", () => {
  assert.deepEqual(transformedSize(1200, 800, 0), { w: 1200, h: 800 })
  assert.deepEqual(transformedSize(1200, 800, 90), { w: 800, h: 1200 })
  assert.deepEqual(transformedSize(1200, 800, 180), { w: 1200, h: 800 })
  assert.deepEqual(transformedSize(1200, 800, 270), { w: 800, h: 1200 })
})

test("clampCrop enforces bounds, minimum size, and aspect ratio", () => {
  assert.deepEqual(clampCrop([-10, -5, 500, 300], 400, 300, 0), [0, 0, 400, 300])
  assert.deepEqual(clampCrop([350, 250, 200, 200], 400, 300, 1), [200, 100, 200, 200])
  assert.deepEqual(clampCrop([5, 5, 2, 2], 400, 300, 0), [5, 5, 16, 16])
  assert.equal(isFullCrop([0, 0, 400, 300], 400, 300), true)
  assert.equal(isFullCrop([10, 0, 390, 300], 400, 300), false)
})

test("suggestDerivedName and formatDerivedPage produce canonical derived file markdown", () => {
  assert.equal(suggestDerivedName("Plough.jpg"), "Plough crop.jpg")
  assert.equal(suggestDerivedName("Plough crop.jpg"), "Plough crop 2.jpg")
  assert.equal(suggestDerivedName("Plough crop 2.png"), "Plough crop 3.png")
  const md = formatDerivedPage({
    title: "Plough detail.jpg",
    from: "Plough.jpg",
    turn: 90,
    flip: "h",
    crop: [10, 20, 300, 200],
  })
  assert.ok(md.includes("from: Plough.jpg\nturn: 90\nflip: h\ncrop: 10,20,300,200"))
  assert.ok(md.includes("![[Plough detail.jpg]]"))
  assert.ok(md.includes("[[Plough.jpg]]"))
})

test("updateDerivedPage changes the steps and keeps what editors wrote", () => {
  const page = "---\ntype: file\ntags: [maps]\nfrom: Plough.jpg\nturn: 90\ncrop: 1,2,30,40\ncredit: Ann\n---\n# Plough detail.jpg\n\nA description.\n\n- **Steps:** `turn=90|crop=1,2,30,40`\n"
  assert.equal(updateDerivedPage(page, { flip: "h", crop: [5, 6, 70, 80] }),
    "---\ntype: file\ntags: [maps]\nfrom: Plough.jpg\nflip: h\ncrop: 5,6,70,80\ncredit: Ann\n---\n# Plough detail.jpg\n\nA description.\n\n- **Steps:** `flip=h|crop=5,6,70,80`\n")
  assert.equal(updateDerivedPage(page, {}), null)
  assert.equal(updateDerivedPage("No head\n", { turn: 90 }), null)
})
