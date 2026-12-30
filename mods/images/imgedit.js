// Lazy-loaded inline image crop / turn / flip editor (T3A).
// Loaded strictly on demand via import("/s/static/imgedit.js"); zero bytes on normal page/editor load.
// Follows canonical FORMAT.md order: EXIF orientation -> turn= (90/180/270 cw) -> flip= (h/v) -> crop=x,y,w,h.

export function parseTransformOptions(extra = []) {
  let turn = 0, flip = "", crop = null
  const other = []
  for (const raw of extra) {
    const o = String(raw || "").trim()
    if (!o) continue
    const eq = o.indexOf("=")
    if (eq > 0) {
      const k = o.slice(0, eq).trim().toLowerCase()
      const v = o.slice(eq + 1).trim().toLowerCase()
      if (k === "turn") {
        const d = parseInt(v, 10)
        if (d === 90 || d === 180 || d === 270) turn = d
        continue
      }
      if (k === "flip") {
        if (v === "h" || v === "v") flip = v
        continue
      }
      if (k === "crop") {
        const p = v.split(",").map(n => parseInt(n.trim(), 10))
        if (p.length === 4 && p.every(Number.isFinite) && p[0] >= 0 && p[1] >= 0 && p[2] > 0 && p[3] > 0) crop = p
        continue
      }
    }
    other.push(o)
  }
  return { turn, flip, crop, other }
}

export function formatTransformOptions({ turn = 0, flip = "", crop = null, other = [] }) {
  const out = []
  if (turn === 90 || turn === 180 || turn === 270) out.push("turn=" + turn)
  if (flip === "h" || flip === "v") out.push("flip=" + flip)
  if (crop && crop.length === 4 && crop[2] > 0 && crop[3] > 0) {
    out.push("crop=" + crop.map(n => Math.max(0, Math.round(n))).join(","))
  }
  for (const o of other) if (o) out.push(o)
  return out
}

export function transformedSize(natW, natH, turn) {
  return (turn === 90 || turn === 270) ? { w: natH, h: natW } : { w: natW, h: natH }
}

