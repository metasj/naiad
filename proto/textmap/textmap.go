// Package textmap implements Naiad Spring Shared Seam 1:
//   - Layer 1: save-time move-aware diff and span mapping (UTF-8 byte offsets)
//   - Layer 2: live-edit CodeMirror 6 compatible UTF-16 ChangeSet & IndexedDoc
//
// Zero external dependencies; decoupled from page prefixes and wiki syntax.
package textmap

import (
	"errors"
	"sort"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// SpanStatus describes what happened to a tracked span between two revisions.
type SpanStatus int

const (
	SpanExact SpanStatus = iota
	SpanEdited
	SpanRemoved
	SpanAmbiguous
)

func (s SpanStatus) String() string {
	switch s {
	case SpanExact:
		return "exact"
	case SpanEdited:
		return "edited"
	case SpanRemoved:
		return "removed"
	case SpanAmbiguous:
		return "ambiguous"
	default:
		return "unknown"
	}
}

// Seg maps an unchanged byte slice [OldFrom, OldTo) to [NewFrom, NewTo).
type Seg struct {
	OldFrom, OldTo int
	NewFrom, NewTo int
	Moved          bool
}

// TextMap stores non-overlapping unchanged segments sorted by OldFrom.
type TextMap struct {
	OldLen, NewLen int
	Segs           []Seg
	ambiguousOld   [][2]int // old byte spans that matched ambiguously (tie)
}

// SpanResult is the outcome of mapping an old span [from, to) through a TextMap.
type SpanResult struct {
	From, To int
	Status   SpanStatus
	Moved    bool
}

type lineSpan struct {
	from, to int
	text     string
}

func nonBlankLines(s string) []lineSpan {
	var out []lineSpan
	for i := 0; i < len(s); {
		j := strings.IndexByte(s[i:], '\n')
		end := len(s)
		next := len(s)
		if j >= 0 {
			end = i + j
			next = end + 1
		}
		if strings.TrimSpace(s[i:end]) != "" {
			out = append(out, lineSpan{from: i, to: end, text: s[i:end]})
		}
		i = next
	}
	return out
}

func tokenSet(s string) map[string]struct{} {
	fields := strings.Fields(strings.ToLower(s))
	m := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		m[f] = struct{}{}
	}
	return m
}

func jaccard(a, b map[string]struct{}) float64 {
	if len(a) == 0 && len(b) == 0 {
		return 1
	}
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if _, ok := b[k]; ok {
			inter++
		}
	}
	return float64(inter) / float64(len(a)+len(b)-inter)
}

func contextScore(oldLines, newLines []lineSpan, oi, ni int) float64 {
	score := 0.0
	if oi > 0 && ni > 0 && oldLines[oi-1].text == newLines[ni-1].text {
		score += 1.0
	}
	if oi+1 < len(oldLines) && ni+1 < len(newLines) && oldLines[oi+1].text == newLines[ni+1].text {
		score += 1.0
	}
	return score
}

