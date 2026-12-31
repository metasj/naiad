import test from "node:test"
import assert from "node:assert/strict"
import {
  parseVttPageTitle,
  parseVttTime,
  formatVttTime,
  parseVttBlocks,
  activeCueAt,
  cueAtLine,
  formatCueBlock,
  replaceCueTiming,
  stripFrontmatterToVtt,
} from "../mods/video/vttedit.js"

test("parseVttPageTitle detects video/audio caption and chapter pages cleanly", () => {
  assert.deepEqual(parseVttPageTitle("plough-doc.webm.en.vtt"), {
    media: "plough-doc.webm", ext: "webm", kind: "captions", lang: "en", format: "vtt", isAudio: false,
  })
  assert.deepEqual(parseVttPageTitle("plough-doc.webm.chapters.vtt"), {
    media: "plough-doc.webm", ext: "webm", kind: "chapters", lang: "", format: "vtt", isAudio: false,
  })
  assert.deepEqual(parseVttPageTitle("interview.ogg.fr-ca.srt"), {
    media: "interview.ogg", ext: "ogg", kind: "captions", lang: "fr-ca", format: "srt", isAudio: true,
  })
  assert.equal(parseVttPageTitle("Regular Page"), null)
  assert.equal(parseVttPageTitle("notes.txt"), null)
})

test("parseVttTime and formatVttTime handle HH:MM:SS.mmm, MM:SS.mmm, and SRT commas", () => {
  assert.equal(parseVttTime("00:01:02.500"), 62.5)
  assert.equal(parseVttTime("01:02,250"), 62.25)
  assert.equal(formatVttTime(62.5), "00:01:02.500")
  assert.equal(formatVttTime(3661.005), "01:01:01.005")
})

test("parseVttBlocks maps cue blocks with 1-indexed line numbers across frontmatter and IDs", () => {
  const doc = [
    "---",
    "status: draft",
    "---",
    "WEBVTT",
    "",
    "cue-1",
    "00:00:00.200 --> 00:00:05.900",
    "In 1763, James Small designed the swing plough.",
    "",
    "00:00:06.250 --> 00:00:11.600",
    "Line one",
    "Line two",
  ].join("\n")

  const cues = parseVttBlocks(doc)
  assert.equal(cues.length, 2)
  assert.deepEqual(cues[0], {
    index: 0, start: 0.2, end: 5.9, startLine: 6, timingLine: 7, endLine: 8,
    text: "In 1763, James Small designed the swing plough.",
  })
  assert.deepEqual(cues[1], {
    index: 1, start: 6.25, end: 11.6, startLine: 10, timingLine: 10, endLine: 12,
    text: "Line one\nLine two",
  })

  assert.equal(activeCueAt(cues, 3.0).index, 0)
  assert.equal(activeCueAt(cues, 6.0), null)
  assert.equal(activeCueAt(cues, 8.5).index, 1)
  assert.equal(cueAtLine(cues, 7).index, 0)
  assert.equal(cueAtLine(cues, 11).index, 1)
  assert.equal(cueAtLine(cues, 4), null)
})

test("formatCueBlock, replaceCueTiming, and stripFrontmatterToVtt normalize SRT/frontmatter cleanly", () => {
  assert.equal(formatCueBlock(6.25, 9.5, "Hello"), "00:00:06.250 --> 00:00:09.500\nHello")
  assert.equal(
    replaceCueTiming("00:00:06.250 --> 00:00:11.600 align:start", 7.0, null),
    "00:00:07.000 --> 00:00:11.600 align:start",
  )
  assert.equal(
    replaceCueTiming("00:00:06.250 --> 00:00:11.600", null, 10.2),
    "00:00:06.250 --> 00:00:10.200",
  )
  const vtt = stripFrontmatterToVtt("---\nstatus: draft\n---\n1\n00:00:01,000 --> 00:00:03,500\nHi\n")
  assert.ok(vtt.startsWith("WEBVTT\n\n"))
  assert.ok(vtt.includes("00:00:01.000 --> 00:00:03.500"))
  assert.ok(!vtt.includes("status: draft"))
})
