import test from "node:test"
import assert from "node:assert/strict"
import { ChangeSet, Compartment, EditorState, StateEffect, StateField, Text, Transaction } from "@codemirror/state"
import { history, undo } from "@codemirror/commands"
import { LiveOTClient, RecentStepLog, backupDraftBeforeJoin, offerDraftBackup, startLiveSession } from "../mods/live/live.js"
import { cut } from "./format.js"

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

// ---- Dedicated regression tests for PR #13 review points 13.7, 13.8, and 13.10

test("13.7 LiveOTClient.rejectInflight keeps unsent edits queued so Save cannot drop refused text", () => {
  const initDoc = Text.of(["base"])
  const c = new LiveOTClient(ChangeSet, 0, "ann")
  const ch = ChangeSet.of([{ from: 4, to: 4, insert: " refused text" }], initDoc.length)
  c.localEdit(ch)
  const sent = c.nextToSend()
  assert.equal(sent.seq, 1)
  assert.equal(c.hasUnsent(), true)

  // Server returns 403/400 refusal: rejectInflight moves inflight back to pending.
  c.rejectInflight(sent.seq)
  assert.equal(c.inflight, null)
  assert.equal(c.hasUnsent(), true)

  // User fixes text (adds another edit) and retries -> gets fresh seq=2 with composed changes.
  const ch2 = ChangeSet.of([{ from: 17, to: 17, insert: " ok" }], 17)
  c.localEdit(ch2)
  const retry = c.nextToSend()
  assert.equal(retry.seq, 2)
  assert.equal(ChangeSet.fromJSON(retry.changes).apply(initDoc).toString(), "base refused text ok")
})

test("13.8 backupDraftBeforeJoin stores unsaved text under a separate key without clobbering draft:<path>", () => {
  const store = new Map()
  const fakeStorage = {
    getItem: k => (store.has(k) ? store.get(k) : null),
    setItem: (k, v) => store.set(k, String(v)),
    removeItem: k => store.delete(k),
  }
  fakeStorage.setItem("draft:/w/Farm", JSON.stringify({ base: "3", text: "original draft" }))
  const bk = backupDraftBeforeJoin(fakeStorage, "/w/Farm", "3", "my unsaved paragraphs")
  assert.equal(bk, "draft-backup:/w/Farm")
  const saved = JSON.parse(fakeStorage.getItem("draft-backup:/w/Farm"))
  assert.equal(saved.base, "3")
  assert.equal(saved.text, "my unsaved paragraphs")
  // Original draft key untouched until caller cleans it.
  assert.equal(JSON.parse(fakeStorage.getItem("draft:/w/Farm")).text, "original draft")
})

test("13.10a late HTTP ack never lowers version when own step and Bob's step already arrived via SSE", () => {
  const initDoc = Text.of(["base"])
  let docA = initDoc
  const a = new LiveOTClient(ChangeSet, 0, "ann")

  const chA = ChangeSet.of([{ from: 4, to: 4, insert: "A" }], docA.length)
  docA = chA.apply(docA)
  a.localEdit(chA)
  const pA = a.nextToSend() // seq 1 at v0

  // Own step 1 AND Bob's step 2 arrive over SSE BEFORE Ann's HTTP response!
  const step1 = { v: 1, clientID: "ann", seq: pA.seq, changes: pA.changes }
  const step2 = { v: 2, clientID: "bob", seq: 1, changes: ChangeSet.of([{ from: 5, to: 5, insert: "B" }], 5).toJSON() }

  const d1 = a.receiveSteps([step1])
  assert.equal(d1, null)
  const d2 = a.receiveSteps([step2])
  assert.ok(d2)
  docA = d2.apply(docA)
  assert.equal(a.version, 2)
  assert.equal(docA.toString(), "baseAB")

  // Now the late HTTP ACK for v1 arrives: must NOT lower version from 2 to 1!
  a.ack(1, pA.seq)
  assert.equal(a.version, 2)

  // Receiving step2 again must be a no-op (never "Mismatched change set lengths")!
  assert.equal(a.receiveSteps([step2]), null)
  assert.equal(docA.toString(), "baseAB")
})

