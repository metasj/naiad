//go:build !no_redirects && !no_subwikis

package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A row that names a topic leads to the page of the reader's own subwiki.
func TestRedirectsToTopics(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", true)
	for title, text := range map[string]string{"Old": "---\nkind: open\n---\nOld texts.", "New": "---\nkind: open\n---\nNew texts.", "Old/Bluebell": "# Bluebell\n\nOld flower.", "New/Bluebell": "# Bluebell\n\nNew flower.\n\n## Uses\n\nGlue.",
		"Old/Bell": "See [[Blue bell]].", "New/Bell": "See [[Blue bell]] and [[Bluebell glue]].", "Bell": "See [[Blue bell]].", "New/Rope": "# Rope\n\n## Knots"} {
		if w, b := do("PUT", "/w/"+strings.ReplaceAll(title, " ", "_"), ann, text); w.StatusCode != 204 {
			t.Fatal(title, b)
		}
	}
	f := filepath.Join(t.TempDir(), "x.tsv")
	os.WriteFile(f, []byte("Blue bell\tBluebell\nBluebell glue\tNew/Bluebell\tUses\nCord\tRope\nRope\tBluebell\nKnot\tRope\tknots\nBow\tRope\tTying\n"), 0o600)
	if err := s.loadRedirects(f, io.Discard); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(f + ".refused"); string(b) != "Rope\tbluebell\t\ta page has this title\nBow\trope\tTying\tkept, but the page has no such heading\n" {
		t.Error(string(b))
	}
	for path, want := range map[string]string{"/w/Old/Bell": `<a href="/w/Old/Bluebell">`, "/w/New/Bell": `<a href="/w/New/Bluebell#Uses">`, "/w/Bell": `<a href="/w/bluebell">`,
		"/w/New/Bluebell": "Also found under: Blue bell</div>\n<div>Also covers: Bluebell glue (Uses)", "/w/New/Rope": "Also covers: Bow (Tying) · Knot (Knots)"} {
		if _, b := do("GET", path, "", ""); !strings.Contains(b, want) {
			t.Errorf("%s: no %s in\n%s", path, want, b)
		}
	}
	for from, to := range map[string]string{"/w/Cord": "/w/New/Rope?redirect", "/w/Blue_bell": "/w/bluebell?redirect"} {
		if w, _ := do("GET", from, "", ""); w.Header.Get("Location") != to {
			t.Error(from, w.Header.Get("Location"))
		}
	}
	if _, b := do("GET", "/bluebell", "", ""); !strings.Contains(b, "Old flower") || !strings.Contains(b, "New flower") {
		t.Error("no topic page", b)
	}
}
