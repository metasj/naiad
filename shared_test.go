package main

import (
	"archive/zip"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ---- What Light and the fuller versions share
//
// This file and testdata/shared.zip are the same on the branches main and all, and every version has to pass:
// the wiki in it was written by Naiad Spring, with tags, an item, a described table, boxes, a film and a picture that
// was sent in pieces. Change them on main. FORMAT.md has the rules.

// sharedWiki unpacks the wiki and opens it with this version.
func sharedWiki(t *testing.T) (*Server, func(method, path, token, body string, h ...string) (*http.Response, string)) {
	t.Helper()
	dir := t.TempDir()
	z, err := zip.OpenReader("testdata/shared.zip")
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	for _, f := range z.File {
		if f.FileInfo().IsDir() || !filepath.IsLocal(f.Name) {
			continue
		}
		in, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(in)
		in.Close()
		p := filepath.Join(dir, filepath.FromSlash(f.Name))
		if err != nil || os.MkdirAll(filepath.Dir(p), 0o755) != nil || os.WriteFile(p, b, 0o644) != nil {
			t.Fatal("cannot unpack ", f.Name)
		}
	}
	st, err := open(filepath.Join(dir, "wiki.db"), 8)
	if err != nil {
		t.Fatal(err)
	}
	s, do := serve(t, st)
	s.files = filepath.Join(dir, "files")
	return s, do
}

func TestSharedAddresses(t *testing.T) {
	s, do := sharedWiki(t)
	ann := account(t, s, "eve", true)
	for path, want := range map[string]string{
		"/w/Barley":              "A grain",
		"/t/grain":               "The grains.",
		"/d/wikidata/Q42":        "A writer.",
		"/d/prices":              "1790",
		"/w/Old_barley?redirect": "Barley",
		"/w/Barley?raw":          "columns=Year",
		"/w/Barley?brief":        "Barley\n",
		"/w/Barley?history":      "ann",
		"/s/recent":              "Barley",
		"/s/search?q=writer":     "/d/wikidata/Q42",
		"/s/suggest?q=bar":       `"Barley"`,
		"/s/list/links/Barley":   "Farm",
		"/s/login":               "password",
		"/s/static/app.js":       "/s/suggest",
	} {
		if w, b := do("GET", path, "", ""); w.StatusCode != 200 || !strings.Contains(b, want) {
			t.Errorf("GET %s: %d, without %q", path, w.StatusCode, want)
		}
	}
	for path, want := range map[string]int{"/s/deleted": 200, "/w/Farm?edit": 200} {
		if w, _ := do("GET", path, ann, ""); w.StatusCode != want {
			t.Errorf("GET %s, signed in: %d", path, w.StatusCode)
		}
	}
	for path, to := range map[string]string{"/w/t:grain": "/t/grain", "/w/d:wikidata/Q42?history": "/d/wikidata/Q42?history", "/w/Old_barley": "/w/Barley?redirect"} {
		if w, _ := do("GET", path, "", ""); w.StatusCode != 302 || w.Header.Get("Location") != to {
			t.Errorf("GET %s: %d to %s", path, w.StatusCode, w.Header.Get("Location"))
		}
	}
	form := []string{"Content-Type", "application/x-www-form-urlencoded"}
	if _, b := do("POST", "/s/exists", "", "t=t:grain&t=d:wikidata/Q42&t=Nowhere", form...); strings.TrimSpace(b) != `["Nowhere"]` {
		t.Error("exists:", b)
	}
	if _, b := do("POST", "/s/preview", ann, "text=[[t:grain]]", form...); !strings.Contains(b, `href="/t/grain"`) {
		t.Error("preview:", b)
	}
	if _, b := do("GET", "/w/index", "", ""); !strings.Contains(b, `href="/t/grain"`) || !strings.Contains(b, `href="/d/wikidata/Q42"`) || !strings.Contains(b, `class="new">Missing one`) {
		t.Error("links:", b)
	}
}

// A version shows what it doesn't know as text or as a link, and a save leaves it as it was.
func TestSharedText(t *testing.T) {
	s, do := sharedWiki(t)
	eve := account(t, s, "eve", false)
	_, b := do("GET", "/w/Barley", "", "")
	for _, want := range []string{"Family", "Grasses", "talk.webm", "prices", "A grain"} {
		if !strings.Contains(b, want) {
			t.Errorf("%q is not on the page", want)
		}
	}
	w, was := do("GET", "/w/Barley?raw", "", "")
	now := strings.Replace(was, "A grain.", "A grain of the north.", 1)
	if w, b := do("PUT", "/w/Barley", eve, now, "If-Match", w.Header.Get("ETag")); w.StatusCode >= 300 {
		t.Fatal(w.StatusCode, b)
	}
	if _, b = do("GET", "/w/Barley?raw", "", ""); b != now {
		t.Errorf("a save changed more than the edit:\n%s", b)
	}
	if w, b := do("PUT", "/t/oats", eve, "# oats\n\nMore grains.\n"); w.StatusCode >= 300 || w.Header.Get("X-Page") != "/t/oats" {
		t.Error("a new tag:", w.StatusCode, w.Header.Get("X-Page"), b)
	}
}

// Pictures: one lies in the folder under its name, one under its hash, and one belongs to a deleted page.
func TestSharedFiles(t *testing.T) {
	s, do := sharedWiki(t)
	admin := account(t, s, "eve", true)
	for path, want := range map[string]int{"/f/plough.png": 200, "/f/sent_in_pieces.png": 200, "/f/gone.png": 404, "/f/gone_pieces.png": 404, "/f/nowhere.png": 404} {
		w, b := do("GET", path, "", "")
		if w.StatusCode != want || want == 200 && (w.Header.Get("Content-Type") != "image/png" || !strings.HasPrefix(b, "\x89PNG")) {
			t.Errorf("GET %s: %d, %s", path, w.StatusCode, w.Header.Get("Content-Type"))
		}
	}
	for _, path := range []string{"/f/gone.png", "/f/gone_pieces.png"} {
		if w, _ := do("GET", path, admin, ""); w.StatusCode != 200 || w.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("GET %s as an admin: %d, %q", path, w.StatusCode, w.Header.Get("Cache-Control"))
		}
	}
}

// An export has the same file names in every version, and can be imported again.
func TestSharedExport(t *testing.T) {
	s, _ := sharedWiki(t)
	dir := t.TempDir()
	if err := exportDir(s.Store, dir); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"Barley.md", "t/grain.md", "d/wikidata/Q42.md", "d/prices.md"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(f))); err != nil {
			t.Error(err)
		}
	}
	s2, _ := setup(t)
	if err := importDir(s2.Store, dir); err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"Barley", "t:grain", "d:wikidata/Q42", "d:prices"} {
		a, e1 := s.load(title)
		b, e2 := s2.load(title)
		if e1 != nil || e2 != nil || a.Text != b.Text {
			t.Errorf("%s came back different: %v %v", title, e1, e2)
		}
	}
}
