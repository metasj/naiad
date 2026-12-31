package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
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

// Every address that changes something says what it takes, so that the modules that limit accounts know it.
func TestSends(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	route := regexp.MustCompile(`m\.HandleFunc\("(?:POST |PUT |PATCH |DELETE )?(/s/[^"]*)`)
	own := map[string]bool{}
	for at := range ownSends {
		own[at] = true
	}
	for _, m := range modules {
		for at := range m.Sends {
			if own[at] {
				t.Error("described twice:", at)
			}
			own[at] = true
		}
	}
	n := 0
	for _, f := range files {
		name, isMod := strings.CutPrefix(strings.TrimSuffix(f, ".go"), "mod_")
		if strings.HasSuffix(f, "_test.go") || isMod && !hasModule(name) {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range route.FindAllStringSubmatch(string(b), -1) {
			n++
			at, _, below := strings.Cut(m[1], "{")
			if ok := own[at]; !ok || below && !strings.HasSuffix(at, "/") {
				t.Errorf("%s: say in Sends what %s takes", f, m[1])
			}
		}
	}
	if n < 3 {
		t.Error("only", n, "found")
	}
	for at, want := range map[string]Sent{"/w/Plough": Checked, "/s/login": Sign, "/s/exists": Quiet, "/s/nothing/like/it": Shown, "/s/uploadsx": Shown, "/": Shown} {
		if got := sentTo(at); got != want {
			t.Errorf("%s takes %d, not %d", at, got, want)
		}
	}
	if hasModule("uploads") {
		if sentTo("/s/uploads") != File || sentTo("/s/uploads/7/finish") != Piece {
			t.Error("uploads")
		}
	}
}

// Pages that Light saved are read by the modules when a fuller version has the wiki again.
func TestCatchUp(t *testing.T) {
	was := modules
	defer func() { modules = was }()
	path := filepath.Join(t.TempDir(), "t.db")
	use := func(with []Module, do func(s *Store)) {
		t.Helper()
		modules = with
		s, err := open(path, 8)
		if err != nil {
			t.Fatal(err)
		}
		do(s)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	save := func(s *Store, title, text string) {
		t.Helper()
		base := int64(0)
		if p, err := s.find(title); err == nil {
			base = p.Rev
		}
		if _, _, err := s.save(title, text, "ann", "", base); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	full := append([]Module{{Name: "looker", Index: func(_ *sql.Tx, _ int64, title, text string) error {
		got = append(got, title+": "+strings.TrimSpace(text))
		return nil
	}}}, was...)
	use(full, func(s *Store) { save(s, "Rye", "one"); save(s, "Oats", "one") })
	got = nil
	use(full, func(s *Store) {})
	if len(got) > 0 {
		t.Error("read again for nothing:", got)
	}
	use(nil, func(s *Store) {
		save(s, "Rye", "two")
		save(s, "Rye", "three")
		for i := range 250 {
			save(s, "New "+strconv.Itoa(i), "![[plough.png|crop="+strconv.Itoa(i)+",1,30,30]]")
		}
	})
	use(full, func(s *Store) {
		if len(got) != 251 || got[0] != "Rye: three" {
			t.Error(len(got), got[:min(3, len(got))])
		}
		if hasModule("images") {
			var n int
			if s.r.QueryRow(`select count(distinct hash) from image_crops where page<>0`).Scan(&n); n != 250 {
				t.Error("crops:", n)
			}
		}
	})
}
