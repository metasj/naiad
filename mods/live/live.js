// Lazy-loaded OT client & shared-cursor UI for mod/live (/s/static/live.js).
// Zero bytes on normal page/editor load; uses CodeMirror 6's built-in ChangeSet OT
// over plain HTTP (SSE + POST) with zero third-party dependencies.

// Pure, Node-testable OT state machine built on @codemirror/state ChangeSet.
// Tracks monotonic per-client push sequence numbers (seq) so late HTTP ACKs never
// lower version, lost HTTP responses retry idempotently without duplicating edits,
// and SSE step gaps trigger a catch-up fetch instead of applying over a gap.
export class LiveOTClient {
  constructor(ChangeSet, version = 0, clientID = "") {
    this.ChangeSet = ChangeSet
    this.version = version
    this.clientID = clientID || ("c" + Math.random().toString(36).slice(2, 10))
    this.nextSeq = 1
    this.inflight = null // { changes: ChangeSet, baseVersion: number, seq: number, retryable: boolean }
    this.pending = null  // ChangeSet queued while inflight is awaiting ACK
    this.ackedSeqs = new Set()
    this.needsSync = false
  }

  hasUnsent() {
    return Boolean(this.inflight || (this.pending && !this.pending.empty))
  }

  localEdit(changes) {
    if (!changes || changes.empty) return
    this.pending = this.pending ? this.pending.compose(changes) : changes
  }

  nextToSend() {
    // If an inflight push lost its HTTP response (retryable=true), resend the exact
    // same (clientID, seq, baseVersion, changes) so the server recognizes a repeat.
    if (this.inflight) {
      if (!this.inflight.retryable) return null
      this.inflight.retryable = false
      return {
        version: this.inflight.baseVersion,
        clientID: this.clientID,
        seq: this.inflight.seq,
        changes: this.inflight.changes.toJSON(),
      }
    }
    if (!this.pending || this.pending.empty) return null
    const seq = this.nextSeq++
    this.inflight = { changes: this.pending, baseVersion: this.version, seq, retryable: false }
    this.pending = null
    return {
      version: this.version,
      clientID: this.clientID,
      seq,
      changes: this.inflight.changes.toJSON(),
    }
  }

  ack(newVersion, seq = null) {
    if (typeof newVersion === "number" && newVersion > this.version) {
      this.version = newVersion
    }
    if (seq != null) this.ackedSeqs.add(seq)
    if (this.inflight && (seq == null || this.inflight.seq === seq)) {
      this.ackedSeqs.add(this.inflight.seq)
      this.inflight = null
    }
  }

  // Called when an HTTP push fails due to a network error / timeout where the server
  // might already have applied it: keep the same seq so the retry is idempotent.
  onNetworkError(seq = null) {
    if (this.inflight && (seq == null || this.inflight.seq === seq)) {
      if (this.ackedSeqs.has(this.inflight.seq)) {
        this.inflight = null
      } else {
        this.inflight.retryable = true
      }
    }
  }

  // Called when the server explicitly refused the push (400/403/413/429/5xx) and did
  // NOT apply it: move inflight back ahead of pending so hasUnsent() stays true and
  // a future edit/retry assigns a fresh seq.
  rejectInflight(seq = null) {
    if (this.inflight && (seq == null || this.inflight.seq === seq)) {
      this.pending = this.pending ? this.inflight.changes.compose(this.pending) : this.inflight.changes
      this.inflight = null
    }
  }

  // Receive ordered server steps starting after this.version.
  // Returns a single composed ChangeSet to apply to the local EditorView (or null if none).
  // If a step arrives with st.v > this.version + 1 (gap), stops before the gap and sets
  // this.needsSync = true so the caller fetches missing steps instead of corrupting state.
  receiveSteps(steps = []) {
    const { ChangeSet } = this
    let toApply = null
    for (const st of steps) {
      if (st.v <= this.version) continue
      if (st.v > this.version + 1) {
        this.needsSync = true
        break
      }
      this.needsSync = false
      if (st.clientID === this.clientID) {
        if (this.inflight && (st.seq == null || st.seq === this.inflight.seq)) {
          this.version = st.v
          this.ackedSeqs.add(this.inflight.seq)
          this.inflight = null
          continue
        }
        if (st.seq != null && this.ackedSeqs.has(st.seq)) {
          this.version = st.v
          continue
        }
      }
      const remote = ChangeSet.fromJSON(st.changes)
      let mapped = remote
      if (this.inflight) {
        const nextInflight = this.inflight.changes.map(mapped, true)
        mapped = mapped.map(this.inflight.changes, false)
        // Rebased inflight becomes a fresh push at the new version once requeued.
        this.inflight = { changes: nextInflight, baseVersion: st.v, seq: this.inflight.seq, retryable: this.inflight.retryable }
      }
      if (this.pending) {
        const nextPending = this.pending.map(mapped, true)
        mapped = mapped.map(this.pending, false)
        this.pending = nextPending
      }
      this.version = st.v
      toApply = toApply ? toApply.compose(mapped) : mapped
    }
    return toApply
  }

