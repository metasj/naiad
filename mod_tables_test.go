//go:build !no_tables

package main

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestTablesModuleAssetsAndBudget(t *testing.T) {
	s, req := setup(t)
	resp, body := req(http.MethodGet, "/static/app.js", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /static/app.js status=%d", resp.StatusCode)
	}
	if !strings.Contains(body, "tbl-sortable") {
		t.Errorf("/static/app.js missing tables enhancer")
	}

	respCSS, cssBody := req(http.MethodGet, "/static/app.css", "", "")
	if respCSS.StatusCode != http.StatusOK {
		t.Fatalf("GET /static/app.css status=%d", respCSS.StatusCode)
	}
	if !strings.Contains(cssBody, "tbl-sort-btn") {
		t.Errorf("/static/app.css missing tables styles")
	}

	// Verify complex Markdown table cells: multi-pipe media embeds, wikilinks, footnotes, Unicode minus.
	md := "# Marine Table\n\n" +
		"| Species | Population | Weight | Media |\n" +
		"|---|---:|---:|---|\n" +
		"| [[Dusky dolphin|Dusky]] | 1,000,000[^1] | 100 kg | ![[dolphin.jpg|120|right]] |\n" +
		"| [[Orca]] | — N/a | 4.5 t | ![[orca.jpg|120|left]] |\n\n" +
		"[^1]: IUCN estimate.\n"
	if _, _, err := s.save("Marine Table", md, "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	pResp, pHTML := req(http.MethodGet, "/w/Marine_Table", "", "")
	if pResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /w/Marine_Table status=%d", pResp.StatusCode)
	}
	if !strings.Contains(pHTML, "<table>") || !strings.Contains(pHTML, "tbl-sort-btn") {
		t.Errorf("rendered page missing table or embedded tables CSS")
	}
	// Multi-pipe ![[dolphin.jpg|120|right]] must NOT split into extra <td> cells (must stay 4 cells/row).
	tbodyIdx := strings.Index(pHTML, "<tbody>")
	if tbodyIdx < 0 {
		t.Fatalf("missing tbody in rendered HTML")
	}
	tbody := pHTML[tbodyIdx:strings.Index(pHTML, "</tbody>")]
	if got := strings.Count(tbody, "<td"); got != 8 {
		t.Errorf("expected 8 <td> cells across 2 rows (4 cols each), got %d:\n%s", got, tbody)
	}
	if !strings.Contains(tbody, `id="fnref:1"`) {
		t.Errorf("expected footnote sup in table cell")
	}
	if !strings.Contains(tbody, `width="120"`) {
		t.Errorf("expected multi-pipe embed ![[dolphin.jpg|120|right]] to keep width=\"120\":\n%s", tbody)
	}

	// Verify Level 2A combined JS + CSS gzipped asset budget stays lean (< 8 KB unminified gz).
	js, err := os.ReadFile("mods/tables/page.js")
	if err != nil {
		t.Fatal(err)
	}
	css, err := os.ReadFile("mods/tables/style.css")
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	_, _ = gw.Write(js)
	_, _ = gw.Write(css)
	_ = gw.Close()
	t.Logf("mod/tables 2A assets: raw=%d B (js=%d, css=%d), gzipped=%d B", len(js)+len(css), len(js), len(css), buf.Len())
	if buf.Len() > 8192 {
		t.Errorf("mod/tables gzipped size %d B exceeds 8 KB budget", buf.Len())
	}
}
