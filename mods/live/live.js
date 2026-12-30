// Lazy-loaded OT client & shared-cursor UI for mod/live (/s/static/live.js).
// Zero bytes on normal page/editor load; uses CodeMirror 6's built-in ChangeSet OT
// over plain HTTP (SSE + POST) with zero third-party dependencies.

// Pure, Node-testable OT state machine built on @codemirror/state ChangeSet.
export class LiveOTClient {
  constructor(ChangeSet, version = 0, clientID = "") {
    this.ChangeSet = ChangeSet
    this.version = version
    this.clientID = clientID || ("c" + Math.random().toString(36).slice(2, 10))
    this.inflight = null // { changes: ChangeSet, baseVersion: number }
    this.pending = null  // ChangeSet queued while inflight is awaiting ACK
  }

  localEdit(changes) {
    if (!changes || changes.empty) return
    if (this.inflight) {
      this.pending = this.pending ? this.pending.compose(changes) : changes
    } else {
      this.pending = this.pending ? this.pending.compose(changes) : changes
    }
  }

  nextToSend() {
    if (this.inflight || !this.pending || this.pending.empty) return null
    this.inflight = { changes: this.pending, baseVersion: this.version }
    this.pending = null
    return {
      version: this.version,
      clientID: this.clientID,
      changes: this.inflight.changes.toJSON(),
    }
  }

  ack(newVersion) {
    this.version = newVersion
    this.inflight = null
  }

