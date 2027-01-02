import test from "node:test"
import assert from "node:assert/strict"
import {parse, write, cleanLabel} from "../mods/boxes/rows.js"

test("linked labels remain fields and survive saving a box", () => {
  const text = [
    "> [!infobox] Club",
    "> [[Members]]: Yes",
    "> [[Members#Founders|Members: founders]]: 3",
    "> [[t:Club|Club]]: Local",
    "> Seats: 40",
    "> https://example.org",
    "> [[Members]]:not a field"
  ].join("\n")
  const {kind, rows} = parse(text)
  assert.deepEqual(rows.slice(1).map(r => [r.role, r.label, r.value]), [
    ["field", "[[Members]]", "Yes"],
    ["field", "[[Members#Founders|Members: founders]]", "3"],
    ["field", "[[t:Club|Club]]", "Local"],
    ["field", "Seats", "40"],
    ["wide", "", "https://example.org"],
    ["wide", "", "[[Members]]:not a field"]
  ])
  assert.equal(write(kind, rows.map(r => r.role=="field"?{...r,label:cleanLabel(r.label)}:r)), text)
})

test("cleanLabel preserves complete linked labels and cleans ordinary labels as before", () => {
  assert.equal(cleanLabel("  [[A  B|words: more]]  "), "[[A  B|words: more]]")
  assert.equal(cleanLabel("  Label [1]: data "), "Label 1 data")
  assert.equal(cleanLabel("[[Broken"), "Broken")
})
