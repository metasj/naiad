//go:build !no_redirects && !no_rename

package main

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

// Renaming a page, also over and back again by someone who means harm, loses none of its names.
func TestRedirectsAfterRename(t *testing.T) {
	s, do := setup(t)
	ana := account(t, s, "ana", false)
	do("PUT", "/w/France", ana, "# France\n")
	do("PUT", "/w/Other", ana, "# Other\n")
	f := filepath.Join(t.TempDir(), "l.tsv")
	os.WriteFile(f, []byte("Gaul\tFrance\nNew name\tOther\n"), 0o600)
	if err := s.loadRedirects(f, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, x := range [][3]string{{"France", "New France", "/w/New_France?redirect"}, {"New France", "France", "/w/France?redirect"}} {
		if _, err := s.rename(x[0], x[1], "ana"); err != nil {
			t.Fatal(err)
		}
		if w, _ := do("GET", "/w/Gaul", "", ""); w.Header.Get("Location") != x[2] {
			t.Error(x, w.Header.Get("Location"))
		}
	}
}
