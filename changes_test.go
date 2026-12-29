//go:build !no_changes

package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestChanges(t *testing.T) {
	s, do := setup(t)
	account(t, s, "ann", false)
	for i := 0; i < 250; i++ {
		author := "ann"
		if i%50 == 49 {
			author = "import"
		}
		if _, _, err := s.save(fmt.Sprintf("Page %03d", i), fmt.Sprintf("Text %d.\n", i), author, "", 0); err != nil {
			t.Fatal(err)
		}
	}
	at, seen := "/s/recent/all", 0
	for pages := 0; at != "" && pages < 9; pages++ {
		_, b := do("GET", at, "", "")
		seen += strings.Count(b, "<td>ann</td>")
		_, next, _ := strings.Cut(b, `<a href="/s/recent/all?before=`)
		if at = ""; next != "" {
			id, _, _ := strings.Cut(next, `"`)
			at = "/s/recent/all?before=" + id
		}
	}
	if seen != 245 {
		t.Error("edits: ", seen)
	}
	var l []LoggedEdit
	_, b := do("GET", "/s/recent/all?json&after=200", "", "")
	if err := json.Unmarshal([]byte(b), &l); err != nil || len(l) < 40 || l[0].ID <= 200 || l[1].ID <= l[0].ID {
		t.Error(err, b)
	}
}
