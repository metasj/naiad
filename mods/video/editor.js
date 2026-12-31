// Video embeds in the visual editor: ![[talk.webm#t=10,30|480|loop|muted|crop=80,45,480,270]],
// with a compact options popup and lazy-loaded timeline trimmer + frame cropper (/s/static/videdit.js).
import {Compartment, StateEffect, StateField} from "@codemirror/state"
import {EditorView, Decoration, WidgetType} from "@codemirror/view"
import {hooks} from "../../ed/hooks.js"
import {open, close, button, el} from "../../ed/popup.js"
import "./editor.css"

const vttCompartment = new Compartment()
hooks.always.push(() => vttCompartment.of([]))

const VTT_PAGE_RE = /^(.+\.(webm|mp4|ogv|ogg|opus|mp3|m4a|wav))\.(chapters|[a-z]{2,3}(?:-[a-z0-9]{2,8})*)\.(vtt|srt)$/i
const AUDIO_EXT = /\.(ogg|opus|mp3|m4a|wav)$/i
const VIDEO = /^!\[\[([^\]|#\n]+\.(?:webm|mp4|ogv|ogg|opus|mp3|m4a|wav))(?:#([^\]|\n]*))?((?:\|[^\]|\n]*)*)\]\]\s*$/i
const CAPTION = /^\*(?![*\s]).*[^*\s]\*\s*$/
const SIZES = [["", "Default (640px)"], ["|800", "Large (800px)"], ["|480", "Medium (480px)"], ["|320", "Small (320px)"]]
const PLACES = [["", "In the middle"], ["|right", "At the right"], ["|left", "At the left"]]

function choice(label, list, value) {
  const l = el("label", "", label + " "), s = l.appendChild(el("select"))
  for (const [v, t] of list) { const o = el("option", "", t); o.value = v; s.append(o) }
  if (!list.some(x => x[0] == value)) { const o = el("option", "", value.slice(1) + " pixels"); o.value = value; s.append(o) }
  s.value = value
  return {l, s}
}

function splitFlags(extra) {
  let loop = false, muted = false, poster = "", crop = ""
  const rest = []
  for (const x of extra || []) {
    const low = x.toLowerCase()
    if (low === "loop") { loop = true; continue }
    if (low === "muted") { muted = true; continue }
    const eq = x.indexOf("=")
    if (eq > 0) {
      const k = x.slice(0, eq).trim().toLowerCase(), v = x.slice(eq + 1).trim()
      if (k === "loop") { loop = v !== "0" && v.toLowerCase() !== "false"; continue }
      if (k === "muted") { muted = v !== "0" && v.toLowerCase() !== "false"; continue }
      if (k === "poster" || k === "thumb") { poster = v; rest.push(x); continue }
      if (k === "crop") { crop = v; rest.push(x); continue }
    }
    rest.push(x)
  }
  return {loop, muted, poster, crop, rest}
}

function change(view, rect, b) {
  const box = open(rect, "Video"); box.back = () => view.focus()
  const size = choice("Size", SIZES, b.px ? "|" + b.px : "")
  const place = choice("Place", PLACES, b.side ? "|" + b.side : "")
  const at = b.at()
  place.s.onchange = () => { if (place.s.value && !size.s.value) size.s.value = "|320" }
  const st = splitFlags(b.extra)
  const mkChk = (lbl, checked) => {
    const l = el("label", "vchk"), i = el("input")
    i.type = "checkbox"; i.checked = checked; l.append(i, lbl)
    return {l, i}
  }
  const loopChk = mkChk("Loop", st.loop), mutedChk = mkChk("Muted", st.muted)

  const save = () => {
    close()
    const opts = []
    if (size.s.value) opts.push(size.s.value.slice(1))
    if (place.s.value) opts.push(place.s.value.slice(1))
    if (loopChk.i.checked) opts.push("loop")
    if (mutedChk.i.checked) opts.push("muted")
    for (const x of st.rest) opts.push(x)
    const frag = b.frag ? "#" + b.frag : ""
    const md = `![[${b.file}${frag}${opts.length ? "|" + opts.join("|") : ""}]]`
    view.dispatch({changes: {from: at, to: at + b.to - b.from, insert: md}})
    view.focus()
  }
  const drop = () => {
    close()
    view.dispatch({changes: {from: at, to: Math.min((b.cap ? at + b.cap.to - b.from : at + b.to - b.from) + 1, view.state.doc.length)}})
    view.focus()
  }
  const trimBtn = button("Trim / crop", async () => {
    trimBtn.disabled = true
    try {
      const videditURL = "/s/static/videdit.js"
      const [mod, chapRes] = await Promise.all([
        import(videditURL),
        fetch(`/s/vtt/${encodeURIComponent(b.file)}/chapters?format=json`).then(r => r.ok ? r.json() : null).catch(() => null),
      ])
      close()
      const curExtra = [...st.rest]
      if (loopChk.i.checked) curExtra.unshift("loop")
      if (mutedChk.i.checked) curExtra.unshift("muted")
      const isAudio = AUDIO_EXT.test(b.file)
      const res = await mod.openVideoEditor({
        file: b.file,
        videoURL: "/f/" + encodeURIComponent(b.file),
        chapters: chapRes?.cues || [],
        fragment: b.frag || "",
        extra: curExtra,
        isAudio,
      })
      if (res) {
        const pxVal = size.s.value ? parseInt(size.s.value.slice(1), 10) : 0
        const sideVal = place.s.value ? place.s.value.slice(1) : ""
        const md = mod.formatVideoEmbed({
          file: b.file,
          px: pxVal,
          side: sideVal,
          start: res.start,
          end: res.end,
          chapter: res.chapter,
          loop: res.loop,
          muted: res.muted,
          poster: res.poster,
          crop: res.crop,
          other: res.other,
        })
        view.dispatch({changes: {from: at, to: at + b.to - b.from, insert: md}})
      }
      view.focus()
    } catch (e) {
      trimBtn.disabled = false
      alert(e.message || "Could not open video editor.")
    }
  })

  const page = el("a", "", "Open its page")
  page.href = "/w/" + encodeURIComponent(b.file).replaceAll("%20", "_")
  page.target = "_blank"; page.rel = "noopener"
  const row = el("div", "bar"), bar = el("div", "bar")
  row.append(size.l, place.l, loopChk.l, mutedChk.l)
  bar.append(button("Save", save), trimBtn, button("Remove video", drop), button("Cancel", () => { close(); view.focus() }), page)
  box.append(row, bar)
  size.s.focus({preventScroll: true})
}

class VideoWidget extends WidgetType {
  constructor(b) { super(); this.b = b }
  eq(o) {
    const a = this.b, b = o.b
    return a.file == b.file && a.frag == b.frag && a.px == b.px && a.side == b.side &&
      (a.extra || []).join("|") == (b.extra || []).join("|") && !a.cap == !b.cap &&
      a.to - a.from == b.to - b.from && (!a.cap || a.cap.to - a.from == b.cap.to - b.from)
  }
  toDOM(view) {
    const {b} = this, d = el("div", "pic vpic opens")
    const w = b.px || (b.side ? 320 : 480)
    if (b.side) d.classList.add(b.side)
    const card = el("div", "vpic-card")
    card.style.width = Math.min(w, 560) + "px"
    card.title = "Click to resize, loop, mute, trim timeline, or crop frame"

    const st = splitFlags(b.extra)
    if (!AUDIO_EXT.test(b.file)) {
      const thumb = el("div", "vpic-thumb")
      const img = el("img")
      const posterFile = st.poster || (b.file + ".poster.jpg")
      img.src = "/f/" + encodeURIComponent(posterFile) + "?w=480"
      img.alt = b.file
      img.onload = () => view.requestMeasure()
      img.onerror = () => img.remove()
      const play = el("span", "vpic-play", "▶")
      thumb.append(img, play)
      card.append(thumb)
    }

    const bar = el("div", "vpic-bar")
    bar.append(el("span", "vpic-name", b.file))
    const tags = []
    if (b.frag) tags.push("#" + b.frag)
    if (st.crop) tags.push("crop=" + st.crop)
    if (st.loop) tags.push("loop")
    if (st.muted) tags.push("muted")
    if (b.px) tags.push(b.px + "px")
    for (const t of tags) bar.append(el("span", "vpic-tag", t))
    card.append(bar)
    d.append(card)

    d.onmousedown = e => {
      e.preventDefault()
      const at = view.posAtDOM(d)
      if (e.target.closest(".addcap")) {
        const t = "\n\n**"
        view.dispatch({changes: {from: at + b.to - b.from, insert: t}, selection: {anchor: at + b.to - b.from + 3}})
        view.focus()
        return
      }
      change(view, card.getBoundingClientRect(), {...b, at: () => at})
    }
    if (!b.cap) {
      const c = d.appendChild(el("button", "addcap", "Add a caption"))
      c.type = "button"
    }
    return d
  }
  ignoreEvent() { return true }
}

hooks.kinds.push({
  name: "video",
  solid: true,
  match(doc, l) {
    const m = l.text.startsWith("![[") && l.text.match(VIDEO)
    if (!m) return null
    const o = m[3].split("|").map(x => x.trim()).filter(Boolean)
    let k = l.number + 1
    while (k <= doc.lines && !doc.line(k).text.trim()) k++
    const c = k > l.number + 1 && k <= doc.lines && CAPTION.test(doc.line(k).text) && (k == doc.lines || !doc.line(k + 1).text.trim()) ? doc.line(k) : null
    let px = 0, side = "", sawPos = false
    const extra = []
    for (const x of o) {
      if (x.includes("=")) { extra.push(x); continue }
      const low = x.toLowerCase()
      if (low == "left" || low == "right") { side = low; continue }
      if (low == "loop" || low == "muted") { extra.push(low); continue }
      if (!sawPos) {
        sawPos = true
        const n = low.match(/^(\d+)(?:px)?$/)
        if (n && +n[1] > 0) { px = +n[1]; continue }
      }
      extra.push(x)
    }
    return {from: l.from, to: l.to, file: m[1], frag: m[2] || "", px, side, extra, cap: c && {from: c.from, to: c.to}}
  },
  widget: b => new VideoWidget(b),
  lines: b => b.cap ? [Decoration.line({class: "caption", attributes: b.side ? {style: `width:${b.px || 320}px;${b.side == "right" ? "margin-left:auto" : ""}`} : {}}).range(b.cap.from)] : [],
})

hooks.start.push(ed => {
  const title = ed.form?.dataset?.title || ""
  if (!VTT_PAGE_RE.test(title)) return
  const vttURL = "/s/static/vttedit.js"
  import(vttURL)
    .then(mod => {
      const info = mod.parseVttPageTitle(title)
      if (!info) return
      mod.mountVttEditor({
        ed,
        CM: {StateEffect, StateField, Decoration, EditorView, vttCompartment},
        info,
      })
    })
    .catch(() => {})
})
