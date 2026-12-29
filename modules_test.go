package main

import (
	"strings"
	"testing"
)

func TestCSP(t *testing.T) {
	saved := modules
	t.Cleanup(func() { modules = saved })

	modules = nil
	const wantBase = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' https: data: blob:; font-src 'self' data:; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"
	if got := cspPolicy(); got != wantBase {
		t.Fatalf("base CSP:\ngot  %q\nwant %q", got, wantBase)
	}

	modules = []Module{
		{Name: "video", CSP: map[string]string{"media-src": "'self'", "script-src": "'wasm-unsafe-eval'"}},
		{Name: "sheets", CSP: map[string]string{"Media-Src": "'self' blob:", "worker-src": "'self'", "script-src": "'wasm-unsafe-eval'"}},
		{Name: "bad", CSP: map[string]string{
			"default-src":     "*",
			"frame-ancestors": "*",
			"script-src":      "'unsafe-inline' *",
			"media-src":       "* 'self'; script-src 'unsafe-eval'",
			"bad;dir":         "'self'",
		}},
	}
	got := cspPolicy()
	if strings.Count(got, "script-src ") != 1 || !strings.Contains(got, "script-src 'self' 'wasm-unsafe-eval'") {
		t.Errorf("script-src not merged cleanly: %q", got)
	}
	if strings.Count(got, "media-src ") != 1 || !strings.Contains(got, "media-src 'self' blob:") {
		t.Errorf("media-src not merged/deduped cleanly: %q", got)
	}
	if !strings.Contains(got, "worker-src 'self'") {
		t.Errorf("missing worker-src: %q", got)
	}
	for _, nope := range []string{"default-src *", "frame-ancestors *", "'unsafe-inline' *", "'unsafe-eval'", "bad;dir", "media-src *"} {
		if strings.Contains(got, nope) {
			t.Errorf("disallowed CSP widening %q was not rejected: %q", nope, got)
		}
	}

	_, do := setup(t)
	w, _ := do("GET", "/w/index", "", "")
	if h := w.Header.Get("Content-Security-Policy"); h != got {
		t.Errorf("HTTP CSP header:\ngot  %q\nwant %q", h, got)
	}
}