test("13.10b lost HTTP response retries with same seq and never duplicates text ('baseA', never 'baseAA')", () => {
  const initDoc = Text.of(["base"])
  let serverDoc = initDoc
  const serverSeen = new Map()
  const serverSteps = []

  const serverPush = (payload) => {
    const key = `${payload.clientID}:${payload.seq}`
    if (serverSeen.has(key)) {
      return { status: 200, body: { version: serverSeen.get(key), seq: payload.seq, duplicate: true } }
    }
    if (payload.version !== serverSteps.length) {
      return { status: 409, body: { version: serverSteps.length, steps: serverSteps.slice(payload.version) } }
    }
    serverDoc = ChangeSet.fromJSON(payload.changes).apply(serverDoc)
    const v = serverSteps.length + 1
    serverSeen.set(key, v)
    const st = { v, clientID: payload.clientID, seq: payload.seq, changes: payload.changes }
    serverSteps.push(st)
    return { status: 200, body: { version: v, seq: payload.seq } }
  }

  let docA = initDoc
  const a = new LiveOTClient(ChangeSet, 0, "ann")
  const chA = ChangeSet.of([{ from: 4, to: 4, insert: "A" }], docA.length)
  docA = chA.apply(docA)
  a.localEdit(chA)

  // First push succeeds on server, but HTTP response is LOST before client receives it!
  const p1 = a.nextToSend()
  const lostResp = serverPush(p1)
  assert.equal(lostResp.status, 200)
  assert.equal(serverDoc.toString(), "baseA")

  // Client observes network error and retries with the EXACT same seq.
  a.onNetworkError(p1.seq)
  const retry = a.nextToSend()
  assert.equal(retry.seq, p1.seq)
  const resp2 = serverPush(retry)
  assert.equal(resp2.status, 200)
  assert.equal(resp2.body.duplicate, true)
  a.ack(resp2.body.version, retry.seq)

  // Even if the SSE echo of step 1 arrives later, client recognizes seq=1 and does NOT apply it again.
  const lateEcho = a.receiveSteps([serverSteps[0]])
  assert.equal(lateEcho, null)
  assert.equal(serverDoc.toString(), "baseA")
  assert.equal(docA.toString(), "baseA")
})

test("13.10c SSE gap sets needsSync instead of applying over missing step, then catch-up converges", () => {
  const initDoc = Text.of(["base"])
  let docA = initDoc
  const a = new LiveOTClient(ChangeSet, 0, "ann")

  const step1 = { v: 1, clientID: "bob", seq: 1, changes: ChangeSet.of([{ from: 4, to: 4, insert: "1" }], 4).toJSON() }
  const step2 = { v: 2, clientID: "bob", seq: 2, changes: ChangeSet.of([{ from: 5, to: 5, insert: "2" }], 5).toJSON() }

  // Step 1 was dropped on SSE and step 2 arrives alone -> must NOT apply over gap!
  const badDelta = a.receiveSteps([step2])
  assert.equal(badDelta, null)
  assert.equal(a.needsSync, true)
  assert.equal(a.version, 0)

  // Catch-up fetch returns [step1, step2] -> both apply cleanly and clear needsSync.
  const catchUp = a.receiveSteps([step1, step2])
  assert.ok(catchUp)
  docA = catchUp.apply(docA)
  assert.equal(a.needsSync, false)
  assert.equal(a.version, 2)
  assert.equal(docA.toString(), "base12")
})

