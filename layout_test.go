package main

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The second process is this program itself, which in a test is the test.
func TestMain(m *testing.M) {
	if os.Getenv("NAIAD_LAYOUT") != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

func TestHeavyPages(t *testing.T) {
	s, _ := setup(t)
	ok := func(name, text, want string) {
		t.Helper()
		at := time.Now()
		h, err := s.on("X").render(text)
		if err != nil || !strings.Contains(string(h), want) {
			t.Errorf("%s: %v %.80q", name, err, h)
		}
		if d := time.Since(at); d > 25*time.Second {
			t.Errorf("%s took %v", name, d)
		}
	}
	s.save("Horse", "An animal.", "ann", "", 0)
	long := strings.Repeat("The [[Horse]] and the [[Unicorn]].\n\n", 10000)
	if !heavy(long) || heavy("A [[Horse]].\n\n| a | b |\n|---|---|\n| 1 | 2 |\n") {
		t.Error("heavy is wrong")
	}
	ok("a long page", long, `<p>The <a href="/w/Horse">Horse</a> and the <a href="/w/Unicorn" class="new">Unicorn</a>.</p>`)
	ok("a wide table", strings.Repeat("|a", 11000)+"|\n"+strings.Repeat("|-", 11000)+"|\n"+strings.Repeat("|\n", 40000), "too heavy")
	ok("the same again", strings.Repeat("|a", 11000)+"|\n"+strings.Repeat("|-", 11000)+"|\n"+strings.Repeat("|\n", 40000), "too heavy")
	ok("a small page after it", "A [[Horse]].", "Horse")

	at := time.Now()
	if _, _, err := s.save("Brackets", strings.Repeat("[[a", 100000), "ann", "", 0); err != nil || time.Since(at) > 5*time.Second {
		t.Error("open brackets:", err, time.Since(at))
	}
	var many strings.Builder
	for i := range mostLinks + 1 {
		many.WriteString("[[p" + strconv.Itoa(i) + "]] ")
	}
	if _, _, err := s.save("Links", many.String(), "ann", "", 0); err == nil {
		t.Error("a page with too many links was saved")
	}
	if err := tooLarge(strings.Repeat("a", mostText+1)); err == nil {
		t.Error("more than 2 MB can be saved")
	}
}

func TestHeavyTriggers(t *testing.T) {
	// Reference-link amplification: long target repeated by many marks.
	ref := "[a]: " + strings.Repeat("x", 4000) + "\n" + strings.Repeat("[a]", 2500)
	if !heavy(ref) {
		t.Error("reference-link amplification should be heavy")
	}
	// Many marks under plainText size.
	if !heavy(strings.Repeat("*", plainMarks+1)) {
		t.Error("marks over plainMarks should be heavy")
	}
	// Wide table cells under plainText size.
	tbl := strings.Repeat("|a", 200) + "|\n" + strings.Repeat("|-", 200) + "|\n" + strings.Repeat("|\n", 600)
	if !heavy(tbl) {
		t.Error("cells over plainCells should be heavy")
	}
	if heavy("Short normal text with [a](https://example.org) and *emphasis*.\n") {
		t.Error("plain short page should not be heavy")
	}
}
