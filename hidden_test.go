package main

import (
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
		if w, _ := do("POST", "/s/accounts/deleted", ad, v.Encode(), "Content-Type", "application/x-www-form-urlencoded"); w.StatusCode != 303 {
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
