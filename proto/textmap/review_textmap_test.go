package textmap

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// A change of one accented letter to another must not cut a letter in half.
func TestReviewWholeLetters(t *testing.T) {
	old, now := "The café stood.", "The cafè stood."
	r := BuildMap(old, now).MapSpan(strings.Index(old, "café"), strings.Index(old, "café")+len("café"))
	if !utf8.ValidString(now[r.From:r.To]) {
		t.Errorf("the span is not whole letters: %q", now[r.From:r.To])
	}
}

// When one of two like passages is taken out, a comment on it must not go, as "exact", to the other.
func TestReviewLikePassages(t *testing.T) {
	block := "Sown in spring.\n\nReaped in August.\n\nStored in barns.\n\n"
	old := "# Oats\n\n" + block + "# Barley\n\n" + block
	now := "# Oats\n\n" + "# Barley\n\n" + block
	at := strings.Index(old, "Reaped")
	r := BuildMap(old, now).MapSpan(at, at+6)
	if r.Status == SpanExact {
		t.Errorf("a comment on the removed line under Oats is now at %d, %v: %q", r.From, r.Status, now[max(0, r.From-40):r.To])
	}
}

// An edited paragraph that stands where it stood has not moved because a line was added above it.
func TestReviewNotMoved(t *testing.T) {
	old := "One.\n\nThe plough was drawn by eight oxen in the spring of that year.\n"
	now := "New line.\n\nOne.\n\nThe plough was drawn by twelve oxen in the spring of that year.\n"
	at := strings.Index(old, "plough")
	if r := BuildMap(old, now).MapSpan(at, at+6); r.Moved {
		t.Errorf("reported as moved: %+v", r)
	}
}

// Many equal lines must not take time by the square of their number.
func TestReviewEqualLines(t *testing.T) {
	for _, n := range []int{5000, 10000, 20000, 40000} {
		s := strings.Repeat("a\n", n)
		st := time.Now()
		BuildMap(s, "new\n"+s)
		d := time.Since(st)
		t.Logf("%d equal lines (%d KB): %v", n, len(s)/1024, d)
		if d > 2*time.Second {
			t.Errorf("%d KB takes %v", len(s)/1024, d)
			break
		}
	}
}
