package main

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
)

// A hidden version must not say anything about its text: whoever guessed right would see their edit merged.
func TestHiddenBase(t *testing.T) {
	s, do := setup(t)
	ed, ad := account(t, s, "ed", false), account(t, s, "ad", true)
	put := func(text, base string) (int, string, string) {
		t.Helper()
		w, b := do("PUT", "/w/Plough", ed, text, "If-Match", base)
		return w.StatusCode, w.Header.Get("ETag"), b
	}
	_, first, _ := put("# Plough\none\n\ntwo\n\nthree\n", "")
	_, hidden, _ := put("# Plough\none\n\nsecret\n\nthree\n", first)
	_, now, _ := put("# Plough\none\n\ntwo\n\nthree\n", hidden)
	admin := func(what string) {
		t.Helper()
		v := url.Values{"title": {"Plough"}, "do": {what}, "rev": {strings.Trim(hidden, `"`)}}
		if w, _ := do("POST", "/s/deleted", ad, v.Encode(), "Content-Type", "application/x-www-form-urlencoded"); w.StatusCode != 303 {
			t.Fatal(what, w.StatusCode)
		}
	}
	admin("hide")
	for _, text := range []string{"# Plough\none\n\nsecret\n\nTHREE\n", "# Plough\none\n\nguess\n\nTHREE\n"} {
		if code, _, b := put(text, hidden); code != 409 || !strings.Contains(b, "Your text is still here") {
			t.Errorf("edit made on a hidden version: %d %s", code, b)
		}
	}
	if w, b := do("GET", "/w/Plough?raw", "", ""); w.Header.Get("ETag") != now || strings.Contains(b, "secret") {
		t.Errorf("the page changed: %s", b)
	}
	// Versions that everybody can read are merged as before, and so is this one once it is shown again.
	if code, _, _ := put("# Plough\nONE\n\ntwo\n\nthree\n", first); code != 204 {
		t.Error("edit made on the first version:", code)
	}
	admin("show")
	if code, _, _ := put("# Plough\none\n\nsecret\n\nTHREE\n", hidden); code != 204 {
		t.Error("edit made on a version shown again:", code)
	}
	if _, b := do("GET", "/w/Plough?raw", "", ""); b != "# Plough\nONE\n\ntwo\n\nTHREE\n" {
		t.Errorf("not merged: %q", b)
	}
}

// A version that an admin has hidden stays closed to editors and visitors, and so do its author and comment.
func TestHiddenVersionsStayHidden(t *testing.T) {
	s, do := setup(t)
	ed, ad := account(t, s, "ed", false), account(t, s, "ad", true)
	if _, _, err := s.save("Plough", "secret\n", "mallory", "an insult", 0); err != nil {
		t.Fatal(err)
	}
	p, _ := s.load("Plough")
	do("PUT", "/w/Plough", ed, "clean\n", "If-Match", fmt.Sprintf(`"%d"`, p.Rev))
	admin := func(form string) {
		do("POST", "/s/deleted", ad, form, "Content-Type", "application/x-www-form-urlencoded")
	}
	admin(fmt.Sprintf("title=Plough&do=hide&rev=%d", p.Rev))
	for _, key := range []string{"", ed} {
		for _, q := range []string{"", "&raw", "&edit"} {
			if _, b := do("GET", fmt.Sprintf("/w/Plough?rev=%d%s", p.Rev, q), key, ""); strings.Contains(b, "secret") {
				t.Errorf("hidden text shown with %q", q)
			}
		}
		if w, _ := do("GET", fmt.Sprintf("/w/Plough?rev=%d&raw", p.Rev), key, ""); w.StatusCode != 403 {
			t.Errorf("hidden version: %d, want 403", w.StatusCode)
		}
		for _, path := range []string{"/w/Plough?history", "/s/recent"} {
			if _, b := do("GET", path, key, ""); strings.Contains(b, "mallory") || strings.Contains(b, "an insult") {
				t.Errorf("%s names the author or comment of a hidden version", path)
			}
		}
	}
	if _, b := do("GET", fmt.Sprintf("/w/Plough?rev=%d&raw", p.Rev), ad, ""); b != "secret\n" {
		t.Errorf("an admin reads %q", b)
	}

	// The version everyone reads can't be hidden.
	now, _ := s.load("Plough")
	admin(fmt.Sprintf("title=Plough&do=hide&rev=%d", now.Rev))
	if w, _ := do("GET", "/w/Plough", "", ""); w.StatusCode != 200 {
		t.Errorf("the current version was hidden: %d", w.StatusCode)
	}

	// A deleted page is not found by a search.
	admin("title=Plough&do=delete")
	if hits, _, _ := s.search("clean", 10, ""); len(hits) != 0 {
		t.Error("a deleted page was found")
	}
}
