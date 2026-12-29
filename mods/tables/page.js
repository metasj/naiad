// Level A sortable tables for Markdown pages.
// Progressive enhancement: zero dependencies, skips colspan/rowspan tables,
// detects numbers/currency/percent/accounting negatives/ISO dates, keeps blanks
// last and pins summary/total rows at the bottom.
(() => {
  const BLANK = /^(\s*|[-–—]+|n\/?a)$/i;
  const TOTAL = /^(total|subtotal|sum|average|mean|grand total)\b/i;
  const ISO = /^(\d{4})(?:-(\d{2})(?:-(\d{2}))?)?$/;
  const NUM = /^\s*(\()?([+\-\u2212])?\s*(?:[$£€¥₹]|CHF|USD|EUR|GBP)?\s*([0-9]{1,3}(?:,[0-9]{3})+|[0-9]+)(?:\.([0-9]+))?\s*(%)?\s*(\))?\s*$/;
  const collator = typeof Intl !== "undefined" && Intl.Collator
    ? new Intl.Collator(undefined, { numeric: true, sensitivity: "base" })
    : null;

  function cellText(cell) {
    return (cell.getAttribute("data-sort") ?? cell.textContent ?? "").trim();
  }

  function parseNumber(raw) {
    if (BLANK.test(raw)) return null;
    const m = NUM.exec(raw);
    if (!m) return null;
    const openParen = !!m[1], sign = m[2], intPart = m[3].replace(/,/g, ""), frac = m[4] || "", closeParen = !!m[6];
    if (openParen !== closeParen) return null;
    let v = Number(intPart + (frac ? "." + frac : ""));
    if (!Number.isFinite(v)) return null;
    if (openParen || sign === "-" || sign === "\u2212") v = -v;
    return v;
  }

  function parseDate(raw) {
    if (BLANK.test(raw)) return null;
    const m = ISO.exec(raw);
    if (!m) return null;
    const y = Number(m[1]), mo = m[2] ? Number(m[2]) : 1, d = m[3] ? Number(m[3]) : 1;
    if (mo < 1 || mo > 12 || d < 1 || d > 31) return null;
    return y * 10000 + mo * 100 + d;
  }

  function hasSpans(table) {
    for (const c of table.querySelectorAll("th,td")) {
      const cs = Number(c.getAttribute("colspan") || 1);
      const rs = Number(c.getAttribute("rowspan") || 1);
      if (cs > 1 || rs > 1) return true;
    }
    return false;
  }

  function isTotalRow(tr) {
    if (tr.hasAttribute("data-total")) return true;
    const first = tr.cells[0];
    if (!first) return false;
    return TOTAL.test(cellText(first));
  }

  function detectType(rows, col) {
    let nonBlank = 0, nums = 0, dates = 0;
    for (const r of rows) {
      const c = r.cells[col];
      if (!c) continue;
      const t = cellText(c);
      if (BLANK.test(t)) continue;
      nonBlank++;
      if (parseDate(t) !== null && t.includes("-")) dates++;
      if (parseNumber(t) !== null) nums++;
    }
    if (nonBlank === 0) return "text";
    if (dates / nonBlank >= 0.8) return "date";
    if (nums / nonBlank >= 0.8) return "num";
    return "text";
  }

  function parseKey(cell, type) {
    const t = cell ? cellText(cell) : "";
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

  function compareText(a, b) {
    if (collator) return collator.compare(a, b);
    return a.localeCompare(b);
  }

  function enhance(table) {
    if (table.classList.contains("nosort") || table.dataset.sortableInit) return;
    const thead = table.tHead;
    const tbody = table.tBodies[0];
    if (!thead || !tbody || thead.rows.length !== 1 || table.tBodies.length !== 1) return;
    if (hasSpans(table)) return;

    const allRows = Array.from(tbody.rows);
    if (allRows.length < 2) return;

    // Pin trailing total/summary rows at the bottom.
    const pinned = [];
    while (allRows.length > 1 && isTotalRow(allRows[allRows.length - 1])) {
      const r = allRows.pop();
      r.classList.add("tbl-total");
      pinned.unshift(r);
    }
    if (allRows.length < 2) return;

    table.dataset.sortableInit = "1";
    table.classList.add("tbl-sortable");
    const origOrder = allRows.slice();
    allRows.forEach((r, idx) => { r.dataset.origIdx = String(idx); });

    const headers = Array.from(thead.rows[0].cells);
    let activeCol = -1;
    let activeDir = 0; // 0 = orig, 1 = asc, -1 = desc

    headers.forEach((th, col) => {
      if (th.tagName !== "TH") return;
      th.setAttribute("aria-sort", "none");
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "tbl-sort-btn";
      while (th.firstChild) btn.appendChild(th.firstChild);
      const icon = document.createElement("span");
      icon.className = "tbl-sort-ind";
      icon.setAttribute("aria-hidden", "true");
      btn.appendChild(icon);
      th.appendChild(btn);

      btn.addEventListener("click", () => {
        if (activeCol === col) {
          activeDir = activeDir === 1 ? -1 : activeDir === -1 ? 0 : 1;
        } else {
          activeCol = col;
          activeDir = 1;
        }
        headers.forEach((h, i) => {
          h.setAttribute("aria-sort", i === activeCol && activeDir !== 0
            ? (activeDir === 1 ? "ascending" : "descending")
            : "none");
        });

        let ordered;
        if (activeDir === 0) {
          ordered = origOrder.slice();
        } else {
          const type = detectType(allRows, col);
          const keyed = allRows.map((row) => ({
            row,
            orig: Number(row.dataset.origIdx),
            key: parseKey(row.cells[col], type),
          }));
          keyed.sort((a, b) => compareKeys(a.key, b.key, type, activeDir) || (a.orig - b.orig));
          ordered = keyed.map((x) => x.row);
        }

        const frag = document.createDocumentFragment();
        for (const r of ordered) frag.appendChild(r);
        for (const r of pinned) frag.appendChild(r);
        tbody.appendChild(frag);
      });
    });
  }

  function init() {
    document.querySelectorAll("article table, main table, .prose table").forEach(enhance);
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", init);
  } else {
    init();
  }
})();
