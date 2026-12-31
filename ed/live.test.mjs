import test from "node:test"
import assert from "node:assert/strict"
import { ChangeSet, EditorState, Text, Transaction } from "@codemirror/state"
import { history, undo } from "@codemirror/commands"
import { LiveOTClient, RecentStepLog } from "../mods/live/live.js"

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

test("Separate per-editor CM6 undo stacks isolate Ann's undo from Bob's remote edits", () => {
  let stateA = EditorState.create({ doc: "Line 1\nLine 2\n", extensions: [history()] })
  let stateB = EditorState.create({ doc: "Line 1\nLine 2\n", extensions: [history()] })

  // Ann pastes a confusing block at the top.
  const trAnn = stateA.update({ changes: { from: 0, insert: "CONFUSING PASTE\n" } })
  stateA = trAnn.state
  // Bob receives Ann's paste as a remote step (addToHistory: false).
  stateB = stateB.update({ changes: trAnn.changes, annotations: Transaction.addToHistory.of(false) }).state

  // Bob appends a new line at the bottom.
  const trBob = stateB.update({ changes: { from: stateB.doc.length, insert: "- Bob's bullet\n" } })
  stateB = trBob.state
  // Ann receives Bob's bullet as a remote step (addToHistory: false).
  stateA = stateA.update({ changes: trBob.changes, annotations: Transaction.addToHistory.of(false) }).state

  // Ann presses Undo -> ONLY Ann's paste is undone; Bob's bullet stays intact!
  undo({ state: stateA, dispatch: tr => { stateA = tr.state } })
  assert.equal(stateA.doc.toString(), "Line 1\nLine 2\n- Bob's bullet\n")

  // Bob presses Undo on his own editor -> ONLY Bob's bullet is undone; Ann's paste stays in Bob's view until synced!
  undo({ state: stateB, dispatch: tr => { stateB = tr.state } })
  assert.equal(stateB.doc.toString(), "CONFUSING PASTE\nLine 1\nLine 2\n")
})

test("RecentStepLog lets Bob cleanly revert Ann's earlier paste while preserving Bob's later edits", () => {
  let doc = Text.of(["## Ideas", "", "- Seed"])
  const log = new RecentStepLog(15)

  // Step 1: Ann pastes a noisy paragraph after heading.
  const paste = ChangeSet.of([{ from: 10, to: 10, insert: "NOISY PASTE\n\n" }], doc.length)
  const entryAnn = log.record("ann", paste, doc, "paste")
  doc = paste.apply(doc)

  // Step 2: Bob appends a good idea at the bottom.
  const bobAdd = ChangeSet.of([{ from: doc.length, to: doc.length, insert: "\n- Bob's good idea" }], doc.length)
  log.record("bob", bobAdd, doc)
  doc = bobAdd.apply(doc)
  assert.equal(doc.toString(), "## Ideas\n\nNOISY PASTE\n\n- Seed\n- Bob's good idea")

  // Bob reverts Ann's paste from Recent edits -> Ann's paste vanishes, Bob's later bullet stays!
  const inv = log.takeRevert(entryAnn.id)
  assert.ok(inv && !inv.empty)
  doc = inv.apply(doc)
  assert.equal(doc.toString(), "## Ideas\n\n- Seed\n- Bob's good idea")
  // Re-taking the same revert entry is a no-op.
  assert.equal(log.takeRevert(entryAnn.id), null)
})

test("RecentStepLog handles concurrent double-revert cleanly without corrupting text", () => {
  let doc = Text.of(["Header\nBody"])
  const logA = new RecentStepLog(15)
  const logB = new RecentStepLog(15)

  // Ann inserts a noisy sentence; both record it.
  const paste = ChangeSet.of([{ from: 7, to: 7, insert: "NOISE\n" }], doc.length)
  const eA = logA.record("ann", paste, doc)
  const eB = logB.record("ann", paste, doc)
  doc = paste.apply(doc)

  // Bob reverts Ann's insert first; Ann receives Bob's revert step before trying to revert too.
  const invB = logB.takeRevert(eB.id)
  logA.record("bob", invB, doc)
  doc = invB.apply(doc)
  assert.equal(doc.toString(), "Header\nBody")

  // Ann's mapped inverse for her original insert is now empty -> takeRevert returns null!
  assert.equal(logA.takeRevert(eA.id), null)
})
