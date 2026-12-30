// Lightweight editor hook for mod/live (Task 1 10% shared brainstorming scratchpad).
// Zero collab logic runs until someone clicks "Live" or joins an active room;
// the OT client & cursor UI live in lazy-loaded /s/static/live.js.
import {Compartment, ChangeSet, StateEffect, StateField, Transaction} from "@codemirror/state"
import {EditorView, Decoration, WidgetType} from "@codemirror/view"
import {hooks} from "../../ed/hooks.js"
import {open, close, button, el} from "../../ed/popup.js"
import "./editor.css"

const liveCompartment = new Compartment()
hooks.always.push(() => liveCompartment.of([]))

const CM = {ChangeSet, StateEffect, StateField, Transaction, EditorView, Decoration, WidgetType, liveCompartment}
let activeLive = null

function listHeadings(doc) {
  const out = []
  for (let i = 1; i <= doc.lines; i++) {
    const m = /^(#{1,6})\s+(.+?)\s*#*\s*$/.exec(doc.line(i).text)
    if (m) out.push(m[2].trim())
  }
  return out
}

async function enterLive(ed, page, section) {
  if (activeLive) return
  const liveURL = "/s/static/live.js"
  const mod = await import(liveURL)
  activeLive = await mod.startLiveSession({ed, CM, page, section, onClose: () => { activeLive = null }})
}

hooks.buttons.push({
  name: "live",
  label: "Live",
  title: "Turn this page or a section into a shared-cursor brainstorming scratchpad",
  after: "table",
  run(ed) {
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
    for (const h of listHeadings(ed.view.state.doc)) {
      const o = el("option", "", "§ " + h)
      o.value = h
      sel.append(o)
    }
    const lbl = el("label", "", "Shared zone ")
    lbl.append(sel)
    const note = el("p", "dim", "Switches to plain Markdown with shared cursors and zero edit conflicts. Click \"Save this version\" any time to record a normal revision.")
    const startBtn = button("Start live session", async () => {
      startBtn.disabled = true
      try {
        close()
        await enterLive(ed, page, sel.value)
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

// Silently check whether another editor already has a live session open on this page.
hooks.start.push(ed => {
  const page = ed.form?.dataset?.title
  if (!page) return
  fetch(`/s/live?page=${encodeURIComponent(page)}&format=json`)
    .then(r => r.ok ? r.json() : null)
    .then(data => {
      const rooms = data?.rooms || []
      if (!rooms.length || activeLive) return
      const cm = document.getElementById("cm")
      if (!cm) return
      const banner = el("div", "live-banner")
      const meta = el("div", "live-meta")
      const dot = el("span", "live-dot")
      const rm = rooms[0]
      const scope = rm.section ? `§ ${rm.section}` : "whole page"
      const who = (rm.authors || []).join(", ") || "someone"
      meta.append(dot, el("strong", "", "Live session open"), el("span", "", `(${scope} · ${who})`))
      const acts = el("div", "live-acts")
      const joinBtn = button("Join live session", async () => {
        joinBtn.disabled = true
        banner.remove()
        try {
          await enterLive(ed, rm.page, rm.section || "")
        } catch (e) {
          alert(e.message || "Could not join live session.")
        }
      })
      joinBtn.className = "prim"
      acts.append(joinBtn, button("Dismiss", () => banner.remove()))
      banner.append(meta, acts)
      cm.before(banner)
    })
    .catch(() => {})
})
