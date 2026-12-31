// Lazy-loaded side-by-side video + WebVTT caption/chapter editor (/s/static/vttedit.js).
// Zero bytes on normal page edits; loaded strictly when editing <media>.<lang>.vtt or <media>.chapters.vtt.

const VTT_PAGE_RE = /^(.+\.(webm|mp4|ogv|ogg|opus|mp3|m4a|wav))\.(chapters|[a-z]{2,3}(?:-[a-z0-9]{2,8})*)\.(vtt|srt)$/i
const TIMING_RE = /^\s*(\d{1,2}:)?\d{1,2}:\d{2}[.,]\d{1,3}\s*-->\s*(\d{1,2}:)?\d{1,2}:\d{2}[.,]\d{1,3}(?:\s+.*)?$/

export function parseVttPageTitle(title = "") {
  const m = VTT_PAGE_RE.exec(String(title || "").trim())
  if (!m) return null
  const ext = m[2].toLowerCase()
  const slot = m[3].toLowerCase()
  return {
    media: m[1],
    ext,
    kind: slot === "chapters" ? "chapters" : "captions",
    lang: slot === "chapters" ? "" : slot,
    format: m[4].toLowerCase(),
    isAudio: ext === "ogg" || ext === "opus" || ext === "mp3" || ext === "m4a" || ext === "wav",
  }
}

export function parseVttTime(raw = "") {
  const s = String(raw || "").trim().replace(",", ".")
  const parts = s.split(":")
  if (parts.length !== 2 && parts.length !== 3) return NaN
  const nums = parts.map(Number)
  if (nums.some(n => !Number.isFinite(n) || n < 0)) return NaN
  return parts.length === 3 ? nums[0] * 3600 + nums[1] * 60 + nums[2] : nums[0] * 60 + nums[1]
}

export function formatVttTime(sec = 0) {
  const ms = Math.max(0, Math.round((Number(sec) || 0) * 1000))
  const h = Math.floor(ms / 3600000)
  const m = Math.floor((ms % 3600000) / 60000)
  const s = Math.floor((ms % 60000) / 1000)
  const f = ms % 1000
  const p2 = n => (n < 10 ? "0" : "") + n
  const p3 = n => String(n).padStart(3, "0")
  return `${p2(h)}:${p2(m)}:${p2(s)}.${p3(f)}`
}

// Parse WebVTT/SRT text into cue blocks with 1-indexed line numbers matching CM6 doc.line(n).
export function parseVttBlocks(docText = "") {
  const lines = String(docText || "").replace(/\r\n/g, "\n").split("\n")
  let i = 0
  // Skip optional YAML frontmatter (--- ... ---)
  if (lines[0]?.trim() === "---") {
    let k = 1
    while (k < lines.length && lines[k].trim() !== "---") k++
    if (k < lines.length) i = k + 1
  }
  const cues = []
  while (i < lines.length) {
    const ln = lines[i]
    if (TIMING_RE.test(ln)) {
      const arrow = ln.indexOf("-->")
      const start = parseVttTime(ln.slice(0, arrow))
      const after = ln.slice(arrow + 3).trim().split(/\s+/)[0]
      const end = parseVttTime(after)
      const timingLine = i + 1 // 1-indexed
      let startLine = timingLine
      // Include optional cue identifier line immediately above timing line (if non-empty and not header)
      if (i > 0 && lines[i - 1].trim() !== "" && !/^WEBVTT\b/i.test(lines[i - 1].trim()) && lines[i - 1].trim() !== "---") {
        const prev = cues[cues.length - 1]
        if (!prev || prev.endLine < i) startLine = i
      }
      let j = i + 1
      const body = []
      while (j < lines.length && lines[j].trim() !== "" && !TIMING_RE.test(lines[j])) {
        body.push(lines[j])
        j++
      }
      const endLine = Math.max(timingLine, j)
      if (Number.isFinite(start) && Number.isFinite(end)) {
        cues.push({
          index: cues.length,
          start,
          end,
          startLine,
          timingLine,
          endLine,
          text: body.join("\n"),
        })
      }
      i = j
      continue
    }
    i++
  }
  return cues
}

export function activeCueAt(cues, sec) {
  const t = Number(sec) || 0
  for (const c of cues) {
    if (t >= c.start && t <= c.end) return c
  }
  return null
}

export function cueAtLine(cues, lineNum) {
  for (const c of cues) {
    if (lineNum >= c.startLine && lineNum <= c.endLine) return c
  }
  return null
}

export function formatCueBlock(startSec, endSec, text = "Caption text") {
  const s = Math.max(0, Number(startSec) || 0)
  const e = Math.max(s + 0.5, Number(endSec) || s + 3)
  return `${formatVttTime(s)} --> ${formatVttTime(e)}\n${text}`
}

