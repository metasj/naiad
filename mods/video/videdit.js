// Lazy-loaded inline video timeline trimmer & consistent frame cropper.
// Loaded strictly on demand via import("/s/static/videdit.js"); zero bytes on normal page/editor load.
// Produces pure declarative Markdown (![[clip.webm#t=3,9|480|loop|muted|crop=80,45,480,270]]) —
// zero server ffmpeg and zero duplicated video files on disk.

export function formatTimeToken(sec) {
  const n = Math.max(0, Math.round((Number(sec) || 0) * 10) / 10)
  return Number.isInteger(n) ? String(n) : n.toFixed(1).replace(/\.0$/, "")
}

export function formatHumanTS(sec) {
  const s = Math.max(0, Number(sec) || 0)
  const total = Math.floor(s)
  const h = Math.floor(total / 3600)
  const m = Math.floor((total % 3600) / 60)
  const r = total % 60
  const frac = Math.floor((s - total) * 10)
  const pad = n => (n < 10 ? "0" : "") + n
  const base = h > 0 ? `${h}:${pad(m)}:${pad(r)}` : `${m}:${pad(r)}`
  return frac ? `${base}.${frac}` : base
}

export function parseVideoOptions(fragment = "", extra = []) {
  let start = 0, end = 0, chapter = ""
  const f = String(fragment || "").replace(/^#/, "").trim()
  if (f) {
    const m = /(?:^|&)t=(\d+(?:\.\d+)?)(?:,(\d+(?:\.\d+)?))?/i.exec(f)
    if (m) {
      start = Math.max(0, parseFloat(m[1]) || 0)
      end = m[2] ? Math.max(0, parseFloat(m[2]) || 0) : 0
    } else {
      chapter = f
    }
  }
  let loop = false, muted = false, crop = null, poster = ""
  const other = []
  for (const raw of extra) {
    const o = String(raw || "").trim()
    if (!o) continue
    const low = o.toLowerCase()
    if (low === "loop") { loop = true; continue }
    if (low === "muted") { muted = true; continue }
    const eq = o.indexOf("=")
    if (eq > 0) {
      const k = o.slice(0, eq).trim().toLowerCase()
      const v = o.slice(eq + 1).trim()
      if (k === "loop") { loop = v !== "0" && v.toLowerCase() !== "false"; continue }
      if (k === "muted") { muted = v !== "0" && v.toLowerCase() !== "false"; continue }
      if (k === "poster" || k === "thumb") { poster = v; continue }
      if (k === "crop") {
        const p = v.split(",").map(n => parseInt(n.trim(), 10))
        if (p.length === 4 && p.every(Number.isFinite) && p[0] >= 0 && p[1] >= 0 && p[2] > 0 && p[3] > 0) crop = p
        continue
      }
    }
    other.push(o)
  }
  return { start, end, chapter, loop, muted, crop, poster, other }
}

export function clampTimeRange(start, end, duration = 0) {
  let s = Math.max(0, Math.round((Number(start) || 0) * 10) / 10)
  let e = Math.max(0, Math.round((Number(end) || 0) * 10) / 10)
  const d = Number(duration) > 0 ? Math.round(Number(duration) * 10) / 10 : 0
  if (d > 0) {
    s = Math.min(s, Math.max(0, d - 0.1))
    if (e > 0) e = Math.min(e, d)
  }
  if (e > 0 && e <= s) e = Math.round((s + 0.1) * 10) / 10
  if (d > 0 && e >= d - 0.05) e = 0
  if (s <= 0.05 && e === 0) return { start: 0, end: 0 }
  return { start: s, end: e }
}

export function clampVideoCrop(c, maxW, maxH, aspect = 0) {
  if (!c || maxW <= 0 || maxH <= 0) return [0, 0, Math.max(1, maxW), Math.max(1, maxH)]
  const minS = Math.min(16, maxW, maxH)
  let [x, y, w, h] = c.map(Math.round)
  w = Math.max(minS, Math.min(w, maxW))
  h = Math.max(minS, Math.min(h, maxH))
  if (aspect > 0) {
    if (w / h > aspect) w = Math.max(minS, Math.round(h * aspect))
    else h = Math.max(minS, Math.round(w / aspect))
    if (w > maxW) { w = maxW; h = Math.max(minS, Math.round(w / aspect)) }
    if (h > maxH) { h = maxH; w = Math.max(minS, Math.round(h * aspect)) }
  }
  x = Math.max(0, Math.min(x, maxW - w))
  y = Math.max(0, Math.min(y, maxH - h))
  return [x, y, w, h]
}

export function isFullVideoCrop(c, maxW, maxH) {
  return !c || (c[0] <= 0 && c[1] <= 0 && c[2] >= maxW && c[3] >= maxH)
}

export function videoCropCSS(crop, natW, natH) {
  if (!crop || crop.length !== 4 || !(crop[2] > 0 && crop[3] > 0) || !(natW > 0 && natH > 0)) return null
  if (isFullVideoCrop(crop, natW, natH)) return null
  const [cx, cy, cw, ch] = crop
  return {
    width: ((natW / cw) * 100).toFixed(4) + "%",
    height: ((natH / ch) * 100).toFixed(4) + "%",
    left: (-(cx / cw) * 100).toFixed(4) + "%",
    top: (-(cy / ch) * 100).toFixed(4) + "%",
  }
}

export function formatVideoEmbed({
  file, px = 0, side = "", start = 0, end = 0, chapter = "",
  loop = false, muted = false, poster = "", crop = null, other = [],
}) {
  let frag = ""
  const ch = String(chapter || "").trim()
  if (ch) {
    frag = "#" + ch
  } else if (start > 0 || end > 0) {
    frag = "#t=" + formatTimeToken(start) + (end > start ? "," + formatTimeToken(end) : "")
  }
  const opts = []
  if (px > 0) opts.push(String(Math.round(px)))
  if (side === "left" || side === "right") opts.push(side)
  if (loop) opts.push("loop")
  if (muted) opts.push("muted")
  if (poster) opts.push("poster=" + poster)
  if (crop && crop.length === 4 && crop[2] > 0 && crop[3] > 0) {
    opts.push("crop=" + crop.map(n => Math.max(0, Math.round(n))).join(","))
  }
  for (const o of other) if (o) opts.push(o)
  return `![[${file}${frag}${opts.length ? "|" + opts.join("|") : ""}]]`
}

// ---- Lazy modal CSS (injected once on first open)

const CSS = `
.vided-back{position:fixed;inset:0;z-index:200;background:rgba(15,18,22,.74);display:flex;align-items:center;justify-content:center;padding:12px}
.vided-dlg{background:var(--bg,#fff);color:var(--ink,#1a1a1a);border:1px solid var(--line,#d0d5dd);border-radius:10px;max-width:780px;width:100%;max-height:95vh;display:flex;flex-direction:column;overflow:hidden;box-shadow:0 16px 48px rgba(0,0,0,.38);font:13px/1.4 system-ui,sans-serif}
.vided-head{display:flex;align-items:center;justify-content:space-between;padding:8px 12px;border-bottom:1px solid var(--line,#e2e5ea);gap:8px}
.vided-title{font-weight:600;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.vided-meta{font-size:12px;color:var(--dim,#667085);font-variant-numeric:tabular-nums}
.vided-stage{position:relative;background:#111318;display:flex;align-items:center;justify-content:center;padding:12px;min-height:180px;max-height:48vh;overflow:hidden;user-select:none}
.vided-wrap{position:relative;display:inline-block;line-height:0;max-width:100%;max-height:44vh}
.vided-wrap video{display:block;max-width:100%;max-height:44vh;width:auto;height:auto;border-radius:2px}
.vided-ov{position:absolute;inset:0;width:100%;height:100%;touch-action:none;cursor:crosshair;outline:none}
.vided-ov:focus-visible{box-shadow:0 0 0 2px #4c8bf5}
.vided-sec{padding:8px 12px;border-top:1px solid var(--line,#e2e5ea);display:flex;flex-direction:column;gap:6px}
.vided-row{display:flex;flex-wrap:wrap;align-items:center;justify-content:space-between;gap:8px}
.vided-grp{display:flex;flex-wrap:wrap;align-items:center;gap:6px}
.vided-track{position:relative;height:14px;background:var(--tint,#eceef2);border-radius:7px;overflow:hidden;cursor:pointer}
.vided-range{position:absolute;top:0;bottom:0;background:rgba(26,95,180,.35);border-left:2px solid var(--link,#1a5fb4);border-right:2px solid var(--link,#1a5fb4)}
.vided-playhead{position:absolute;top:0;bottom:0;width:2px;background:#e03131;pointer-events:none}
.vided-times{display:grid;grid-template-columns:1fr 1fr;gap:8px}
.vided-tctl{display:flex;align-items:center;gap:6px;font-size:12px}
.vided-tctl input[type="range"]{flex:1;min-width:60px}
.vided-tctl input[type="number"]{width:58px;font:inherit;padding:2px 4px;border:1px solid var(--line,#cbd2d9);border-radius:4px;background:var(--bg,#fff);color:inherit;font-variant-numeric:tabular-nums}
.vided-chaps{display:flex;flex-wrap:wrap;gap:4px;align-items:center}
.vided-dlg button{font:inherit;padding:4px 9px;border-radius:6px;border:1px solid var(--line,#cbd2d9);background:var(--bg,#fff);color:inherit;cursor:pointer}
.vided-dlg button:hover{background:rgba(127,127,127,.12)}
.vided-dlg button[aria-pressed="true"]{background:var(--link,#1a5fb4);color:#fff;border-color:transparent}
.vided-dlg button.prim{background:var(--link,#1a5fb4);color:#fff;border-color:transparent;font-weight:600}
.vided-chk{display:inline-flex;align-items:center;gap:4px;cursor:pointer}
.vided-hint{font-size:11.5px;color:var(--dim,#667085)}
`

let styled = false
function ensureStyle() {
  if (styled || typeof document === "undefined") return
  styled = true
  const s = document.createElement("style")
  s.textContent = CSS
  document.head.appendChild(s)
}

const ASPECTS = [["Free", 0], ["16:9", 16 / 9], ["4:3", 4 / 3], ["1:1", 1], ["9:16", 9 / 16]]

function handlePoints(x, y, w, h) {
  return [
    ["nw", x, y], ["n", x + w / 2, y], ["ne", x + w, y],
    ["e", x + w, y + h / 2], ["se", x + w, y + h],
    ["s", x + w / 2, y + h], ["sw", x, y + h], ["w", x, y + h / 2],
  ]
}

export async function openVideoEditor({
  file, videoURL, chapters = [], fragment = "", extra = [], isAudio = false,
}) {
  ensureStyle()
  const init = parseVideoOptions(fragment, extra)
  let start = init.start, end = init.end, chapter = init.chapter
  let loop = init.loop, muted = init.muted
  let crop = init.crop ? [...init.crop] : null
  let aspect = 0
  let duration = 0
  let natW = 0, natH = 0
  let previewingClip = false

  // Resolve initial named chapter to [start, end] for visual preview.
  if (chapter && start === 0 && end === 0 && chapters.length) {
    const low = chapter.toLowerCase()
    const hit = chapters.find(c => String(c.text || "").trim().toLowerCase() === low)
    if (hit) { start = +hit.t || 0; end = +hit.end || 0 }
  }

  return new Promise(resolve => {
    const back = document.createElement("div")
    back.className = "vided-back"
    const dlg = document.createElement("div")
    dlg.className = "vided-dlg"
    dlg.setAttribute("role", "dialog")
    dlg.setAttribute("aria-modal", "true")
    dlg.setAttribute("aria-label", "Trim and crop " + file)
    back.appendChild(dlg)

    const head = document.createElement("div")
    head.className = "vided-head"
    const titleEl = document.createElement("div")
    titleEl.className = "vided-title"
    titleEl.textContent = file
    const metaEl = document.createElement("div")
    metaEl.className = "vided-meta"
    head.append(titleEl, metaEl)

    const stage = document.createElement("div")
    stage.className = "vided-stage"
    const wrap = document.createElement("div")
    wrap.className = "vided-wrap"
    const media = document.createElement(isAudio ? "audio" : "video")
    media.src = videoURL
    media.preload = "metadata"
    if (!isAudio) media.playsInline = true
    else media.controls = true
    media.muted = muted
    wrap.appendChild(media)

    const cv = isAudio ? null : document.createElement("canvas")
    let ctx = null
    if (cv) {
      cv.className = "vided-ov"
      cv.tabIndex = 0
      cv.setAttribute("role", "application")
      cv.setAttribute("aria-label", "Video frame crop region. Drag handles to crop, arrows to nudge, Esc to cancel.")
      wrap.appendChild(cv)
      ctx = cv.getContext("2d")
    }
    stage.appendChild(wrap)

    const mkBtn = (label, fn, cls = "") => {
      const b = document.createElement("button")
      b.type = "button"
      b.textContent = label
      if (cls) b.className = cls
      b.onclick = fn
      return b
    }

    // ---- Timeline trim controls
    const timeSec = document.createElement("div")
    timeSec.className = "vided-sec"

    const track = document.createElement("div")
    track.className = "vided-track"
    const rangeBar = document.createElement("div")
    rangeBar.className = "vided-range"
    const playhead = document.createElement("div")
    playhead.className = "vided-playhead"
    track.append(rangeBar, playhead)

    const transportRow = document.createElement("div")
    transportRow.className = "vided-row"
    const playGrp = document.createElement("div")
    playGrp.className = "vided-grp"
    const playBtn = mkBtn("▶ Play", () => {
      previewingClip = false
      if (media.paused) media.play().catch(() => {})
      else media.pause()
    })
    const clipBtn = mkBtn("▶ Preview clip", () => {
      previewingClip = true
      media.currentTime = start
      media.play().catch(() => {})
    })
    const timeRead = document.createElement("span")
    timeRead.className = "vided-meta"
    timeRead.textContent = "0:00 / 0:00"
    playGrp.append(playBtn, clipBtn, timeRead)

    const setGrp = document.createElement("div")
    setGrp.className = "vided-grp"
    const setInBtn = mkBtn("Set In", () => {
      chapter = ""
      start = Math.round(media.currentTime * 10) / 10
      if (end > 0 && end <= start) end = duration > 0 ? Math.min(duration, start + 0.5) : 0
      syncTimelineUI()
    })
    const setOutBtn = mkBtn("Set Out", () => {
      chapter = ""
      const cur = Math.round(media.currentTime * 10) / 10
      end = cur > start ? cur : Math.round((start + 0.5) * 10) / 10
      syncTimelineUI()
    })
    const clearTrimBtn = mkBtn("Full timeline", () => {
      chapter = ""; start = 0; end = 0
      syncTimelineUI()
    })
    setGrp.append(setInBtn, setOutBtn, clearTrimBtn)
    transportRow.append(playGrp, setGrp)

    const timesGrid = document.createElement("div")
    timesGrid.className = "vided-times"
    const mkTimeCtl = (label, onChange) => {
      const box = document.createElement("label")
      box.className = "vided-tctl"
      const sp = document.createElement("span")
      sp.textContent = label
      const rng = document.createElement("input")
      rng.type = "range"; rng.min = "0"; rng.max = "60"; rng.step = "0.1"; rng.value = "0"
      const num = document.createElement("input")
      num.type = "number"; num.min = "0"; num.step = "0.1"; num.value = "0"
      rng.oninput = () => { num.value = rng.value; onChange(parseFloat(rng.value) || 0) }
      num.onchange = () => { rng.value = num.value; onChange(parseFloat(num.value) || 0) }
      box.append(sp, rng, num)
      return { box, rng, num }
    }
    const inCtl = mkTimeCtl("In (s)", v => {
      chapter = ""
      start = Math.max(0, v)
      if (end > 0 && end <= start) end = Math.min(duration || start + 1, start + 0.5)
      if (media.readyState >= 1) media.currentTime = start
      syncTimelineUI()
    })
    const outCtl = mkTimeCtl("Out (s)", v => {
      chapter = ""
      end = v <= 0 || (duration > 0 && v >= duration - 0.05) ? 0 : Math.max(start + 0.1, v)
      if (media.readyState >= 1 && end > 0) media.currentTime = end
      syncTimelineUI()
    })
    timesGrid.append(inCtl.box, outCtl.box)
    timeSec.append(track, transportRow, timesGrid)

    // Optional chapter presets row
    const chapBtns = []
    if (chapters.length) {
      const chRow = document.createElement("div")
      chRow.className = "vided-chaps"
      const lbl = document.createElement("span")
      lbl.className = "vided-meta"
      lbl.textContent = "Chapters:"
      chRow.appendChild(lbl)
      for (const ch of chapters) {
        const b = mkBtn(`${ch.ts || formatHumanTS(ch.t)} ${ch.text}`, () => {
          chapter = ch.text
          start = +ch.t || 0
          end = +ch.end || 0
          if (media.readyState >= 1) media.currentTime = start
          syncTimelineUI()
        })
        chapBtns.push([b, ch.text])
        chRow.appendChild(b)
      }
      timeSec.appendChild(chRow)
    }

    // ---- Frame crop + loop/muted + actions
    const actSec = document.createElement("div")
    actSec.className = "vided-sec"
    const barRow = document.createElement("div")
    barRow.className = "vided-row"

    const leftGrp = document.createElement("div")
    leftGrp.className = "vided-grp"
    const aspBtns = []
    if (!isAudio) {
      for (const [lbl, a] of ASPECTS) {
        const b = mkBtn(lbl, () => setAspect(a))
        aspBtns.push([b, a])
        leftGrp.appendChild(b)
      }
      leftGrp.appendChild(mkBtn("Full frame", () => {
        aspect = 0
        if (natW && natH) crop = [0, 0, natW, natH]
        drawOverlay()
      }))
    }
    const mkChk = (label, checked, onChange) => {
      const l = document.createElement("label")
      l.className = "vided-chk"
      const i = document.createElement("input")
      i.type = "checkbox"; i.checked = checked
      i.onchange = () => onChange(i.checked)
      l.append(i, label)
      return { l, i }
    }
    const loopChk = mkChk("Loop", loop, v => { loop = v; updateMeta() })
    const mutedChk = mkChk("Muted", muted, v => { muted = v; media.muted = v; updateMeta() })
    leftGrp.append(loopChk.l, mutedChk.l)

    const rightGrp = document.createElement("div")
    rightGrp.className = "vided-grp"
    const resetAll = () => {
      chapter = ""; start = 0; end = 0; loop = false; muted = false; aspect = 0
      loopChk.i.checked = false; mutedChk.i.checked = false; media.muted = false
      if (natW && natH) crop = [0, 0, natW, natH]
      syncTimelineUI()
      drawOverlay()
    }
    const finish = res => {
      try { media.pause() } catch {}
      window.removeEventListener("resize", onResize)
      back.remove()
      resolve(res)
    }
    const applyAndClose = () => {
      const ranged = chapter ? { start: 0, end: 0 } : clampTimeRange(start, end, duration)
      const finalCrop = (!isAudio && natW && natH && crop && !isFullVideoCrop(crop, natW, natH))
        ? clampVideoCrop(crop, natW, natH, 0)
        : null
      finish({
        start: ranged.start,
        end: ranged.end,
        chapter,
        loop,
        muted,
        crop: finalCrop,
        poster: init.poster,
        other: init.other,
      })
    }
    rightGrp.append(
      mkBtn("Reset", resetAll),
      mkBtn("Cancel", () => finish(null)),
      mkBtn("Apply", applyAndClose, "prim")
    )
    barRow.append(leftGrp, rightGrp)
    const hint = document.createElement("div")
    hint.className = "vided-hint"
    hint.textContent = isAudio
      ? "Set In/Out points or pick a chapter to clip without duplicating the audio file."
      : "Drag on the video to crop every frame consistently, and set In/Out points or pick a chapter. Esc cancels."
    actSec.append(barRow, hint)

    // ---- Overlay drawing & pointer crop interaction
    let dispW = 0, dispH = 0, scaleX = 1, scaleY = 1

    function updateMeta() {
      const bits = []
      if (chapter) bits.push("#" + chapter)
      else if (start > 0 || end > 0) bits.push(`#t=${formatTimeToken(start)}${end > start ? "," + formatTimeToken(end) : ""}`)
      if (!isAudio && natW && natH && crop && !isFullVideoCrop(crop, natW, natH)) {
        bits.push(`crop ${crop[2]}×${crop[3]} @${crop[0]},${crop[1]}`)
      }
      if (loop) bits.push("loop")
      if (muted) bits.push("muted")
      metaEl.textContent = bits.length ? bits.join(" · ") : (natW ? `${natW}×${natH}` : "Full video")
    }

    function syncTimelineUI() {
      const dur = duration || Math.max(60, end || start + 10)
      inCtl.rng.max = String(dur); outCtl.rng.max = String(dur)
      inCtl.rng.value = String(start); inCtl.num.value = formatTimeToken(start)
      const effEnd = end > start ? end : dur
      outCtl.rng.value = String(effEnd); outCtl.num.value = end > 0 ? formatTimeToken(end) : ""
      outCtl.num.placeholder = duration > 0 ? formatTimeToken(duration) : "end"
      if (dur > 0) {
        const lPct = Math.min(100, Math.max(0, (start / dur) * 100))
        const rPct = Math.min(100, Math.max(lPct, (effEnd / dur) * 100))
        rangeBar.style.left = lPct + "%"
        rangeBar.style.width = Math.max(0.5, rPct - lPct) + "%"
        playhead.style.left = Math.min(100, Math.max(0, (media.currentTime / dur) * 100)) + "%"
      }
      timeRead.textContent = `${formatHumanTS(media.currentTime)} / ${formatHumanTS(duration)}`
      for (const [b, txt] of chapBtns) b.setAttribute("aria-pressed", chapter === txt ? "true" : "false")
      updateMeta()
    }

    function layoutOverlay() {
      if (!cv || !natW || !natH) return
      const r = media.getBoundingClientRect()
      if (!r.width || !r.height) return
      dispW = Math.round(r.width)
      dispH = Math.round(r.height)
      scaleX = dispW / natW
      scaleY = dispH / natH
      const dpr = Math.min(window.devicePixelRatio || 1, 2)
      cv.width = Math.max(1, Math.round(dispW * dpr))
      cv.height = Math.max(1, Math.round(dispH * dpr))
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
    }

    function drawOverlay() {
      if (!cv || !ctx) { updateMeta(); return }
      if (!natW || !natH) { updateMeta(); return }
      if (!dispW || !dispH) layoutOverlay()
      if (!crop) crop = [0, 0, natW, natH]
      ctx.clearRect(0, 0, dispW, dispH)
      const cx = crop[0] * scaleX, cy = crop[1] * scaleY, cw = crop[2] * scaleX, ch = crop[3] * scaleY
      if (!isFullVideoCrop(crop, natW, natH)) {
        ctx.fillStyle = "rgba(0,0,0,.52)"
        ctx.fillRect(0, 0, dispW, cy)
        ctx.fillRect(0, cy + ch, dispW, dispH - (cy + ch))
        ctx.fillRect(0, cy, cx, ch)
        ctx.fillRect(cx + cw, cy, dispW - (cx + cw), ch)
      }
      ctx.strokeStyle = "rgba(255,255,255,.35)"
      ctx.lineWidth = 1
      ctx.beginPath()
      for (let i = 1; i <= 2; i++) {
        ctx.moveTo(cx + (cw * i) / 3, cy); ctx.lineTo(cx + (cw * i) / 3, cy + ch)
        ctx.moveTo(cx, cy + (ch * i) / 3); ctx.lineTo(cx + cw, cy + (ch * i) / 3)
      }
      ctx.stroke()
      ctx.strokeStyle = "#fff"
      ctx.lineWidth = 1.5
      ctx.strokeRect(cx + 0.5, cy + 0.5, Math.max(1, cw - 1), Math.max(1, ch - 1))
      ctx.fillStyle = "#fff"
      ctx.strokeStyle = "#111318"
      ctx.lineWidth = 1
      for (const [, px, py] of handlePoints(cx, cy, cw, ch)) {
        ctx.fillRect(px - 4, py - 4, 8, 8)
        ctx.strokeRect(px - 4, py - 4, 8, 8)
      }
      for (const [b, a] of aspBtns) b.setAttribute("aria-pressed", aspect === a ? "true" : "false")
      updateMeta()
    }

    function setAspect(a) {
      aspect = a
      if (!natW || !natH) return
      if (!crop) crop = [0, 0, natW, natH]
      if (a > 0) {
        const cx = crop[0] + crop[2] / 2, cy = crop[1] + crop[3] / 2
        let nw = crop[2], nh = Math.round(nw / a)
        if (nh > natH) { nh = natH; nw = Math.round(nh * a) }
        if (nw > natW) { nw = natW; nh = Math.round(nw / a) }
        crop = clampVideoCrop([cx - nw / 2, cy - nh / 2, nw, nh], natW, natH, a)
      }
      drawOverlay()
    }

    if (cv) {
      const hitTest = (px, py) => {
        const cx = crop[0] * scaleX, cy = crop[1] * scaleY, cw = crop[2] * scaleX, ch = crop[3] * scaleY
        for (const [name, hx, hy] of handlePoints(cx, cy, cw, ch)) {
          if (Math.abs(px - hx) <= 10 && Math.abs(py - hy) <= 10) return name
        }
        if (px >= cx && px <= cx + cw && py >= cy && py <= cy + ch) return "move"
        return "new"
      }
      const ptIn = e => { const r = cv.getBoundingClientRect(); return [e.clientX - r.left, e.clientY - r.top] }
      let drag = null
      cv.onpointerdown = e => {
        if (!natW || !natH) return
        e.preventDefault()
        cv.focus({ preventScroll: true })
        const [px, py] = ptIn(e)
        drag = { mode: hitTest(px, py), px, py, start: [...crop] }
        cv.setPointerCapture(e.pointerId)
      }
      cv.onpointermove = e => {
        if (!natW || !natH) return
        const [px, py] = ptIn(e)
        if (!drag) {
          const m = hitTest(px, py)
          cv.style.cursor = m === "move" ? "move" : m === "new" ? "crosshair" : m + "-resize"
          return
        }
        const dx = (px - drag.px) / scaleX, dy = (py - drag.py) / scaleY
        const [x, y, w, h] = drag.start
        if (drag.mode === "move") {
          crop = clampVideoCrop([x + dx, y + dy, w, h], natW, natH, 0)
        } else if (drag.mode === "new") {
          const x0 = Math.min(drag.px, px) / scaleX, y0 = Math.min(drag.py, py) / scaleY
          const nw = Math.abs(px - drag.px) / scaleX, nh = Math.abs(py - drag.py) / scaleY
          if (nw >= 8 && nh >= 8) crop = clampVideoCrop([x0, y0, nw, nh], natW, natH, aspect)
        } else {
          let l = x, t = y, r = x + w, b = y + h
          if (drag.mode.includes("w")) l = Math.min(r - 16, Math.max(0, x + dx))
          if (drag.mode.includes("e")) r = Math.max(l + 16, Math.min(natW, x + w + dx))
          if (drag.mode.includes("n")) t = Math.min(b - 16, Math.max(0, y + dy))
          if (drag.mode.includes("s")) b = Math.max(t + 16, Math.min(natH, y + h + dy))
          let nw = r - l, nh = b - t
          if (aspect > 0) {
            if (drag.mode === "n" || drag.mode === "s") nw = nh * aspect
            else nh = nw / aspect
            if (drag.mode.includes("w")) l = r - nw
            if (drag.mode.includes("n")) t = b - nh
          }
          crop = clampVideoCrop([l, t, nw, nh], natW, natH, aspect)
        }
        drawOverlay()
      }
      cv.onpointerup = e => { if (drag) { drag = null; try { cv.releasePointerCapture(e.pointerId) } catch {} } }
      cv.onpointercancel = () => { drag = null }
    }

    track.onclick = e => {
      if (!duration) return
      const r = track.getBoundingClientRect()
      const frac = Math.min(1, Math.max(0, (e.clientX - r.left) / r.width))
      media.currentTime = frac * duration
      syncTimelineUI()
    }

    media.onloadedmetadata = () => {
      duration = Number.isFinite(media.duration) ? media.duration : 0
      if (!isAudio && media.videoWidth && media.videoHeight) {
        natW = media.videoWidth; natH = media.videoHeight
        crop = crop ? clampVideoCrop(crop, natW, natH, 0) : [0, 0, natW, natH]
      }
      if (start > 0 && start < (duration || Infinity)) media.currentTime = start
      requestAnimationFrame(() => { layoutOverlay(); drawOverlay(); syncTimelineUI() })
    }
    media.onplay = () => { playBtn.textContent = "⏸ Pause" }
    media.onpause = () => { playBtn.textContent = "▶ Play" }
    media.ontimeupdate = () => {
      if (previewingClip && end > start && media.currentTime >= end) {
        if (loop) { media.currentTime = start }
        else { media.pause(); previewingClip = false }
      }
      syncTimelineUI()
    }

    dlg.onkeydown = e => {
      if (e.key === "Escape") { e.preventDefault(); finish(null); return }
      if (cv && e.target === cv && natW && natH) {
        if (e.key === "Enter") { e.preventDefault(); applyAndClose(); return }
        const step = e.shiftKey ? 10 : 1
        if (e.key === "ArrowLeft" || e.key === "ArrowRight" || e.key === "ArrowUp" || e.key === "ArrowDown") {
          e.preventDefault()
          const dx = e.key === "ArrowLeft" ? -step : e.key === "ArrowRight" ? step : 0
          const dy = e.key === "ArrowUp" ? -step : e.key === "ArrowDown" ? step : 0
          if (e.altKey) crop = clampVideoCrop([crop[0], crop[1], crop[2] + dx, crop[3] + dy], natW, natH, aspect)
          else crop = clampVideoCrop([crop[0] + dx, crop[1] + dy, crop[2], crop[3]], natW, natH, 0)
          drawOverlay()
        }
      }
    }
    back.onclick = e => { if (e.target === back) finish(null) }
    const onResize = () => { layoutOverlay(); drawOverlay() }
    window.addEventListener("resize", onResize)

    dlg.append(head, stage, timeSec, actSec)
    document.body.appendChild(back)
    syncTimelineUI()
  })
}
