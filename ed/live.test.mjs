import test from "node:test"
import assert from "node:assert/strict"
import { ChangeSet, Text } from "@codemirror/state"
import { LiveOTClient } from "../mods/live/live.js"

test("LiveOTClient converges concurrent edits including emoji surrogate pairs on 409 rebase", () => {
  const initDoc = Text.of(["Hello 😀 world"])
  let serverDoc = initDoc
  const steps = []

  const a = new LiveOTClient(ChangeSet, 0, "ann")
  const b = new LiveOTClient(ChangeSet, 0, "bob")
  let docA = initDoc
  let docB = initDoc

  // Both edit concurrently at version 0: Ann inserts prefix, Bob replaces "world" -> "Naiad".
  const chA = ChangeSet.of([{ from: 0, to: 0, insert: ">> " }], docA.length)
  docA = chA.apply(docA)
  a.localEdit(chA)

  const chB = ChangeSet.of([{ from: 9, to: 14, insert: "Naiad" }], docB.length)
  docB = chB.apply(docB)
  b.localEdit(chB)

  // Ann's push arrives first at server (v0 -> v1).
  const pA = a.nextToSend()
  assert.equal(pA.version, 0)
  serverDoc = ChangeSet.fromJSON(pA.changes).apply(serverDoc)
  const step1 = { v: 1, clientID: pA.clientID, changes: pA.changes }
  steps.push(step1)
  a.ack(1)

  // Bob's push at v0 hits 409 with missing [step1]; Bob rebases and retries at v1 -> v2.
  const pB1 = b.nextToSend()
  assert.equal(pB1.version, 0)
  const applyToB = b.handleConflict([step1])
  if (applyToB) docB = applyToB.apply(docB)

  const pB2 = b.nextToSend()
  assert.equal(pB2.version, 1)
  serverDoc = ChangeSet.fromJSON(pB2.changes).apply(serverDoc)
  const step2 = { v: 2, clientID: pB2.clientID, changes: pB2.changes }
  steps.push(step2)
  b.ack(2)

  // Ann receives step2 over SSE.
  const applyToA = a.receiveSteps([step2])
  if (applyToA) docA = applyToA.apply(docA)

  assert.equal(serverDoc.toString(), ">> Hello 😀 Naiad")
  assert.equal(docA.toString(), serverDoc.toString())
  assert.equal(docB.toString(), serverDoc.toString())
})

test("LiveOTClient handles SSE self-echo before HTTP ACK without double-applying", () => {
  const initDoc = Text.of(["abc"])
  const a = new LiveOTClient(ChangeSet, 0, "ann")
  const ch = ChangeSet.of([{ from: 3, to: 3, insert: "def" }], initDoc.length)
  a.localEdit(ch)
  const p = a.nextToSend()
  // SSE arrives with our own clientID before HTTP response completes.
  const delta = a.receiveSteps([{ v: 1, clientID: "ann", changes: p.changes }])
  assert.equal(delta, null)
  assert.equal(a.version, 1)
  assert.equal(a.inflight, null)
})
