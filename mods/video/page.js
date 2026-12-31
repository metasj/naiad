// Thin vanilla JS for mod/video: seamless caption switching without pausing,
// playback speed, interactive chapter markers, loop/timeline clipping, consistent
// frame cropping, live-synced transcript, #t= deep-links, and resumable uploads.

const CAP_KEY = "naiad-cap-lang"
const SPD_KEY = "naiad-play-speed"
const MAX_RETRIES = 5

function parseT(hash) {
  const m = /(?:^|[#&])t=(\d+(?:\.\d+)?)(?:,(\d+(?:\.\d+)?))?/i.exec(hash || "")
  return m ? { start: +m[1], end: m[2] ? +m[2] : 0 } : null
}

function fmtTS(sec) {
  const t = Math.max(0, Math.floor(sec || 0))
  const h = Math.floor(t / 3600), m = Math.floor((t % 3600) / 60), s = t % 60
  const pad = n => (n < 10 ? "0" : "") + n
  return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${m}:${pad(s)}`
}

for (const fig of document.querySelectorAll(".naiad-video")) {
  const media = fig.querySelector("video,audio")
  if (!media) continue
  const sel = fig.querySelector(".nv-lang")
  const spdSel = fig.querySelector(".nv-speed")
  const editLink = fig.querySelector(".nv-editcap")
  const trans = fig.querySelector(".nv-trans")
  const list = trans?.querySelector(".nv-cues")
  const sum = trans?.querySelector("summary")
  const chapBtns = [...fig.querySelectorAll(".nv-ch[data-t]")]
  const clipBadge = fig.querySelector(".nv-clip")
  const fullBtn = fig.querySelector(".nv-full")
  let rows = [...(list?.querySelectorAll("li[data-t]") || [])]
  let clipStart = +(media.dataset.start || 0)
  let activeEnd = +(media.dataset.end || 0)
  let pendingStart = clipStart

  // Apply playback speed (persisted across videos). Setting both defaultPlaybackRate
  // and playbackRate prevents Chrome from resetting speed to 1x on preload="none" load or loop.
  const applySpeed = (rate, persist) => {
    const r = Math.min(4, Math.max(0.25, +rate || 1))
    media.defaultPlaybackRate = r
    media.playbackRate = r
    if (persist) {
      try { localStorage.setItem(SPD_KEY, String(r)) } catch {}
    }
  }
  const syncSpeed = () => {
    if (!spdSel) return
    const r = Math.min(4, Math.max(0.25, +spdSel.value || 1))
    media.defaultPlaybackRate = r
    if (Math.abs(media.playbackRate - r) > 0.001) media.playbackRate = r
  }
  if (spdSel) {
    let savedSpd = null
    try { savedSpd = localStorage.getItem(SPD_KEY) } catch {}
    if (savedSpd && [...spdSel.options].some(o => o.value === savedSpd)) {
      spdSel.value = savedSpd
      applySpeed(savedSpd, false)
    }
    spdSel.addEventListener("change", () => applySpeed(spdSel.value, true))
    media.addEventListener("play", syncSpeed)
    media.addEventListener("playing", syncSpeed)
    media.addEventListener("seeked", syncSpeed)
  }

  // Apply consistent single-frame crop (data-crop="x,y,w,h") + custom transport bar so controls aren't clipped.
  const cropSpec = (media.dataset.crop || "").split(",").map(Number)
  const ctrl = fig.querySelector(".nv-ctrl")
  const playBtn = ctrl?.querySelector(".nv-play")
  const seekIn = ctrl?.querySelector(".nv-seek")
  const timeEl = ctrl?.querySelector(".nv-time")
  const muteBtn = ctrl?.querySelector(".nv-mute")
  const fsBtn = ctrl?.querySelector(".nv-fs")
  const applyCropBox = (natW, natH) => {
    if (cropSpec.length !== 4 || !(cropSpec[2] > 0 && cropSpec[3] > 0) || !(natW > 0 && natH > 0)) return
    const [cx, cy, cw, ch] = cropSpec
    media.style.width = ((natW / cw) * 100).toFixed(4) + "%"
    media.style.height = ((natH / ch) * 100).toFixed(4) + "%"
    media.style.left = (-(cx / cw) * 100).toFixed(4) + "%"
    media.style.top = (-(cy / ch) * 100).toFixed(4) + "%"
  }
  if (cropSpec.length === 4 && cropSpec[2] > 0 && cropSpec[3] > 0 && ctrl) {
    media.controls = false
    ctrl.hidden = false
    const frame = fig.querySelector(".nv-frame")
    const togglePlay = () => {
      if (media.paused) media.play().catch(() => {})
      else media.pause()
    }
    playBtn?.addEventListener("click", togglePlay)
    frame?.addEventListener("click", togglePlay)
    muteBtn?.addEventListener("click", () => {
      media.muted = !media.muted
      muteBtn.textContent = media.muted ? "🔇" : "🔊"
    })
    if (muteBtn) muteBtn.textContent = media.muted ? "🔇" : "🔊"
    fsBtn?.addEventListener("click", () => {
      if (document.fullscreenElement === fig) document.exitFullscreen?.()
      else fig.requestFullscreen?.()
    })
    seekIn?.addEventListener("input", () => {
      const lo = clipStart
      const hi = activeEnd > lo ? activeEnd : (Number.isFinite(media.duration) ? media.duration : 0)
      if (hi > lo) {
        const target = lo + ((hi - lo) * (+seekIn.value)) / 1000
        if (media.readyState >= 1) media.currentTime = target
        else pendingStart = target
      }
    })
    media.addEventListener("play", () => { if (playBtn) playBtn.textContent = "⏸" })
    media.addEventListener("pause", () => { if (playBtn) playBtn.textContent = "▶" })
    // If poster exists, pre-align the crop box before Play using poster dimensions.
    if (media.poster) {
      const pi = new Image()
      pi.onload = () => {
        if (!media.videoWidth && pi.naturalWidth >= cropSpec[0] + cropSpec[2] && pi.naturalHeight >= cropSpec[1] + cropSpec[3]) {
          applyCropBox(pi.naturalWidth, pi.naturalHeight)
        }
      }
      pi.src = media.poster
    }
  }

  // Apply caption language strictly via TextTrack.mode (never pauses or seeks playback!).
  const setLang = (lang, persist) => {
    const tracks = media.textTracks
    for (let i = 0; i < tracks.length; i++) {
      if (tracks[i].kind === "chapters") continue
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

  const jumpTo = (t, end, autoPlay) => {
    activeEnd = end || 0
    if (end) clipStart = t
    if (autoPlay) {
      if (media.readyState >= 1) {
        media.currentTime = t
        media.play().catch(() => {})
      } else {
        pendingStart = t
        media.play().catch(() => {})
      }
    } else {
      pendingStart = t
      if (media.readyState >= 1) media.currentTime = t
    }
  }

  // Allow reader to expand a timeline-cropped clip back to the full recording.
  fullBtn?.addEventListener("click", () => {
    clipStart = 0
    activeEnd = 0
    if (clipBadge) clipBadge.hidden = true
  })

  // Chapter chips jump & play smoothly without duplicating files.
  for (const ch of chapBtns) {
    ch.addEventListener("click", () => {
      clipStart = 0
      if (clipBadge) clipBadge.hidden = true
      jumpTo(+ch.dataset.t, 0, true)
    })
  }

  // Jump & play when user clicks any transcript cue or timestamp button.
  list?.addEventListener("click", e => {
    const li = e.target.closest("li[data-t]")
    if (!li) return
    jumpTo(+li.dataset.t, 0, true)
  })

  // Apply deferred start time, saved speed, and exact frame crop once metadata arrives.
  media.addEventListener("loadedmetadata", () => {
    if (media.videoWidth && media.videoHeight) applyCropBox(media.videoWidth, media.videoHeight)
    syncSpeed()
    if (pendingStart > 0 && pendingStart < (media.duration || Infinity)) {
      media.currentTime = pendingStart
      pendingStart = 0
    }
  })

  // Highlight active cue & chapter on timeupdate, update custom cropped seek bar,
  // and honor #t=start,end (looping back to clipStart when loop is enabled!).
  let lastNow = null
  media.addEventListener("timeupdate", () => {
    const t = media.currentTime
    if (activeEnd > 0 && t >= activeEnd) {
      if (media.loop) {
        media.currentTime = clipStart
        syncSpeed()
        if (media.paused) media.play().catch(() => {})
        return
      }
      activeEnd = 0
      media.pause()
    }
    if (ctrl && !ctrl.hidden) {
      const lo = clipStart
      const hi = activeEnd > lo ? activeEnd : (Number.isFinite(media.duration) ? media.duration : 0)
      if (seekIn && hi > lo) seekIn.value = String(Math.round(Math.min(1, Math.max(0, (t - lo) / (hi - lo))) * 1000))
      if (timeEl) timeEl.textContent = hi > 0 ? `${fmtTS(t)} / ${fmtTS(hi)}` : fmtTS(t)
    }
    for (const ch of chapBtns) {
      ch.classList.toggle("now", t >= +ch.dataset.t && t < +ch.dataset.end)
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
    fig.scrollIntoView({ behavior: "smooth", block: "nearest" })
    if (rows.length) {
      for (const r of rows) r.classList.toggle("now", start >= +r.dataset.t && start <= +r.dataset.end)
    }
    jumpTo(start, end, autoPlay)
  }
}

function targetVideoFor(anchor) {
  const figs = [...document.querySelectorAll(".naiad-video")]
  if (!figs.length) return null
  if (!anchor || figs.length === 1) return figs[0]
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