test("13.10d 3-editor randomized chaos test (random delays, dropped ACKs, dropped SSE, duplicate retries) converges 100%", () => {
  // Deterministic PRNG (mulberry32) so failures are 100% reproducible.
  let seed = 0x1310cafe
  const rand = () => {
    seed = (seed + 0x6d2b79f5) | 0
    let t = Math.imul(seed ^ (seed >>> 15), 1 | seed)
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296
  }

  let serverDoc = Text.of(["Start line", "Middle line", "End line"])
  const serverSteps = []
  const serverSeen = new Map()

  const clients = ["ann", "bob", "carol"].map(id => ({
    id,
    ot: new LiveOTClient(ChangeSet, 0, id),
    doc: serverDoc,
    inFlightHTTP: null, // delayed response or network drop
    sseQueue: [],       // delayed SSE events (some randomly dropped!)
  }))

  const serverPush = (payload) => {
    const key = `${payload.clientID}:${payload.seq}`
    if (serverSeen.has(key)) {
      return { status: 200, body: { version: serverSeen.get(key), seq: payload.seq, duplicate: true } }
    }
    if (payload.version !== serverSteps.length) {
      return { status: 409, body: { version: serverSteps.length, steps: serverSteps.slice(payload.version) } }
    }
    serverDoc = ChangeSet.fromJSON(payload.changes).apply(serverDoc)
    const v = serverSteps.length + 1
    serverSeen.set(key, v)
    const st = { v, clientID: payload.clientID, seq: payload.seq, changes: payload.changes }
    serverSteps.push(st)
    // Enqueue SSE for all clients, randomly dropping 25% of SSE frames to force gap catch-up!
    for (const c of clients) {
      if (rand() > 0.25) c.sseQueue.push(st)
    }
    return { status: 200, body: { version: v, seq: payload.seq } }
  }

  const catchUp = (c) => {
    const missing = serverSteps.slice(c.ot.version)
    const delta = c.ot.receiveSteps(missing)
    if (delta) c.doc = delta.apply(c.doc)
  }

  const words = ["ox", "clay", "plough", "field", "\n", " 😀", "42", "—"]

  for (let tick = 0; tick < 300; tick++) {
    // 1. Occasionally produce a random local edit on a random editor (first 160 ticks).
    if (tick < 160 && rand() < 0.7) {
      const c = clients[Math.floor(rand() * clients.length)]
      const len = c.doc.length
      const from = Math.floor(rand() * (len + 1))
      const del = Math.min(len - from, rand() < 0.35 ? Math.floor(rand() * 5) : 0)
      const ins = rand() < 0.8 ? words[Math.floor(rand() * words.length)] : ""
      if (del > 0 || ins.length > 0) {
        const ch = ChangeSet.of([{ from, to: from + del, insert: ins }], len)
        c.doc = ch.apply(c.doc)
        c.ot.localEdit(ch)
      }
    }

    // 2. Start HTTP pushes for idle clients with unsent edits.
    for (const c of clients) {
      if (!c.inFlightHTTP) {
        const payload = c.ot.nextToSend()
        if (payload) {
          // 20% chance the request arrives at server but the HTTP response is lost!
          const resp = serverPush(payload)
          const dropResp = rand() < 0.20
          c.inFlightHTTP = { payload, resp, dropResp, deliverAt: tick + 1 + Math.floor(rand() * 4) }
        }
      }
    }

    // 3. Deliver delayed SSE frames (sometimes before HTTP ACKs!).
    for (const c of clients) {
      while (c.sseQueue.length && rand() < 0.6) {
        const st = c.sseQueue.shift()
        const delta = c.ot.receiveSteps([st])
        if (delta) c.doc = delta.apply(c.doc)
        if (c.ot.needsSync) catchUp(c)
      }
    }

    // 4. Deliver delayed HTTP responses (or trigger network drop -> idempotent retry).
    for (const c of clients) {
      if (c.inFlightHTTP && tick >= c.inFlightHTTP.deliverAt) {
        const { payload, resp, dropResp } = c.inFlightHTTP
        c.inFlightHTTP = null
        if (dropResp) {
          c.ot.onNetworkError(payload.seq)
        } else if (resp.status === 200) {
          c.ot.ack(resp.body.version, payload.seq)
        } else if (resp.status === 409) {
          const delta = c.ot.handleConflict(resp.body.steps)
          if (delta) c.doc = delta.apply(c.doc)
          if (c.ot.needsSync) catchUp(c)
        }
      }
    }
  }

  // Drain any remaining pushes & SSE catch-up so all 3 editors settle cleanly.
  for (let drain = 0; drain < 60; drain++) {
    for (const c of clients) {
      if (c.inFlightHTTP) {
        const { payload, resp } = c.inFlightHTTP
        c.inFlightHTTP = null
        if (resp.status === 200) c.ot.ack(resp.body.version, payload.seq)
        else if (resp.status === 409) {
          const delta = c.ot.handleConflict(resp.body.steps)
          if (delta) c.doc = delta.apply(c.doc)
        }
      }
      const p = c.ot.nextToSend()
      if (p) {
        const resp = serverPush(p)
        if (resp.status === 200) c.ot.ack(resp.body.version, p.seq)
        else if (resp.status === 409) {
          const delta = c.ot.handleConflict(resp.body.steps)
          if (delta) c.doc = delta.apply(c.doc)
        }
      }
      catchUp(c)
    }
  }

  assert.ok(serverSteps.length > 50, `expected >50 applied steps, got ${serverSteps.length}`)
  for (const c of clients) {
    assert.equal(c.ot.hasUnsent(), false, `${c.id} still had unsent edits`)
    assert.equal(c.ot.version, serverSteps.length, `${c.id} version mismatch`)
    assert.equal(c.doc.toString(), serverDoc.toString(), `${c.id} diverged from server!`)
  }
})

