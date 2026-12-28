// The map of a subwiki: every article is a run of cells, read down one narrow column after another.
(() => {
const fig = document.getElementById("map"), name = fig.dataset.name, base = fig.dataset.base || ""
const source = fig.dataset.src || base + "/subwikis/" + encodeURIComponent(name) + "/map?view="
const el = (tag, cls, text) => { const e = document.createElement(tag); if (cls) e.className = cls; if (text) e.textContent = text; return e }
const intro = document.querySelector("article > p")
if (intro && !fig.dataset.src) intro.after(fig) // above the rules, below the first paragraph

const tabs = el("div", "row"), plot = el("div", "plot"), legend = el("div", "row"), more = el("div")
const map = el("canvas"), over = el("canvas"), tip = el("a", "tip")
const go = el("a") // around the picture, and always leading to the article under the pointer, so that every kind of click works
go.append(map)
go.tabIndex = 0
if (fig.dataset.src) go.target = tip.target = "_blank"
tip.hidden = true
tip.setAttribute("aria-live", "polite")
const wait = el("p", "dim", "Drawing the map …")
fig.append(tabs, wait, plot, legend, more)

const kept = {}
let V, titles = [], zoom = -1, at = -1, plan, asked = 0
const bookOf = i => { // the edition that article i is from: its date, and its subwiki if that is another
  if (V.views[V.view].kind !== "all") return V.views[V.view]
  for (const g of V.groups) if ((i -= g.n) < 0) return V.views[g.view]
}
const atOf = i => bookOf(i).at
const link = (t, i = -1) => base + "/w/" + ((i >= 0 && bookOf(i).prefix || V.prefix) + t).split("/").map(p => encodeURIComponent(p.replace(/ /g, "_"))).join("/") + (i >= 0 && atOf(i) ? "?at=" + atOf(i) : "")
const bare = t => t.replace(/^[a-z]{2}\//, "").replace(/ \([^()]*, [^()]+\)$/, "")
const number = n => n.toLocaleString("en")

// The first line is enough to draw; the titles follow it.
async function show(view) {
  const mine = ++asked
  if (!kept[view]) {
    const r = await fetch(source + view)
    if (!r.ok) throw Error(r.status)
    const read = r.body.pipeThrough(new TextDecoderStream()).getReader()
    const got = kept[view] = {titles: []}
    let text = "", part
    const take = lines => { if (!got.v) got.v = JSON.parse(lines.shift()); for (const l of lines) got.titles.push(l) }
    got.first = (async () => {
      while (!got.v && !(part = await read.read()).done) {
        text += part.value
        if (part.value.includes("\n")) { const l = text.split("\n"); text = l.pop(); take(l) }
      }
    })()
    got.first.then(async () => {
      while (!(part = await read.read()).done) { const l = (text + part.value).split("\n"); text = l.pop(); take(l) }
      if (zoom >= 0 && titles === got.titles) draw()
      if (titles === got.titles) parts()
    }).catch(() => delete kept[view])
  }
  const k = kept[view]
  await k.first
  if (mine !== asked) return
  V = k.v; titles = k.titles; zoom = -1
  wait.remove()
  controls(); draw(); parts()
}

function controls() {
  tabs.replaceChildren()
  if (V.views.length > 1) V.views.forEach((x, i) => {
    const b = el("button", "", x.name + " ")
    if (x.years) b.append(el("small", "", x.years))
    b.setAttribute("aria-pressed", i === V.view)
    b.onclick = () => show(i)
    tabs.append(b)
  })
}

// Each kind of article has three: where it starts, the rest of it, and one that is a single cell.
// Colors come from the style sheet, so that they follow the reader's light or dark setting.
function colors() {
  const probe = el("i"), c = document.createElement("canvas").getContext("2d", {willReadFrequently: true})
  fig.append(probe)
  const rgb = v => { probe.style.color = `var(${v})`; c.fillStyle = getComputedStyle(probe).color; c.fillRect(0, 0, 1, 1); return [...c.getImageData(0, 0, 1, 1).data].slice(0, 3) }
  const paper = rgb("--bg"), out = []
  const mix = (a, f) => a.map((x, i) => Math.round(x * f + paper[i] * (1 - f)))
  const all = many()
  if (all) for (let i = 0; i < 24; i++) {
    const ink = rgb("--k" + (i >> 1) % 7)
    out.push([mix(ink, .9), mix(ink, i % 2 ? .6 : .2), mix(ink, .42)])
  } else {
    const one = v => { const c = rgb(v); return [c, c, c] }, two = v => { const c = rgb(v); return [rgb(v + "1"), c, c] }, blue = rgb("--ks")
    out.push(one("--ka"))
    for (const v of ["--kt", "--kh"]) { const c = two(v); out.push(c, [blue, c[1], blue]) } // a part of a treatise starts brighter, the treatise itself in blue
    out.push(one("--kf"), two("--kg"))
  }
  probe.remove()
  return {out, paper, ink: rgbOf()}
  function rgbOf() { fig.append(probe); const x = rgb("--fg"); probe.remove(); return x }
}
const many = () => V.views[V.view].kind === "new"
const css = c => `rgb(${c})`

// How many cells article i has: one for a definition or a short article, at least two for a longer one, so that its start shows.
const cellsOf = (i, scale) => {
  const k = many() ? "" : V.kinds[i]
  return k === "a" || k === "f" ? 1 : Math.max(k === "g" ? 2 : 1, Math.round(V.sizes[i] * V.unit / scale))
}

// arrange finds the finest scale at which the groups fit into the width, in bands of columns.
function arrange(taller = 1) {
  const W = Math.floor(fig.clientWidth), narrow = W < 640, named = V.groups.some(g => g.name.length > 3)
  const groups = zoom < 0 ? V.groups : [V.groups[zoom]]
  let from = 0
  const starts = V.groups.map(g => (from += g.n) - g.n), total = groups.reduce((n, g) => n + g.n, 0)
  const bands = Math.round((zoom >= 0 ? (narrow ? 3 : 2) : named ? (narrow ? 12 : 6) : narrow ? 5 : 1) * taller)
  const H = (narrow ? 780 : Math.max(480, Math.min(720, innerHeight - 170)) * (total > 9e4 ? 1.25 : 1)) * taller, top = 18, gap = zoom < 0 ? 5 : 0, dpr = devicePixelRatio || 1
  const labels = groups.map(g => zoom >= 0 ? 0 : g.name.length > 3 ? Math.min(g.name.length * 7 + 6, narrow ? 100 : 130) : g.name.length * 9)
  const first = zoom < 0 ? 0 : starts[zoom]
  const fit = (cell, wide, scale) => {
    const rows = Math.floor((H / bands - top - 6) / cell), step = wide * cell + Math.max(1, cell / 2), cols = []
    let x = 0, band = 0, cells = 0
    const heads = []
    for (let g = 0; g < groups.length; g++) {
      let n = 0, a = zoom < 0 ? starts[g] : first
      for (let i = 0; i < groups[g].n; i++) n += cellsOf(a + i, scale)
      cells += n
      if (x > 0 && x + Math.max(step, labels[g]) > W) { x = 0; band++ }
      const x0 = x
      heads.push({g, x, y: band * H / bands})
      for (let c = 0; c < n; c += rows * wide) {
        if (x + step > W + 1) { x = 0; band++ }
        cols.push({x, y: band * H / bands + top, g, from: c, n: Math.min(rows * wide, n - c)})
        x += step
      }
      x = (x > x0 ? Math.max(x, x0 + labels[g]) : x) + gap
    }
    return {W, H, cell, wide, rows, step, cols, heads, bands: band + 1, cells, scale, groups, starts: groups.map((g, i) => zoom < 0 ? starts[i] : first), fits: band < bands}
  }
  let best
  for (const cell of dpr >= 2 && narrow ? [8, 6, 5, 4, 3, 2, 1.5, 1] : [8, 6, 5, 4, 3, 2]) {
    const wide = zoom < 0 ? (narrow ? 8 : 10) : Math.round(96 / cell)
    let lo = many() ? 1 : 1500, hi = 1e7 // a cell is never finer than 250 words, or articles of 1,000 words would dwarf the short ones
    if (!fit(cell, wide, hi).fits) continue
    if (fit(cell, wide, lo).fits) hi = lo
    while (hi / lo > 1.02) { const m = Math.sqrt(lo * hi); fit(cell, wide, m).fits ? hi = m : lo = m }
    best = fit(cell, wide, hi)
    if (total / best.cells < .4 || !many() && best.scale < 3600) break
  }
  // So many articles or groups need more room. On a phone the picture may grow until long articles stand out.
  return best && (!narrow || taller > 2 || best.cells > total * 1.3) ? best : arrange(taller * 1.25)
}

function draw() {
  plan = arrange()
  const {W, H, cell, wide, cols, groups, scale} = plan, dpr = devicePixelRatio || 1, p = Math.max(1, Math.round(cell * dpr)), C = colors()
  const line = p >= 4 ? p - Math.max(1, Math.round(p / 5)) : p // a little space between the lines, as in print
  for (const c of [map, over]) { c.width = Math.round(W * dpr); c.height = Math.round(H * dpr); c.style.width = W + "px"; c.style.height = H + "px" }
  plot.style.height = H + "px"
  const ctx = map.getContext("2d"), img = ctx.createImageData(map.width, map.height), px = new Uint32Array(img.data.buffer)
  const word = c => (255 << 24 | c[2] << 16 | c[1] << 8 | c[0]) >>> 0, shade = C.out.map(x => x.map(word))
  plan.begin = groups.map((g, i) => { // the first cell of each article in its group
    const b = new Uint32Array(g.n + 1)
    for (let k = 0; k < g.n; k++) b[k + 1] = b[k] + cellsOf(plan.starts[i] + k, scale)
    return b
  })
  const all = many()
  let k = 0, g = -1, blue = 0
  for (const col of cols) {
    if (col.g !== g) { g = col.g; k = blue = 0 }
    const b = plan.begin[g], s = plan.starts[g], X = Math.round(col.x * dpr), Y = Math.round(col.y * dpr)
    for (let i = 0; i < col.n; i++) {
      const at = col.from + i
      while (b[k + 1] <= at) k++
      const kind = V.kinds.charCodeAt(s + k) - 97, n = b[k + 1] - b[k]
      let c = shade[kind][at !== b[k] ? 1 : n > 1 ? 0 : 2]
      if (!all && kind) { // one cell in blue is too small to see, so the first five of a treatise have it, whatever its first parts are
        if (kind === 2 || kind === 4) blue = b[k] + (/[bd]/.test(V.kinds[s + k + 1]) ? 5 : Math.min(5, Math.ceil(n / 4)))
        if (at < blue) c = shade[2][0]
      }
      const x = X + i % wide * p, y = Y + Math.floor(i / wide) * p
      for (let r = 0; r < line; r++) px.fill(c, (y + r) * map.width + x, (y + r) * map.width + x + p)
    }
  }
  plan.p = p; plan.line = line
  ctx.putImageData(img, 0, 0)
  plot.replaceChildren(go, over, tip)
  heads()
  keys(C)
  go.setAttribute("aria-label", `Map of ${number(V.sizes.length)} articles of ${name}. Arrow keys move from article to article, Enter opens one.`)
  pick(-1)
}

function heads() {
  if (zoom < 0) plan.heads.forEach((h, i) => {
    const g = plan.groups[h.g], next = plan.heads[i + 1], b = el("button", "head", g.name)
    b.title = `${g.name}: ${number(g.n)} articles. Look closer`
    if (g.view) b.append(" ", el("small", "", V.views[g.view].years))
    b.style.cssText = `left:${h.x}px;top:${h.y}px;max-width:${(next && next.y === h.y ? next.x : plan.W) - h.x - 4}px`
    b.onclick = () => { if (g.view) return show(g.view); zoom = i; draw(); go.focus({preventScroll: true}) }
    plot.append(b)
  })
  else for (const c of plan.cols) { // guide words, as at the head of a printed page
    const t = titles[article(c.g, c.from)]
    if (!t) continue
    const s = el("span", "head guide", bare(t))
    s.style.cssText = `left:${c.x}px;top:${c.y - 17}px;max-width:${plan.step - 5}px`
    plot.append(s)
  }
}

function keys(C) {
  legend.replaceChildren()
  if (zoom >= 0) {
    const back = el("button", "", "← Whole map"), g = V.groups[zoom]
    back.onclick = () => { zoom = -1; draw() }
    legend.append(back, el("span", "", `${g.name}: ${number(g.n)} articles`))
    if (g.after) { const a = el("a", "", "as a list"); a.href = base + "/subwikis/" + encodeURIComponent(V.prefix.slice(0, -1)) + "?after=" + encodeURIComponent(g.after); legend.append(a) }
  }
  const key = (c, text) => { const k = el("span", "key"), i = el("i"); i.style.background = c; k.append(i, text); legend.append(k) }
  const pair = ([a, b]) => `linear-gradient(90deg,${css(a)} 5px,${css(b)} 5px)`
  const treat = "treatise or article over 10,000 words"
  const count = r => (V.kinds.slice(plan.starts[0], plan.starts[0] + plan.groups.reduce((n, g) => n + g.n, 0)).match(r) || []).length
  if (many()) {
    V.views.slice(2).forEach((x, i) => key(pair(C.out[i * 2]), (i ? "new in " : "in ") + x.name.replace(/^./, c => c.toLowerCase())))
    if (/[bdfhjlnprtvx]/.test(V.kinds)) key(css(C.out[1][1]), "stronger: " + treat)
  } else {
    const some = count(/[ce]/g), huge = count(/e/g), small = count(/f/g)
    if (small) key(css(C.out[5][0]), "definition, under 200 words: " + number(small))
    if (count(/a/g)) key(css(C.out[0][0]), "short article, under 1,000 words")
    if (count(/g/g)) key(pair(C.out[6]), "article, brighter where it starts, up to 10,000 words")
    if (some) key(css(C.out[2][0]), "start of a treatise: " + number(some))
    if (some > huge) key(pair(C.out[1]), treat)
    if (huge) key(pair(C.out[3]), "long treatise, over 50,000 words: " + number(huge))
  }
  legend.append(el("span", "key", `one cell is about ${number(Math.max(1, Math.round(plan.scale / 60) * 10))} words`))
}

function parts() {
  more.replaceChildren()
  if (!V.parts.length || V.views[V.view].kind) return
  const d = el("details"), u = el("ul", "parts")
  d.append(el("summary", "", `${V.parts.length} treatises divided into topics`), u)
  for (const t of V.parts) {
    const li = el("li"), a = el("a", "", bare(t.name))
    a.href = link(t.name, t.from)
    if (fig.dataset.src) a.target = "_blank"
    li.append(a, " ", el("small", "", t.n + " pages"))
    li.onmouseenter = () => mark(t.from, t.n)
    li.onmouseleave = () => mark(-1)
    u.append(li)
  }
  more.append(d)
}

function article(g, cell) { // the article that has this cell
  const b = plan.begin[g]
  let lo = 0, hi = b.length - 1
  while (hi - lo > 1) { const m = lo + hi >> 1; b[m] <= cell ? lo = m : hi = m }
  return plan.starts[g] + lo
}

function hit(e) {
  const r = map.getBoundingClientRect(), x = e.clientX - r.left, y = e.clientY - r.top, c = plan.p / (devicePixelRatio || 1)
  for (const col of plan.cols) if (x >= col.x && x < col.x + plan.wide * c && y >= col.y && y < col.y + plan.rows * c) {
    const i = Math.floor((y - col.y) / c) * plan.wide + Math.floor((x - col.x) / c)
    return i < col.n ? article(col.g, col.from + i) : -1
  }
  return -1
}

// mark darkens n articles from article i, and says where the first of them is.
function mark(i, n = 1) {
  const ctx = over.getContext("2d"), dpr = devicePixelRatio || 1, p = plan.p
  ctx.clearRect(0, 0, over.width, over.height)
  if (i < 0) return
  ctx.fillStyle = getComputedStyle(fig).color
  let where
  for (const col of plan.cols) {
    const s = plan.starts[col.g], b = plan.begin[col.g]
    if (i < s || i >= s + b.length - 1) continue
    const from = Math.max(b[i - s], col.from), to = Math.min(b[Math.min(i - s + n, b.length - 1)], col.from + col.n)
    for (let k = from; k < to; k++) {
      const a = k - col.from, x = Math.round(col.x * dpr) + a % plan.wide * p, y = Math.round(col.y * dpr) + Math.floor(a / plan.wide) * p
      where ||= [x / dpr, y / dpr]
      ctx.fillRect(x, y, p, plan.line)
    }
  }
  return where
}

function pick(i, spot, touch) {
  at = i
  const where = mark(i)
  map.style.cursor = i < 0 ? "default" : ""
  if (i >= 0 && titles[i]) go.href = link(titles[i], i)
  else go.removeAttribute("href")
  if (tip.hidden = i < 0 || !where) return
  const t = titles[i], words = Math.max(10, Math.round(V.sizes[i] * V.unit / 60) * 10), x = V.kinds.charCodeAt(i) - 97
  tip.replaceChildren(el("b", "", t ? bare(t) : "…"))
  const p = V.parts.find(p => i >= p.from && i < p.from + p.n)
  const say = [`about ${number(words)} words`]
  if (p) say.unshift(p.from === i ? `treatise on ${p.n} pages` : "part of " + bare(p.name))
  if (many()) say.push("first in " + V.views[(x >> 1) + 2].name.replace(/^./, c => c.toLowerCase()))
  tip.append(el("div", "", say.join(" · ")))
  tip.classList.toggle("touch", !!touch)
  if (touch && t) { tip.href = link(t, i); tip.append(el("span", "open", "Open →")) } else tip.removeAttribute("href")
  const [X, Y] = spot || where, w = tip.offsetWidth, h = tip.offsetHeight
  tip.style.left = Math.max(0, Math.min(X + 14, plan.W - w)) + "px"
  tip.style.top = (Y + 18 + h > plan.H ? Y - h - 12 : Y + 18) + "px"
}

const spotOf = e => { const r = map.getBoundingClientRect(); return [e.clientX - r.left, e.clientY - r.top] }
let kind = "mouse"
map.addEventListener("pointerdown", e => kind = e.pointerType)
map.addEventListener("pointermove", e => { if (e.pointerType === "mouse") pick(hit(e), spotOf(e)) })
map.addEventListener("pointerleave", e => { if (e.pointerType === "mouse") pick(-1) })
go.addEventListener("click", e => {
  if (e.detail && kind !== "mouse") { e.preventDefault(); pick(hit(e), spotOf(e), true) } // a finger covers what it points at: the name first, then the link in it
})
go.addEventListener("keydown", e => {
  const first = plan.starts[0], last = first + plan.groups.reduce((n, g) => n + g.n, 0) - 1
  const step = {ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1, PageDown: 100, PageUp: -100}[e.key]
  if (step) { e.preventDefault(); pick(at < 0 ? first : Math.max(first, Math.min(last, at + step))) }
  else if (e.key === "Escape" && zoom >= 0) { zoom = -1; draw() }
})
let was = 0
new ResizeObserver(() => { if (V && fig.clientWidth && was !== fig.clientWidth) { was = fig.clientWidth; draw() } }).observe(fig)
matchMedia("(prefers-color-scheme: dark)").addEventListener("change", () => V && draw())
show(0).catch(() => { wait.textContent = "The map can't be drawn just now." })
})()
