import test from "node:test"
import assert from "node:assert/strict"
import {
  parseTransformOptions,
  formatTransformOptions,
  transformedSize,
  clampCrop,
  isFullCrop,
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