// ---- Minimal DOM / Editor / Fetch harness for testing startLiveSession (13.5, 13.6, 13.7, 13.8)

function makeSessionHarness({ pathname, initialPage, initialRev = "1", fetchImpl, confirmImpl = () => true }) {
  const storageMap = new Map()
  const localStorage = {
    getItem: k => (storageMap.has(k) ? storageMap.get(k) : null),
    setItem: (k, v) => storageMap.set(k, String(v)),
    removeItem: k => storageMap.delete(k),
  }

  const mkEl = (tag = "div") => ({
    tag,
    className: "",
    textContent: "",
    hidden: false,
    children: [],
    style: { setProperty() {} },
    append(...xs) { this.children.push(...xs) },
    replaceChildren(...xs) { this.children = [...xs] },
    before() {},
    remove() {},
    scrollIntoView() {},
  })
  const detailsEl = mkEl("details")
  const cmEl = mkEl("div")
  const listeners = new Map()
  const form = {
    elements: { base: { value: String(initialRev) } },
    addEventListener(ev, fn, cap) { listeners.set(`${ev}:${!!cap}`, fn) },
    removeEventListener(ev, fn, cap) { if (listeners.get(`${ev}:${!!cap}`) === fn) listeners.delete(`${ev}:${!!cap}`) },
    dispatchSubmit() {
      let prevented = false, stopped = false
      const ev = { preventDefault() { prevented = true }, stopImmediatePropagation() { stopped = true } }
      const fn = listeners.get("submit:true")
      if (fn) fn(ev)
      return { prevented, stopped }
    },
  }

  const liveCompartment = new Compartment()
  const activeListeners = new Set()
  const EditorView = {
    decorations: { from: () => [] },
    updateListener: { of: fn => ({ __liveListener: fn }) },
  }
  const origReconf = liveCompartment.reconfigure.bind(liveCompartment)
  liveCompartment.reconfigure = exts => {
    activeListeners.clear()
    const list = Array.isArray(exts) ? exts : [exts]
    for (const x of list) {
      if (x && typeof x.__liveListener === "function") activeListeners.add(x.__liveListener)
    }
    return origReconf([])
  }
  const Decoration = {
    none: { map() { return this } },
    mark: () => ({ range: (from, to) => ({ from, to, startSide: 0 }) }),
    widget: () => ({ range: pos => ({ from: pos, to: pos, startSide: 1 }) }),
    set: () => Decoration.none,
  }
  class WidgetType {}

  let [head, body] = cut(initialPage)
  let dirty = false
  let cleanCount = 0
  const key = "draft:" + pathname
  let state = EditorState.create({ doc: body, extensions: [liveCompartment.of([])] })
  const view = {
    get state() { return state },
    dispatch(spec) {
      const startState = state
      const tr = state.update(spec)
      state = tr.state
      if (tr.docChanged) dirty = true
      for (const fn of activeListeners) {
        fn({ docChanged: tr.docChanged, selectionSet: tr.selection != null, transactions: [tr], startState, state })
      }
    },
    focus() {},
  }
  const ed = {
    form,
    key,
    view,
    status: { textContent: "" },
    get dirty() { return dirty },
    get head() { return head },
    get cleanCount() { return cleanCount },
    text: () => head + state.doc.toString(),
    clean() { dirty = false; cleanCount++; localStorage.removeItem(key) },
    touch() { dirty = true },
    put(base, t) {
      const [h, b] = cut(t)
      form.elements.base.value = String(base)
      head = h
      view.dispatch({ changes: { from: 0, to: state.doc.length, insert: b } })
    },
  }

  const CM = { ChangeSet, StateEffect, StateField, Transaction, EditorView, Decoration, WidgetType, undo: null, redo: null, liveCompartment }
  const events = {}
  class FakeEventSource {
    addEventListener(name, fn) { events[name] = fn }
    close() {}
  }

  const prev = {
    document: globalThis.document,
    window: globalThis.window,
    location: globalThis.location,
    localStorage: globalThis.localStorage,
    fetch: globalThis.fetch,
    EventSource: globalThis.EventSource,
    confirm: globalThis.confirm,
  }
  globalThis.document = {
    createElement: mkEl,
    getElementById: id => (id === "cm" ? cmEl : id === "details" ? detailsEl : null),
  }
  globalThis.window = { addEventListener() {} }
  globalThis.location = { pathname }
  globalThis.localStorage = localStorage
  globalThis.fetch = fetchImpl
  globalThis.EventSource = FakeEventSource
  globalThis.confirm = confirmImpl

  const restore = () => { Object.assign(globalThis, prev) }
  return { ed, CM, form, events, localStorage, storageMap, detailsEl, restore }
}