  // On HTTP 409 conflict with missing steps, rebase inflight + pending cleanly.
  // Returns the ChangeSet to apply to the local EditorView (or null).
  handleConflict(missingSteps = []) {
    const toApply = this.receiveSteps(missingSteps)
    if (this.inflight) {
      // Server rejected at old baseVersion (did not apply inflight): requeue ahead of
      // pending so nextToSend retries with a fresh seq at the updated version.
      this.pending = this.pending ? this.inflight.changes.compose(this.pending) : this.inflight.changes
      this.inflight = null
    }
    return toApply
  }

  reset(newVersion) {
    this.version = newVersion
    this.inflight = null
    this.pending = null
    this.needsSync = false
  }
}

// Pure, Node-testable ring buffer of recent local & remote edits with mapped inverses.
export class RecentStepLog {
  constructor(maxEntries = 15) {
    this.maxEntries = maxEntries
    this.nextID = 1
    this.entries = [] // newest first: { id, author, summary, inv, reverted }
  }

  record(author, changes, prevDoc, label = "") {
    if (!changes || changes.empty) return null
    for (const e of this.entries) {
      if (!e.reverted && e.inv) e.inv = e.inv.map(changes, false)
    }
    let del = 0, ins = 0
    changes.iterChanges((fromA, toA, fromB, toB) => {
      del += toA - fromA
      ins += toB - fromB
    })
    const summary = label || (ins && del ? `+${ins}/-${del} chars` : ins ? `+${ins} chars` : `-${del} chars`)
    const entry = {
      id: this.nextID++,
      author: author || "editor",
      summary,
      inv: changes.invert(prevDoc),
      reverted: false,
    }
    this.entries.unshift(entry)
    if (this.entries.length > this.maxEntries) this.entries.pop()
    return entry
  }

  takeRevert(id) {
    const e = this.entries.find(x => x.id === id && !x.reverted)
    if (!e || !e.inv || e.inv.empty) return null
    e.reverted = true
    return e.inv
  }

  clear() {
    this.entries.length = 0
  }
}

// Helper for 13.8: back up a joining editor's unsaved text under a separate storage key
// before asking whether to replace the editor view with an existing room's text.
export function backupDraftBeforeJoin(storage, pathname, base, text) {
  if (!storage || !text) return null
  const backupKey = "draft-backup:" + pathname
  try {
    storage.setItem(backupKey, JSON.stringify({ base: String(base || "0"), text, savedAt: Date.now() }))
    return backupKey
  } catch {
    return null
  }
}

// Helper for 13.19: offer to restore a pre-live backup copy in ed.status if one exists.
export function offerDraftBackup(ed, storage, pathname, makeBtn = () => document.createElement("button")) {
  if (!ed || !storage || !pathname || ed.form?.elements?.section) return null
  const bkKey = "draft-backup:" + pathname
  let d = null
  try { d = JSON.parse(storage.getItem(bkKey) || "null") } catch { return null }
  if (!d || !d.text || d.text === ed.text()) return null
  const b = makeBtn()
  b.type = "button"
  b.textContent = "Bring back your pre-live text"
  b.onclick = () => {
    ed.put(d.base || "0", d.text)
    ed.touch()
    try { storage.removeItem(bkKey) } catch {}
    if (b.remove) b.remove()
  }
  ed.status?.append?.(b)
  return b
}

