// The map of a subwiki: every article is a run of cells, read down one narrow column after another.
(() => {
const fig = document.getElementById("map"), name = fig.dataset.name, base = fig.dataset.base || ""
const source = fig.dataset.src || base + "/subwikis/" + encodeURIComponent(name) + "/map?view="
const el = (tag, cls, text) => { const e = document.createElement(tag); if (cls) e.className = cls; if (text) e.textContent = text; return e }
const intro = document.querySelector("article > p")
if (intro && fig.dataset.place === "first") intro.after(fig) // above the rules, below the first paragraph

const tabs = el("div", "row"), plot = el("div", "plot"), legend = el("div", "row"), more = el("div")
const map = el("canvas"), over = el("canvas"), tip = el("a", "tip"), half = el("i", "half"), follow = el("div", "row follow") // half holds a color of the style sheet
const go = el("a") // around the picture, and always leading to the article under the pointer, so that every kind of click works
go.append(map)
go.tabIndex = 0
if (fig.dataset.src) go.target = tip.target = "_blank"
tip.hidden = true
tip.setAttribute("aria-live", "polite")
const wait = el("p", "dim", "Drawing the map …")
fig.append(tabs, follow, wait, plot, legend, more, half)
const again = document.querySelector("form.again")
if (again) fig.append(again)

const kept = {}
let V, titles = [], zoom = -1, at = -1, plan, asked = 0
let topic = "" // the subject that the reader follows through the editions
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
  follow.replaceChildren()
  if (!V.follow) return
  follow.append(el("span", "dim", V.views[V.view].kind ? "Follow through the editions" : "Highlight"))
  for (const t of V.follow) {
    const b = el("button", "", t.name), on = t.name === topic
    b.setAttribute("aria-pressed", on)
    b.onclick = () => { topic = on ? "" : t.name; controls(); draw(); follow.querySelectorAll("button")[V.follow.indexOf(t)].focus() }
    follow.append(b)
  }
  const t = followed()
  if (t) follow.append(el("div", "said", said(t)))
}
const followed = () => V.follow?.find(t => t.name === topic)

// said tells how long the articles on a subject are, in each edition that has them.
function said(t) {
  const words = new Map()
  for (const a of t.at) {
    const x = bookOf(a.from), n = V.sizes.slice(a.from, a.from + a.n).reduce((n, s) => n + s * V.unit / 6, 0)
    words.set(x, (words.get(x) || 0) + n)
  }
  const round = n => { const to = n < 1000 ? 10 : n < 10000 ? 100 : 1000; return number(Math.max(10, Math.round(n / to) * to)) }
  return [...words].map(([x, n], i) => round(n) + (i ? "" : " words") + (x.years ? " in " + x.years : "")).join(", ")
}

// Each kind of article has three: where it starts, the rest of it, and one that is a single cell. The kinds are
// a definition, a short article, and then lengths from 1,000 to 250,000 words in equal steps of their logarithm.
// Colors come from the style sheet, so that they follow the reader's light or dark setting.
const steps = 64, longest = 250
const stops = [1, 100, longest] // thousands of words at the colors --r0 to --r2: light beige, light umber, burnt umber
const fade = 16 // thousands of words where the gray of short articles, all there is at 1,000, has faded out of them
const step = bytes => 2 + Math.round(Math.max(0, Math.min(1, Math.log(bytes / 6000) / Math.log(longest))) * steps)
function colors() {
  const probe = el("i"), c = document.createElement("canvas").getContext("2d", {willReadFrequently: true})
  fig.append(probe)
  const rgb = v => { probe.style.color = v; c.fillStyle = getComputedStyle(probe).color; c.fillRect(0, 0, 1, 1); return [...c.getImageData(0, 0, 1, 1).data].slice(0, 3) }
  const out = []
  for (const v of ["--kf", "--ka"]) { const c = rgb(`var(${v})`); out.push([c, c, c]) }
  for (let i = 0; i <= steps; i++) {
    const at = longest ** (i / steps), k = Math.max(1, stops.findIndex(x => x >= at * .999)), part = Math.log(at / stops[k - 1]) / Math.log(stops[k] / stops[k - 1])
    const brown = `color-mix(in oklab,var(--r${k}) ${part * 100}%,var(--r${k - 1}))`, gray = Math.max(0, 1 - Math.log(at) / Math.log(fade))
    const base = `color-mix(in oklab,var(--ka) ${gray * 100}%,${brown})`
    const c = rgb(base)
    out.push([rgb(`oklab(from ${base} calc(l + .06) a b)`), c, c]) // the start is brighter by the same amount at every length
  }
  const blue = rgb("var(--ks)")
  probe.remove()
  return {out, blue}
}

// look gives the kind of every article for its color, and says which start a treatise. All parts of one have the color of its whole length.
function look() {
  if (V.look) return
  V.look = Uint8Array.from(V.sizes, (s, i) => V.kinds[i] === "f" ? 0 : V.kinds[i] === "a" ? 1 : step(s * V.unit))
  V.starts = new Map()
  V.inside = new Set()
  for (const p of V.parts) {
    let n = 0
    for (let i = p.from; i < p.from + p.n; i++) n += V.sizes[i] * V.unit
    V.look.fill(step(n), p.from, p.from + p.n)
    for (let i = p.from; i < p.from + p.n; i++) V.inside.add(i)
    V.starts.set(p.from, p)
  }
}
const css = c => `rgb(${c})`

const scale = 9000 // bytes in one cell, about 1,500 words

// cells says how many cells each article has. On the whole map the texts run on from cell to cell, so that the picture
// is as large as the work, and an article that shares its only cell may have none. A treatise counts as one article
// there, and its cells then go to its pages in the same way. Looking closer, each article has cells of its own: one
// for a definition or a short article, at least two for a longer one, so that its start shows.
function cells() {
  const near = zoom >= 0, is = near ? "near" : "far"
  if (V[is]) return V[is]
  const count = V[is] = new Uint32Array(V.sizes.length), size = i => V.sizes[i] * V.unit
  const short = i => V.kinds[i] === "a" || V.kinds[i] === "f"
  if (near) return count.forEach((_, i) => count[i] = short(i) ? 1 : Math.max(V.kinds[i] === "g" ? 2 : 1, Math.round(size(i) / scale))), count
  let i = 0
  V.tones = []
  for (const g of V.groups) {
    const all = []
    let at = 0
    for (const end = i + g.n; i < end;) {
      const from = at, n = V.starts.get(i)?.n || 1, pages = []
      for (let k = 0; k < n; k++, i++) pages.push({i, from: at, to: at += size(i), long: !short(i)})
      all.push({pages, from, to: at, long: n > 1 ? at - from >= 6000 : pages[0].long})
    }
    V.tones.push(average(all, Math.ceil(at / scale)))
    const own = new Map()
    share(all, 0, Math.ceil(at / scale), (a, cell) => own.has(a) ? own.get(a).push(cell) : own.set(a, [cell]))
    for (const [a, c] of own) {
      count[a.pages[0].i]++ // where a treatise starts, whatever page the cell falls on
      share(a.pages, c[0] + 1, c[0] + c.length, p => count[p.i]++)
    }
  }
  return count
}

// average gives the color of each cell for the mean length of all articles that have text in it, whole treatises among
// them. It is the mean of the logarithms, as the colors follow those: many definitions weigh more than the end of one long article.
function average(list, cells) {
  const sum = new Float64Array(cells), n = new Uint32Array(cells)
  for (const a of list) for (let c = Math.floor(a.from / scale); c < cells && (c * scale < a.to || c * scale <= a.from); c++) {
    sum[c] += Math.log(Math.max(6, a.to - a.from))
    n[c]++
  }
  return sum.map((s, c) => { const mean = Math.exp(s / n[c]); return mean < 1200 ? 0 : mean < 6000 ? 1 : step(mean) })
}

// share gives each cell to the long article that is running where the cell begins, or else to the first article that begins in it.
function share(list, cell, end, give) {
  for (let k = 0; cell < end; cell++) {
    const x = cell * scale
    while (k + 1 < list.length && list[k].to <= x) k++
    const next = list[k + 1], a = list[k]
    if (a.long || a.from >= x) give(a, cell)
    else if (next && next.from < x + scale) give(next, cell)
    else if (a.pages === undefined) give(a, cell) // the last page of a treatise
  }
}

// shared says how many more articles are in the cell of article i.
const shared = i => {
  const g = plan.starts.findLastIndex(s => s <= i), end = plan.starts[g] + plan.groups[g].n
  let n = 0
  if (plan.count[i] === 1 && !V.inside.has(i)) while (i + n + 1 < end && !plan.count[i + n + 1]) n++
  return n
}

// arrange finds the largest cells with which the groups fit into the width, in bands of columns.
function arrange(taller = 1) {
  const W = Math.floor(fig.clientWidth), narrow = W < 640, named = V.groups.some(g => g.name.length > 3)
  const groups = zoom < 0 ? V.groups : [V.groups[zoom]]
  let from = 0
  const starts = V.groups.map(g => (from += g.n) - g.n)
  const bands = Math.round((zoom >= 0 ? (narrow ? 3 : 2) : named ? (narrow ? 12 : 6) : narrow ? 5 : 1) * Math.sqrt(taller))
  const H = (narrow ? 780 : Math.max(480, Math.min(720, innerHeight - 170))) * taller, top = 18, gap = zoom < 0 ? 5 : 0
  const labels = groups.map(g => zoom >= 0 ? 0 : g.name.length > 3 ? Math.min(g.name.length * 7 + 6, narrow ? 100 : 130) : g.name.length * 9)
  const first = zoom < 0 ? 0 : starts[zoom], count = cells()
  const fit = (cell, wide) => {
    const rows = Math.floor((H / bands - top - 6) / cell), step = wide * cell + Math.max(1, cell / 2), cols = []
    let x = 0, band = 0
    const heads = []
    for (let g = 0; g < groups.length; g++) {
      let n = 0, a = zoom < 0 ? starts[g] : first
      for (let i = 0; i < groups[g].n; i++) n += count[a + i]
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
    const used = Math.max(...cols.map(c => c.y + Math.ceil(c.n / wide) * cell)) + 6
    return {count, W, H: used, cell, wide, rows, step, cols, heads, groups, starts: groups.map((g, i) => zoom < 0 ? starts[i] : first), fits: band < bands}
  }
  for (const cell of narrow ? [8, 6, 5, 4, 3, 2] : [12, 10, 8, 7, 6, 5, 4, 3]) for (const wide of zoom >= 0 ? [Math.round(96 / cell)] : narrow ? [8] : named ? [10] : [10, 8, 7]) {
    const best = fit(cell, wide)
    if (best.fits) return best
  }
  return arrange(taller * 1.15) // so many articles or groups need a taller picture
}

const blues = cells => Math.min(2, Math.ceil(cells / 12)) // of a treatise with so many cells, at its start

function draw() {
  look()
  plan = arrange()
  const {W, H, cell, wide, cols, groups} = plan, dpr = devicePixelRatio || 1, p = Math.max(1, Math.round(cell * dpr)), C = colors()
  const line = p >= 12 ? p - 1 : p // a hairline between the lines of large cells
  for (const c of [map, over]) { c.width = Math.round(W * dpr); c.height = Math.round(H * dpr); c.style.width = W + "px"; c.style.height = H + "px" }
  plot.style.height = H + "px"
  const ctx = map.getContext("2d"), img = ctx.createImageData(map.width, map.height), px = new Uint32Array(img.data.buffer)
  const word = c => (255 << 24 | c[2] << 16 | c[1] << 8 | c[0]) >>> 0, shade = C.out.map(x => x.map(word)), sky = word(C.blue)
  plan.begin = groups.map((g, i) => { // the first cell of each article in its group
    const b = new Uint32Array(g.n + 1)
    for (let k = 0; k < g.n; k++) b[k + 1] = b[k] + plan.count[plan.starts[i] + k]
    return b
  })
  const flat = zoom < 0 // from afar, only treatises show their start: the label under the pointer names each article
  let k = 0, g = -1, blue = 0
  for (const col of cols) {
    if (col.g !== g) { g = col.g; k = blue = 0 }
    const b = plan.begin[g], s = plan.starts[g], X = Math.round(col.x * dpr), Y = Math.round(col.y * dpr)
    for (let i = 0; i < col.n; i++) {
      const at = col.from + i
      while (b[k + 1] <= at) k++
      const n = b[k + 1] - b[k], t = V.starts.get(s + k)
      let c = flat ? shade[V.tones[g][at]][1] : shade[V.look[s + k]][at !== b[k] ? 1 : n > 1 ? 0 : 2]
      // One cell in a color of its own, and in a long treatise two, so that it is seen beside so much of another color.
      if (t && at === b[k]) blue = at + blues(b[k + t.n] - at)
      if (at < blue) c = sky
      const x = X + i % wide * p, y = Y + Math.floor(i / wide) * p
      for (let r = 0; r < line; r++) px.fill(c, (y + r) * map.width + x, (y + r) * map.width + x + p)
    }
  }
  plan.p = p; plan.line = line
  ctx.putImageData(img, 0, 0)
  trace()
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
    if (g.after) { const a = el("a", "", "as a list"); a.href = link("Contents") + "?from=" + encodeURIComponent(g.after.slice(g.after.indexOf("/") + 1)); legend.append(a) }
  }
  const key = (c, text) => { const k = el("span", "key"), i = el("i"); i.style.background = c; k.append(i, text); legend.append(k) }
  const count = r => (V.kinds.slice(plan.starts[0], plan.starts[0] + plan.groups.reduce((n, g) => n + g.n, 0)).match(r) || []).length
  const defined = count(/f/g), from = plan.starts[0], to = plan.starts.at(-1) + plan.groups.at(-1).n
  const some = V.parts.filter(p => p.from >= from && p.from < to).length
  if (defined) key(css(C.out[0][0]), "definition, under 200 words: " + number(defined))
  if (count(/a/g)) key(css(C.out[1][0]), "short article, under 1,000 words")
  if (some) key(css(C.blue), "start of a treatise, an article with parts of its own: " + number(some))
  const ramp = el("span", "key ramp"), bar = el("i")
  bar.style.background = `linear-gradient(90deg,${C.out.slice(2).map(c => css(c[1]))})`
  ramp.append("1,000", bar, `${longest},000 words` + (zoom >= 0 ? ", brighter where an article starts" : ""))
  legend.append(ramp)
  legend.append(el("span", "key", `one cell is about ${number(scale / 6)} words` + (zoom < 0 && small() ? "; its color is for the average length of the entries in it" : "")))
}
const small = () => /[af]/.test(V.kinds)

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

// fill paints n articles from article i, without the blue start of a treatise if that is to stay, and says where the
// first cell is. An article that shares its cell with others has none of its own: with "least", it gets the shared one.
function fill(canvas, color, i, n, {start, least} = {}) {
  const ctx = canvas.getContext("2d"), dpr = devicePixelRatio || 1, p = plan.p
  let where
  ctx.fillStyle = color
  for (const col of plan.cols) {
    const s = plan.starts[col.g], b = plan.begin[col.g]
    if (i < s || i >= s + b.length - 1) continue
    let first = b[i - s], end = b[Math.min(i - s + n, b.length - 1)]
    if (least && first === end) first = Math.max(0, first - 1), end = first + 1
    const from = Math.max(first + (start ? blues(end - first) : 0), col.from), to = Math.min(end, col.from + col.n)
    for (let k = from; k < to; k++) {
      const a = k - col.from, x = Math.round(col.x * dpr) + a % plan.wide * p, y = Math.round(col.y * dpr) + Math.floor(a / plan.wide) * p
      where ||= [x / dpr, y / dpr]
      ctx.fillRect(x, y, p, plan.line)
    }
  }
  return where
}

// mark highlights n articles from article i, and says where the first of them is. The treatise around a single one
// gets half the blue of its start, which stays as it is, unless the reader follows it and it is orange.
function mark(i, n = 1) {
  over.getContext("2d").clearRect(0, 0, over.width, over.height)
  if (i < 0) return
  const within = t => i >= t.from && i < t.from + t.n, t = n === 1 && V.parts.find(within)
  if (t && !followed()?.at.some(within)) fill(over, getComputedStyle(half).color, t.from, t.n, {start: true})
  return fill(over, getComputedStyle(fig).color, i, n)
}

// trace shows the subject that the reader follows: its articles in orange, and all others faded.
function trace() {
  const t = followed()
  if (!t) return
  const ctx = map.getContext("2d"), s = getComputedStyle(follow)
  ctx.globalAlpha = .6
  ctx.fillStyle = s.backgroundColor
  ctx.fillRect(0, 0, map.width, map.height)
  ctx.globalAlpha = 1
  for (const a of t.at) fill(map, s.getPropertyValue("outline-color"), a.from, a.n, {least: true})
}

function pick(i, spot, touch) {
  at = i
  const where = mark(i)
  map.style.cursor = i < 0 ? "default" : ""
  if (i >= 0 && titles[i]) go.href = link(titles[i], i)
  else go.removeAttribute("href")
  if (tip.hidden = i < 0 || !where) return
  const t = titles[i]
  const p = V.parts.find(p => i >= p.from && i < p.from + p.n), whole = V.starts.has(i)
  tip.replaceChildren(el("b", whole ? "treatise" : "", t ? bare(t) : "…"))
  const size = whole ? V.sizes.slice(p.from, p.from + p.n).reduce((n, s) => n + s, 0) : V.sizes[i]
  const say = [`about ${number(Math.max(10, Math.round(size * V.unit / 60) * 10))} words`]
  if (whole) say[0] += ` on ${p.n} pages`
  const line = el("div")
  if (p && p.from !== i) line.append("part of ", el("span", "treatise", bare(p.name)), " · ")
  line.append(say.join(" · "))
  tip.append(line)
  const n = shared(i)
  if (n) tip.append(el("div", "", `and ${number(n)} more here; look closer to see ${n > 1 ? "them" : "it"}`))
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
  if (step) {
    e.preventDefault()
    let i = at < 0 ? first : Math.max(first, Math.min(last, at + step))
    while (i > first && i < last && !plan.count[i]) i += Math.sign(step)
    while (i > first && !plan.count[i]) i--
    pick(i)
  }
  else if (e.key === "Escape" && zoom >= 0) { zoom = -1; draw() }
})
let was = 0
new ResizeObserver(() => { if (V && fig.clientWidth && was !== fig.clientWidth) { was = fig.clientWidth; draw() } }).observe(fig)
matchMedia("(prefers-color-scheme: dark)").addEventListener("change", () => V && draw())
const wanted = (fig.dataset.edition || "").toLowerCase()
show(0).then(() => { // the edition that the page asks for
  const i = wanted ? V.views.findIndex(x => !x.kind && (x.name + " " + x.years).toLowerCase().includes(wanted)) : 0
  if (i > 0) return show(i)
}).catch(() => { wait.textContent = "The map can't be drawn just now." })
})()
