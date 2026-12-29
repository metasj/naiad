//go:build !no_reports

package main

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReports(t *testing.T) {
	s, do := setup(t)
	bob := account(t, s, "bob", false)
	do("PUT", "/w/War", bob, "# War\n\nSee [p. 9](https://old.example/9) and the wrod.\n")
	report := func(v url.Values) int {
		w, _ := do("POST", "/s/report/War", "", v.Encode(), "Content-Type", "application/x-www-form-urlencoded")
		return w.StatusCode
	}
	if _, b := do("GET", "/w/War", "", ""); !strings.Contains(b, `href="/s/report/War?rev=1"`) {
		t.Error(b)
	}
	if _, b := do("GET", "/s/report/War?rev=1&words=the+wrod", "", ""); !strings.Contains(b, "<option>https://old.example/9") || !strings.Contains(b, "the wrod</textarea>") {
		t.Error(b)
	}
	link := url.Values{"rev": {"1"}, "kind": {"link-broken"}, "link": {"https://old.example/9"}, "note": {"<b>gone</b>"}}
	for i, v := range []url.Values{link, link, {"kind": {"misread"}, "words": {"the  wrod"}, "heading": {"War"}, "link": {"javascript:x"}}, {"kind": {"other"}, "note": {"I like it"}}} {
		if c := report(v); c != 200 {
			t.Error(i, c)
		}
	}
	if report(url.Values{"kind": {"misread"}}) != 400 || report(url.Values{"kind": {"praise"}, "note": {"x"}}) != 400 {
		t.Error("an empty report was taken")
	}
	_, b := do("GET", "/s/todo/reports", "", "")
	if !strings.Contains(b, "old.example (1)") || !strings.Contains(b, "&lt;b&gt;gone") || strings.Contains(b, "javascript:") || strings.Contains(b, "Correct it") {
		t.Error(b)
	}
	if _, b = do("GET", "/s/todo/reports?json", "", ""); strings.Count(b, "\n") != 3 || !strings.Contains(b, `"site":"old.example","kind":"link-broken"`) || !strings.Contains(b, `"words":"the wrod"`) {
		t.Error(b)
	}

	// a correction closes the report it was made for
	if _, b = do("GET", "/w/War?edit&report=2", bob, ""); !strings.Contains(b, `name="report" value="2"`) {
		t.Error(b)
	}
	do("POST", "/w/War", bob, url.Values{"text": {"# War\n\nSee [p. 9](https://old.example/9) and the word.\n"}, "base": {"1"}, "report": {"2"}}.Encode(), "Content-Type", "application/x-www-form-urlencoded")
	if l, _ := s.reports(`e.id=2`); l[0].State != "corrected" || l[0].Fixed != s.versionID(2) {
		t.Errorf("%+v", l)
	}
	do("PUT", "/w/Peace?report=1", bob, "Another page.\n")
	if w, _ := do("POST", "/s/todo/reports", "", "id=3", "Content-Type", "application/x-www-form-urlencoded"); w.StatusCode != 401 {
		t.Error("closed by a stranger")
	}
	do("POST", "/s/todo/reports", bob, "id=3", "Content-Type", "application/x-www-form-urlencoded")
	if _, b = do("GET", "/w/War", "", ""); !strings.Contains(b, "1 reported") {
		t.Error("the page does not count its open reports")
	}
	f := filepath.Join(t.TempDir(), "x")
	os.WriteFile(f, []byte(`{"id":1,"state":"corrected","fixed":"`+s.versionID(2)+`"}`), 0o600)
	if err := closeReports(s, []string{f}); err != nil {
		t.Error(err)
	}
	if l, _ := s.reports(`e.state='open'`); len(l) != 0 {
		t.Error(l)
	}
	many := 0
	for range 30 {
		if report(url.Values{"kind": {"other"}, "note": {strings.Repeat("x", many+1)}}) == 200 {
			many++
		}
	}
	if many > 20 {
		t.Error("no limit on reports", many)
	}
}
