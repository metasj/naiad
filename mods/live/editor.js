// The button Live in the editor.
// Zero collab logic runs until someone clicks "Live" or joins an active room;
// the OT client & cursor UI live in lazy-loaded /s/static/live.js.
import {Compartment, ChangeSet, StateEffect, StateField, Transaction} from "@codemirror/state"
import {EditorView, Decoration, WidgetType} from "@codemirror/view"
import {undo, redo} from "@codemirror/commands"
import {hooks} from "../../ed/hooks.js"
import {open, close, button, el} from "../../ed/popup.js"
import "./editor.css"

const liveCompartment = new Compartment()
hooks.always.push(() => liveCompartment.of([]))

const CM = {ChangeSet, StateEffect, StateField, Transaction, EditorView, Decoration, WidgetType, undo, redo, liveCompartment}
let activeLive = null

// Skip fenced code blocks (``` / ~~~) and preserve 1-based ## / ### heading indices
// matching sections.go so duplicate headings resolve deterministically.
function listHeadings(doc) {
  const out = []
  let fenceChar = "", fenceLen = 0, idx = 0
  for (let i = 1; i <= doc.lines; i++) {
    const line = doc.line(i).text
    const trimmed = line.replace(/^ {0,3}/, "")
    if (fenceChar) {
      let k = 0
      while (k < trimmed.length && trimmed[k] === fenceChar) k++
      if (k >= fenceLen && trimmed.slice(k).trim() === "") { fenceChar = ""; fenceLen = 0 }
      continue
    }
    if (trimmed.startsWith("```") || trimmed.startsWith("~~~")) {
      const ch = trimmed[0]
      let k = 0
      while (k < trimmed.length && trimmed[k] === ch) k++
      if (k >= 3 && (ch === "~" || !trimmed.slice(k).includes("`"))) { fenceChar = ch; fenceLen = k; continue }
    }
    const m = /^(#{2,3})[ \t]+(.+?)\s*#*\s*$/.exec(trimmed)
    if (m) {
      idx++
      out.push({title: m[2].trim(), index: idx})
    }
  }
  return out
}

async function enterLive(ed, page, section, sectionIndex = 0, roomKey = "") {
  if (activeLive) return
  const liveURL = "/s/static/live.js"
  const mod = await import(liveURL)
  const sess = await mod.startLiveSession({
    ed, CM, page, section, sectionIndex, roomKey,
    onClose: () => { activeLive = null },
  })
  if (sess) activeLive = sess
}

hooks.buttons.push({
  name: "live",
  label: "Live",
  title: "Turn this page or a section into a shared-cursor brainstorming scratchpad",
  after: "table",
  run(ed) {
    if (ed.form?.elements?.section) return
    if (activeLive) { activeLive.focusBar(); return }
    const page = ed.form?.dataset?.title
    if (!page) { alert("Save this page once before starting a live session."); return }
    const rect = document.querySelector("#tb [data-do=live]")?.getBoundingClientRect() || document.getElementById("tb").getBoundingClientRect()
    const box = open(rect, "Start live scratchpad")
    box.back = () => ed.view.focus()
    const sel = el("select")
    const optAll = el("option", "", "Whole page")
    optAll.value = ""
    sel.append(optAll)
    const heads = listHeadings(ed.view.state.doc)
    const seenCounts = new Map()
    for (const h of heads) {
      const n = (seenCounts.get(h.title.toLowerCase()) || 0) + 1
      seenCounts.set(h.title.toLowerCase(), n)
      const o = el("option", "", n > 1 ? `§ ${h.title} (#${n})` : `§ ${h.title}`)
      o.value = JSON.stringify(h)
      sel.append(o)
    }
    const lbl = el("label", "", "Shared zone ")
    lbl.append(sel)
    const note = el("p", "dim", "Switches to plain Markdown with shared cursors, separate undo stacks, and zero edit conflicts. Unsaved edits stay preserved as a suggested draft if everyone leaves.")
    const startBtn = button("Start live session", async () => {
      startBtn.disabled = true
      try {
        close()
        const picked = sel.value ? JSON.parse(sel.value) : {title: "", index: 0}
        await enterLive(ed, page, picked.title, picked.index)
      } catch (e) {
        alert(e.message || "Could not start live session.")
      }
    })
    const bar = el("div", "bar")
    bar.append(startBtn, button("Cancel", () => { close(); ed.view.focus() }))
    box.append(lbl, note, bar)
    sel.focus({preventScroll: true})
  },
})

// Silently check whether an active live session OR preserved unsaved live draft exists on this page,
// hide Live on single-section edit forms, and offer pre-live draft backup recovery.
hooks.start.push(ed => {
  if (ed.form?.elements?.section) {
    const lb = document.querySelector("#tb [data-do=live]")
    if (lb) lb.hidden = true
    return
  }
  try {
    const bkKey = "draft-backup:" + location.pathname
    const d = JSON.parse(localStorage.getItem(bkKey) || "null")
    if (d && d.text && d.text !== ed.text()) {
      const b = document.createElement("button")
      b.type = "button"
      b.textContent = "Bring back your pre-live text"
      b.onclick = () => {
        ed.put(d.base || "0", d.text)
        ed.touch()
        try { localStorage.removeItem(bkKey) } catch {}
        b.remove()
      }
      ed.status?.append(b)
    }
  } catch {}
  const page = ed.form?.dataset?.title
  if (!page) return
  fetch(`/s/live?page=${encodeURIComponent(page)}&format=json`)
    .then(r => r.ok ? r.json() : null)
    .then(data => {
      const rooms = (data?.rooms || []).filter(rm => rm.active > 0 || rm.hasChanges)
      if (!rooms.length || activeLive) return
      const cm = document.getElementById("cm")
      if (!cm) return
      const wanted = new URLSearchParams(location.search).get("live")
      const rm = rooms.find(x => x.key === wanted) || rooms[0]
      const isDraft = rm.active === 0 && rm.hasChanges
      const banner = el("div", isDraft ? "live-banner live-draft" : "live-banner")
      const meta = el("div", "live-meta")
      if (!isDraft) meta.append(el("span", "live-dot"))
      const scope = rm.section ? `§ ${rm.section}` : "whole page"
      const who = (rm.authors || []).join(", ") || "someone"
      meta.append(
        el("strong", "", isDraft ? "Unsaved live draft" : "Live session open"),
        el("span", "", `(${scope} · ${who})`),
      )
      const acts = el("div", "live-acts")
      if (isDraft) {
        const approveBtn = button("Approve & save", async () => {
          approveBtn.disabled = true
          const r = await fetch("/s/live/save", {
            method: "POST",
            headers: {"Content-Type": "application/json"},
            body: JSON.stringify({key: rm.key, close: true}),
          })
          if (r.ok) {
            const d = await r.json()
            ed.clean()
            banner.remove()
            if (d.url) location = d.url
          } else {
            approveBtn.disabled = false
            alert(await r.text() || "Could not save live draft.")
          }
        })
        approveBtn.className = "prim"
        acts.append(approveBtn)
      }
      const joinBtn = button(isDraft ? "Reopen live" : "Join live session", async () => {
        joinBtn.disabled = true
        try {
          await enterLive(ed, rm.page, rm.section || "", rm.sectionIndex || 0, rm.key)
          if (activeLive) banner.remove()
          else joinBtn.disabled = false
        } catch (e) {
          joinBtn.disabled = false
          alert(e.message || "Could not join live session.")
        }
      })
      if (!isDraft) joinBtn.className = "prim"
      acts.append(joinBtn)
      if (isDraft) {
        const dropBtn = button("Discard draft", async () => {
          if (!confirm("Discard the unsaved live scratchpad draft? You can still restore it from /s/live within 7 days.")) return
          dropBtn.disabled = true
          const r = await fetch("/s/live/discard", {
            method: "POST",
            headers: {"Content-Type": "application/json"},
            body: JSON.stringify({key: rm.key}),
          })
          if (r.ok) banner.remove()
          else { dropBtn.disabled = false; alert(await r.text() || "Could not discard draft.") }
        })
        acts.append(dropBtn)
      } else {
        acts.append(button("Dismiss", () => banner.remove()))
      }
      banner.append(meta, acts)
      cm.before(banner)
      // "Join live" on the page already said yes.
      if (wanted && wanted === rm.key) joinBtn.click()
    })
    .catch(() => {})
})