export function replaceCueTiming(timingLineText, newStart, newEnd) {
  const arrow = timingLineText.indexOf("-->")
  if (arrow < 0) return timingLineText
  const curStart = parseVttTime(timingLineText.slice(0, arrow))
  const rest = timingLineText.slice(arrow + 3).trim()
  const sp = rest.search(/\s/)
  const curEndStr = sp < 0 ? rest : rest.slice(0, sp)
  const settings = sp < 0 ? "" : rest.slice(sp)
  const curEnd = parseVttTime(curEndStr)
  let s = newStart != null ? Math.max(0, newStart) : curStart
  let e = newEnd != null ? Math.max(0, newEnd) : curEnd
  if (e <= s) e = s + 0.5
  return `${formatVttTime(s)} --> ${formatVttTime(e)}${settings}`
}

export function stripFrontmatterToVtt(docText = "") {
  let s = String(docText || "").replace(/\r\n/g, "\n")
  if (s.startsWith("---\n")) {
    const end = s.indexOf("\n---\n", 4)
    if (end >= 0) s = s.slice(end + 5)
  }
  // Normalize SRT commas in timestamps to WebVTT dots so <track> always parses cleanly.
  s = s.replace(/(\d{1,2}:\d{2}:\d{2}),(\d{3})/g, "$1.$2")
  s = s.trimStart()
  if (!/^WEBVTT\b/.test(s)) s = "WEBVTT\n\n" + s
  return s
}

const CSS = `
.vtt-split{display:grid;grid-template-columns:minmax(280px,420px) minmax(0,1fr);gap:14px;align-items:start}
@media(max-width:920px){.vtt-split{grid-template-columns:1fr}}
.vtt-pane{position:sticky;top:48px;z-index:3;border:1px solid var(--line,#d0d5dd);border-radius:8px;background:var(--bg,#fff);padding:10px;display:flex;flex-direction:column;gap:8px;font:13px/1.4 system-ui,sans-serif}
@media(max-width:920px){.vtt-pane{position:static}}
.vtt-head{display:flex;align-items:center;justify-content:space-between;gap:6px;font-size:12.5px}
.vtt-pane video,.vtt-pane audio{display:block;width:100%;max-width:100%;border-radius:5px;background:#111}
.vtt-pane audio{background:transparent;min-height:40px}
.vtt-bar{display:flex;flex-wrap:wrap;align-items:center;gap:5px}
.vtt-bar button,.vtt-bar select{font:inherit;font-size:12px;padding:3px 8px;border:1px solid var(--line,#cbd2d9);border-radius:5px;background:var(--bg,#fff);color:inherit;cursor:pointer}
.vtt-bar button.prim{background:var(--link,#1a5fb4);color:#fff;border-color:transparent;font-weight:600}
.vtt-time{font:12px/1.2 ui-monospace,monospace;font-variant-numeric:tabular-nums;color:var(--dim,#5c6573)}
.vtt-cue-preview{padding:6px 8px;border-radius:5px;background:light-dark(#f3f5f7,#20262a);font-size:12.5px;min-height:2.4em;white-space:pre-wrap}
.vtt-opts{display:flex;flex-wrap:wrap;gap:10px;font-size:12px;color:var(--dim,#5c6573)}
.vtt-opts label{display:inline-flex;align-items:center;gap:4px;cursor:pointer}
#cm .vtt-active-line{background:light-dark(rgba(26,95,180,.13),rgba(110,168,254,.18));box-shadow:inset 3px 0 0 var(--link,#1a5fb4)}
`