test("13.5 section room intercepts form submit (Save/Ctrl+S) and Leave restores full page text with base rev", async () => {
  const fullPage = "# Plan\n\nIntro paragraph.\n\n## Ideas\n\n- Seed\n\n## Notes\n\nKeep these notes.\n"
  const sectionText = "## Ideas\n\n- Seed\n\n"
  let saveCalls = 0
  const h = makeSessionHarness({
    pathname: "/w/Plan",
    initialPage: fullPage,
    initialRev: "4",
    fetchImpl: async (url) => {
      if (url === "/s/live/start") {
        return { ok: true, json: async () => ({ key: "plan#ideas", page: "Plan", section: "Ideas", version: 0, text: sectionText, baseRev: 4, created: true, authors: ["ann"], cursors: [], me: "ann", color: "#1a5fb4" }) }
      }
      if (url === "/s/live/save") {
        saveCalls++
        return { ok: true, json: async () => ({ rev: 5, page: "Plan", section: "Ideas", closed: false }) }
      }
      if (url === "/w/Plan?raw") {
        return { ok: true, headers: { get: k => (k === "ETag" ? '"5"' : null) }, text: async () => fullPage }
      }
      return { ok: true, status: 204, json: async () => ({}) }
    },
  })
  try {
    const sess = await startLiveSession({ ed: h.ed, CM: h.CM, page: "Plan", section: "Ideas" })
    assert.ok(sess)
    // While live, the editor shows ONLY the section, and submitting the normal form (Publish / Ctrl+S)
    // is intercepted and routed to /s/live/save instead of overwriting the full page!
    assert.equal(h.ed.view.state.doc.toString(), sectionText)
    const sub = h.form.dispatchSubmit()
    assert.equal(sub.prevented, true)
    assert.equal(sub.stopped, true)
    await new Promise(r => setTimeout(r, 10))
    assert.equal(saveCalls, 1)

    // Clicking Leave restores the FULL page text (including Intro & ## Notes) and latest rev!
    await sess.leave()
    assert.equal(h.form.elements.base.value, "5")
    assert.equal(h.ed.text(), fullPage)
    assert.ok(h.ed.text().includes("Intro paragraph.") && h.ed.text().includes("Keep these notes."))
  } finally {
    h.restore()
  }
})

