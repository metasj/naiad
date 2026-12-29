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

	md := "# Crops\n\n| Crop | Yield | Change | Year |\n|---|---:|---:|---:|\n| Oats | 1,250 | +4.2% | 1794-05-01 |\n| Barley | 980 | −1.5% | 1794-06-12 |\n| Wheat | (120) | — | 1794-04-03 |\n| Total | 2,110 | +2.7% | |\n"
	if _, _, err := s.save("Crops", md, "ann", "", 0); err != nil {
		t.Fatal(err)
	}
	pResp, pHTML := req(http.MethodGet, "/w/Crops", "", "")
	if pResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /w/Crops status=%d", pResp.StatusCode)
	}
	if !strings.Contains(pHTML, "<table>") || !strings.Contains(pHTML, "tbl-sort-btn") {
		t.Errorf("rendered page missing table or embedded tables CSS")
	}

	// Verify Level A combined JS + CSS gzipped asset budget stays strictly under 3 KB.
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
	t.Logf("mod/tables assets: raw=%d B (js=%d, css=%d), gzipped=%d B", len(js)+len(css), len(js), len(css), buf.Len())
	if buf.Len() > 3072 {
		t.Errorf("mod/tables gzipped size %d B exceeds 3 KB budget", buf.Len())
	}
}
