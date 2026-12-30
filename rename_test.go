//go:build !no_rename

package main

import (
	"net/url"
	"os"
	"strings"
	"testing"
)

func TestRename(t *testing.T) {
	s, do := setup(t)
	ann := account(t, s, "ann", false)
	do("PUT", "/w/Plough", ann, "---\ntags: tools\n---\n# Plough\n\nTurns earth.\n")
	do("PUT", "/w/Farm", ann, "Has a [[plough]].\n")
	do("PUT", "/w/Spade", ann, "Digs.\n")
	first, _ := s.load("Plough")
	rename := func(who, from, to string) (int, string) {
		w, b := do("POST", "/s/rename", who, url.Values{"title": {from}, "to": {to}}.Encode(), "Content-Type", "application/x-www-form-urlencoded")
		return w.StatusCode, b
	}
	for _, x := range []struct {
		who, from, to string
		code          int
	}{{"", "Plough", "Plow", 401}, {ann, "Nothing", "Plow", 404}, {ann, "Plough", "spade", 409}, {ann, "Plough", "a|b", 409}, {ann, "Plough", "x.jpg", 409}, {ann, "Plough", "Plow", 303}} {
		if c, b := rename(x.who, x.from, x.to); c != x.code {
			t.Errorf("%s to %s: %d %s", x.from, x.to, c, b)
		}
	}
	p, _ := s.load("Plow")
	if p.ID != first.ID || p.Text != "---\ntags: tools\n---\n# Plow\n\nTurns earth.\n" {
		t.Errorf("%d %q", p.ID, p.Text)
	}
	var n int
	s.r.QueryRow(`select count(*) from revisions where page=?`, p.ID).Scan(&n)
	if n != 2 {
		t.Error("versions: ", n)
	}
	if w, _ := do("GET", "/w/Plough", "", ""); w.Header.Get("Location") != "/w/Plow?redirect" {
		t.Error("the old title leads to ", w.Header.Get("Location"))
	}
	if _, b := do("GET", "/s/search?all&q=plow", "", ""); !strings.Contains(b, "Plow") {
		t.Error("not found under its new title")
	}
	// Back again, and only another capital.
	if c, b := rename(ann, "Plow", "Plough"); c != 303 {
		t.Fatal(c, b)
	}
	if q, _ := s.load("Plough"); q.ID != p.ID {
		t.Error("another page")
	}
	if q, _ := s.load("Plow"); q.ID == p.ID || !strings.Contains(q.Text, "[[Plough]]") {
		t.Error("the other title does not lead back")
	}
	if c, b := rename(ann, "Plough", "PLOUGH"); c != 303 {
		t.Fatal(c, b)
	}
	if q, _ := s.load("plough"); q.Title != "PLOUGH" || !strings.Contains(q.Text, "# PLOUGH\n") {
		t.Errorf("%q %q", q.Title, q.Text)
	}
}

func TestRenameList(t *testing.T) {
	s, _ := setup(t)
	for _, x := range []string{"concepts/bias", "concepts/word-embeddings"} {
		if _, _, err := s.save(x, "# "+x+"\n", "ann", "", 0); err != nil {
			t.Fatal(err)
		}
	}
	was, _ := s.find("concepts/bias")
	f := t.TempDir() + "/list"
	if err := os.WriteFile(f, []byte("concepts/bias\tOmn/Bias and Fairness\nconcepts/word-embeddings\tOmn/Word Embeddings\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := renameList(s, []string{f}); err != nil {
			t.Fatal(err)
		}
	}
	if p, err := s.find("Omn/Bias and Fairness"); err != nil || p.ID != was.ID {
		t.Error("the page is not the same one", err)
	}
	if p, err := pageAt(s.Store, "concepts/bias"); err != nil || !isRedirect(p.Text) {
		t.Error("the old title leads nowhere", err)
	}
}