test("13.6 whole-page room on a page with YAML frontmatter never doubles the --- head", async () => {
  const pageWithHead = "---\ntags: [farm]\ncredit: Ann\n---\n# Plough\n\nBody text.\n"
  const h = makeSessionHarness({
    pathname: "/w/Plough",
    initialPage: pageWithHead,
    initialRev: "2",
    fetchImpl: async (url) => {
      if (url === "/s/live/start") {
        return { ok: true, json: async () => ({ key: "plough", page: "Plough", section: "", version: 0, text: pageWithHead, baseRev: 2, created: true, authors: ["ann"], cursors: [], me: "ann", color: "#1a5fb4" }) }
      }
      if (url === "/w/Plough?raw") {
        return { ok: true, headers: { get: k => (k === "ETag" ? '"2"' : null) }, text: async () => pageWithHead }
      }
      return { ok: true, status: 204, json: async () => ({}) }
    },
  })
  try {
    const sess = await startLiveSession({ ed: h.ed, CM: h.CM, page: "Plough" })
    assert.ok(sess)
    // #meta head was cleared before loading full text into CodeMirror, so ed.text() has ONE frontmatter block!
    assert.equal(h.ed.head, "")
    assert.equal(h.ed.text(), pageWithHead)
    assert.equal((h.ed.text().match(/^---$/gm) || []).length, 2)

    // After Leave, ed.put splits frontmatter back into #meta and body cleanly -> still ONE frontmatter block!
    await sess.leave()
    assert.equal(h.ed.text(), pageWithHead)
    assert.equal((h.ed.text().match(/^---$/gm) || []).length, 2)
  } finally {
    h.restore()
  }
})

test("13.7 client surfaces server push refusal, keeps draft backup, and blocks Save while unsent", async () => {
  const page = "Seed text\n"
  let saveCalls = 0
  const h = makeSessionHarness({
    pathname: "/w/Refusal",
    initialPage: page,
    initialRev: "1",
    fetchImpl: async (url) => {
      if (url === "/s/live/start") {
        return { ok: true, json: async () => ({ key: "refusal", page: "Refusal", section: "", version: 0, text: page, baseRev: 1, created: true, authors: ["fresh"], cursors: [], me: "fresh", color: "#1a5fb4" }) }
      }
      if (url === "/s/live/push") {
        return { ok: false, status: 403, text: async () => "Not saved: a new account can add 3 links to other sites." }
      }
      if (url === "/s/live/save") {
        saveCalls++
        return { ok: true, json: async () => ({ rev: 2 }) }
      }
      return { ok: true, status: 204, json: async () => ({}) }
    },
  })
  try {
    const sess = await startLiveSession({ ed: h.ed, CM: h.CM, page: "Refusal" })
    const cleanAfterJoin = h.ed.cleanCount
    // Type an edit that the server refuses with 403.
    h.ed.view.dispatch({ changes: { from: h.ed.view.state.doc.length, insert: "https://a.x https://b.x https://c.x https://d.x" } })
    await new Promise(r => setTimeout(r, 20))

    assert.match(h.ed.status.textContent, /3 links/)
    assert.ok(h.localStorage.getItem("draft-live:refusal").includes("https://d.x"))
    assert.equal(h.ed.cleanCount, cleanAfterJoin, "ed.clean must NOT run after a refused push")

    // Clicking "Save this version" must NOT call /s/live/save while refused edits are unsent!
    await sess.save()
    assert.equal(saveCalls, 0)
    assert.match(h.ed.status.textContent, /Not saved:/)
  } finally {
    h.restore()
  }
})

