// Interactive view for Level 1 Markdown formula tables and Level 2 /d/ data tables.
// Supports formula inspection, fx toggle, safe CSV export, and live what-if editing
// (including <tfoot> summary rows) backed by server-side sheetcalc (POST /s/sheets/eval).
(() => {
  function csvCell(s) {
    // Guard against spreadsheet formula injection on computed text exports.
    let v = String(s ?? "");
    if (/^[=+\-@\t\r]/.test(v) && !/^−?\d/.test(v)) v = "'" + v;
    if (/[",\r\n]/.test(v)) v = '"' + v.replace(/"/g, '""') + '"';
    return v;
  }

  function setSVG(td, svgStr) {
    if (!svgStr) return false;
    try {
      const doc = new DOMParser().parseFromString(svgStr, "image/svg+xml");
      const root = doc.documentElement;
      if (root && root.tagName.toLowerCase() === "svg" && !doc.querySelector("parsererror")) {
        td.replaceChildren(document.importNode(root, true));
        return true;
      }
    } catch {}
    return false;
  }

  function enhanceSheet(box) {
    if (box.dataset.sheetInit) return;
    box.dataset.sheetInit = "1";
    const table = box.querySelector("table.sheet-table");
    const bar = box.querySelector(".sheet-bar");
    const fxStatus = bar?.querySelector(".sheet-fx");
    const fxBtn = bar?.querySelector('[data-act="fx"]');
    const resetBtn = bar?.querySelector('[data-act="reset"]');
    const csvBtn = bar?.querySelector('[data-act="csv"]');
    if (!table || !bar) return;

    const origSummary = fxStatus.textContent;
    const readOnly = table.dataset.readonly === "1";
    const footerStart = Number(table.dataset.footerStart) || 0;
    let showFx = false;
    let dirty = false;
    let selectedTd = null;

    // Snapshot original grid across tbody + tfoot indexed by original (r, c).
    const headers = Array.from(table.tHead.rows[0].cells).map(
      (th) => th.dataset.col || th.textContent.replace(/[↕▲▼]/g, "").trim()
    );
    const cellMap = new Map(); // "r:c" -> { td, origRaw, origVal, origHTML, origSVG, raw, val, svg, edited }
    let maxR = 0;
    for (const td of table.querySelectorAll("tbody td[data-r], tfoot td[data-r]")) {
      const r = Number(td.dataset.r), c = Number(td.dataset.c);
      if (r > maxR) maxR = r;
      const sparkEl = td.querySelector("svg.sheet-spark");
      const origSVG = sparkEl ? sparkEl.outerHTML : "";
      cellMap.set(`${r}:${c}`, {
        td, r, c,
        origRaw: td.dataset.raw || "",
        origVal: td.dataset.val || "",
        origHTML: td.innerHTML,
        origSVG,
        raw: td.dataset.raw || "",
        val: td.dataset.val || "",
        svg: origSVG,
        edited: false,
      });
    }

    function selectCell(td) {
      if (selectedTd) selectedTd.classList.remove("sheet-sel");
      selectedTd = td;
      if (!td) {
        fxStatus.textContent = origSummary;
        return;
      }
      td.classList.add("sheet-sel");
      const entry = cellMap.get(`${td.dataset.r}:${td.dataset.c}`);
      if (!entry) return;
      const colName = headers[entry.c] || td.dataset.a1 || "";
      const rowTag = footerStart > 0 && entry.r >= footerStart ? "total" : `row ${entry.r}`;
      const label = colName ? `${colName} (${rowTag})` : (td.dataset.a1 || "");
      if (entry.raw.startsWith("=")) {
        fxStatus.textContent = `${label}: ${entry.raw}  →  ${entry.val}`;
      } else {
        fxStatus.textContent = `${label}: ${entry.raw || "(empty)"}`;
      }
    }

    function renderCells() {
      for (const e of cellMap.values()) {
        if (e.td.querySelector("input.sheet-edit")) continue;
        if (e.raw.startsWith("=") || e.edited) {
          if (showFx && e.raw.startsWith("=")) {
            e.td.textContent = e.raw;
          } else if (e.svg && setSVG(e.td, e.svg)) {
            // Sparkline rendered inline as SVG.
          } else {
            e.td.textContent = e.val;
          }
        }
      }
      if (fxBtn) fxBtn.classList.toggle("active", showFx);
      if (resetBtn) resetBtn.hidden = !dirty;
    }

    async function recalc() {
      const rows = [headers.slice()];
      for (let r = 1; r <= maxR; r++) {
        const row = [];
        for (let c = 0; c < headers.length; c++) {
          row.push(cellMap.get(`${r}:${c}`)?.raw ?? "");
        }
        rows.push(row);
      }
      const res = await fetch("/s/sheets/eval", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ rows, footerStart }),
      });
      if (!res.ok) return;
      const data = await res.json();
      for (const e of cellMap.values()) {
        if (!e.raw.startsWith("=") && !e.edited) continue;
        const nextVal = data.values?.[e.r]?.[e.c] ?? "";
        const nextSVG = data.svgs?.[e.r]?.[e.c] || "";
        const isErr = !!data.errors?.[e.r]?.[e.c];
        const isNum = !!data.nums?.[e.r]?.[e.c];
        const changed = nextVal !== e.val || nextSVG !== e.svg;
        e.val = nextVal;
        e.svg = nextSVG;
        e.td.dataset.val = nextVal;
        e.td.dataset.raw = e.raw;
        e.td.title = e.raw.startsWith("=") ? e.raw : "";
        e.td.classList.toggle("sheet-err", isErr);
        e.td.classList.toggle("sheet-formula", !isErr && e.raw.startsWith("="));
        e.td.classList.toggle("sheet-spark-cell", !isErr && !!nextSVG);
        e.td.classList.toggle("tbl-num", isNum);
        if (changed) {
          e.td.classList.remove("sheet-pulse");
          void e.td.offsetWidth;
          e.td.classList.add("sheet-pulse");
        }
      }
      renderCells();
      if (selectedTd) selectCell(selectedTd);
    }

    function beginEdit(td) {
      if (readOnly) return;
      const entry = cellMap.get(`${td.dataset.r}:${td.dataset.c}`);
      if (!entry || td.querySelector("input.sheet-edit")) return;
      selectCell(td);
      const inp = document.createElement("input");
      inp.type = "text";
      inp.className = "sheet-edit";
      inp.value = entry.raw;
      td.replaceChildren(inp);
      inp.focus();
      inp.select();

      let done = false;
      const commit = async (save) => {
        if (done) return;
        done = true;
        const val = inp.value.trim();
        td.replaceChildren();
        if (save && val !== entry.raw) {
          entry.raw = val;
          entry.edited = true;
          dirty = true;
          await recalc();
        } else {
          if (!entry.raw.startsWith("=") && !entry.edited) {
            entry.td.innerHTML = entry.origHTML;
          } else {
            renderCells();
          }
        }
      };
      inp.addEventListener("keydown", (e) => {
        if (e.key === "Enter") { e.preventDefault(); commit(true); }
        else if (e.key === "Escape") { e.preventDefault(); commit(false); }
      });
      inp.addEventListener("blur", () => commit(true));
    }

    table.addEventListener("click", (e) => {
      const td = e.target.closest("tbody td[data-r], tfoot td[data-r]");
      if (td) selectCell(td);
    });
    table.addEventListener("dblclick", (e) => {
      const td = e.target.closest("tbody td[data-r], tfoot td[data-r]");
      if (td) beginEdit(td);
    });

    fxBtn?.addEventListener("click", () => {
      showFx = !showFx;
      renderCells();
    });

    resetBtn?.addEventListener("click", () => {
      for (const e of cellMap.values()) {
        e.raw = e.origRaw;
        e.val = e.origVal;
        e.svg = e.origSVG;
        e.edited = false;
        e.td.dataset.raw = e.origRaw;
        e.td.dataset.val = e.origVal;
        e.td.innerHTML = e.origHTML;
        e.td.classList.remove("sheet-err", "sheet-pulse");
        e.td.classList.toggle("sheet-formula", e.origRaw.startsWith("="));
        e.td.classList.toggle("sheet-spark-cell", !!e.origSVG);
      }
      dirty = false;
      renderCells();
      if (selectedTd) selectCell(selectedTd);
    });

    csvBtn?.addEventListener("click", () => {
      const lines = [headers.map(csvCell).join(",")];
      const emitSection = (sec) => {
        if (!sec) return;
        for (const tr of sec.rows) {
          if (tr.hidden) continue;
          const row = Array.from(tr.cells).map((td) => csvCell(td.dataset.val ?? td.textContent.trim()));
          lines.push(row.join(","));
        }
      };
      emitSection(table.tBodies[0]);
      emitSection(table.tFoot);
      const blob = new Blob(["\ufeff" + lines.join("\r\n") + "\r\n"], { type: "text/csv;charset=utf-8" });
      const a = document.createElement("a");
      a.href = URL.createObjectURL(blob);
      const name = (bar.querySelector(".sheet-title")?.textContent || document.title || "table")
        .replace(/[^a-z0-9_-]+/gi, "_").replace(/^_|_$/g, "").toLowerCase();
      a.download = (name || "table") + ".csv";
      a.click();
      setTimeout(() => URL.revokeObjectURL(a.href), 1000);

      // Report structured export losses (formulas saved as values, sparklines as text, etc.).
      const report = globalThis.naiadTables?.detectExportLosses?.(table, "csv");
      let summary = report?.summary || "";
      if (!report) {
        let formulas = 0, sparks = 0;
        for (const e of cellMap.values()) {
          if (e.td.parentElement?.hidden) continue;
          if (e.raw.startsWith("=")) formulas++;
          if (e.svg) sparks++;
        }
        const parts = [];
        if (formulas) parts.push(`${formulas} ${formulas === 1 ? "formula" : "formulas"} saved as values`);
        if (sparks) parts.push(`${sparks} ${sparks === 1 ? "sparkline" : "sparklines"} saved as text`);
        summary = parts.join("; ");
      }
      if (fxStatus && summary) {
        fxStatus.textContent = `CSV downloaded (${summary})`;
      }
    });
  }

  function init() {
    document.querySelectorAll(".sheet-box").forEach(enhanceSheet);
  }
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", init);
  else init();
})();