  // Receive ordered server steps starting after this.version.
  // Returns a single composed ChangeSet to apply to the local EditorView (or null if none).
  receiveSteps(steps = []) {
    const { ChangeSet } = this
    let toApply = null
    for (const st of steps) {
      if (st.v <= this.version) continue
      const remote = ChangeSet.fromJSON(st.changes)
      if (this.inflight && st.clientID === this.clientID) {
        // Our own inflight step arrived over SSE/poll before HTTP ACK.
        this.version = st.v
        this.inflight = null
        continue
      }
      let mapped = remote
      if (this.inflight) {
        const nextInflight = this.inflight.changes.map(mapped, true)
        mapped = mapped.map(this.inflight.changes, false)
        this.inflight = { changes: nextInflight, baseVersion: st.v }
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
      // Requeue inflight ahead of pending so nextToSend retries at the new version.
      this.pending = this.pending ? this.inflight.changes.compose(this.pending) : this.inflight.changes
      this.inflight = null
    }
    return toApply
  }

  reset(newVersion) {
    this.version = newVersion
    this.inflight = null
    this.pending = null
  }
}

export async function startLiveSession({ ed, CM, page, section = "", onClose }) {
  const { ChangeSet, StateEffect, StateField, Transaction, EditorView, Decoration, WidgetType, liveCompartment } = CM
  const view = ed.view

  // Switch cleanly into plain Markdown mode so nested table/box widgets never collide with remote edits.
  const tb = document.getElementById("tb")
  const modeBtn = document.getElementById("mode")
  if (tb && modeBtn && !tb.classList.contains("plain")) {
    modeBtn.click()
  }

  const startRes = await fetch("/s/live/start", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      page,
      section,
      text: ed.text(),
      base: +(ed.form?.elements?.base?.value || 0),
    }),
  })
  if (!startRes.ok) throw new Error(await startRes.text() || "Failed to start live session.")
  const init = await startRes.json()

  const clientID = "c" + Math.random().toString(36).slice(2, 10)
  const ot = new LiveOTClient(ChangeSet, init.version, clientID)
  const remoteAnn = Transaction.userEvent.of("live.remote")
  let closed = false
  let pushing = false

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
  const teardown = (statusText, skipLeave = false) => {
    if (closed) return
    closed = true
    clearTimeout(cursorTimer)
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
    if (statusText && ed.status) ed.status.textContent = statusText
    if (onClose) onClose()
  }

  const saveVersion = async (endRoom) => {
    msgEl.textContent = endRoom ? "Saving & ending…" : "Saving version…"
    const r = await fetch("/s/live/save", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ key: init.key, close: endRoom }),
    })
    if (!r.ok) { msgEl.textContent = await r.text() || "Save failed."; return }
    const d = await r.json()
    ed.clean()
    if (endRoom) {
      teardown(`Live session saved as revision #${d.rev}.`, true)
      if (d.url) location = d.url
    } else {
      msgEl.textContent = `Saved rev #${d.rev}`
    }
  }

  const saveBtn = mkBtn("Save this version", () => saveVersion(false), "prim")
  const endBtn = mkBtn("End live session", () => saveVersion(true))
  const leaveBtn = mkBtn("Leave", () => teardown("Left live session."))
  acts.append(saveBtn, endBtn, leaveBtn)
  bar.append(meta, acts)
  document.getElementById("cm")?.before(bar)

  // Replace editor text with authoritative room text & install OT + cursor extensions.
  const applyRemote = (changes) => {
    if (!changes || changes.empty) return
    view.dispatch({
      changes,
      annotations: [remoteAnn, Transaction.addToHistory.of(false)],
    })
  }

  const resyncFull = async () => {
    const r = await fetch(`/s/live/state?key=${encodeURIComponent(init.key)}`)
    if (!r.ok) return
    const st = await r.json()
    ot.reset(st.version)
    view.dispatch({
      changes: { from: 0, to: view.state.doc.length, insert: st.text },
      annotations: [remoteAnn, Transaction.addToHistory.of(false)],
    })
    updateChips(st.cursors, st.authors)
    view.dispatch({ effects: setCursorsEffect.of(st.cursors || []) })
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
    if (closed || pushing) return
    const payload = ot.nextToSend()
    if (!payload) return
    pushing = true
    try {
      const r = await fetch("/s/live/push", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ key: init.key, ...payload }),
      })
      if (r.ok) {
        const d = await r.json()
        ot.ack(d.version)
        msgEl.textContent = ""
      } else if (r.status === 409) {
        const d = await r.json()
        const delta = ot.handleConflict(d.steps || [])
        applyRemote(delta)
      } else if (r.status === 410) {
        await resyncFull()
      } else if (r.status === 404) {
        teardown("Live session ended.")
        return
      }
    } catch {
      // Transient network blip: requeue inflight cleanly and retry in 1s.
      ot.handleConflict([])
      msgEl.textContent = "Reconnecting…"
      setTimeout(() => flushPush(), 1000)
    } finally {
      pushing = false
      if (!closed && ot.pending && !ot.pending.empty) flushPush()
    }
  }

  const listener = EditorView.updateListener.of(u => {
    if (closed) return
    if (u.docChanged && !u.transactions.every(tr => tr.annotation(Transaction.userEvent) === "live.remote")) {
      for (const tr of u.transactions) {
        if (tr.docChanged && tr.annotation(Transaction.userEvent) !== "live.remote") {
          ot.localEdit(tr.changes)
        }
      }
      flushPush()
    }
    if (u.selectionSet || u.docChanged) {
      clearTimeout(cursorTimer)
      cursorTimer = setTimeout(sendCursor, 90)
    }
  })

  view.dispatch({
    changes: { from: 0, to: view.state.doc.length, insert: init.text },
    annotations: [remoteAnn, Transaction.addToHistory.of(false)],
    effects: [
      liveCompartment.reconfigure([cursorField, listener]),
      setCursorsEffect.of(init.cursors || []),
    ],
  })
  updateChips(init.cursors, init.authors)
  sendCursor()

  // Subscribe to SSE updates
  es = new EventSource(`/s/live/events?key=${encodeURIComponent(init.key)}`)
  es.addEventListener("step", e => {
    if (closed) return
    const st = JSON.parse(e.data)
    const delta = ot.receiveSteps([st])
    applyRemote(delta)
  })
  es.addEventListener("cursor", e => {
    if (closed) return
    const d = JSON.parse(e.data)
    updateChips(d.cursors, d.authors)
    view.dispatch({ effects: setCursorsEffect.of(d.cursors || []) })
  })
  es.addEventListener("saved", e => {
    const d = JSON.parse(e.data)
    ed.clean()
    msgEl.textContent = `Saved rev #${d.rev} by ${d.by}`
  })
  es.addEventListener("closed", e => {
    const d = JSON.parse(e.data)
    ed.clean()
    teardown(`Live session ended by ${d.by} (rev #${d.rev}).`, true)
  })
  es.addEventListener("ready", async e => {
    const d = JSON.parse(e.data)
    updateChips(d.cursors, d.authors)
    if (d.version > ot.version) {
      const r = await fetch(`/s/live/state?key=${encodeURIComponent(init.key)}&since=${ot.version}`)
      if (r.ok) {
        const s = await r.json()
        if (s.steps) applyRemote(ot.receiveSteps(s.steps))
        else if (typeof s.text === "string") {
          ot.reset(s.version)
          view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: s.text }, annotations: [remoteAnn, Transaction.addToHistory.of(false)] })
        }
      }
    }
  })

  window.addEventListener("pagehide", () => teardown(), { once: true })

  return {
    key: init.key,
    focusBar: () => bar.scrollIntoView({ behavior: "smooth", block: "nearest" }),
    leave: () => teardown("Left live session."),
  }
}