// BuildMap computes a move-aware TextMap between old and now.
func BuildMap(old, now string) TextMap {
	tm := TextMap{OldLen: len(old), NewLen: len(now)}
	if old == now {
		if len(old) > 0 {
			tm.Segs = []Seg{{OldFrom: 0, OldTo: len(old), NewFrom: 0, NewTo: len(now)}}
		}
		return tm
	}
	ol := nonBlankLines(old)
	nl := nonBlankLines(now)
	if len(ol) == 0 || len(nl) == 0 {
		return tm
	}

	oldMatch := make([]int, len(ol))
	newMatch := make([]int, len(nl))
	for i := range oldMatch {
		oldMatch[i] = -1
	}
	for i := range newMatch {
		newMatch[i] = -1
	}
	movedLine := make([]bool, len(ol))

	// Pass 1: Patience-style unique identical lines via LIS.
	oldIdx := make(map[string][]int, len(ol))
	newIdx := make(map[string][]int, len(nl))
	for i, l := range ol {
		oldIdx[l.text] = append(oldIdx[l.text], i)
	}
	for i, l := range nl {
		newIdx[l.text] = append(newIdx[l.text], i)
	}
	type pair struct{ o, n int }
	var uniq []pair
	for i, l := range ol {
		if len(oldIdx[l.text]) == 1 && len(newIdx[l.text]) == 1 {
			uniq = append(uniq, pair{o: i, n: newIdx[l.text][0]})
		}
	}
	// LIS on uniq[].n
	if len(uniq) > 0 {
		tails := make([]int, 0, len(uniq))
		prev := make([]int, len(uniq))
		for i, u := range uniq {
			k := sort.Search(len(tails), func(t int) bool { return uniq[tails[t]].n >= u.n })
			if k > 0 {
				prev[i] = tails[k-1]
			} else {
				prev[i] = -1
			}
			if k == len(tails) {
				tails = append(tails, i)
			} else {
				tails[k] = i
			}
		}
		inLIS := make([]bool, len(uniq))
		for cur := tails[len(tails)-1]; cur >= 0; cur = prev[cur] {
			inLIS[cur] = true
			u := uniq[cur]
			oldMatch[u.o] = u.n
			newMatch[u.n] = u.o
		}
		// Out-of-order unique lines are unambiguous moves.
		for i, u := range uniq {
			if !inLIS[i] {
				oldMatch[u.o] = u.n
				newMatch[u.n] = u.o
				movedLine[u.o] = true
			}
		}
	}

	// Pass 2: Remaining identical lines (handles duplicates & duplicate moves) with context tie detection.
	for text, ois := range oldIdx {
		nis := newIdx[text]
		if len(nis) == 0 {
			continue
		}
		var uo, un []int
		for _, oi := range ois {
			if oldMatch[oi] < 0 {
				uo = append(uo, oi)
			}
		}
		for _, ni := range nis {
			if newMatch[ni] < 0 {
				un = append(un, ni)
			}
		}
		if len(uo) == 0 || len(un) == 0 {
			continue
		}
		// If identical count & strictly monotonic, check context; if ambiguous duplicates exist with equal context, flag.
		usedN := make([]bool, len(un))
		for _, oi := range uo {
			bestIdx := -1
			bestScore := -1.0
			tied := false
			for j, ni := range un {
				if usedN[j] {
					continue
				}
				sc := contextScore(ol, nl, oi, ni)
				if sc > bestScore {
					bestScore = sc
					bestIdx = j
					tied = false
				} else if sc == bestScore {
					tied = true
				}
			}
			if bestIdx < 0 {
				continue
			}
			// If tied with zero distinguishing neighbor context and count > 1, mark ambiguous if order shifted or count mismatched.
			if tied && bestScore == 0 && (len(uo) != len(un) || oi != un[bestIdx]) {
				tm.ambiguousOld = append(tm.ambiguousOld, [2]int{ol[oi].from, ol[oi].to})
				continue
			}
			ni := un[bestIdx]
			usedN[bestIdx] = true
			oldMatch[oi] = ni
			newMatch[ni] = oi
			if oi != ni {
				movedLine[oi] = true
			}
		}
	}

	// Pass 3: Fuzzy matching for edited paragraphs (best-score-first, tie detection).
	var remO, remN []int
	for i := range ol {
		if oldMatch[i] < 0 {
			remO = append(remO, i)
		}
	}
	for i := range nl {
		if newMatch[i] < 0 {
			remN = append(remN, i)
		}
	}
	if len(remO) > 0 && len(remN) > 0 && len(remO)*len(remN) <= 400000 {
		tokO := make([]map[string]struct{}, len(remO))
		tokN := make([]map[string]struct{}, len(remN))
		for i, oi := range remO {
			tokO[i] = tokenSet(ol[oi].text)
		}
		for j, ni := range remN {
			tokN[j] = tokenSet(nl[ni].text)
		}
		type cand struct {
			i, j  int
			score float64
		}
		var cands []cand
		for i := range remO {
			for j := range remN {
				sc := jaccard(tokO[i], tokN[j])
				if sc >= 0.45 {
					cands = append(cands, cand{i: i, j: j, score: sc})
				}
			}
		}
		sort.Slice(cands, func(a, b int) bool { return cands[a].score > cands[b].score })
		// Detect near-equal ties per old line before committing.
		bestPerO := make(map[int]float64)
		tiedO := make(map[int]bool)
		for _, c := range cands {
			if prev, ok := bestPerO[c.i]; !ok {
				bestPerO[c.i] = c.score
			} else if prev-c.score < 0.02 {
				tiedO[c.i] = true
			}
		}
		for _, c := range cands {
			oi, ni := remO[c.i], remN[c.j]
			if oldMatch[oi] >= 0 || newMatch[ni] >= 0 {
				continue
			}
			if tiedO[c.i] {
				tm.ambiguousOld = append(tm.ambiguousOld, [2]int{ol[oi].from, ol[oi].to})
				continue
			}
			oldMatch[oi] = ni
			newMatch[ni] = oi
			if oi != ni {
				movedLine[oi] = true
			}
		}
	}

	// Emit segments for matched lines (exact full line or intra-line prefix/suffix/word matches).
	var segs []Seg
	for oi, ni := range oldMatch {
		if ni < 0 {
			continue
		}
		oSpan, nSpan := ol[oi], nl[ni]
		if oSpan.text == nSpan.text {
			segs = append(segs, Seg{
				OldFrom: oSpan.from, OldTo: oSpan.to,
				NewFrom: nSpan.from, NewTo: nSpan.to,
				Moved: movedLine[oi],
			})
			continue
		}
		segs = append(segs, diffLineSegs(oSpan.text, nSpan.text, oSpan.from, nSpan.from, movedLine[oi])...)
	}

	sort.Slice(segs, func(i, j int) bool { return segs[i].OldFrom < segs[j].OldFrom })
	// Coalesce adjacent contiguous segments.
	for _, s := range segs {
		if n := len(tm.Segs); n > 0 {
			last := &tm.Segs[n-1]
			if last.OldTo == s.OldFrom && last.NewTo == s.NewFrom && last.Moved == s.Moved {
				last.OldTo = s.OldTo
				last.NewTo = s.NewTo
				continue
			}
		}
		tm.Segs = append(tm.Segs, s)
	}
	return tm
}