export async function startLiveSession({ ed, CM, page, section = "", sectionIndex = 0, roomKey = "", onClose }) {
  const { ChangeSet, StateEffect, StateField, Transaction, EditorView, Decoration, WidgetType, undo, redo, liveCompartment } = CM
  const view = ed.view

  // Snapshot original full-page state BEFORE entering live mode (13.5, 13.6, 13.8).
  const origFullText = ed.text()
  const origBase = ed.form?.elements?.base?.value || "0"
  const origDirty = ed.dirty
  let storedDraft = null
  try { storedDraft = JSON.parse(globalThis.localStorage?.getItem(ed.key) || "null") } catch {}
  const hasStoredDraft = Boolean(storedDraft && storedDraft.text && storedDraft.text !== origFullText)

  // 13.8: If joining an existing room while the editor has unsaved local edits (or a stored draft),
  // ask before replacing the editor view and keep a backup copy under a separate storage key.
  if ((origDirty || hasStoredDraft) && roomKey) {
    const ok = globalThis.confirm(
      "You have unsaved edits in this editor. Joining the live session will show the room's text instead (a backup copy of your edits will be saved in this browser). Join anyway?",
    )
    if (!ok) return null
    backupDraftBeforeJoin(
      globalThis.localStorage,
      location.pathname,
      origDirty ? origBase : storedDraft.base,
      origDirty ? origFullText : storedDraft.text,
    )
  }

  const startRes = await fetch("/s/live/start", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      page,
      section,
      sectionIndex,
      key: roomKey,
      text: origFullText,
      base: +origBase,
    }),
  })
  if (!startRes.ok) throw new Error(await startRes.text() || "Failed to start live session.")
  const init = await startRes.json()

  // 13.8: Even if started via toolbar button ("Live"), if an existing room was joined
  // (created === false) and the user had unsaved edits that differ from the room text,
  // back them up and confirm before replacing the editor view.
  if (!init.created && (origDirty || hasStoredDraft) && !roomKey) {
    const draftText = origDirty ? origFullText : storedDraft.text
    const draftBase = origDirty ? origBase : storedDraft.base
    const sameText = init.text === draftText || (init.section && draftText.includes(init.text))
    if (!sameText) {
      const ok = globalThis.confirm(
        "A live session is already open on this page. Joining it will replace your unsaved edits in this view (a backup copy will be kept in this browser). Join anyway?",
      )
      if (!ok) return null
      backupDraftBeforeJoin(globalThis.localStorage, location.pathname, draftBase, draftText)
    }
  } else if (hasStoredDraft && !roomKey) {
    backupDraftBeforeJoin(globalThis.localStorage, location.pathname, storedDraft.base, storedDraft.text)
  }

  // Switch cleanly into plain Markdown mode so nested table/box widgets never collide with remote edits.
  const tb = document.getElementById("tb")
  const modeBtn = document.getElementById("mode")
  if (tb && modeBtn && !tb.classList.contains("plain")) {
    modeBtn.click()
  }

  const clientID = "c" + Math.random().toString(36).slice(2, 10)
  const ot = new LiveOTClient(ChangeSet, init.version, clientID)
  const remoteAnn = Transaction.userEvent.of("live.remote")
  let closed = false
  let pushing = false
  let pushBlocked = false
  let lastPushErr = ""
  let ending = false // the room has been saved and closed; nothing more is sent
  let gone = null    // waits for the word that follows a room that is not there any more

  // ---- Remote cursor decorations (color + visible name flag)
  class CaretWidget extends WidgetType {
    constructor(user, color) { super(); this.user = user; this.color = color }
    eq(o) { return o.user === this.user && o.color === this.color }
    toDOM() {
      const s = document.createElement("span")
      s.className = "live-caret"
      s.style.setProperty("--lc", this.color)
      const flag = document.createElement("span")
      flag.className = "live-flag"
      flag.textContent = this.user
      s.appendChild(flag)
      return s
    }
    ignoreEvent() { return true }
  }

  const setCursorsEffect = StateEffect.define()
  const cursorField = StateField.define({
    create() { return Decoration.none },
    update(decos, tr) {
      decos = decos.map(tr.changes)
      for (const e of tr.effects) {
        if (e.is(setCursorsEffect)) {
          const items = []
          const len = tr.state.doc.length
          for (const c of e.value || []) {
            if (c.clientID === clientID) continue
            const from = Math.max(0, Math.min(len, c.from || 0))
            const to = Math.max(0, Math.min(len, c.to || 0))
            const lo = Math.min(from, to), hi = Math.max(from, to)
            if (hi > lo) {
              items.push(Decoration.mark({
                class: "live-sel",
                attributes: { style: `--ls:${c.color}33` },
              }).range(lo, hi))
            }
            items.push(Decoration.widget({
              widget: new CaretWidget(c.user, c.color),
              side: 1,
            }).range(to))
          }
          items.sort((a, b) => a.from - b.from || a.startSide - b.startSide)
          decos = Decoration.set(items, true)
        }
      }
      return decos
    },
    provide: f => EditorView.decorations.from(f),
  })

  // ---- Live status bar above editor
  const bar = document.createElement("div")
  bar.className = "live-banner"
  const meta = document.createElement("div")
  meta.className = "live-meta"
  const dot = document.createElement("span")
  dot.className = "live-dot"
  const titleEl = document.createElement("strong")
  titleEl.textContent = init.section ? `Live · § ${init.section}` : "Live · Whole page"
  const chipsEl = document.createElement("span")
  chipsEl.className = "live-meta"
  const msgEl = document.createElement("span")
  msgEl.className = "dim"
  meta.append(dot, titleEl, chipsEl, msgEl)

  const acts = document.createElement("div")
  acts.className = "live-acts"
  const mkBtn = (label, fn, cls = "") => {
    const b = document.createElement("button")
    b.type = "button"; b.textContent = label
    if (cls) b.className = cls
    b.onclick = fn
    return b
  }

  const updateChips = (cursors = [], authors = []) => {
    const seen = new Map()
    for (const c of cursors) seen.set(c.user, c.color)
    if (!seen.has(init.me)) seen.set(init.me, init.color || "#1a5fb4")
    const nodes = []
    for (const [u, col] of seen) {
      const sp = document.createElement("span")
      sp.className = "live-chip"
      sp.style.background = col
      sp.textContent = u === init.me ? `${u} (you)` : u
      nodes.push(sp)
    }
    if (authors.length > seen.size) {
      const more = document.createElement("span")
      more.className = "dim"
      more.textContent = `${authors.length} contributors`
      nodes.push(more)
    }
    chipsEl.replaceChildren(...nodes)
  }

  let es = null
  let cursorTimer = null
  const detailsEl = document.getElementById("details")
  const prevDetailsHidden = detailsEl ? detailsEl.hidden : false
  if (detailsEl) detailsEl.hidden = true

  // 13.5: During a live session, intercept normal form Save / Publish / Ctrl+S so both
  // save the live version instead of submitting a section fragment to /w/<page>.
  const onFormSubmit = e => {
    if (closed) return
    e.preventDefault()
    e.stopImmediatePropagation()
    saveVersion(false)
  }
  ed.form?.addEventListener("submit", onFormSubmit, true)

  const restoreFullPage = async () => {
    try {
      const r = await fetch(`/w/${encodeURIComponent(init.page).replaceAll("%20", "_")}?raw`, { cache: "no-store" })
      if (r.ok) {
        const rev = (r.headers.get("ETag") || "").replaceAll('"', "") || origBase
        const fullText = await r.text()
        ed.put(rev, fullText)
        ed.clean()
        return
      }
    } catch {}
    ed.put(origBase, origFullText)
    if (!origDirty) ed.clean()
  }

  const teardown = async (statusText, { skipLeave = false, restorePage = false } = {}) => {
    if (closed) return
    closed = true
    clearTimeout(cursorTimer)
    clearTimeout(gone)
    ed.form?.removeEventListener("submit", onFormSubmit, true)
    if (es) { es.close(); es = null }
    if (!skipLeave) {
      fetch("/s/live/cursor", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ key: init.key, clientID, leave: true }),
        keepalive: true,
      }).catch(() => {})
    }
    view.dispatch({ effects: liveCompartment.reconfigure([]) })
    if (detailsEl) detailsEl.hidden = prevDetailsHidden
    bar.remove()
    if (restorePage) {
      await restoreFullPage()
      view.focus()
    }
    ed.live = false
    if (statusText && ed.status) ed.status.textContent = statusText
    if (onClose) onClose()
  }

  // The room was saved as version d.rev and closed. What was typed here meanwhile is in no version:
  // it goes on top of the saved page, in the ordinary editor. Returns whether there was any.
  let finished = null
  const finish = d => finished ??= finishRoom(d)
  const finishRoom = async d => {
    if (closed) return false
    ending = true
    clearTimeout(gone)
    let full = null
    try {
      const r = await fetch(`/w/${encodeURIComponent(init.page).replaceAll("%20", "_")}?raw&rev=${d.rev}`)
      if (r.ok) full = await r.text()
    } catch {}
    const late = ot.hasUnsent() // asked only now: people type on while the page is on its way
    if (full == null) {
      await teardown(`Live session ended by ${d.by} (rev #${d.rev}).`, { skipLeave: true, restorePage: true })
      return false
    }
    const mine = view.state.doc.toString(), at = view.state.selection.main.head
    teardown("", { skipLeave: true })
    const whole = full.slice(0, d.start) + mine + full.slice(d.end)
    ed.put(d.rev, whole)
    const doc = view.state.doc.length // without the fields at the top, which have their own box
    view.dispatch({ selection: { anchor: Math.max(0, Math.min(doc, d.start + at - (whole.length - doc))) }, scrollIntoView: true })
    if (late) ed.touch()
    else ed.clean()
    if (ed.status) ed.status.textContent = late
      ? `Live session ended by ${d.by}. Your last changes came too late for it. They are still here: save the page to add them.`
      : `Live session ended by ${d.by} (rev #${d.rev}).`
    return late
  }

  const saveVersion = async (endRoom) => {
    // 13.7: Never save while edits are unsent or refused!
    // Wait for what is typed up to now, and not for what somebody goes on typing.
    const last = ot.nextSeq, sent = () => !ot.hasUnsent() || [...ot.ackedSeqs].some(n => n >= last)
    for (let i = 0; i < 60 && !sent() && !pushBlocked; i++) {
      flushPush()
      await new Promise(r => setTimeout(r, 50))
    }
    if (!sent()) {
      const why = lastPushErr || "changes have not finished syncing"
      const m = `Not saved: ${why}`
      msgEl.textContent = m
      if (ed.status) ed.status.textContent = m
      return
    }
    msgEl.textContent = endRoom ? "Saving & ending…" : "Saving version…"
    const r = await fetch("/s/live/save", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ key: init.key, close: endRoom }),
    })
    if (!r.ok) {
      const errTxt = (await r.text()).trim() || "Save failed."
      msgEl.textContent = errTxt
      if (ed.status) ed.status.textContent = errTxt
      return
    }
    const d = await r.json()
    try { localStorage.removeItem("draft-live:" + init.key) } catch {}
    if (!ot.hasUnsent()) ed.clean()
    if (d.held) {
      msgEl.textContent = "Edit sent for review."
      if (endRoom) {
        await teardown("Edit sent for review.", { skipLeave: true })
        if (d.url) location = d.url
      }
      return
    }
    if (d.section) titleEl.textContent = `Live · § ${d.section}`
    if (endRoom) {
      if (finished || ot.hasUnsent()) {
        // The event stream may still bring what others changed: wait a moment for its own word.
        for (let i = 0; i < 20 && !finished; i++) await new Promise(r => setTimeout(r, 50))
        if (await finish(d)) return
      }
      await teardown(`Live session saved as revision #${d.rev}.`, { skipLeave: true })
      if (d.url) location = d.url
    } else {
      msgEl.textContent = `Saved rev #${d.rev}`
    }
  }

  const recentLog = new RecentStepLog(15)
  const histPop = document.createElement("div")
  histPop.className = "live-hist-pop"
  histPop.hidden = true

  const undoBtn = mkBtn("↶", () => { if (undo) undo(view); view.focus() })
  undoBtn.title = "Undo my last edit (separate per-editor undo stack)"
  const redoBtn = mkBtn("↷", () => { if (redo) redo(view); view.focus() })
  redoBtn.title = "Redo my last edit"
  const histBtn = mkBtn("Recent (0)", () => {
    histPop.hidden = !histPop.hidden
    if (!histPop.hidden) renderRecent()
  })
  histBtn.title = "Revert any recent edit or paste (including another editor's)"

  const renderRecent = () => {
    const active = recentLog.entries.filter(e => !e.reverted && e.inv && !e.inv.empty)
    histBtn.textContent = `Recent (${active.length})`
    if (histPop.hidden) return
    if (!active.length) {
      histPop.textContent = "No recent edits in this session yet."
      return
    }
    histPop.replaceChildren(...active.map(entry => {
      const row = document.createElement("div")
      row.className = "live-hist-row"
      const lbl = document.createElement("span")
      lbl.textContent = `${entry.author}: ${entry.summary}`
      const revBtn = mkBtn("Revert", () => {
        const inv = recentLog.takeRevert(entry.id)
        if (!inv) return
        view.dispatch({ changes: inv, userEvent: "undo.remote" })
        view.focus()
        renderRecent()
      })
      row.append(lbl, revBtn)
      return row
    }))
  }

  const saveBtn = mkBtn("Save this version", () => saveVersion(false), "prim")
  const endBtn = mkBtn("End & save", () => saveVersion(true))
  const leaveBtn = mkBtn("Leave", () => teardown("Left live session (unsaved edits preserved as a suggested draft).", { restorePage: true }))
  leaveBtn.title = "Leave live session — restores the full page here; unsaved edits stay preserved as a suggested draft"
  acts.append(saveBtn, undoBtn, redoBtn, histBtn, endBtn, leaveBtn, histPop)
  bar.append(meta, acts)
  document.getElementById("cm")?.before(bar)

  const applyRemote = (changes, author = "teammate") => {
    if (!changes || changes.empty) return
    recentLog.record(author, changes, view.state.doc)
    view.dispatch({
      changes,
      annotations: [remoteAnn, Transaction.addToHistory.of(false)],
    })
    renderRecent()
  }

  const resyncFull = async () => {
    const r = await fetch(`/s/live/state?key=${encodeURIComponent(init.key)}`)
    if (!r.ok) return
    const st = await r.json()
    ot.reset(st.version)
    recentLog.clear()
    view.dispatch({
      changes: { from: 0, to: view.state.doc.length, insert: st.text },
      annotations: [remoteAnn, Transaction.addToHistory.of(false)],
    })
    updateChips(st.cursors, st.authors)
    view.dispatch({ effects: setCursorsEffect.of(st.cursors || []) })
    renderRecent()
  }

  const catchUpSteps = async () => {
    const r = await fetch(`/s/live/state?key=${encodeURIComponent(init.key)}&since=${ot.version}`)
    if (!r.ok) return
    const s = await r.json()
    if (Array.isArray(s.steps)) {
      const who = s.steps.map(x => x.author).filter(Boolean).slice(-1)[0] || "teammate"
      applyRemote(ot.receiveSteps(s.steps), who)
      if (ot.needsSync) await resyncFull()
    } else if (typeof s.text === "string") {
      ot.reset(s.version)
      recentLog.clear()
      view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: s.text }, annotations: [remoteAnn, Transaction.addToHistory.of(false)] })
      renderRecent()
    }
  }

  const sendCursor = () => {
    if (closed) return
    const sel = view.state.selection.main
    fetch("/s/live/cursor", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ key: init.key, clientID, from: sel.from, to: sel.to }),
    }).catch(() => {})
  }

  const flushPush = async () => {
    if (closed || ending || pushing || pushBlocked) return
    const payload = ot.nextToSend()
    if (!payload) return
    pushing = true
    let networkErr = false
    try {
      const r = await fetch("/s/live/push", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ key: init.key, ...payload }),
      })
      if (r.ok) {
        const d = await r.json()
        ot.ack(d.version, payload.seq)
        lastPushErr = ""
        msgEl.textContent = ""
      } else if (r.status === 409) {
        const d = await r.json()
        const who = (d.steps || []).map(s => s.author).filter(Boolean).slice(-1)[0] || "teammate"
        const delta = ot.handleConflict(d.steps || [])
        applyRemote(delta, who)
        if (ot.needsSync) await catchUpSteps()
      } else if (r.status === 410) {
        await resyncFull()
      } else if (r.status === 503) {
        // Someone is just ending the session. What was typed waits here: finish() keeps it, or it is
        // sent again when the session goes on after all.
        ot.rejectInflight(payload.seq)
        networkErr = true
        lastPushErr = "the session is being saved"
        setTimeout(() => flushPush(), 250)
      } else if (r.status === 404) {
        // The room was saved, discarded or renamed a moment ago. The word about it comes as an event.
        ot.rejectInflight(payload.seq)
        pushBlocked = true
        lastPushErr = "The live session has ended."
        clearTimeout(gone)
        gone = setTimeout(() => { if (!ending) teardown("Live session ended.", { skipLeave: true, restorePage: true }) }, 3000)
      } else {
        // 13.7: Surface refusal clearly, keep unsent edits & local backup, and stop
        // spinning until the user modifies the text (so Save cannot silently drop edits).
        const errTxt = (await r.text()).trim() || `Edit refused (${r.status}).`
        ot.rejectInflight(payload.seq)
        pushBlocked = true
        lastPushErr = errTxt
        msgEl.textContent = errTxt
        if (ed.status) ed.status.textContent = errTxt
        try { localStorage.setItem("draft-live:" + init.key, view.state.doc.toString()) } catch {}
      }
    } catch {
      // Transient network blip: keep the SAME seq so retry is idempotent (13.10).
      networkErr = true
      ot.onNetworkError(payload.seq)
      lastPushErr = "Reconnecting…"
      msgEl.textContent = "Reconnecting…"
      setTimeout(() => flushPush(), 1000)
    } finally {
      pushing = false
      if (!closed && !pushBlocked && !networkErr && ot.hasUnsent()) flushPush()
    }
  }

  const listener = EditorView.updateListener.of(u => {
    if (closed) return
    if (u.docChanged && !u.transactions.every(tr => tr.annotation(Transaction.userEvent) === "live.remote")) {
      pushBlocked = false
      for (const tr of u.transactions) {
        if (tr.docChanged && tr.annotation(Transaction.userEvent) !== "live.remote") {
          const ev = tr.annotation(Transaction.userEvent) || ""
          const lbl = ev === "input.paste" ? "paste" : ev === "undo.remote" ? "revert" : ""
          recentLog.record(init.me, tr.changes, tr.startState.doc, lbl)
          ot.localEdit(tr.changes)
        }
      }
      renderRecent()
      flushPush()
    }
    if (u.selectionSet || u.docChanged) {
      clearTimeout(cursorTimer)
      cursorTimer = setTimeout(sendCursor, 90)
    }
  })

  // 13.6 + 13.18: Pause whole-page server draft autosave (ed.live = true) and clear
  // ed's separate YAML head box via ed.put(base, "") BEFORE loading init.text into
  // CodeMirror, so a whole-page room never doubles its `---` frontmatter or overwrites drafts!
  ed.live = true
  ed.put(init.baseRev, "")
  view.dispatch({
    changes: { from: 0, to: view.state.doc.length, insert: init.text },
    annotations: [remoteAnn, Transaction.addToHistory.of(false)],
    effects: [
      liveCompartment.reconfigure([cursorField, listener]),
      setCursorsEffect.of(init.cursors || []),
    ],
  })
  ed.clean()
  updateChips(init.cursors, init.authors)
  sendCursor()

  // Subscribe to SSE updates
  es = new EventSource(`/s/live/events?key=${encodeURIComponent(init.key)}`)
  es.addEventListener("step", async e => {
    if (closed) return
    const st = JSON.parse(e.data)
    const delta = ot.receiveSteps([st])
    applyRemote(delta, st.author || "teammate")
    if (ot.needsSync) await catchUpSteps()
  })
  es.addEventListener("cursor", e => {
    if (closed) return
    const d = JSON.parse(e.data)
    updateChips(d.cursors, d.authors)
    view.dispatch({ effects: setCursorsEffect.of(d.cursors || []) })
  })
  es.addEventListener("saved", e => {
    const d = JSON.parse(e.data)
    if (d.section) titleEl.textContent = `Live · § ${d.section}`
    if (!ot.hasUnsent()) ed.clean()
    msgEl.textContent = `Saved rev #${d.rev} by ${d.by}`
  })
  es.addEventListener("closed", e => {
    const d = JSON.parse(e.data)
    if (!ot.hasUnsent()) ed.clean()
    if (d.deleted) teardown("Page deleted by a moderator; live session closed.", { skipLeave: true })
    else finish(d)
  })
  es.addEventListener("renamed", e => {
    const d = JSON.parse(e.data)
    init.key = d.key
    init.page = d.page
    clearTimeout(gone)
    pushBlocked = false
    lastPushErr = ""
    flushPush()
  })
  es.addEventListener("discarded", e => {
    const d = JSON.parse(e.data)
    teardown(`Live draft discarded by ${d.by}.`, { skipLeave: true, restorePage: true })
  })
  es.addEventListener("ready", async e => {
    const d = JSON.parse(e.data)
    updateChips(d.cursors, d.authors)
    if (d.version > ot.version) await catchUpSteps()
  })

  window.addEventListener("pagehide", () => teardown("", { restorePage: false }), { once: true })

  return {
    key: init.key,
    focusBar: () => bar.scrollIntoView({ behavior: "smooth", block: "nearest" }),
    leave: () => teardown("Left live session (unsaved edits preserved as a suggested draft).", { restorePage: true }),
    save: () => saveVersion(false),
  }
}
