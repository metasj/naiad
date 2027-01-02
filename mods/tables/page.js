// Level A sortable & readable Markdown tables for Naiad Spring.
// Zero dependencies; handles real-world Wikipedia tables (footnotes, pinned World/Total
// rows, —N/a blanks, inline (2024) qualifiers, Unicode minus, units/ranges, multi-row
// grouped headers, Shift+Click multi-column sort, grouped non-sortable auto-skip,
// sticky headers, wide-table scroll shadows, and long-table quick filter).
(() => {
  const BLANK = /^(\s*|[-–—]+(?:\s*n\/?a)?|n\/?a|unknown|tbd|\?|none)$/i;
  const TOTAL_BOTTOM = /^(total|subtotal|sum|average|mean|grand total)\b/i;
  const PIN_TOP = /^(world|global|all(\s+countries|\s+regions)?)$/i;
  const NOTE_BRACKETS = /\s*\[(?:[a-z]{1,2}\s*\d+|\d+|[a-z]|citation needed|note \d+|clarification needed)\]/gi;
  const ISO = /^(\d{4})(?:-(\d{2})(?:-(\d{2}))?)?$/;
  const MONTHS = { jan: 1, feb: 2, mar: 3, apr: 4, may: 5, jun: 6, jul: 7, aug: 8, sep: 9, oct: 10, nov: 11, dec: 12 };
  const DMY = /^(\d{1,2})\s+([a-z]{3})[a-z]*\.?,?\s+(\d{4})$/i;
  const MDY = /^([a-z]{3})[a-z]*\.?\s+(\d{1,2}),?\s+(\d{4})$/i;
  // Matches plain/comma numbers, currency, %, Unicode minus, accounting (123),
  // approx (~, c., <, >), ranges (100–200), magnitude/metric units, and trailing (2024) qualifiers.
  const NUM = /^\s*(?:(?:c\.|ca\.|approx\.?)\s*)?([~≈<>≤≥]\s*)?(\()?([+\-\u2212])?\s*(?:[$£€¥₹]|CHF|USD|EUR|GBP|US\$)?\s*([0-9]{1,3}(?:,[0-9]{3})+|[0-9]+)(?:\.([0-9]+))?(?:\s*[–\-]\s*([0-9]{1,3}(?:,[0-9]{3})+|[0-9]+)(?:\.([0-9]+))?)?\s*(%|thousand|million|billion|trillion|kg|mg|km|cm|mm|g|t|m(?=\s|$|\())?\s*(\))?(?:\s*\((?:19|20)\d{2}\)|\s*\([^)]{1,24}\))?\s*$/i;
  const UNIT_SCALE = {
    thousand: 1e3, million: 1e6, billion: 1e9, trillion: 1e12,
    mg: 1e-6, g: 1e-3, kg: 1, t: 1000,
    mm: 1e-3, cm: 1e-2, m: 1, km: 1000,
  };
  const collator = typeof Intl !== "undefined" && Intl.Collator
    ? new Intl.Collator(undefined, { numeric: true, sensitivity: "base" })
    : null;

  function cellText(cell) {
    if (!cell) return "";
    const override = cell.getAttribute("data-sort-value") ?? cell.getAttribute("data-sort");
    if (override != null) return override.trim();
    if (cell.classList?.contains("sheet-spark-cell") || cell.querySelector?.("svg.sheet-spark")) {
      const val = cell.getAttribute("data-val");
      if (val != null) return val.trim();
    }
    let out = "";
    const walk = (node) => {
      if (node.nodeType === 3) {
        out += node.nodeValue;
        return;
      }
      if (node.nodeType !== 1) return;
      const tag = node.tagName;
      if (tag === "SUP" || tag === "STYLE" || tag === "SCRIPT" || tag === "SVG") return;
      if (node.getAttribute("aria-hidden") === "true" || node.classList.contains("sr-only")) return;
      if (tag === "BR") {
        out += " ";
        return;
      }
      for (const ch of node.childNodes) walk(ch);
    };
    walk(cell);
    return out.replace(NOTE_BRACKETS, "").replace(/\s+/g, " ").trim();
  }

  function isMediaOnly(cell) {
    if (!cell) return false;
    if (cellText(cell) !== "") return false;
    return !!cell.querySelector("img, svg, picture, video, audio");
  }

  function parseNumber(raw) {
    if (BLANK.test(raw)) return null;
    const m = NUM.exec(raw);
    if (!m) return null;
    const openParen = !!m[2], sign = m[3], closeParen = !!m[9];
    if (openParen !== closeParen) return null;
    let v = Number(m[4].replace(/,/g, "") + (m[5] ? "." + m[5] : ""));
    if (!Number.isFinite(v)) return null;
    // For numeric ranges like 200,000–300,000, use midpoint for intuitive ordering.
    if (m[6]) {
      const hi = Number(m[6].replace(/,/g, "") + (m[7] ? "." + m[7] : ""));
      if (Number.isFinite(hi)) v = (v + hi) / 2;
    }
    const unit = (m[8] || "").toLowerCase();
    if (unit && unit !== "%" && UNIT_SCALE[unit]) v *= UNIT_SCALE[unit];
    if (openParen || sign === "-" || sign === "\u2212") v = -v;
    return v;
  }

  function parseDate(raw) {
    if (BLANK.test(raw)) return null;
    let m = ISO.exec(raw);
    if (m && raw.includes("-")) {
      const y = +m[1], mo = m[2] ? +m[2] : 1, d = m[3] ? +m[3] : 1;
      if (mo >= 1 && mo <= 12 && d >= 1 && d <= 31) return y * 10000 + mo * 100 + d;
      return null;
    }
    m = DMY.exec(raw);
    if (m) {
      const mo = MONTHS[m[2].toLowerCase()];
      if (mo) return (+m[3]) * 10000 + mo * 100 + (+m[1]);
    }
    m = MDY.exec(raw);
    if (m) {
      const mo = MONTHS[m[1].toLowerCase()];
      if (mo) return (+m[3]) * 10000 + mo * 100 + (+m[2]);
    }
    return null;
  }

  function hasBodySpans(tbody) {
    for (const c of tbody.querySelectorAll("th,td")) {
      if ((Number(c.getAttribute("colspan")) || 1) > 1 || (Number(c.getAttribute("rowspan")) || 1) > 1) return true;
    }
    return false;
  }

  // Maps leaf <th> cells of a 1-row or multi-row grouped <thead> to 0-based column indices.
  function leafHeaders(thead, colCount) {
    const rows = Array.from(thead.rows);
    if (!rows.length) return null;
    const grid = rows.map(() => []);
    for (let r = 0; r < rows.length; r++) {
      let col = 0;
      for (const cell of rows[r].cells) {
        while (grid[r][col]) col++;
        const cs = Number(cell.getAttribute("colspan")) || 1;
        const rs = Number(cell.getAttribute("rowspan")) || 1;
        for (let dr = 0; dr < rs && r + dr < rows.length; dr++) {
          for (let dc = 0; dc < cs; dc++) grid[r + dr][col + dc] = cell;
        }
        col += cs;
      }
    }
    const last = grid[rows.length - 1];
    if (last.length !== colCount) return null;
    const leaves = [];
    for (let c = 0; c < colCount; c++) {
      const cell = last[c];
      if (!cell || cell.tagName !== "TH") return null;
      if ((Number(cell.getAttribute("colspan")) || 1) > 1) return null;
      leaves.push(cell);
    }
    return leaves;
  }

  function isGroupedMarkdown(headerTexts, rows) {
    const cols = headerTexts.length;
    if (cols < 3 || rows.length < 3) return false;
    let bannerCount = 0;
    const headSig = headerTexts.join("\x1f").toLowerCase();
    for (const tr of rows) {
      if (tr.cells.length !== cols) continue;
      let nonEmpty = 0, firstNonEmpty = false;
      const parts = [];
      for (let c = 0; c < cols; c++) {
        const t = cellText(tr.cells[c]);
        parts.push(t);
        if (t !== "" || isMediaOnly(tr.cells[c])) {
          nonEmpty++;
          if (c === 0) firstNonEmpty = true;
        }
      }
      if (parts.join("\x1f").toLowerCase() === headSig) return true; // repeated header row in tbody
      if (nonEmpty === 1 && firstNonEmpty) bannerCount++;
    }
    return bannerCount >= 2;
  }

  function isBottomPinned(tr) {
    if (tr.hasAttribute("data-total") || tr.classList.contains("sortbottom")) return true;
    const first = tr.cells[0];
    return !!first && TOTAL_BOTTOM.test(cellText(first));
  }

  function isTopPinned(tr, totalRows) {
    if (tr.hasAttribute("data-sort-top") || tr.classList.contains("sorttop")) return true;
    if (totalRows < 4) return false;
    const first = tr.cells[0];
    return !!first && PIN_TOP.test(cellText(first));
  }

  function detectType(rows, col) {
    let nonBlank = 0, nums = 0, dates = 0, mediaOnly = 0;
    for (const r of rows) {
      const c = r.cells[col];
      if (!c) continue;
      if (isMediaOnly(c)) {
        mediaOnly++;
        continue;
      }
      const t = cellText(c);
      if (BLANK.test(t)) continue;
      nonBlank++;
      if (parseDate(t) !== null) dates++;
      if (parseNumber(t) !== null) nums++;
    }
    if (nonBlank === 0 && mediaOnly > 0) return "media";
    if (nonBlank === 0) return "text";
    if (dates / nonBlank >= 0.75) return "date";
    if (nums / nonBlank >= 0.75) return "num";
    return "text";
  }

  function parseKey(cell, type) {
    const t = cellText(cell);
    if (BLANK.test(t)) return { blank: true, val: null };
    if (type === "num") {
      const n = parseNumber(t);
      return n === null ? { blank: false, val: NaN, text: t } : { blank: false, val: n };
    }
    if (type === "date") {
      const d = parseDate(t);
      return d === null ? { blank: false, val: NaN, text: t } : { blank: false, val: d };
    }
    return { blank: false, val: t };
  }

  function compareText(a, b) {
    return collator ? collator.compare(a, b) : a.localeCompare(b);
  }

  function compareKeys(a, b, type, dir) {
    if (a.blank && b.blank) return 0;
    if (a.blank) return 1; // blanks always last
    if (b.blank) return -1;
    let cmp = 0;
    if (type === "num" || type === "date") {
      const aNaN = Number.isNaN(a.val), bNaN = Number.isNaN(b.val);
      if (aNaN && bNaN) cmp = compareText(a.text || "", b.text || "");
      else if (aNaN) return 1;
      else if (bNaN) return -1;
      else cmp = a.val < b.val ? -1 : a.val > b.val ? 1 : 0;
    } else {
      cmp = compareText(a.val, b.val);
    }
    return cmp * dir;
  }

  function attachColResizers(table) {
    const thead = table.tHead;
    if (!thead || !thead.rows.length) return;
    const lastRow = thead.rows[thead.rows.length - 1];
    const ths = Array.from(lastRow.cells).filter((c) => c.tagName === "TH");
    if (!ths.length) return;
    let cg = table.querySelector(":scope > colgroup");
    if (!cg) {
      cg = document.createElement("colgroup");
      for (let i = 0; i < ths.length; i++) cg.appendChild(document.createElement("col"));
      table.prepend(cg);
    }
    const cols = Array.from(cg.children);
    ths.forEach((th, idx) => {
      if (th.querySelector(".tbl-col-resizer")) return;
      const colEl = cols[idx];
      if (!colEl) return;
      const handle = document.createElement("span");
      handle.className = "tbl-col-resizer";
      handle.setAttribute("aria-hidden", "true");
      handle.title = "Drag to resize column (double-click to reset)";
      handle.addEventListener("click", (e) => { e.preventDefault(); e.stopPropagation(); });
      handle.addEventListener("pointerdown", (e) => {
        e.preventDefault();
        e.stopPropagation();
        const startX = e.clientX;
        const startW = th.getBoundingClientRect().width;
        handle.classList.add("dragging");
        const onMove = (ev) => {
          const px = Math.max(48, Math.round(startW + (ev.clientX - startX)));
          colEl.style.width = px + "px";
          th.style.width = px + "px";
          th.style.minWidth = px + "px";
        };
        const onUp = () => {
          handle.classList.remove("dragging");
          window.removeEventListener("pointermove", onMove);
          window.removeEventListener("pointerup", onUp);
        };
        window.addEventListener("pointermove", onMove);
        window.addEventListener("pointerup", onUp);
      });
      handle.addEventListener("dblclick", (e) => {
        e.preventDefault();
        e.stopPropagation();
        colEl.style.width = "";
        th.style.width = "";
        th.style.minWidth = "";
      });
      th.appendChild(handle);
    });
  }

  function wrapTable(table) {
    if (table.parentElement && table.parentElement.classList.contains("tbl-wrap")) {
      return table.parentElement;
    }
    const wrap = document.createElement("div");
    wrap.className = "tbl-wrap";
    table.parentNode.insertBefore(wrap, table);
    wrap.appendChild(table);
    attachColResizers(table);
    const updateLayout = () => {
      // Expand genuinely wide tables beyond 44rem on wide viewports (re-checked as images/buttons lay out).
      if (!wrap.classList.contains("tbl-wide") && Math.max(wrap.scrollWidth, table.scrollWidth) > wrap.clientWidth + 4) {
        wrap.classList.add("tbl-wide");
        if (wrap.previousElementSibling?.classList.contains("tbl-bar")) {
          wrap.previousElementSibling.classList.add("tbl-wide");
        }
      }
      const maxScroll = wrap.scrollWidth - wrap.clientWidth;
      wrap.classList.toggle("tbl-scroll-l", wrap.scrollLeft > 2);
      wrap.classList.toggle("tbl-scroll-r", maxScroll > 2 && wrap.scrollLeft < maxScroll - 2);
    };
    wrap.addEventListener("scroll", updateLayout, { passive: true });
    if (typeof ResizeObserver !== "undefined") {
      const ro = new ResizeObserver(updateLayout);
      ro.observe(wrap);
      ro.observe(table);
    }
    requestAnimationFrame(updateLayout);
    window.addEventListener("load", updateLayout, { once: true });
    return wrap;
  }

  function classify(table) {
    if (table.classList.contains("nosort") || table.hasAttribute("data-nosort")) return { sortable: false, reason: "nosort" };
    const thead = table.tHead;
    const tbody = table.tBodies[0];
    if (!thead || !tbody || table.tBodies.length !== 1) return { sortable: false, reason: "structure" };
    if (hasBodySpans(tbody)) return { sortable: false, reason: "body-spans" };
    const allRows = Array.from(tbody.rows);
    if (allRows.length < 2) return { sortable: false, reason: "too-short" };
    const colCount = allRows[0].cells.length;
    if (!colCount) return { sortable: false, reason: "empty" };
    const headers = leafHeaders(thead, colCount);
    if (!headers) return { sortable: false, reason: "header-mismatch" };
    const headerTexts = headers.map((h) => cellText(h));
    if (isGroupedMarkdown(headerTexts, allRows)) return { sortable: false, reason: "grouped", headerTexts, colCount };
    return { sortable: true, headers, colCount };
  }

  function enhance(table) {
    if (table.dataset.tblInit) return;
    table.dataset.tblInit = "1";
    const wrap = wrapTable(table);
    const info = classify(table);
    if (!info.sortable) {
      table.classList.add("tbl-static");
      if (info.reason === "grouped") {
        table.classList.add("tbl-grouped");
        // Visually span single-cell section banner rows (e.g. "Genus ...") and style repeated subheaders.
        const headSig = info.headerTexts.join("\x1f").toLowerCase();
        for (const tr of Array.from(table.tBodies[0].rows)) {
          if (tr.cells.length !== info.colCount) continue;
          const parts = Array.from(tr.cells, (c) => cellText(c));
          if (parts.join("\x1f").toLowerCase() === headSig) {
            tr.classList.add("tbl-subhead");
            continue;
          }
          const nonEmpty = Array.from(tr.cells).filter((c, idx) => parts[idx] !== "" || isMediaOnly(c));
          if (nonEmpty.length === 1 && (parts[0] !== "" || isMediaOnly(tr.cells[0]))) {
            tr.classList.add("tbl-group-row");
            tr.cells[0].colSpan = info.colCount;
            while (tr.cells.length > 1) tr.deleteCell(1);
          }
        }
      }
      return;
    }

    const tbody = table.tBodies[0];
    const allRows = Array.from(tbody.rows);
    const pinnedTop = [];
    const pinnedBottom = [];

    // Pin leading summary rows (e.g. World in GDP table).
    while (allRows.length > 2 && isTopPinned(allRows[0], allRows.length + pinnedTop.length)) {
      const r = allRows.shift();
      r.classList.add("tbl-pinned-top");
      pinnedTop.push(r);
    }
    // Pin trailing summary rows (Total / Subtotal / Average).
    while (allRows.length > 1 && isBottomPinned(allRows[allRows.length - 1])) {
      const r = allRows.pop();
      r.classList.add("tbl-total");
      pinnedBottom.unshift(r);
    }
    if (allRows.length < 2) return;

    table.classList.add("tbl-sortable");
    if (allRows.length >= 25) wrap.classList.add("tbl-long");

    const origOrder = allRows.slice();
    const rowSearch = allRows.map((r) => Array.from(r.cells, cellText).join(" ").toLowerCase());
    allRows.forEach((r, idx) => { r.dataset.origIdx = String(idx); });

    const headers = info.headers;
    const colTypes = headers.map((_, col) => detectType(allRows, col));
    colTypes.forEach((t, col) => {
      if (t === "num") {
        for (const r of tbody.rows) {
          if (r.cells[col]) r.cells[col].classList.add("tbl-num");
        }
      }
    });

    // Multi-column sort stack: [{ col, dir: 1|-1 }]
    let sortKeys = [];
    let filterQuery = "";
    let statusEl = null;
    let resetBtn = null;
    let filterInput = null;
    const keyCache = new Map();

    function keysFor(col) {
      let arr = keyCache.get(col);
      if (!arr) {
        const type = colTypes[col];
        arr = origOrder.map((row) => parseKey(row.cells[col], type));
        keyCache.set(col, arr);
      }
      return arr;
    }

    function updateHeaderAttrs() {
      headers.forEach((th, i) => {
        if (th.classList.contains("tbl-nosort-col")) return;
        const ind = th.querySelector(".tbl-sort-ind");
        const idx = sortKeys.findIndex((k) => k.col === i);
        if (idx === -1) {
          th.setAttribute("aria-sort", "none");
          if (ind) ind.removeAttribute("data-rank");
        } else {
          th.setAttribute("aria-sort", sortKeys[idx].dir === 1 ? "ascending" : "descending");
          if (ind) {
            if (sortKeys.length > 1) ind.setAttribute("data-rank", String(idx + 1));
            else ind.removeAttribute("data-rank");
          }
        }
      });
    }

    function applyFilter() {
      const q = filterQuery;
      let shown = 0;
      for (const r of origOrder) {
        const orig = Number(r.dataset.origIdx);
        const hide = !!q && !rowSearch[orig].includes(q);
        if (r.hidden !== hide) r.hidden = hide;
        if (!hide) shown++;
      }
      if (statusEl) {
        statusEl.textContent = q ? `${shown} / ${origOrder.length} rows` : `${origOrder.length} rows`;
      }
      if (resetBtn) {
        resetBtn.hidden = sortKeys.length === 0 && !q;
      }
    }

    function applyView() {
      let ordered = origOrder.slice();
      if (sortKeys.length > 0) {
        const prepared = sortKeys.map((k) => ({ col: k.col, dir: k.dir, type: colTypes[k.col], keys: keysFor(k.col) }));
        const idxArr = ordered.map((_, i) => i);
        idxArr.sort((ia, ib) => {
          for (const p of prepared) {
            const c = compareKeys(p.keys[ia], p.keys[ib], p.type, p.dir);
            if (c !== 0) return c;
          }
          return ia - ib;
        });
        ordered = idxArr.map((i) => origOrder[i]);
      }

      const frag = document.createDocumentFragment();
      for (const r of pinnedTop) frag.appendChild(r);
      for (const r of ordered) frag.appendChild(r);
      for (const r of pinnedBottom) frag.appendChild(r);
      tbody.appendChild(frag);
      updateHeaderAttrs();
      applyFilter();
    }

    headers.forEach((th, col) => {
      if (colTypes[col] === "media" || th.classList.contains("unsortable") || th.hasAttribute("data-nosort")) {
        th.classList.add("tbl-nosort-col");
        return;
      }
      th.setAttribute("aria-sort", "none");
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "tbl-sort-btn";
      btn.title = "Sort column (Shift+Click for secondary sort)";
      while (th.firstChild) btn.appendChild(th.firstChild);
      const icon = document.createElement("span");
      icon.className = "tbl-sort-ind";
      icon.setAttribute("aria-hidden", "true");
      btn.appendChild(icon);
      th.appendChild(btn);

      btn.addEventListener("click", (e) => {
        const existingIdx = sortKeys.findIndex((k) => k.col === col);
        if (e.shiftKey && sortKeys.length > 0) {
          if (existingIdx >= 0) {
            if (sortKeys[existingIdx].dir === 1) sortKeys[existingIdx].dir = -1;
            else sortKeys.splice(existingIdx, 1);
          } else {
            sortKeys.push({ col, dir: 1 });
          }
        } else {
          if (existingIdx === 0 && sortKeys.length === 1) {
            if (sortKeys[0].dir === 1) sortKeys[0].dir = -1;
            else sortKeys = [];
          } else {
            sortKeys = [{ col, dir: 1 }];
          }
        }
        applyView();
      });
    });

    // Whisper-quiet filter bar on long tables (>= 20 data rows), plus Copy TSV / CSV export on all data tables.
    const bar = document.createElement("div");
    bar.className = origOrder.length >= 20 ? "tbl-bar" : "tbl-bar tbl-bar-slim";
    if (origOrder.length >= 20) {
      filterInput = document.createElement("input");
      filterInput.type = "search";
      filterInput.className = "tbl-filter";
      filterInput.placeholder = `Filter ${origOrder.length} rows…`;
      filterInput.setAttribute("aria-label", `Filter table (${origOrder.length} rows)`);
      statusEl = document.createElement("span");
      statusEl.className = "tbl-count dim";
      statusEl.textContent = `${origOrder.length} rows`;
      resetBtn = document.createElement("button");
      resetBtn.type = "button";
      resetBtn.className = "tbl-reset";
      resetBtn.textContent = "Reset";
      resetBtn.hidden = true;
      bar.append(filterInput, statusEl, resetBtn);

      let timer = 0;
      filterInput.addEventListener("input", () => {
        clearTimeout(timer);
        const run = () => {
          filterQuery = filterInput.value.trim().toLowerCase();
          applyFilter();
        };
        if (origOrder.length > 2000) timer = setTimeout(run, 40);
        else run();
      });
      resetBtn.addEventListener("click", () => {
        const wasSorted = sortKeys.length > 0;
        sortKeys = [];
        filterQuery = "";
        filterInput.value = "";
        if (wasSorted) applyView();
        else applyFilter();
      });
    }
    attachExportButtons(bar, table);
    wrap.parentNode.insertBefore(bar, wrap);
  }

  const SAFE_SIGNED_NUM = /^[+-]\s*(?:[$£€¥₹]\s*)?\d[\d,]*(?:\.\d+)?%?$/;

  function sanitizeSpreadsheetCell(val) {
    const s = String(val ?? "");
    if (!s) return "";
    const ch = s[0];
    if ((ch === "=" || ch === "@" || ch === "\t" || ch === "\r") ||
        ((ch === "+" || ch === "-") && !SAFE_SIGNED_NUM.test(s))) {
      return "'" + s;
    }
    return s;
  }

  function formatCSVCell(val) {
    const s = sanitizeSpreadsheetCell(val);
    if (/[",\r\n]/.test(s)) return '"' + s.replace(/"/g, '""') + '"';
    return s;
  }

  function formatTSVCell(val) {
    return String(val ?? "").replace(/[\t\r\n]+/g, " ");
  }

  function tableRows(table) {
    const rows = [];
    const readSection = (sec) => {
      if (!sec) return;
      for (const tr of sec.rows) {
        if (tr.hidden) continue;
        const cells = [];
        for (const c of tr.cells) cells.push(cellText(c));
        if (cells.length) rows.push(cells);
      }
    };
    readSection(table.tHead);
    for (const tb of table.tBodies) readSection(tb);
    readSection(table.tFoot);
    return rows;
  }

  function serializeTable(table, fmt = "tsv") {
    const rows = tableRows(table);
    if (fmt === "csv") {
      return rows.map((r) => r.map(formatCSVCell).join(",")).join("\r\n") + "\r\n";
    }
    return rows.map((r) => r.map(formatTSVCell).join("\t")).join("\n") + "\n";
  }

  function csvFilename(table) {
    let base = (document.querySelector("h1")?.textContent || document.title || "table").trim();
    const cap = table.querySelector("caption")?.textContent?.trim();
    if (cap) base = cap;
    return (base.toLowerCase().replace(/[^\p{L}\p{M}\p{N}]+/gu, "-").replace(/^-|-$/g, "").slice(0, 60) || "table") + ".csv";
  }

  function detectExportLosses(table, fmt = "csv") {
    const counts = {
      formulas: 0,
      merged: 0,
      sparklines: 0,
      multiline: 0,
      filteredOut: 0,
      sanitized: 0,
    };
    const scanSection = (sec, countHidden) => {
      if (!sec) return;
      for (const tr of sec.rows) {
        if (tr.hidden) {
          if (countHidden) counts.filteredOut++;
          continue;
        }
        for (const c of tr.cells) {
          const raw = c.getAttribute("data-raw") || "";
          if (raw.startsWith("=") || c.classList?.contains("sheet-formula")) {
            counts.formulas++;
          }
          const cs = Number(c.getAttribute("colspan")) || 1;
          const rs = Number(c.getAttribute("rowspan")) || 1;
          if (cs > 1 || rs > 1) counts.merged++;
          if (c.classList?.contains("sheet-spark-cell") || c.querySelector?.("svg.sheet-spark")) {
            counts.sparklines++;
          }
          const hasBR = !!(c.querySelector?.("br"));
          const text = cellText(c);
          if (hasBR || (fmt === "tsv" && /[\r\n]/.test(text))) {
            counts.multiline++;
          }
          if (fmt === "csv" && sanitizeSpreadsheetCell(text) !== text) {
            counts.sanitized++;
          }
        }
      }
    };
    scanSection(table.tHead, false);
    for (const tb of table.tBodies || []) scanSection(tb, true);
    scanSection(table.tFoot, false);

    const plural = (n, one, many) => `${n} ${n === 1 ? one : many}`;
    const messages = [];
    if (counts.formulas) messages.push(`${plural(counts.formulas, "formula", "formulas")} saved as values`);
    if (counts.sparklines) messages.push(`${plural(counts.sparklines, "sparkline", "sparklines")} saved as text`);
    if (counts.merged) messages.push(`${plural(counts.merged, "merged cell", "merged cells")} flattened`);
    if (counts.multiline) messages.push(`${plural(counts.multiline, "multi-line cell", "multi-line cells")} flattened`);
    if (counts.filteredOut) messages.push(`${plural(counts.filteredOut, "filtered row", "filtered rows")} omitted`);
    if (counts.sanitized) messages.push(`${plural(counts.sanitized, "cell", "cells")} escaped for formula safety`);
    const total = counts.formulas + counts.sparklines + counts.merged + counts.multiline + counts.filteredOut + counts.sanitized;
    return { total, counts, messages, summary: messages.join("; ") };
  }

  function attachExportButtons(bar, table) {
    const grp = document.createElement("span");
    grp.className = "tbl-export";
    const noteEl = document.createElement("span");
    noteEl.className = "tbl-exp-note dim";
    noteEl.setAttribute("aria-live", "polite");
    noteEl.hidden = true;
    let noteTimer = 0;
    const showLosses = (fmt) => {
      clearTimeout(noteTimer);
      const losses = detectExportLosses(table, fmt);
      if (losses.summary) {
        noteEl.textContent = losses.summary;
        noteEl.hidden = false;
        noteTimer = setTimeout(() => { noteEl.hidden = true; }, 6000);
      } else {
        noteEl.textContent = "";
        noteEl.hidden = true;
      }
    };

    const copyBtn = document.createElement("button");
    copyBtn.type = "button";
    copyBtn.className = "tbl-exp-btn";
    copyBtn.textContent = "Copy TSV";
    copyBtn.title = "Copy visible rows as tab-separated values for spreadsheets";
    copyBtn.addEventListener("click", async () => {
      const tsv = serializeTable(table, "tsv");
      let ok = false;
      try {
        if (navigator.clipboard?.writeText) {
          await navigator.clipboard.writeText(tsv);
          ok = true;
        }
      } catch {}
      if (!ok) {
        const ta = document.createElement("textarea");
        ta.value = tsv;
        ta.style.cssText = "position:fixed;opacity:0;pointer-events:none";
        document.body.appendChild(ta);
        ta.select();
        try { ok = document.execCommand("copy"); } catch {}
        ta.remove();
      }
      copyBtn.textContent = ok ? "Copied!" : "Copy failed";
      if (ok) showLosses("tsv");
      setTimeout(() => { copyBtn.textContent = "Copy TSV"; }, 1400);
    });

    const csvBtn = document.createElement("button");
    csvBtn.type = "button";
    csvBtn.className = "tbl-exp-btn";
    csvBtn.textContent = "CSV";
    csvBtn.title = "Download visible rows as a CSV file";
    csvBtn.addEventListener("click", () => {
      const csv = serializeTable(table, "csv");
      const url = URL.createObjectURL(new Blob(["\ufeff" + csv], // the mark tells Excel that this is UTF-8
        { type: "text/csv;charset=utf-8" }));
      const a = document.createElement("a");
      a.href = url;
      a.download = csvFilename(table);
      document.body.appendChild(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
      showLosses("csv");
    });

    grp.append(noteEl, copyBtn, csvBtn);
    bar.append(grp);
  }

  function init() {
    document.querySelectorAll("article table, main table, .prose table").forEach((t) => {
      if (t.closest("#cm") || t.classList.contains("list")) return;
      enhance(t);
    });
  }

  globalThis.naiadTables = {
    enhance, classify, cellText, parseNumber, parseDate, detectType,
    sanitizeSpreadsheetCell, formatCSVCell, formatTSVCell, serializeTable,
    detectExportLosses,
  };

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", init);
  } else {
    init();
  }
})();
