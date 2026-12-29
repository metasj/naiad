//go:build !no_redirects

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRedirects(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", true)
	page := func(title, text string) {
		t.Helper()
		if w, b := do("PUT", "/w/"+strings.ReplaceAll(title, " ", "_"), ann, text); w.StatusCode != 204 {
			t.Fatal(title, w.StatusCode, b)
		}
	}
	page("Bluebell", "# Bluebell\n\nA flower.\n\n## In *Gardens*\n\nMany.\n")
	page("Pansy", "# Pansy\n\nSee [[blue bell]], [[Bells, blue#Other|bells]], [[blue flower garden]], [[Viola tricolor]] and [[Nothing]].\n")
	page("Heartsease", "---\ntags: redirect\n---\nSee [[Pansy]].\n")
	file := filepath.Join(t.TempDir(), "a.tsv")
	load := func(text string) string {
		t.Helper()
		os.WriteFile(file, []byte(text), 0o600)
		var b bytes.Buffer
		if err := s.loadRedirects(file, &b); err != nil {
			t.Fatal(err)
		}
		r, _ := os.ReadFile(file + ".refused")
		return string(r)
	}
	export := func() string {
		var b bytes.Buffer
		if err := s.exportRedirects(&b); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	no := load("Blue bell\tBluebell\n" +
		"Bells, blue\tblue  bell\n" + // a chain in the list
		"Blue flower garden\tBluebell\tin gardens\n" +
		"Viola tricolor\tHeartsease\n" + // over a redirect page
		"Johnny-Jump-Up\tViola tricolor\r\n" +
		"BLUE BELL\tPansy\n" +
		"Pansy\tBluebell\n" +
		"Ghost\tNobody\n" +
		"Round\tAbout\nAbout\tRound\n" +
		"Same\tsame\n" +
		"Bad|one\tPansy\n" +
		"Lost corner\tBluebell\tNo such part\n" +
		"Petal\tBlue bell\t\tbroader\nSmall petal\tPetal\n" +
		"Odd\tPansy\t\tnarrower\n")
	for _, want := range []string{"BLUE BELL\tPansy\t\talready in", "Pansy\tbluebell\t\ta page has this title", "Ghost\tnobody\t\tthe target has no page", "Round\t", "About\t",
		"Same\tsame\t\tleads to itself", "Bad|one\tPansy\t\tnot a usable title", "Lost corner\tbluebell\tNo such part\tkept", "Odd\tPansy\t\tthe fourth part"} {
		if !strings.Contains(no, want) {
			t.Errorf("not refused: %q in\n%s", want, no)
		}
	}
	if x := export(); strings.Count(x, "\n") != 8 || !strings.Contains(x, "\nSmall petal\tBluebell\t\tbroader\n") || !strings.Contains(x, "Bells, blue\tBluebell\n") || !strings.Contains(x, "Blue flower garden\tBluebell\tIn Gardens\n") ||
		!strings.Contains(x, "Viola tricolor\tHeartsease\n") || !strings.Contains(x, "Johnny-Jump-Up\tHeartsease\n") {
		t.Error("export:\n" + x)
	}
	_, b := do("GET", "/w/Pansy", "", "")
	for _, want := range []string{`<a href="/w/Bluebell">blue bell</a>`, `<a href="/w/Bluebell#Other">bells</a>`, `<a href="/w/Bluebell#In_Gardens">`, `<a href="/w/Pansy">Viola`,
		`<a href="/w/Nothing" class="new">`} {
		if !strings.Contains(b, want) {
			t.Errorf("no %s in\n%s", want, b)
		}
	}
	if _, b = do("GET", "/w/Bluebell", "", ""); !strings.Contains(b, "Also found under: Bells, blue · Blue bell</div>") ||
		!strings.Contains(b, "Also covers: Blue flower garden (In Gardens) · Lost corner (No such part) · Petal · Small petal</div>") {
		t.Error("foot of the page: ", b)
	}
	if _, b = do("GET", "/w/Heartsease?redirect", "", ""); !strings.Contains(b, "Also found under: Johnny-Jump-Up · Viola tricolor") {
		t.Error("foot of a redirect page: ", b)
	}
	goes := func(from, to string) {
		t.Helper()
		if w, _ := do("GET", from, "", ""); w.Header.Get("Location") != to {
			t.Errorf("%s leads to %q (%d), not %q", from, w.Header.Get("Location"), w.StatusCode, to)
		}
	}
	goes("/w/blue_Bell", "/w/Bluebell?redirect")
	goes("/w/blue_Bell?raw", "/w/Bluebell?redirect&raw")
	goes("/w/Blue_flower_garden", "/w/Bluebell?redirect#In_Gardens")
	goes("/s/search?q=blue+bell", "/w/blue_bell")
	if _, b = do("GET", "/s/suggest?q=bl", "", ""); b != `["Bluebell","Blue bell","Blue flower garden"]`+"\n" {
		t.Error("suggest: ", b)
	}
	if _, b = do("POST", "/s/exists", "", "t=Blue+bell&t=Ghost", "Content-Type", "application/x-www-form-urlencoded"); b != `["Ghost"]`+"\n" {
		t.Error("exists: ", b)
	}

	// The article is merged into another one: what led to it leads on, and nothing leads twice.
	page("Hyacinthoides", "# Hyacinthoides\n\nThe genus.\n")
	p, _ := s.load("Bluebell")
	if _, _, err := s.save("Bluebell", "---\ntags: redirect\n---\nSee [[Hyacinthoides#Species]].\n", "ann", "", p.Rev); err != nil {
		t.Fatal(err)
	}
	goes("/w/Blue_bell", "/w/Hyacinthoides?redirect#Species")
	goes("/w/Blue_flower_garden", "/w/Hyacinthoides?redirect#In_Gardens")

	// One edit must not move the names of an article for good.
	turned, _ := s.load("Bluebell")
	if _, _, err := s.save("Bluebell", p.Text, "ann", "", turned.Rev); err != nil {
		t.Fatal(err)
	}
	goes("/w/Blue_bell", "/w/Bluebell?redirect")
	goes("/w/Petal", "/w/Bluebell?redirect")
	p, _ = s.load("Bluebell")
	s.save("Bluebell", turned.Text, "ann", "", p.Rev)
	goes("/w/Petal", "/w/Hyacinthoides?redirect#Species")

	// A page wins, and the row comes back when the page is gone.
	page("Blue bell", "# Blue bell\n\nA boat.\n")
	if _, b = do("GET", "/w/Pansy", "", ""); !strings.Contains(b, `<a href="/w/blue_bell">blue bell</a>`) {
		t.Error("the row hides a page")
	}
	p, _ = s.load("Blue bell")
	s.setDeleted(p, true)
	if _, b = do("GET", "/w/Pansy", "", ""); !strings.Contains(b, `<a href="/w/Hyacinthoides#Species">blue bell</a>`) {
		t.Error("the row did not come back")
	}
	// No page any more at the end: the redirect page is the last one there is, and without it the titles are missing ones again.
	p, _ = s.load("Hyacinthoides")
	s.setDeleted(p, true)
	if _, b = do("GET", "/w/Pansy", "", ""); !strings.Contains(b, `<a href="/w/Bluebell">blue bell</a>`) {
		t.Error("a link leads to a deleted page")
	}
	q, _ := s.load("Bluebell")
	s.setDeleted(q, true)
	if _, b = do("GET", "/w/Pansy", "", ""); !strings.Contains(b, `<a href="/w/blue_bell" class="new">`) {
		t.Error("a link leads to nothing and does not say so")
	}
	s.setDeleted(q, false)
	s.setDeleted(p, false)

	// Loading again replaces the list; another list keeps out of it.
	if no = load("Blue flower garden\tPansy\n"); no != "" || export() != "Blue flower garden\tPansy\n" {
		t.Error("loaded again: ", no, export())
	}
	file = filepath.Join(filepath.Dir(file), "b.tsv")
	if no = load("Blue flower garden\tHyacinthoides\nBlue bell\tHyacinthoides\n"); !strings.Contains(no, "already") || strings.Count(export(), "\n") != 2 {
		t.Error("second list: ", no, export())
	}
	old, _ := s.redirectFiles("a.tsv", 0)
	if n, err := s.dropRedirects(old); n != 1 || err != nil || export() != "Blue bell\tHyacinthoides\n" {
		t.Error("drop: ", n, err, export())
	}
	var ok string
	if s.r.QueryRow(`pragma integrity_check`).Scan(&ok); ok != "ok" {
		t.Error(ok)
	}
}
