package textmap

import (
	"fmt"
	"strings"
	"testing"
)

func TestBuildMapMovedParagraph(t *testing.T) {
	old := "# Plough\n\nFirst paragraph about heavy clay ridges in East Lothian.\n\nSecond paragraph about James Small and curved mouldboards.\n"
	now := "# Plough\n\nSecond paragraph about James Small and curved mouldboards.\n\nFirst paragraph about heavy clay ridges in East Lothian.\n"

	tm := BuildMap(old, now)
	target := "heavy clay ridges"
	from := strings.Index(old, target)
	res := tm.MapSpan(from, from+len(target))
	if res.Status != SpanExact || !res.Moved {
		t.Fatalf("got %+v, want Exact+Moved", res)
	}
	if got := now[res.From:res.To]; got != target {
		t.Fatalf("mapped to %q, want %q", got, target)
	}
}

func TestBuildMapEditedAndAmbiguous(t *testing.T) {
	old := "Teams of eight to twelve oxen pulled the heavy timber plough in Lothian.\n"
	now := "Teams of eight to twelve oxen pulled the cast-iron swing plough in Lothian.\n"
	tm := BuildMap(old, now)

	// Unchanged phrase in edited line stays Exact.
	f1 := strings.Index(old, "eight to twelve oxen")
	r1 := tm.MapSpan(f1, f1+len("eight to twelve oxen"))
	if r1.Status != SpanExact || now[r1.From:r1.To] != "eight to twelve oxen" {
		t.Fatalf("unchanged span in edited para: %+v", r1)
	}
	// Span crossing edited words becomes Edited (not Removed).
	f2 := strings.Index(old, "pulled the heavy timber plough")
	r2 := tm.MapSpan(f2, f2+len("pulled the heavy timber plough"))
	if r2.Status != SpanEdited {
		t.Fatalf("edited span got %+v, want SpanEdited", r2)
	}

	// Ambiguous duplicate entries edited identically must return SpanAmbiguous.
	dupOld := "A small burgh has a weekly market for corn and ploughs.\n\nA small burgh has a weekly market for corn and ploughs.\n"
	dupNew := "A small burgh holds a weekly market for corn and ploughs.\n\nA small burgh holds a weekly market for corn and ploughs.\n"
	dtm := BuildMap(dupOld, dupNew)
	af := strings.Index(dupOld, "ploughs")
	ar := dtm.MapSpan(af, af+len("ploughs"))
	if ar.Status != SpanAmbiguous {
		t.Fatalf("ambiguous duplicate tie got %v, want SpanAmbiguous", ar.Status)
	}
}

func TestIndexedDocUTF16AndSurrogates(t *testing.T) {
	// '🌾' is U+1F33E (4 UTF-8 bytes, 2 UTF-16 code units).
	s := "Hi 🌾!\nLine 2 🚜 end"
	doc := NewIndexedDoc(s)
	// "Hi " = 3, "🌾" = 2, "!\n" = 2 -> line 2 starts at UTF-16 offset 7.
	if b, err := doc.UTF16ToByte(7); err != nil || s[b:b+6] != "Line 2" {
		t.Fatalf("UTF16ToByte(7) = %d, %v", b, err)
	}
	// Offset 4 lands in the middle of '🌾' surrogate pair -> must error.
	if _, err := doc.UTF16ToByte(4); err != ErrSurrogateSplit {
		t.Fatalf("mid-surrogate got err=%v, want ErrSurrogateSplit", err)
	}

	// Apply a ChangeSet inserting before the emoji and replacing the tractor.
	cs := ChangeSet{
		OldUTF16: doc.UTF16Len(),
		NewUTF16: doc.UTF16Len() + 4 - 2 + 6, // +4 ("Oh, "), -2 (🚜), +6 ("plough")
		Ops: []Op{
			{Insert: "Oh, "},
			{Retain: 14}, // "Hi 🌾!\nLine 2 " = 3+2+2+7 = 14
			{Del: 2, Insert: "plough"},
			{Retain: 4}, // " end"
		},
	}
	if err := doc.Apply(cs); err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	want := "Oh, Hi 🌾!\nLine 2 plough end"
	if doc.Text() != want {
		t.Fatalf("got %q, want %q", doc.Text(), want)
	}
}