func diffLineSegs(a, b string, aOff, bOff int, moved bool) []Seg {
	// Common byte prefix (respecting UTF-8 rune boundaries).
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	for pre > 0 && !utf8.RuneStart(a[pre-1]) && pre < len(a) && !utf8.RuneStart(a[pre]) {
		pre--
	}
	// Common byte suffix.
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	for suf > 0 && !utf8.RuneStart(a[len(a)-suf]) {
		suf--
	}
	var segs []Seg
	if pre > 0 {
		segs = append(segs, Seg{OldFrom: aOff, OldTo: aOff + pre, NewFrom: bOff, NewTo: bOff + pre, Moved: moved})
	}
	if suf > 0 {
		segs = append(segs, Seg{
			OldFrom: aOff + len(a) - suf, OldTo: aOff + len(a),
			NewFrom: bOff + len(b) - suf, NewTo: bOff + len(b),
			Moved: moved,
		})
	}
	return segs
}

// MapSpan maps an old byte range [from, to) through the TextMap.
func (m TextMap) MapSpan(from, to int) SpanResult {
	if from < 0 || to < from || to > m.OldLen {
		return SpanResult{Status: SpanRemoved}
	}
	for _, amb := range m.ambiguousOld {
		if from < amb[1] && to > amb[0] {
			return SpanResult{Status: SpanAmbiguous}
		}
	}
	// Binary search for first segment with OldTo > from.
	idx := sort.Search(len(m.Segs), func(i int) bool { return m.Segs[i].OldTo > from })
	if idx < len(m.Segs) {
		s := m.Segs[idx]
		if s.OldFrom <= from && to <= s.OldTo {
			delta := s.NewFrom - s.OldFrom
			return SpanResult{From: from + delta, To: to + delta, Status: SpanExact, Moved: s.Moved}
		}
	}
	// Check partial overlap across one or more segments in [from, to).
	minNew, maxNew := -1, -1
	moved := false
	for i := idx; i < len(m.Segs) && m.Segs[i].OldFrom < to; i++ {
		s := m.Segs[i]
		ovFrom := max(from, s.OldFrom)
		ovTo := min(to, s.OldTo)
		if ovFrom < ovTo {
			nf := s.NewFrom + (ovFrom - s.OldFrom)
			nt := s.NewFrom + (ovTo - s.OldFrom)
			if minNew < 0 || nf < minNew {
				minNew = nf
			}
			if nt > maxNew {
				maxNew = nt
			}
			if s.Moved {
				moved = true
			}
		}
	}
	if minNew >= 0 {
		return SpanResult{From: minNew, To: maxNew, Status: SpanEdited, Moved: moved}
	}
	return SpanResult{Status: SpanRemoved}
}