export function mountVttEditor({ ed, CM, info }) {
  const { StateEffect, StateField, Decoration, EditorView, vttCompartment } = CM
  const view = ed.view
  const cm = document.getElementById("cm")
  if (!cm || !info) return null

  if (!document.getElementById("vtt-edit-css")) {
    const st = document.createElement("style")
    st.id = "vtt-edit-css"
    st.textContent = CSS
    document.head.appendChild(st)
  }

  // Switch to plain monospace mode so WebVTT timestamps and cues render cleanly.
  const tb = document.getElementById("tb")
  const modeBtn = document.getElementById("mode")
  if (tb && modeBtn && !tb.classList.contains("plain")) modeBtn.click()

  const setActiveCue = StateEffect.define()
  const activeCueField = StateField.define({
    create() { return Decoration.none },
    update(decos, tr) {
      decos = decos.map(tr.changes)
      for (const e of tr.effects) {
        if (e.is(setActiveCue)) {
          const cue = e.value
          if (!cue) { decos = Decoration.none; continue }
          const items = []
          const maxLine = tr.state.doc.lines
          for (let ln = Math.max(1, cue.startLine); ln <= Math.min(maxLine, cue.endLine); ln++) {
            items.push(Decoration.line({ class: "vtt-active-line" }).range(tr.state.doc.line(ln).from))
          }
          decos = Decoration.set(items, true)
        }
      }
      return decos
    },
    provide: f => EditorView.decorations.from(f),
  })

  // Wrap #cm in a side-by-side grid alongside the sticky media pane.
  const split = document.createElement("div")
  split.className = "vtt-split"
  const pane = document.createElement("aside")
  pane.className = "vtt-pane"
  pane.setAttribute("aria-label", "Synced video caption preview")

  const head = document.createElement("div")
  head.className = "vtt-head"
  const titleEl = document.createElement("strong")
  titleEl.textContent = `${info.media} (${info.kind === "chapters" ? "chapters" : info.lang})`
  const timeEl = document.createElement("span")
  timeEl.className = "vtt-time"
  timeEl.textContent = "00:00.0 / 00:00.0"
  head.append(titleEl, timeEl)

  const media = document.createElement(info.isAudio ? "audio" : "video")
  media.controls = true
  media.playsInline = true
  media.preload = "metadata"
  media.src = "/f/" + encodeURIComponent(info.media)

  const mkBtn = (txt, fn, cls = "", title = "") => {
    const b = document.createElement("button")
    b.type = "button"; b.textContent = txt
    if (cls) b.className = cls
    if (title) b.title = title
    b.onmousedown = e => e.preventDefault()
    b.onclick = fn
    return b
  }

  let cues = parseVttBlocks(view.state.doc.toString())
  let lastActiveIdx = -1
  let trackURL = null
  let trackEl = null
  let trackTimer = null

  const refreshLiveTrack = () => {
    cues = parseVttBlocks(view.state.doc.toString())
    if (info.kind === "chapters") return
    const vtt = stripFrontmatterToVtt(view.state.doc.toString())
    const nextURL = URL.createObjectURL(new Blob([vtt], { type: "text/vtt" }))
    if (trackEl) trackEl.remove()
    if (trackURL) URL.revokeObjectURL(trackURL)
    trackURL = nextURL
    trackEl = document.createElement("track")
    trackEl.kind = "captions"
    trackEl.srclang = info.lang || "en"
    trackEl.label = "Live draft"
    trackEl.default = true
    trackEl.src = nextURL
    media.appendChild(trackEl)
    for (let i = 0; i < media.textTracks.length; i++) media.textTracks[i].mode = "showing"
  }

  const togglePlay = () => {
    if (media.paused) media.play().catch(() => {})
    else media.pause()
  }
  const nudge = delta => {
    const dur = Number.isFinite(media.duration) ? media.duration : Infinity
    media.currentTime = Math.min(dur, Math.max(0, (media.currentTime || 0) + delta))
  }

  const insertCueAtPlayhead = () => {
    const t = media.currentTime || 0
    const dur = Number.isFinite(media.duration) && media.duration > t ? Math.min(media.duration, t + 3) : t + 3
    const block = formatCueBlock(t, dur, "")
    const doc = view.state.doc
    const next = parseVttBlocks(doc.toString()).find(c => c.start > t)
    if (next) { // cues stay in the order of time
      const at = doc.line(next.startLine).from
      view.dispatch({ changes: { from: at, insert: block + "\n\n" }, selection: { anchor: at + block.length } })
      view.focus()
      return
    }
    const prefix = doc.length > 0 && !doc.sliceString(Math.max(0, doc.length - 2)).endsWith("\n\n")
      ? (doc.sliceString(doc.length - 1) === "\n" ? "\n" : "\n\n")
      : ""
    const ins = prefix + block + "\n"
    const cursorPos = doc.length + ins.length - 1
    view.dispatch({ changes: { from: doc.length, to: doc.length, insert: ins }, selection: { anchor: cursorPos } })
    view.focus()
  }

  const setBoundary = which => {
    const lineNum = view.state.doc.lineAt(view.state.selection.main.head).number
    const cue = cueAtLine(cues, lineNum)
    if (!cue) return
    const ln = view.state.doc.line(cue.timingLine)
    const t = media.currentTime || 0
    const updated = replaceCueTiming(ln.text, which === "start" ? t : null, which === "end" ? t : null)
    view.dispatch({ changes: { from: ln.from, to: ln.to, insert: updated } })
    view.focus()
  }

  const playBtn = mkBtn("▶ Play", togglePlay, "prim", "Play/Pause (Alt+Space)")
  const backBtn = mkBtn("⏪ -2s", () => nudge(-2), "", "Rewind 2 seconds")
  const fwdBtn = mkBtn("⏩ +2s", () => nudge(2), "", "Forward 2 seconds")
  const insBtn = mkBtn("+ Cue here", insertCueAtPlayhead, "", "Insert new cue block at current playhead")
  const setStartBtn = mkBtn("Set start", () => setBoundary("start"), "", "Set active cue start to playhead")
  const setEndBtn = mkBtn("Set end", () => setBoundary("end"), "", "Set active cue end to playhead")

  const spdSel = document.createElement("select")
  spdSel.setAttribute("aria-label", "Playback speed")
  for (const r of ["0.5", "0.75", "1", "1.25", "1.5", "2"]) {
    const o = document.createElement("option"); o.value = r; o.textContent = r + "×"
    if (r === "1") o.selected = true
    spdSel.appendChild(o)
  }
  const syncSpeed = () => {
    const r = Math.min(4, Math.max(0.25, +spdSel.value || 1))
    media.defaultPlaybackRate = r
    if (Math.abs(media.playbackRate - r) > 0.001) media.playbackRate = r
  }
  spdSel.onchange = syncSpeed

  const bar1 = document.createElement("div"); bar1.className = "vtt-bar"
  bar1.append(playBtn, backBtn, fwdBtn, spdSel)
  const bar2 = document.createElement("div"); bar2.className = "vtt-bar"
  bar2.append(insBtn, setStartBtn, setEndBtn)

  const cuePreview = document.createElement("div")
  cuePreview.className = "vtt-cue-preview"
  cuePreview.textContent = "Click any cue in the editor to jump there, or press Alt+Space to play/pause."

  const opts = document.createElement("div"); opts.className = "vtt-opts"
  const mkOpt = (label, checked) => {
    const l = document.createElement("label")
    const i = document.createElement("input"); i.type = "checkbox"; i.checked = checked
    l.append(i, label); return { l, i }
  }
  const pauseOnEdit = mkOpt("Pause while typing", true)
  const clickSeeks = mkOpt("Click cue to seek", true)
  opts.append(pauseOnEdit.l, clickSeeks.l)

  pane.append(head, media, bar1, bar2, cuePreview, opts)

  cm.before(split)
  split.append(pane, cm)

  const syncHighlight = () => {
    const t = media.currentTime || 0
    const dur = Number.isFinite(media.duration) ? media.duration : 0
    timeEl.textContent = `${formatVttTime(t).slice(3, 10)} / ${formatVttTime(dur).slice(3, 10)}`
    const hit = activeCueAt(cues, t)
    const idx = hit ? hit.index : -1
    if (idx !== lastActiveIdx) {
      lastActiveIdx = idx
      view.dispatch({ effects: setActiveCue.of(hit) })
      cuePreview.textContent = hit ? `[${formatVttTime(hit.start).slice(3, 10)}] ${hit.text || "(empty cue)"}` : "—"
    }
  }

  media.addEventListener("timeupdate", syncHighlight)
  media.addEventListener("seeked", () => { syncSpeed(); syncHighlight() })
  media.addEventListener("loadedmetadata", () => { syncSpeed(); syncHighlight() })
  media.addEventListener("play", () => { syncSpeed(); playBtn.textContent = "⏸ Pause" })
  media.addEventListener("playing", syncSpeed)
  media.addEventListener("pause", () => { playBtn.textContent = "▶ Play" })

  let lastClickedLine = -1
  const listener = EditorView.updateListener.of(u => {
    if (u.docChanged) {
      if (pauseOnEdit.i.checked && !media.paused) media.pause()
      clearTimeout(trackTimer)
      trackTimer = setTimeout(() => { refreshLiveTrack(); lastActiveIdx = -1; syncHighlight() }, 200)
    }
    if (u.selectionSet && clickSeeks.i.checked && !u.docChanged) {
      const ln = u.state.doc.lineAt(u.state.selection.main.head).number
      if (ln !== lastClickedLine) {
        lastClickedLine = ln
        const cue = cueAtLine(cues, ln)
        if (cue && Math.abs((media.currentTime || 0) - cue.start) > 0.25) {
          media.currentTime = cue.start
          syncHighlight()
        }
      }
    }
  })

  const keyHandler = EditorView.domEventHandlers({
    keydown(e) {
      if (e.altKey && e.code === "Space") {
        e.preventDefault()
        togglePlay()
        return true
      }
      if (e.altKey && (e.key === "ArrowLeft" || e.key === "ArrowRight")) {
        e.preventDefault()
        nudge(e.key === "ArrowLeft" ? -2 : 2)
        return true
      }
      return false
    },
  })

  view.dispatch({ effects: vttCompartment.reconfigure([activeCueField, listener, keyHandler]) })
  refreshLiveTrack()
  syncHighlight()

  return {
    destroy() {
      clearTimeout(trackTimer)
      if (trackURL) URL.revokeObjectURL(trackURL)
      view.dispatch({ effects: vttCompartment.reconfigure([]) })
    },
  }
}