test("13.8 joining an existing room with unsaved edits asks first and backs up draft under draft-backup:<path>", async () => {
  const savedPage = "Original page\n"
  const roomText = "Room text from Bob\n"
  let confirmCalls = 0
  let allowJoin = false
  const h = makeSessionHarness({
    pathname: "/w/Farm",
    initialPage: savedPage,
    initialRev: "3",
    confirmImpl: () => { confirmCalls++; return allowJoin },
    fetchImpl: async (url) => {
      if (url === "/s/live/start") {
        return { ok: true, json: async () => ({ key: "farm", page: "Farm", section: "", version: 1, text: roomText, baseRev: 3, created: false, authors: ["bob"], cursors: [], me: "ann", color: "#1a5fb4" }) }
      }
      return { ok: true, status: 204, json: async () => ({}) }
    },
  })
  try {
    // Ann types unsaved local edits before clicking "Join live session".
    h.ed.view.dispatch({ changes: { from: h.ed.view.state.doc.length, insert: "My precious unsaved notes" } })
    assert.equal(h.ed.dirty, true)

    // First attempt: Ann clicks Cancel -> returns null and keeps her unsaved edits intact!
    allowJoin = false
    const declined = await startLiveSession({ ed: h.ed, CM: h.CM, page: "Farm", roomKey: "farm" })
    assert.equal(declined, null)
    assert.equal(confirmCalls, 1)
    assert.ok(h.ed.text().includes("My precious unsaved notes"))

    // Second attempt: Ann confirms -> unsaved edits are backed up to draft-backup:/w/Farm before room text loads!
    allowJoin = true
    const joined = await startLiveSession({ ed: h.ed, CM: h.CM, page: "Farm", roomKey: "farm" })
    assert.ok(joined)
    assert.equal(confirmCalls, 2)
    assert.equal(h.ed.text(), roomText)
    const backup = JSON.parse(h.localStorage.getItem("draft-backup:/w/Farm"))
    assert.ok(backup && backup.text.includes("My precious unsaved notes"))
  } finally {
    h.restore()
  }
})

test("13.18 startLiveSession sets ed.live=true while active (pausing mods/drafts) and clears it on Leave", async () => {
  const fullPage = "# Plan\n\nIntro.\n\n## Ideas\n\n- Seed\n"
  const secText = "## Ideas\n\n- Seed\n"
  const h = makeSessionHarness({
    pathname: "/w/Plan",
    initialPage: fullPage,
    initialRev: "2",
    fetchImpl: async (url) => {
      if (url === "/s/live/start") {
        return { ok: true, json: async () => ({ key: "plan#ideas", page: "Plan", section: "Ideas", version: 0, text: secText, baseRev: 2, created: true, authors: ["ann"], cursors: [], me: "ann", color: "#1a5fb4" }) }
      }
      if (url === "/w/Plan?raw") {
        return { ok: true, headers: { get: k => (k === "ETag" ? '"2"' : null) }, text: async () => fullPage }
      }
      return { ok: true, status: 204, json: async () => ({}) }
    },
  })
  try {
    assert.equal(Boolean(h.ed.live), false)
    const sess = await startLiveSession({ ed: h.ed, CM: h.CM, page: "Plan", section: "Ideas" })
    assert.equal(h.ed.live, true, "ed.live must be true while inside a live session so drafts skips PUT /s/draft")
    await sess.leave()
    assert.equal(h.ed.live, false, "ed.live must be cleared after Leave restores the full page")
  } finally {
    h.restore()
  }
})