// ---------- Layer 2: Live UTF-16 ChangeSet & IndexedDoc ----------

var (
	ErrInvalidChangeSet = errors.New("textmap: invalid changeset")
	ErrSurrogateSplit   = errors.New("textmap: UTF-16 position splits a surrogate pair")
	ErrOutOfRange       = errors.New("textmap: position out of range")
)

// Op is either Retain > 0 (unchanged UTF-16 units) or replace Del UTF-16 units with Insert.
type Op struct {
	Retain int    `json:"r,omitempty"`
	Del    int    `json:"d,omitempty"`
	Insert string `json:"i,omitempty"`
}

// ChangeSet represents an atomic CodeMirror 6 compatible edit in UTF-16 units.
type ChangeSet struct {
	OldUTF16 int  `json:"old"`
	NewUTF16 int  `json:"new"`
	Ops      []Op `json:"ops"`
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// Validate checks internal consistency of a ChangeSet.
func (c ChangeSet) Validate() error {
	if c.OldUTF16 < 0 || c.NewUTF16 < 0 {
		return ErrInvalidChangeSet
	}
	oldSum, newSum := 0, 0
	for _, op := range c.Ops {
		if op.Retain < 0 || op.Del < 0 {
			return ErrInvalidChangeSet
		}
		if op.Retain > 0 && (op.Del > 0 || op.Insert != "") {
			return ErrInvalidChangeSet
		}
		if op.Retain > 0 {
			oldSum += op.Retain
			newSum += op.Retain
		} else {
			oldSum += op.Del
			newSum += utf16Len(op.Insert)
		}
	}
	if oldSum != c.OldUTF16 || newSum != c.NewUTF16 {
		return ErrInvalidChangeSet
	}
	return nil
}

// MapPos maps a UTF-16 position across c. assoc < 0 biases left of insertions, assoc >= 0 biases right.
func (c ChangeSet) MapPos(pos int, assoc int) int {
	if pos < 0 {
		return 0
	}
	oldOff, newOff := 0, 0
	for _, op := range c.Ops {
		if op.Retain > 0 {
			if pos < oldOff+op.Retain {
				return newOff + (pos - oldOff)
			}
			if pos == oldOff+op.Retain && assoc < 0 {
				return newOff + op.Retain
			}
			oldOff += op.Retain
			newOff += op.Retain
			continue
		}
		insLen := utf16Len(op.Insert)
		if op.Del == 0 && pos == oldOff {
			if assoc < 0 {
				return newOff
			}
			return newOff + insLen
		}
		if pos >= oldOff && pos <= oldOff+op.Del {
			if pos == oldOff && assoc < 0 {
				return newOff
			}
			if pos == oldOff+op.Del && assoc >= 0 {
				return newOff + insLen
			}
			if assoc < 0 {
				return newOff
			}
			return newOff + insLen
		}
		oldOff += op.Del
		newOff += insLen
	}
	return newOff
}

// MapSpan maps a UTF-16 span [from, to) across c and reports whether the edit touched its interior.
func (c ChangeSet) MapSpan(from, to int) (newFrom, newTo int, touched bool) {
	newFrom = c.MapPos(from, +1)
	newTo = c.MapPos(to, -1)
	if newTo < newFrom {
		newTo = newFrom
	}
	oldOff := 0
	for _, op := range c.Ops {
		if op.Retain > 0 {
			oldOff += op.Retain
			continue
		}
		delEnd := oldOff + op.Del
		if (op.Del > 0 && oldOff < to && delEnd > from) || (op.Del == 0 && oldOff > from && oldOff < to) {
			touched = true
		}
		oldOff = delEnd
	}
	return newFrom, newTo, touched
}

func appendOp(ops []Op, op Op) []Op {
	if op.Retain == 0 && op.Del == 0 && op.Insert == "" {
		return ops
	}
	if len(ops) > 0 {
		last := &ops[len(ops)-1]
		if op.Retain > 0 && last.Retain > 0 {
			last.Retain += op.Retain
			return ops
		}
		if op.Retain == 0 && last.Retain == 0 {
			last.Del += op.Del
			last.Insert += op.Insert
			return ops
		}
	}
	return append(ops, op)
}

func sliceUTF16(s string, uStart, uCount int) string {
	if uCount <= 0 {
		return ""
	}
	u := 0
	byteStart := -1
	for i, r := range s {
		if u == uStart {
			byteStart = i
		}
		step := 1
		if r > 0xFFFF {
			step = 2
		}
		u += step
		if byteStart >= 0 && u == uStart+uCount {
			return s[byteStart : i+utf8.RuneLen(r)]
		}
	}
	if byteStart >= 0 {
		return s[byteStart:]
	}
	return ""
}

// Compose combines ChangeSet a followed by ChangeSet b into a single ChangeSet.
func Compose(a, b ChangeSet) (ChangeSet, error) {
	if err := a.Validate(); err != nil {
		return ChangeSet{}, err
	}
	if err := b.Validate(); err != nil {
		return ChangeSet{}, err
	}
	if a.NewUTF16 != b.OldUTF16 {
		return ChangeSet{}, ErrInvalidChangeSet
	}

	type curA struct {
		retain int
		del    int
		ins    string
		insU   int
	}
	type curB struct {
		retain int
		del    int
		ins    string
	}
	ia, ib := 0, 0
	var ca curA
	var cb curB
	loadA := func() bool {
		for ca.retain == 0 && ca.del == 0 && ca.insU == 0 {
			if ia >= len(a.Ops) {
				return false
			}
			op := a.Ops[ia]
			ia++
			ca = curA{retain: op.Retain, del: op.Del, ins: op.Insert, insU: utf16Len(op.Insert)}
		}
		return true
	}
	loadB := func() bool {
		for cb.retain == 0 && cb.del == 0 && cb.ins == "" {
			if ib >= len(b.Ops) {
				return false
			}
			op := b.Ops[ib]
			ib++
			cb = curB{retain: op.Retain, del: op.Del, ins: op.Insert}
		}
		return true
	}

	var out []Op
	for {
		hasA := loadA()
		hasB := loadB()
		if !hasA && !hasB {
			break
		}
		// Flush pure deletions from A first (consume nothing from intermediate doc).
		if hasA && ca.del > 0 {
			out = appendOp(out, Op{Del: ca.del})
			ca.del = 0
			continue
		}
		// Flush pure insertions from B when B has no pending retain/del.
		if hasB && cb.retain == 0 && cb.del == 0 && cb.ins != "" {
			out = appendOp(out, Op{Insert: cb.ins})
			cb.ins = ""
			continue
		}
		if !hasA || !hasB {
			return ChangeSet{}, ErrInvalidChangeSet
		}
		switch {
		case ca.retain > 0 && cb.retain > 0:
			n := min(ca.retain, cb.retain)
			out = appendOp(out, Op{Retain: n})
			ca.retain -= n
			cb.retain -= n
		case ca.retain > 0 && cb.del > 0:
			n := min(ca.retain, cb.del)
			out = appendOp(out, Op{Del: n})
			ca.retain -= n
			cb.del -= n
		case ca.insU > 0 && cb.retain > 0:
			n := min(ca.insU, cb.retain)
			seg := sliceUTF16(ca.ins, 0, n)
			out = appendOp(out, Op{Insert: seg})
			ca.ins = ca.ins[len(seg):]
			ca.insU -= n
			cb.retain -= n
		case ca.insU > 0 && cb.del > 0:
			n := min(ca.insU, cb.del)
			seg := sliceUTF16(ca.ins, 0, n)
			ca.ins = ca.ins[len(seg):]
			ca.insU -= n
			cb.del -= n
		default:
			return ChangeSet{}, ErrInvalidChangeSet
		}
	}
	return ChangeSet{OldUTF16: a.OldUTF16, NewUTF16: b.NewUTF16, Ops: out}, nil
}

// Mapping applies a sequence of ChangeSets in order when exact intermediate
// insert/delete boundaries must be preserved (mirrors ProseMirror's Mapping).
type Mapping []ChangeSet

// MapPos maps pos step-by-step through every ChangeSet in m.
func (m Mapping) MapPos(pos, assoc int) int {
	for _, cs := range m {
		pos = cs.MapPos(pos, assoc)
	}
	return pos
}

// MapSpan maps [from, to) step-by-step through m.
func (m Mapping) MapSpan(from, to int) (newFrom, newTo int, touched bool) {
	newFrom, newTo = from, to
	for _, cs := range m {
		var t bool
		newFrom, newTo, t = cs.MapSpan(newFrom, newTo)
		if t {
			touched = true
		}
	}
	return newFrom, newTo, touched
}

// IndexedDoc maintains a UTF-8 document with a per-line UTF-16 offset index
// for O(log L) UTF-16 <-> UTF-8 byte translation and surrogate-safe ChangeSet application.
type IndexedDoc struct {
	text      string
	lineByte  []int // start byte offset of each line (len = lines + 1)
	lineUTF16 []int // start UTF-16 offset of each line (len = lines + 1)
}

// NewIndexedDoc indexes s for fast UTF-16 coordinate operations.
func NewIndexedDoc(s string) *IndexedDoc {
	d := &IndexedDoc{text: s}
	d.reindex()
	return d
}

func (d *IndexedDoc) reindex() {
	lines := strings.Count(d.text, "\n") + 1
	d.lineByte = make([]int, 0, lines+1)
	d.lineUTF16 = make([]int, 0, lines+1)
	d.lineByte = append(d.lineByte, 0)
	d.lineUTF16 = append(d.lineUTF16, 0)
	u := 0
	for i, r := range d.text {
		if r > 0xFFFF {
			u += 2
		} else {
			u++
		}
		if r == '\n' {
			d.lineByte = append(d.lineByte, i+1)
			d.lineUTF16 = append(d.lineUTF16, u)
		}
	}
	if d.lineByte[len(d.lineByte)-1] != len(d.text) {
		d.lineByte = append(d.lineByte, len(d.text))
		d.lineUTF16 = append(d.lineUTF16, u)
	}
}

func (d *IndexedDoc) Text() string  { return d.text }
func (d *IndexedDoc) UTF16Len() int { return d.lineUTF16[len(d.lineUTF16)-1] }

// UTF16ToByte converts a UTF-16 code unit offset to a UTF-8 byte offset.
// Returns ErrSurrogateSplit if pos lands in the middle of a UTF-16 surrogate pair.
func (d *IndexedDoc) UTF16ToByte(pos int) (int, error) {
	total := d.UTF16Len()
	if pos < 0 || pos > total {
		return 0, ErrOutOfRange
	}
	if pos == total {
		return len(d.text), nil
	}
	// Binary search line containing pos.
	li := sort.Search(len(d.lineUTF16), func(i int) bool { return d.lineUTF16[i] > pos }) - 1
	u := d.lineUTF16[li]
	b := d.lineByte[li]
	end := d.lineByte[li+1]
	for b < end {
		if u == pos {
			return b, nil
		}
		r, sz := utf8.DecodeRuneInString(d.text[b:end])
		step := len(utf16.Encode([]rune{r}))
		if pos > u && pos < u+step {
			return 0, ErrSurrogateSplit
		}
		u += step
		b += sz
	}
	if u == pos {
		return b, nil
	}
	return 0, ErrOutOfRange
}

// ByteToUTF16 converts a UTF-8 byte offset to a UTF-16 code unit offset.
func (d *IndexedDoc) ByteToUTF16(off int) int {
	if off <= 0 {
		return 0
	}
	if off >= len(d.text) {
		return d.UTF16Len()
	}
	li := sort.Search(len(d.lineByte), func(i int) bool { return d.lineByte[i] > off }) - 1
	u := d.lineUTF16[li]
	b := d.lineByte[li]
	for b < off {
		r, sz := utf8.DecodeRuneInString(d.text[b:])
		if r > 0xFFFF {
			u += 2
		} else {
			u++
		}
		b += sz
	}
	return u
}

// Apply validates and applies a UTF-16 ChangeSet to d.
func (d *IndexedDoc) Apply(c ChangeSet) error {
	if err := c.Validate(); err != nil {
		return err
	}
	if c.OldUTF16 != d.UTF16Len() {
		return ErrInvalidChangeSet
	}
	var out strings.Builder
	out.Grow(len(d.text) + 64)
	uPos := 0
	for _, op := range c.Ops {
		if op.Retain > 0 {
			bStart, err := d.UTF16ToByte(uPos)
			if err != nil {
				return err
			}
			bEnd, err := d.UTF16ToByte(uPos + op.Retain)
			if err != nil {
				return err
			}
			out.WriteString(d.text[bStart:bEnd])
			uPos += op.Retain
			continue
		}
		if op.Del > 0 {
			if _, err := d.UTF16ToByte(uPos); err != nil {
				return err
			}
			if _, err := d.UTF16ToByte(uPos + op.Del); err != nil {
				return err
			}
			uPos += op.Del
		}
		out.WriteString(op.Insert)
	}
	d.text = out.String()
	d.reindex()
	return nil
}

// DiffToChangeSet converts an offline old->now document transition into a minimal
// UTF-16 ChangeSet suitable for broadcasting to live CodeMirror 6 sessions.
func DiffToChangeSet(old, now string) ChangeSet {
	oldDoc := NewIndexedDoc(old)
	newU := utf16Len(now)
	if old == now {
		var ops []Op
		if oldDoc.UTF16Len() > 0 {
			ops = []Op{{Retain: oldDoc.UTF16Len()}}
		}
		return ChangeSet{OldUTF16: oldDoc.UTF16Len(), NewUTF16: newU, Ops: ops}
	}
	// Find longest common prefix and suffix on rune boundaries.
	pre := 0
	for pre < len(old) && pre < len(now) && old[pre] == now[pre] {
		pre++
	}
	for pre > 0 && pre < len(old) && !utf8.RuneStart(old[pre]) {
		pre--
	}
	suf := 0
	for suf < len(old)-pre && suf < len(now)-pre && old[len(old)-1-suf] == now[len(now)-1-suf] {
		suf++
	}
	for suf > 0 && !utf8.RuneStart(old[len(old)-suf]) {
		suf--
	}

	preU := oldDoc.ByteToUTF16(pre)
	sufStartU := oldDoc.ByteToUTF16(len(old) - suf)
	delU := sufStartU - preU
	sufU := oldDoc.UTF16Len() - sufStartU
	ins := now[pre : len(now)-suf]

	var ops []Op
	if preU > 0 {
		ops = appendOp(ops, Op{Retain: preU})
	}
	if delU > 0 || ins != "" {
		ops = appendOp(ops, Op{Del: delU, Insert: ins})
	}
	if sufU > 0 {
		ops = appendOp(ops, Op{Retain: sufU})
	}
	return ChangeSet{OldUTF16: oldDoc.UTF16Len(), NewUTF16: newU, Ops: ops}
}
