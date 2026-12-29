package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInspectDataPage(t *testing.T) {
	cases := []struct {
		name     string
		head     string
		wantKind DataKind
		wantDecl string
	}{
		{"plain", "tags: crop", DataPlain, ""},
		{"inferred table", "columns:\n  Year: year\n  Price: number", DataTable, ""},
		{"explicit table", "kind: table\ncolumns:\n  Year: year", DataTable, "table"},
		{"table without columns", "kind: table", DataPlain, "table"},
		{"sheet overrides columns", "kind: sheet\ncolumns:\n  A: number", DataSheet, "sheet"},
		{"published stays plain", "kind: published\nlanguage: fr", DataPlain, "published"},
		{"view stays plain", "kind: view", DataPlain, "view"},
		{"unknown kind fails closed", "kind: geojson\ncolumns:\n  A: number", DataUnknown, "geojson"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := inspectDataPage(tc.head)
			if got.Kind != tc.wantKind || got.Declared != tc.wantDecl {
				t.Fatalf("inspectDataPage(%q) = {Kind:%q Declared:%q}, want {Kind:%q Declared:%q}",
					tc.head, got.Kind, got.Declared, tc.wantKind, tc.wantDecl)
			}
		})
	}
}

func TestInspectMediaFileAndFilesSecurityGate(t *testing.T) {
	cases := []struct {
		name       string
		file       string
		head       []byte
		wantClass  MediaClass
		wantInline bool
		wantDisg   bool
		wantMIME   string
	}{
		{"png image", "plough.png", []byte("\x89PNG\r\n\x1a\n"), MediaImage, true, false, "image/png"},
		{"svg disguised as png", "evil.png", []byte(`<svg onload="alert(1)"></svg>`), MediaImage, false, true, "application/octet-stream"},
		{"html disguised as jpg", "evil.jpg", []byte("  <!DOCTYPE html><script>alert(1)</script>"), MediaImage, false, true, "application/octet-stream"},
		{"xml BOM disguised as webp", "evil.webp", []byte("\xef\xbb\xbf<?xml version=\"1.0\"?><svg/>"), MediaImage, false, true, "application/octet-stream"},
		{"utf8 txt", "source.txt", []byte("Hello, world!\n"), MediaText, true, false, "text/plain; charset=utf-8"},
		{"utf8 vtt", "talk.webm.fr.vtt", []byte("WEBVTT\n\n00:00.000 --> 00:01.000\nBonjour\n"), MediaText, true, false, "text/vtt; charset=utf-8"},
		{"binary in txt", "bad.txt", []byte{0xff, 0xfe, 0x00, 0x01}, MediaText, false, true, "application/octet-stream"},
		{"svg risky", "diagram.svg", []byte(`<svg/>`), MediaRisky, false, false, "application/octet-stream"},
		{"html risky", "page.html", []byte(`<html></html>`), MediaRisky, false, false, "application/octet-stream"},
		{"pdf risky", "book.pdf", []byte(`%PDF-1.7`), MediaRisky, false, false, "application/octet-stream"},
		{"unknown ext", "blob.bin", []byte("data"), MediaUnknown, false, false, "application/octet-stream"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pol := inspectMediaFile(tc.file, tc.head)
			if pol.Class != tc.wantClass || pol.SafeInline != tc.wantInline || pol.Disguised != tc.wantDisg || pol.ContentType != tc.wantMIME {
				t.Fatalf("inspectMediaFile(%q) = %+v, want class=%q inline=%v disguised=%v mime=%q",
					tc.file, pol, tc.wantClass, tc.wantInline, tc.wantDisg, tc.wantMIME)
			}
		})
	}

	// End-to-end HTTP check: a disguised SVG/HTML payload with a .png extension is
	// quarantined as a sandboxed octet-stream attachment, while real images serve inline.
	s, do := setup(t)
	dir := t.TempDir()
	s.files = dir
	if err := os.WriteFile(filepath.Join(dir, "ok.png"), []byte("\x89PNG\r\n\x1a\nok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "polyglot.png"), []byte("<svg onload=alert(1)></svg>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "vector.svg"), []byte("<svg></svg>"), 0o644); err != nil {
		t.Fatal(err)
	}

	w, _ := do(http.MethodGet, "/f/ok.png", "", "")
	if w.StatusCode != 200 || w.Header.Get("Content-Type") != "image/png" || w.Header.Get("Content-Disposition") != "" {
		t.Errorf("ok.png: status=%d ct=%q cd=%q", w.StatusCode, w.Header.Get("Content-Type"), w.Header.Get("Content-Disposition"))
	}

	w, _ = do(http.MethodGet, "/f/polyglot.png", "", "")
	if w.StatusCode != 200 || w.Header.Get("Content-Type") != "application/octet-stream" ||
		!strings.Contains(w.Header.Get("Content-Disposition"), `attachment; filename="polyglot.png"`) ||
		w.Header.Get("Content-Security-Policy") != mediaSandboxCSP ||
		w.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("polyglot.png not quarantined: status=%d ct=%q cd=%q csp=%q nosniff=%q",
			w.StatusCode, w.Header.Get("Content-Type"), w.Header.Get("Content-Disposition"),
			w.Header.Get("Content-Security-Policy"), w.Header.Get("X-Content-Type-Options"))
	}

	w, _ = do(http.MethodGet, "/f/vector.svg", "", "")
	if w.StatusCode != 404 {
		t.Errorf("vector.svg should be rejected by default /f/ handler: got %d", w.StatusCode)
	}
}