test("13.19 offerDraftBackup offers 'Bring back your pre-live text' and restores & clears the backup on click", () => {
  const store = new Map()
  const storage = {
    getItem: k => (store.has(k) ? store.get(k) : null),
    setItem: (k, v) => store.set(k, String(v)),
    removeItem: k => store.delete(k),
  }
  backupDraftBeforeJoin(storage, "/w/Farm", "7", "My backed up paragraphs")
  const appended = []
  let putArgs = null
  let touched = false
  let removed = false
  const fakeEd = {
    form: { elements: {} },
    text: () => "Current page text",
    put: (base, text) => { putArgs = { base, text } },
    touch: () => { touched = true },
    status: { append: el => appended.push(el) },
  }
  const btn = offerDraftBackup(fakeEd, storage, "/w/Farm", () => ({
    type: "",
    textContent: "",
    onclick: null,
    remove() { removed = true },
  }))
  assert.ok(btn)
  assert.equal(btn.textContent, "Bring back your pre-live text")
  assert.equal(appended.length, 1)

  // Clicking restores text + base, marks dirty, removes backup key and button.
  btn.onclick()
  assert.deepEqual(putArgs, { base: "7", text: "My backed up paragraphs" })
  assert.equal(touched, true)
  assert.equal(removed, true)
  assert.equal(storage.getItem("draft-backup:/w/Farm"), null)

  // On a single-section edit form (form.elements.section), offerDraftBackup must do nothing (13.18).
  backupDraftBeforeJoin(storage, "/w/Farm", "7", "Whole page text")
  const secBtn = offerDraftBackup({ ...fakeEd, form: { elements: { section: { value: "1" } } } }, storage, "/w/Farm")
  assert.equal(secBtn, null)
})

test("letters typed while another editor ends the session stay in the editor, in their place in the saved page", async () => {
  const saved = "---\ntags: [x]\n---\nIntro.\n\n## Ideas\n\none\n\n## Notes\n"
  const room = "## Ideas\n\none\n\n"
  const start = saved.indexOf("## Ideas"), end = start + room.length
  const h = makeSessionHarness({
    pathname: "/w/Plan",
    initialPage: saved,
    initialRev: "2",
    fetchImpl: async url => {
      if (url === "/s/live/start") return { ok: true, json: async () => ({ key: "plan#ideas", page: "Plan", section: "Ideas", version: 0, text: room, baseRev: 2, authors: ["bob"], cursors: [], me: "bob" }) }
      if (url === "/s/live/push") return { ok: false, status: 503, text: async () => "This live session is saving and closing." }
      if (url === "/w/Plan?raw&rev=7") return { ok: true, text: async () => saved }
      return { ok: true, status: 204, json: async () => ({}) }
    },
  })
  try {
    await startLiveSession({ ed: h.ed, CM: h.CM, page: "Plan", section: "Ideas" })
    const at = room.indexOf("one") + 3
    h.ed.view.dispatch({ changes: { from: at, insert: " and two" }, selection: { anchor: at + 8 } })
    await new Promise(r => setTimeout(r, 5))
    h.events.closed({ data: JSON.stringify({ rev: 7, by: "ann", start, end }) })
    await new Promise(r => setTimeout(r, 5))
    assert.equal(h.ed.text(), saved.replace("one", "one and two"))
    assert.equal(h.form.elements.base.value, "7")
    assert.equal(h.ed.dirty, true)
    const doc = h.ed.view.state.doc.toString()
    assert.equal(h.ed.view.state.selection.main.head, doc.indexOf("one and two") + 11)
    assert.match(h.ed.status.textContent, /still here/)
  } finally {
    h.restore()
  }
})
