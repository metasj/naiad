import test from "node:test"
import assert from "node:assert/strict"
import {
  formatTimeToken,
  formatHumanTS,
  parseVideoOptions,
  formatVideoEmbed,
  clampTimeRange,
  clampVideoCrop,
  isFullVideoCrop,
  videoCropCSS,
} from "../mods/video/videdit.js"

test("parseVideoOptions and formatVideoEmbed round-trip timeline clip, flags, poster, crop, and unknown opts", () => {
  const parsed = parseVideoOptions("t=3.1,5.9", ["loop", "muted", "poster=thumb.jpg", "crop=80,45,480,270", "extra=1"])
  assert.deepEqual(parsed, {
    start: 3.1,
    end: 5.9,
    chapter: "",
    loop: true,
    muted: true,
    crop: [80, 45, 480, 270],
    poster: "thumb.jpg",
    other: ["extra=1"],
  })
  assert.equal(
    formatVideoEmbed({ file: "plough.webm", px: 480, side: "right", ...parsed }),
    "![[plough.webm#t=3.1,5.9|480|right|loop|muted|poster=thumb.jpg|crop=80,45,480,270|extra=1]]"
  )
})

test("parseVideoOptions and formatVideoEmbed support named chapter fragments without file duplication", () => {
  const parsed = parseVideoOptions("Draught Comparison", ["loop=1", "muted=0"])
  assert.equal(parsed.chapter, "Draught Comparison")
  assert.equal(parsed.start, 0)
  assert.equal(parsed.end, 0)
  assert.equal(parsed.loop, true)
  assert.equal(parsed.muted, false)
  assert.equal(
    formatVideoEmbed({ file: "plough.webm", px: 480, ...parsed }),
    "![[plough.webm#Draught Comparison|480|loop]]"
  )
})

test("clampTimeRange normalizes full-video bounds to zero and enforces start < end", () => {
  assert.deepEqual(clampTimeRange(0, 12, 12), { start: 0, end: 0 })
  assert.deepEqual(clampTimeRange(0.02, 11.98, 12), { start: 0, end: 0 })
  assert.deepEqual(clampTimeRange(3.14, 8.96, 12), { start: 3.1, end: 9 })
  assert.deepEqual(clampTimeRange(5, 4, 12), { start: 5, end: 5.1 })
  assert.equal(formatTimeToken(3.0), "3")
  assert.equal(formatTimeToken(3.5), "3.5")
  assert.equal(formatHumanTS(65.4), "1:05.4")
})

test("clampVideoCrop, isFullVideoCrop, and videoCropCSS compute consistent frame crops", () => {
  assert.deepEqual(clampVideoCrop([-10, -5, 900, 500], 640, 360, 0), [0, 0, 640, 360])
  assert.deepEqual(clampVideoCrop([80, 45, 480, 270], 640, 360, 16 / 9), [80, 45, 480, 270])
  assert.equal(isFullVideoCrop([0, 0, 640, 360], 640, 360), true)
  assert.equal(isFullVideoCrop([80, 45, 480, 270], 640, 360), false)
  assert.equal(videoCropCSS([0, 0, 640, 360], 640, 360), null)
  assert.deepEqual(videoCropCSS([160, 90, 320, 180], 640, 360), {
    width: "200.0000%",
    height: "200.0000%",
    left: "-50.0000%",
    top: "-50.0000%",
  })
})