export function clampCrop(c, maxW, maxH, aspect = 0) {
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

export function isFullCrop(c, maxW, maxH) {
  return !c || (c[0] <= 0 && c[1] <= 0 && c[2] >= maxW && c[3] >= maxH)
}

export function suggestDerivedName(file) {
  const m = /^(.+?)(\.(?:jpe?g|png|gif|webp))$/i.exec(String(file || "").trim())
  if (!m) return (file || "image") + " crop.jpg"
  const [, stem, ext] = m
  const n = /^(.+ crop)(?: (\d+))?$/i.exec(stem)
  if (n) return `${n[1]} ${n[2] ? (+n[2] + 1) : 2}${ext}`
  return `${stem} crop${ext}`
}

// updateDerivedPage gives a file page other steps and leaves the rest of it as its editors wrote it.
export function updateDerivedPage(text, { turn = 0, flip = "", crop = null }) {
  const page = String(text).replace(/\r\n/g, "\n")
  const m = /^---\n([\s\S]*?)\n---(?=\n|$)/.exec(page)
  if (!m) return null
  const steps = []
  if (turn === 90 || turn === 180 || turn === 270) steps.push(["turn", turn])
  if (flip === "h" || flip === "v") steps.push(["flip", flip])
  if (crop && crop.length === 4 && crop[2] > 0 && crop[3] > 0) steps.push(["crop", crop.map(n => Math.max(0, Math.round(n))).join(",")])
  const head = m[1].split("\n").filter(l => !/^(?:turn|flip|crop|steps)\s*:/i.test(l))
  const at = head.findIndex(l => /^from\s*:/i.test(l))
  if (at < 0 || !steps.length) return null
  head.splice(at + 1, 0, ...steps.map(([k, v]) => `${k}: ${v}`))
  const rest = page.slice(m[0].length).replace(/^- \*\*Steps:\*\* `[^`\n]*`$/m, () => "- **Steps:** `" + steps.map(x => x.join("=")).join("|") + "`")
  return "---\n" + head.join("\n") + "\n---" + rest
}

export function formatDerivedPage({ title, from, turn = 0, flip = "", crop = null }) {
  const fm = ["---", "type: file", `from: ${from}`]
  const steps = []
  if (turn === 90 || turn === 180 || turn === 270) {
    fm.push(`turn: ${turn}`)
    steps.push("turn=" + turn)
  }
  if (flip === "h" || flip === "v") {
    fm.push(`flip: ${flip}`)
    steps.push("flip=" + flip)
  }
  if (crop && crop.length === 4 && crop[2] > 0 && crop[3] > 0) {
    const cs = crop.map(n => Math.max(0, Math.round(n))).join(",")
    fm.push(`crop: ${cs}`)
    steps.push("crop=" + cs)
  }
  fm.push("---")
  return `${fm.join("\n")}\n# ${title}\n\n![[${title}]]\n\n- **Derived from:** [[${from}]]\n- **Steps:** \`${steps.join("|")}\`\n`
}

// ---- Lazy modal CSS (injected once on first open)

const CSS = `
.imged-back{position:fixed;inset:0;z-index:200;background:rgba(15,18,22,.72);display:flex;align-items:center;justify-content:center;padding:12px}
.imged-dlg{background:var(--bg,#fff);color:var(--ink,#1a1a1a);border:1px solid var(--line,#d0d5dd);border-radius:10px;max-width:760px;width:100%;max-height:94vh;display:flex;flex-direction:column;overflow:hidden;box-shadow:0 16px 48px rgba(0,0,0,.35);font:13px/1.4 system-ui,sans-serif}
.imged-head{display:flex;align-items:center;justify-content:space-between;padding:8px 12px;border-bottom:1px solid var(--line,#e2e5ea);gap:8px}
.imged-title{font-weight:600;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.imged-meta{font-size:12px;color:var(--dim,#667085);font-variant-numeric:tabular-nums}
.imged-stage{position:relative;flex:1;min-height:240px;max-height:62vh;background:#16181d;display:flex;align-items:center;justify-content:center;overflow:hidden;padding:14px;user-select:none}
.imged-stage canvas{display:block;max-width:100%;max-height:100%;touch-action:none;cursor:crosshair;outline:none;border-radius:2px}
.imged-stage canvas:focus-visible{box-shadow:0 0 0 2px #4c8bf5}
.imged-bar{display:flex;flex-wrap:wrap;align-items:center;justify-content:space-between;gap:8px;padding:8px 12px;border-top:1px solid var(--line,#e2e5ea)}
.imged-grp{display:flex;flex-wrap:wrap;align-items:center;gap:4px}
.imged-dlg button{font:inherit;padding:4px 9px;border-radius:6px;border:1px solid var(--line,#cbd2d9);background:var(--bg,#fff);color:inherit;cursor:pointer}
.imged-dlg button:hover{background:rgba(127,127,127,.12)}
.imged-dlg button[aria-pressed="true"]{background:var(--link,#1a5fb4);color:#fff;border-color:transparent}
.imged-dlg button.prim{background:var(--link,#1a5fb4);color:#fff;border-color:transparent;font-weight:600}
.imged-savebar{display:flex;flex-wrap:wrap;align-items:center;gap:6px;padding:6px 12px;border-top:1px solid var(--line,#e2e5ea);background:var(--tint,#f6f7f9)}
.imged-savebar[hidden]{display:none}
.imged-savebar input{flex:1;min-width:180px;font:inherit;padding:4px 8px;border:1px solid var(--line,#cbd2d9);border-radius:6px;background:var(--bg,#fff);color:inherit}
.imged-hint{font-size:11.5px;color:var(--dim,#667085);padding:0 12px 6px}
`

let styled = false
function ensureStyle() {
  if (styled || typeof document === "undefined") return
  styled = true
  const s = document.createElement("style")
  s.textContent = CSS
  document.head.appendChild(s)
}

const ASPECTS = [["Free", 0], ["1:1", 1], ["4:3", 4 / 3], ["3:2", 3 / 2], ["16:9", 16 / 9]]

export async function openImageEditor({ file, previewURL, naturalW = 0, naturalH = 0, extra = [], derived = false, from = "" }) {
  ensureStyle()
  const init = parseTransformOptions(extra)
  let turn = init.turn, flip = init.flip, aspect = 0
  let natW = naturalW, natH = naturalH
  let crop = init.crop ? [...init.crop] : null

  const img = new Image()
  img.decoding = "async"
  const loaded = new Promise((res, rej) => {
    img.onload = () => res()
    img.onerror = () => rej(new Error("Could not load image preview."))
  })
  img.src = previewURL
  await loaded
  if (!natW || !natH) {
    natW = img.naturalWidth
    natH = img.naturalHeight
  }

  return new Promise(resolve => {
    const back = document.createElement("div")
    back.className = "imged-back"
    const dlg = document.createElement("div")
    dlg.className = "imged-dlg"
    dlg.setAttribute("role", "dialog")
    dlg.setAttribute("aria-modal", "true")
    dlg.setAttribute("aria-label", "Crop and turn " + file)
    back.appendChild(dlg)

    const head = document.createElement("div")
    head.className = "imged-head"
    const titleEl = document.createElement("div")
    titleEl.className = "imged-title"
    titleEl.textContent = file
    const metaEl = document.createElement("div")
    metaEl.className = "imged-meta"
    head.append(titleEl, metaEl)

    const stage = document.createElement("div")
    stage.className = "imged-stage"
    const cv = document.createElement("canvas")
    cv.tabIndex = 0
    cv.setAttribute("role", "application")
    cv.setAttribute("aria-label", "Crop region. Use arrow keys to move, Shift+arrows for 10px, Alt+arrows to resize, R to rotate, H or V to flip, Enter to apply.")
    stage.appendChild(cv)
    const ctx = cv.getContext("2d")

    const hint = document.createElement("div")
    hint.className = "imged-hint"
    hint.textContent = "Drag inside to move, corners to resize. Keys: arrows (Shift 10px, Alt resize), R turn, H/V flip, Enter apply, Esc cancel."

    const bar = document.createElement("div")
    bar.className = "imged-bar"
    const leftGrp = document.createElement("div")
    leftGrp.className = "imged-grp"
    const aspGrp = document.createElement("div")
    aspGrp.className = "imged-grp"
    const actGrp = document.createElement("div")
    actGrp.className = "imged-grp"
    bar.append(leftGrp, aspGrp, actGrp)

    const mkBtn = (label, fn, cls = "") => {
      const b = document.createElement("button")
      b.type = "button"
      b.textContent = label
      if (cls) b.className = cls
      b.onclick = fn
      return b
    }

    const curBounds = () => transformedSize(natW, natH, turn)
    const ensureCrop = () => {
      const { w, h } = curBounds()
      crop = crop ? clampCrop(crop, w, h, aspect) : [0, 0, w, h]
    }
    ensureCrop()

    let dispW = 0, dispH = 0, scale = 1

    function layoutCanvas() {
      const { w, h } = curBounds()
      const maxW = Math.max(220, Math.min(700, stage.clientWidth - 28 || 640))
      const maxH = Math.max(180, Math.min(460, Math.floor(window.innerHeight * 0.56)))
      scale = Math.min(maxW / w, maxH / h, 1)
      dispW = Math.max(1, Math.round(w * scale))
      dispH = Math.max(1, Math.round(h * scale))
      const dpr = Math.min(window.devicePixelRatio || 1, 2)
      cv.width = Math.round(dispW * dpr)
      cv.height = Math.round(dispH * dpr)
      cv.style.width = dispW + "px"
      cv.style.height = dispH + "px"
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
    }

    function draw() {
      const { w, h } = curBounds()
      if (!dispW || !dispH) layoutCanvas()
      ctx.clearRect(0, 0, dispW, dispH)

      // Apply FORMAT.md order: EXIF (already in img) -> turn CW -> flip H/V.
      ctx.save()
      ctx.translate(dispW / 2, dispH / 2)
      if (flip === "h") ctx.scale(-1, 1)
      if (flip === "v") ctx.scale(1, -1)
      if (turn) ctx.rotate((turn * Math.PI) / 180)
      const drawW = (turn === 90 || turn === 270) ? dispH : dispW
      const drawH = (turn === 90 || turn === 270) ? dispW : dispH
      ctx.drawImage(img, -drawW / 2, -drawH / 2, drawW, drawH)
      ctx.restore()

      // Crop rectangle in display coordinates
      const cx = crop[0] * scale, cy = crop[1] * scale, cw = crop[2] * scale, ch = crop[3] * scale
      // Dim outside crop
      ctx.fillStyle = "rgba(0,0,0,.52)"
      ctx.fillRect(0, 0, dispW, cy)
      ctx.fillRect(0, cy + ch, dispW, dispH - (cy + ch))
      ctx.fillRect(0, cy, cx, ch)
      ctx.fillRect(cx + cw, cy, dispW - (cx + cw), ch)

      // Rule of thirds + border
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

      // 8 resize handles
      const pts = handlePoints(cx, cy, cw, ch)
      ctx.fillStyle = "#fff"
      ctx.strokeStyle = "#16181d"
      ctx.lineWidth = 1
      for (const [, px, py] of pts) {
        ctx.fillRect(px - 4, py - 4, 8, 8)
        ctx.strokeRect(px - 4, py - 4, 8, 8)
      }

      // Status readout
      const bits = [`${crop[2]} × ${crop[3]} px`]
      if (turn) bits.push(`turn=${turn}`)
      if (flip) bits.push(`flip=${flip}`)
      if (!isFullCrop(crop, w, h)) bits.push(`@${crop[0]},${crop[1]}`)
      metaEl.textContent = bits.join(" · ")
      flipHBtn.setAttribute("aria-pressed", flip === "h" ? "true" : "false")
      flipVBtn.setAttribute("aria-pressed", flip === "v" ? "true" : "false")
      for (const [b, a] of aspBtns) b.setAttribute("aria-pressed", aspect === a ? "true" : "false")
    }

    function handlePoints(x, y, w, h) {
      return [
        ["nw", x, y], ["n", x + w / 2, y], ["ne", x + w, y],
        ["e", x + w, y + h / 2], ["se", x + w, y + h],
        ["s", x + w / 2, y + h], ["sw", x, y + h], ["w", x, y + h / 2],
      ]
    }

    function hitTest(px, py) {
      const cx = crop[0] * scale, cy = crop[1] * scale, cw = crop[2] * scale, ch = crop[3] * scale
      for (const [name, hx, hy] of handlePoints(cx, cy, cw, ch)) {
        if (Math.abs(px - hx) <= 10 && Math.abs(py - hy) <= 10) return name
      }
      if (px >= cx && px <= cx + cw && py >= cy && py <= cy + ch) return "move"
      return "new"
    }

    const rotateBy = delta => {
      turn = (turn + delta + 360) % 360
      const { w, h } = curBounds()
      crop = clampCrop([0, 0, w, h], w, h, aspect)
      layoutCanvas()
      draw()
    }
    const toggleFlip = axis => {
      const prev = flip
      flip = flip === axis ? "" : axis
      const { w, h } = curBounds()
      if (crop && !isFullCrop(crop, w, h)) {
        if (prev === "h" || flip === "h") crop = clampCrop([w - crop[0] - crop[2], crop[1], crop[2], crop[3]], w, h, 0)
        if (prev === "v" || flip === "v") crop = clampCrop([crop[0], h - crop[1] - crop[3], crop[2], crop[3]], w, h, 0)
      }
      draw()
    }
    const setAspect = a => {
      aspect = a
      const { w, h } = curBounds()
      if (a > 0) {
        const cx = crop[0] + crop[2] / 2, cy = crop[1] + crop[3] / 2
        let nw = crop[2], nh = Math.round(nw / a)
        if (nh > h) { nh = h; nw = Math.round(nh * a) }
        if (nw > w) { nw = w; nh = Math.round(nw / a) }
        crop = clampCrop([cx - nw / 2, cy - nh / 2, nw, nh], w, h, a)
      }
      draw()
    }
    const resetAll = () => {
      turn = 0; flip = ""; aspect = 0
      crop = [0, 0, natW, natH]
      layoutCanvas()
      draw()
    }
    const finish = result => {
      window.removeEventListener("resize", onResize)
      back.remove()
      resolve(result)
    }
    const curResult = (mode = "inline", targetFile = file) => {
      const { w, h } = curBounds()
      const finalCrop = isFullCrop(crop, w, h) ? null : crop
      return {
        mode,
        targetFile,
        from: from || file,
        turn,
        flip,
        crop: finalCrop,
        extra: formatTransformOptions({ turn, flip, crop: finalCrop, other: init.other }),
      }
    }
    const applyAndClose = () => {
      const res = curResult(derived ? "update-derived" : "inline", file)
      if (derived && !res.turn && !res.flip && !res.crop) { // a file page without a step shows no picture
        saveBar.hidden = false
        saveErr.textContent = "Crop, turn, or flip first."
        return
      }
      finish(res)
    }

    const saveBar = document.createElement("div")
    saveBar.className = "imged-savebar"
    saveBar.hidden = true
    const nameIn = document.createElement("input")
    nameIn.type = "text"
    nameIn.value = suggestDerivedName(file)
    nameIn.setAttribute("aria-label", "New derived file name")
    const saveErr = document.createElement("span")
    saveErr.className = "imged-meta"
    const confirmNewDerived = () => {
      const res = curResult("new-derived", nameIn.value.trim())
      if (!res.turn && !res.flip && !res.crop) {
        saveErr.textContent = "Crop, turn, or flip first."
        return
      }
      let target = res.targetFile.replace(/[/\\]/g, "").trim()
      if (!target) { saveErr.textContent = "Enter a file name."; return }
      if (!/\.(?:jpe?g|png|gif|webp)$/i.test(target)) {
        const ext = (res.from.match(/\.(?:jpe?g|png|gif|webp)$/i) || [".jpg"])[0]
        target += ext
      }
      res.targetFile = target
      finish(res)
    }
    saveBar.append(
      nameIn,
      mkBtn("Save file", confirmNewDerived, "prim"),
      mkBtn("Hide", () => { saveBar.hidden = true; cv.focus({ preventScroll: true }) }),
      saveErr
    )

    const flipHBtn = mkBtn("⇄ Flip H", () => toggleFlip("h"))
    const flipVBtn = mkBtn("⇅ Flip V", () => toggleFlip("v"))
    leftGrp.append(
      mkBtn("↺ -90°", () => rotateBy(-90)),
      mkBtn("↻ +90°", () => rotateBy(90)),
      flipHBtn,
      flipVBtn
    )

    const aspBtns = ASPECTS.map(([lbl, a]) => {
      const b = mkBtn(lbl, () => setAspect(a))
      aspGrp.appendChild(b)
      return [b, a]
    })
    const saveAsBtn = mkBtn(derived ? "Save as copy…" : "Save as file…", () => {
      saveErr.textContent = ""
      saveBar.hidden = !saveBar.hidden
      if (!saveBar.hidden) { nameIn.focus(); nameIn.select() }
    })
    actGrp.append(
      mkBtn("Reset", resetAll),
      mkBtn("Cancel", () => finish(null)),
      saveAsBtn,
      mkBtn(derived ? "Update file" : "Apply", applyAndClose, "prim")
    )

    // Pointer interaction (mouse + touch)
    let drag = null
    const ptInCanvas = e => {
      const r = cv.getBoundingClientRect()
      return [e.clientX - r.left, e.clientY - r.top]
    }
    cv.onpointerdown = e => {
      e.preventDefault()
      cv.focus({ preventScroll: true })
      const [px, py] = ptInCanvas(e)
      const mode = hitTest(px, py)
      drag = { mode, px, py, start: [...crop] }
      cv.setPointerCapture(e.pointerId)
    }
    cv.onpointermove = e => {
      const [px, py] = ptInCanvas(e)
      if (!drag) {
        const m = hitTest(px, py)
        cv.style.cursor = m === "move" ? "move" : m === "new" ? "crosshair" : m + "-resize"
        return
      }
      const { w: maxW, h: maxH } = curBounds()
      const dx = (px - drag.px) / scale, dy = (py - drag.py) / scale
      let [x, y, w, h] = drag.start
      if (drag.mode === "move") {
        crop = clampCrop([x + dx, y + dy, w, h], maxW, maxH, 0)
      } else if (drag.mode === "new") {
        const x0 = Math.min(drag.px, px) / scale, y0 = Math.min(drag.py, py) / scale
        const nw = Math.abs(px - drag.px) / scale, nh = Math.abs(py - drag.py) / scale
        if (nw >= 8 && nh >= 8) crop = clampCrop([x0, y0, nw, nh], maxW, maxH, aspect)
      } else {
        let l = x, t = y, r = x + w, b = y + h
        if (drag.mode.includes("w")) l = Math.min(r - 16, Math.max(0, x + dx))
        if (drag.mode.includes("e")) r = Math.max(l + 16, Math.min(maxW, x + w + dx))
        if (drag.mode.includes("n")) t = Math.min(b - 16, Math.max(0, y + dy))
        if (drag.mode.includes("s")) b = Math.max(t + 16, Math.min(maxH, y + h + dy))
        let nw = r - l, nh = b - t
        if (aspect > 0) {
          if (drag.mode === "n" || drag.mode === "s") nw = nh * aspect
          else nh = nw / aspect
          if (drag.mode.includes("w")) l = r - nw
          if (drag.mode.includes("n")) t = b - nh
        }
        crop = clampCrop([l, t, nw, nh], maxW, maxH, aspect)
      }
      draw()
    }
    cv.onpointerup = e => { if (drag) { drag = null; try { cv.releasePointerCapture(e.pointerId) } catch {} } }
    cv.onpointercancel = () => { drag = null }

    // Keyboard controls
    dlg.onkeydown = e => {
      if (e.key === "Escape") { e.preventDefault(); finish(null); return }
      if (e.target.tagName === "INPUT") {
        if (e.key === "Enter") { e.preventDefault(); confirmNewDerived() }
        return
      }
      if (e.key === "Enter" && e.target === cv) { e.preventDefault(); applyAndClose(); return }
      const { w: maxW, h: maxH } = curBounds()
      const step = e.shiftKey ? 10 : 1
      if (e.key === "ArrowLeft" || e.key === "ArrowRight" || e.key === "ArrowUp" || e.key === "ArrowDown") {
        e.preventDefault()
        const dx = e.key === "ArrowLeft" ? -step : e.key === "ArrowRight" ? step : 0
        const dy = e.key === "ArrowUp" ? -step : e.key === "ArrowDown" ? step : 0
        if (e.altKey) crop = clampCrop([crop[0], crop[1], crop[2] + dx, crop[3] + dy], maxW, maxH, aspect)
        else crop = clampCrop([crop[0] + dx, crop[1] + dy, crop[2], crop[3]], maxW, maxH, 0)
        draw()
        return
      }
      if (e.key === "r") { e.preventDefault(); rotateBy(90) }
      else if (e.key === "R") { e.preventDefault(); rotateBy(-90) }
      else if (e.key === "h" || e.key === "H") { e.preventDefault(); toggleFlip("h") }
      else if (e.key === "v" || e.key === "V") { e.preventDefault(); toggleFlip("v") }
      else if (e.key === "0") { e.preventDefault(); resetAll() }
    }
    back.onclick = e => { if (e.target === back) finish(null) }

    const onResize = () => { layoutCanvas(); draw() }
    window.addEventListener("resize", onResize)

    dlg.append(head, stage, hint, saveBar, bar)
    document.body.appendChild(back)
    layoutCanvas()
    draw()
    cv.focus({ preventScroll: true })
  })
}
