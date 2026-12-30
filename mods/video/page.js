// Thin vanilla JS for mod/video: seamless caption switching without pausing,
// live-synced clickable transcript, #t= moment deep-links, and resumable chunked upload UI.

const CAP_KEY = "naiad-cap-lang"
const MAX_RETRIES = 5

function parseT(hash) {
  const m = /(?:^|[#&])t=(\d+(?:\.\d+)?)(?:,(\d+(?:\.\d+)?))?/i.exec(hash || "")
  return m ? { start: +m[1], end: m[2] ? +m[2] : 0 } : null
}

function fmtTS(sec) {
  const t = Math.max(0, Math.floor(sec))
  const h = Math.floor(t / 3600), m = Math.floor((t % 3600) / 60), s = t % 60
  const pad = n => (n < 10 ? "0" : "") + n
  return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${m}:${pad(s)}`
}

for (const fig of document.querySelectorAll(".naiad-video")) {
  const media = fig.querySelector("video,audio")
  if (!media) continue
  const sel = fig.querySelector(".nv-lang")
  const editLink = fig.querySelector(".nv-editcap")
  const trans = fig.querySelector(".nv-trans")
  const list = trans?.querySelector(".nv-cues")
  const sum = trans?.querySelector("summary")
  let rows = [...(list?.querySelectorAll("li[data-t]") || [])]
  let activeEnd = +(media.dataset.end || 0)
  let pendingStart = +(media.dataset.start || 0)

  // Apply caption language strictly via TextTrack.mode (never pauses or seeks playback!).
  const setLang = (lang, persist) => {
    const tracks = media.textTracks
    for (let i = 0; i < tracks.length; i++) {
      tracks[i].mode = (lang && tracks[i].language === lang) ? "showing" : "disabled"
    }
    if (persist) {
      try { localStorage.setItem(CAP_KEY, lang) } catch {}
    }
  }

  const syncTranscript = async opt => {
    if (editLink && opt?.dataset.page) editLink.href = opt.dataset.page
    if (!opt?.value || !opt.dataset.json || !list) return
    try {
      const r = await fetch(opt.dataset.json)
      if (!r.ok) return
      const d = await r.json()
      list.dir = d.dir === "rtl" ? "rtl" : "auto"
      list.replaceChildren(...(d.cues || []).map(c => {
        const li = document.createElement("li")
        li.dataset.t = c.t
        li.dataset.end = c.end
        const btn = document.createElement("button")
        btn.type = "button"
        btn.className = "nv-ts"
        btn.textContent = c.ts || fmtTS(c.t)
        btn.setAttribute("aria-label", "Jump to " + btn.textContent)
        const sp = document.createElement("span")
        sp.className = "nv-txt"
        sp.dir = "auto"
        sp.textContent = c.text
        li.append(btn, sp)
        return li
      }))
      rows = [...list.querySelectorAll("li[data-t]")]
      if (sum) sum.textContent = `Transcript (${d.label || opt.value}, ${rows.length} lines)`
    } catch {}
  }

  // Restore saved caption language if available on this video (keeping transcript in sync).
  if (sel) {
    const initial = sel.value
    let saved = null
    try { saved = localStorage.getItem(CAP_KEY) } catch {}
    if (saved !== null && [...sel.options].some(o => o.value === saved)) {
      sel.value = saved
      setLang(saved, false)
      if (saved !== initial) syncTranscript(sel.selectedOptions[0])
    } else if (sel.value) {
      setLang(sel.value, false)
    }
    sel.addEventListener("change", () => {
      const opt = sel.selectedOptions[0]
      setLang(sel.value, true)
      syncTranscript(opt)
    })
  }

  // Jump & play when user clicks any transcript cue or timestamp button.
  list?.addEventListener("click", e => {
    const li = e.target.closest("li[data-t]")
    if (!li) return
    const t = +li.dataset.t
    activeEnd = 0
    if (media.readyState >= 1) {
      media.currentTime = t
      media.play().catch(() => {})
    } else {
      pendingStart = t
      media.play().catch(() => {})
    }
  })

  // Apply deferred start time once metadata arrives (keeps preload="none" strictly intact!).
  media.addEventListener("loadedmetadata", () => {
    if (pendingStart > 0 && pendingStart < (media.duration || Infinity)) {
      media.currentTime = pendingStart
      pendingStart = 0
    }
  })

  // Highlight active cue on timeupdate and honor optional #t=start,end end-stop once.
  let lastNow = null
  media.addEventListener("timeupdate", () => {
    const t = media.currentTime
    if (activeEnd > 0 && t >= activeEnd) {
      activeEnd = 0
      media.pause()
    }
    let hit = null
    for (const r of rows) {
      const on = t >= +r.dataset.t && t <= +r.dataset.end
      if (on) hit = r
      r.classList.toggle("now", on)
    }
    if (hit && hit !== lastNow) {
      lastNow = hit
      if (trans?.open && list) {
        const top = hit.offsetTop - list.offsetTop
        if (top < list.scrollTop || top + hit.offsetHeight > list.scrollTop + list.clientHeight) {
          list.scrollTop = Math.max(0, top - 32)
        }
      }
    }
  })

  // Expose seek helper for #t= fragment links without triggering preload on page load.
  fig._nvSeek = (start, end, autoPlay) => {
    activeEnd = end || 0
    fig.scrollIntoView({ behavior: "smooth", block: "nearest" })
    if (rows.length) {
      for (const r of rows) r.classList.toggle("now", start >= +r.dataset.t && start <= +r.dataset.end)
    }
    if (autoPlay) {
      if (media.readyState >= 1) {
        media.currentTime = start
        media.play().catch(() => {})
      } else {
        pendingStart = start
        media.play().catch(() => {})
      }
    } else {
      pendingStart = start
      if (media.readyState >= 1) media.currentTime = start
    }
  }
}

function targetVideoFor(anchor) {
  const figs = [...document.querySelectorAll(".naiad-video")]
  if (!figs.length) return null
  if (!anchor || figs.length === 1) return figs[0]
  // Pick the nearest preceding video in document order, falling back to the first.
  let best = figs[0]
  for (const f of figs) {
    if (f.compareDocumentPosition(anchor) & Node.DOCUMENT_POSITION_FOLLOWING) best = f
  }
  return best
}

// Handle page-load #t=95[,120] fragments (no unsolicited autoplay) and in-page #t= clicks.
function applyHashT(autoPlay) {
  const frag = parseT(location.hash)
  if (!frag) return
  const fig = targetVideoFor(null)
  if (fig?._nvSeek) fig._nvSeek(frag.start, frag.end, autoPlay)
}
if (location.hash) applyHashT(false)
window.addEventListener("hashchange", () => applyHashT(false))
document.addEventListener("click", e => {
  const a = e.target.closest("a[href*='#t=']")
  if (!a) return
  const u = new URL(a.href, location.href)
  if (u.pathname !== location.pathname) return
  const frag = parseT(u.hash)
  if (!frag) return
  const fig = targetVideoFor(a)
  if (!fig?._nvSeek) return
  e.preventDefault()
  history.replaceState(null, "", u.hash)
  fig._nvSeek(frag.start, frag.end, true)
})

// Resumable chunked uploader helper on /f/ (uses shared /s/uploads seam with 4 MB chunks).
const upForm = document.getElementById("nv-chunk-form")
if (upForm) {
  const fileIn = upForm.querySelector('input[name="file"]') || upForm.querySelector('input[type="file"]')
  const posterIn = upForm.querySelector('input[name="poster"]')
  const autoPosterIn = upForm.querySelector('input[name="autoposter"]')
  const srcIn = upForm.querySelector('input[name="source"]')
  const capIn = upForm.querySelector('input[name="caption"]')
  const submitBtn = upForm.querySelector('button[type="submit"]')
  const cancelBtn = upForm.querySelector(".nv-up-cancel")
  const out = upForm.querySelector(".nv-up-status")
  const prog = upForm.querySelector("progress")
  let activeID = null
  let aborted = false

  // Extract a JPEG thumbnail frame locally in the browser (zero server ffmpeg).
  const captureVideoThumb = file => new Promise(resolve => {
    const url = URL.createObjectURL(file)
    const v = document.createElement("video")
    v.muted = true; v.playsInline = true; v.preload = "auto"
    const done = blob => { URL.revokeObjectURL(url); resolve(blob) }
    v.onerror = () => done(null)
    v.onloadedmetadata = () => {
      const target = Number.isFinite(v.duration) && v.duration > 0 ? Math.min(1.5, v.duration / 3) : 0
      v.currentTime = target
    }
    v.onseeked = () => {
      try {
        const w = Math.min(v.videoWidth || 640, 960), h = Math.max(1, Math.round((v.videoHeight || 360) * w / (v.videoWidth || 640)))
        const cv = document.createElement("canvas")
        cv.width = w; cv.height = h
        cv.getContext("2d").drawImage(v, 0, 0, w, h)
        cv.toBlob(b => done(b), "image/jpeg", 0.84)
      } catch { done(null) }
    }
    v.src = url
  })

  const uploadBlob = async (blob, filename, mime, source, caption, onProg) => {
    const cr = await fetch("/s/uploads", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ size: blob.size, filename, mime, source, caption }),
    })
    if (!cr.ok) throw new Error(await cr.text())
    const { id, chunkSize = 4 << 20 } = await cr.json()
    activeID = id
    let off = 0, retries = 0
    while (off < blob.size) {
      if (aborted) throw new Error("Upload canceled.")
      const chunk = blob.slice(off, Math.min(off + chunkSize, blob.size))
      const pr = await fetch("/s/uploads/" + id, { method: "PATCH", headers: { "Upload-Offset": String(off) }, body: chunk }).catch(() => null)
      if (!pr || pr.status === 409) {
        if (++retries > MAX_RETRIES) throw new Error("Upload failed after repeated retries.")
        await new Promise(r => setTimeout(r, 300 * retries))
        if (aborted) throw new Error("Upload canceled.")
        const hr = await fetch("/s/uploads/" + id, { method: "HEAD" }).catch(() => null)
        if (!hr || !hr.ok) throw new Error("Upload interrupted.")
        off = +(hr.headers.get("Upload-Offset") || 0)
        continue
      }
      if (!pr.ok) throw new Error(await pr.text())
      retries = 0
      off = +(pr.headers.get("Upload-Offset") || (off + chunk.size))
      if (onProg) onProg(off)
    }
    if (aborted) throw new Error("Upload canceled.")
    const fr = await fetch("/s/uploads/" + id + "/finish", { method: "POST" })
    activeID = null
    if (!fr.ok) throw new Error(await fr.text())
    return fr.json()
  }

  cancelBtn?.addEventListener("click", async () => {
    aborted = true
    if (activeID) {
      const id = activeID
      activeID = null
      await fetch("/s/uploads/" + id, { method: "DELETE" }).catch(() => {})
    }
  })

  upForm.addEventListener("submit", async e => {
    e.preventDefault()
    const file = fileIn?.files?.[0]
    if (!file || submitBtn?.disabled) return
    const say = msg => { if (out) out.textContent = msg }
    aborted = false
    if (submitBtn) submitBtn.disabled = true
    if (cancelBtn) cancelBtn.hidden = false
    try {
      say("Starting upload…")
      if (prog) { prog.hidden = false; prog.max = file.size; prog.value = 0 }
      const res = await uploadBlob(file, file.name, file.type, srcIn?.value || "", capIn?.value || "", off => {
        if (prog) prog.value = off
        say(`Uploaded ${Math.round((off * 100) / file.size)}%`)
      })
      let posterNote = ""
      if (!aborted && res.mime?.startsWith("video/")) {
        let thumbBlob = posterIn?.files?.[0] || null
        let ext = thumbBlob ? (thumbBlob.name.match(/\.(?:jpe?g|png|webp)$/i)?.[0]?.toLowerCase() || ".jpg") : ".jpg"
        if (!thumbBlob && autoPosterIn?.checked) {
          say("Capturing thumbnail…")
          thumbBlob = await captureVideoThumb(file)
        }
        if (thumbBlob && thumbBlob.size > 0) {
          say("Uploading thumbnail…")
          const pres = await uploadBlob(thumbBlob, `${res.title}.poster${ext}`, thumbBlob.type || "image/jpeg", srcIn?.value || "", `Thumbnail for ${res.title}`, null)
          posterNote = ` (thumbnail: ${pres.title})`
        }
      }
      say("")
      const a = document.createElement("a")
      a.href = res.url
      a.textContent = res.title
      out.replaceChildren("Uploaded: ", a, posterNote, res.warning ? " — " + res.warning : "")
    } catch (err) {
      if (activeID && !aborted) {
        await fetch("/s/uploads/" + activeID, { method: "DELETE" }).catch(() => {})
      }
      activeID = null
      say(err.message || "Upload failed.")
    } finally {
      if (submitBtn) submitBtn.disabled = false
      if (cancelBtn) cancelBtn.hidden = true
    }
  })
}
