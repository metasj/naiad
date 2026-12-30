//go:build !no_tables

package main

import (
	"bytes"
	"compress/gzip"
	"image"
	"image/jpeg"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTablesModuleAssetsAndBudget(t *testing.T) {
	s, req := setup(t)
	s.files = t.TempDir()
	var jpg bytes.Buffer
	_ = jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 240, 120)), nil)
	if err := os.WriteFile(filepath.Join(s.files, "dolphin.jpg"), jpg.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	resp, body := req(http.MethodGet, "/s/static/app.js", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /s/static/app.js status=%d", resp.StatusCode)
	}
	if !strings.Contains(body, "tbl-sortable") {
		t.Errorf("/s/static/app.js missing tables enhancer")
	}

	respCSS, cssBody := req(http.MethodGet, "/s/static/app.css", "", "")
	if respCSS.StatusCode != http.StatusOK {
		t.Fatalf("GET /s/static/app.css status=%d", respCSS.StatusCode)
	}
	if !strings.Contains(cssBody, "tbl-sort-btn") {
		t.Errorf("/s/static/app.css missing tables styles")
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
	if buf.Len() > 10240 {
		t.Errorf("mod/tables gzipped size %d B exceeds 10 KB budget", buf.Len())
	}
}

func TestSafeTableLineBreaks(t *testing.T) {
	s, req := setup(t)
	md := "# Taxa\n\n" +
		"| Species | Notes |\n" +
		"|---|---|\n" +
		"| *Aethalodelphis obscurus*<br>Gray, 1828 | Line 1<br />Line 2 and code `<br>` |\n" +
		"| Unsafe | <br onclick=\"alert(1)\"><script>alert(1)</script>clean |\n"
	if _, _, err := s.save("Taxa", md, "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	resp, html := req(http.MethodGet, "/w/Taxa", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	if !strings.Contains(html, "<em>Aethalodelphis obscurus</em><br>") {
		t.Errorf("expected safe <br> inside table cell:\n%s", html)
	}
	if !strings.Contains(html, "<code>&lt;br&gt;</code>") {
		t.Errorf("expected inline code `<br>` to stay escaped:\n%s", html)
	}
	if strings.Contains(html, "onclick") || strings.Contains(html, "<script>alert") {
		t.Errorf("unsafe HTML leaked into rendered page:\n%s", html)
	}
}

func TestTableCellJoins(t *testing.T) {
	s, req := setup(t)
	md := "# Spans\n\n" +
		"| Group | < | Value |\n" +
		"| --- | --- | --: |\n" +
		"| Grain | Wheat | 54 |\n" +
		"| ^ | Barley | 48 |\n" +
		"| Note | < | \\^ |\n" +
		"| Block | < | 1 |\n" +
		"| ^ | < | 2 |\n"
	if _, _, err := s.save("Spans", md, "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	resp, html := req(http.MethodGet, "/w/Spans", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	for _, want := range []string{
		`<th colspan="2">Group</th>`,
		`<td rowspan="2">Grain</td>`,
		`<td colspan="2">Note</td>`,
		`<td rowspan="2" colspan="2">Block</td>`,
		`>^</td>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing expected span HTML %q:\n%s", want, html)
		}
	}
}

func TestPlainTableFooterDivider(t *testing.T) {
	s, req := setup(t)
	md := "| Crop | Yield |\n| --- | --: |\n| Wheat | 54 |\n| Barley | 48 |\n| --- | --- |\n| Total | 102 |\n"
	if _, _, err := s.save("Plain Footer", md, "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	resp, html := req(http.MethodGet, "/w/Plain_Footer", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	for _, want := range []string{"</tbody>\n<tfoot>", "<td>Total</td>", "</tfoot>"} {
		if !strings.Contains(html, want) {
			t.Errorf("missing expected footer HTML %q:\n%s", want, html)
		}
	}
}