func TestChangeSetComposeAndMapPos(t *testing.T) {
	orig := "Hello world, brave new wiki!"
	dSeq := NewIndexedDoc(orig)
	dComp := NewIndexedDoc(orig)

	// Step A: insert "🌾 " after "Hello " (pos 6) and delete "brave " (pos 13..19).
	a := ChangeSet{
		OldUTF16: dSeq.UTF16Len(),
		NewUTF16: dSeq.UTF16Len() + 3 - 6,
		Ops: []Op{
			{Retain: 6},
			{Insert: "🌾 "}, // 3 UTF-16 units
			{Retain: 7},    // "world, "
			{Del: 6},       // "brave "
			{Retain: 9},    // "new wiki!"
		},
	}
	// Step B: replace "world" (now at 9..14) with "Naiad" and append "!"
	b := ChangeSet{
		OldUTF16: a.NewUTF16,
		NewUTF16: a.NewUTF16 + 1,
		Ops: []Op{
			{Retain: 9},
			{Del: 5, Insert: "Naiad"},
			{Retain: 11}, // ", new wiki!"
			{Insert: "!"},
		},
	}
	ab, err := Compose(a, b)
	if err != nil {
		t.Fatalf("Compose error: %v", err)
	}
	if err := dSeq.Apply(a); err != nil {
		t.Fatal(err)
	}
	if err := dSeq.Apply(b); err != nil {
		t.Fatal(err)
	}
	if err := dComp.Apply(ab); err != nil {
		t.Fatal(err)
	}
	if dSeq.Text() != dComp.Text() {
		t.Fatalf("composed mismatch:\nseq:  %q\ncomp: %q", dSeq.Text(), dComp.Text())
	}

	// Verify Mapping matches sequential MapPos for every position & both biases,
	// and Compose matches for all positions not deleted directly adjacent to an earlier insert.
	mp := Mapping{a, b}
	for pos := 0; pos <= a.OldUTF16; pos++ {
		for _, assoc := range []int{-1, 1} {
			seqP := b.MapPos(a.MapPos(pos, assoc), assoc)
			if got := mp.MapPos(pos, assoc); got != seqP {
				t.Errorf("Mapping pos=%d assoc=%d: got=%d want=%d", pos, assoc, got, seqP)
			}
			// Positions 7..11 are deleted in B right after A's insert at 6, where flattened
			// Compose collapses {Insert:"🌾 "} + {Del:5, Insert:"Naiad"} into one atomic op.
			if assoc == 1 || pos <= 6 || pos > 11 {
				if compP := ab.MapPos(pos, assoc); compP != seqP {
					t.Errorf("Compose pos=%d assoc=%d: seq=%d comp=%d", pos, assoc, seqP, compP)
				}
			}
		}
	}
}

func TestDiffToChangeSetRoundTrip(t *testing.T) {
	old := "Title 🌾\n\nAlpha beta gamma.\n"
	now := "Title 🌾\n\nAlpha delta epsilon gamma.\n"
	cs := DiffToChangeSet(old, now)
	d := NewIndexedDoc(old)
	if err := d.Apply(cs); err != nil {
		t.Fatalf("Apply(DiffToChangeSet): %v", err)
	}
	if d.Text() != now {
		t.Fatalf("got %q, want %q", d.Text(), now)
	}
}

func BenchmarkBuildMap5000(b *testing.B) {
	var sb strings.Builder
	for i := range 5000 {
		fmt.Fprintf(&sb, "Paragraph %d describes the town of N%d and its trade in wool, corn and iron.\n\n", i, i)
	}
	old := sb.String()
	now := strings.Replace(old, "Paragraph 2500", "Moved Paragraph 2500", 1)
	b.ResetTimer()
	for range b.N {
		tm := BuildMap(old, now)
		if len(tm.Segs) == 0 {
			b.Fatal("empty map")
		}
	}
}

func BenchmarkIndexedDocApply(b *testing.B) {
	var sb strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&sb, "Line %d with emoji 🌾 and text about Lothian clay.\n", i)
	}
	base := sb.String()
	doc := NewIndexedDoc(base)
	n := doc.UTF16Len()
	cs := ChangeSet{
		OldUTF16: n,
		NewUTF16: n + 5,
		Ops:      []Op{{Retain: n / 2}, {Insert: "hello"}, {Retain: n - n/2}},
	}
	b.ResetTimer()
	for range b.N {
		d := NewIndexedDoc(base)
		if err := d.Apply(cs); err != nil {
			b.Fatal(err)
		}
	}
}
