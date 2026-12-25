//go:build !no_who

package main

import (
	"database/sql"
	"encoding/binary"
	"fmt"
	"hash/maphash"
	"html/template"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/renderer"
	gmhtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/util"
)

func init() {
	register(Module{Name: "who", Schema: whoSchema,
		Saved: func(tx *sql.Tx, p *Page, was int64) error {
			var before *credited
			if was != 0 {
				var err error
				if before, err = credits(tx, p.ID, was, keepWords(tx, p.ID)); err != nil {
					return err
				}
			}
			return keepWords(tx, p.ID)(p.Rev, credit(p.Text, p.Rev, before, earlierOf(tx, p.ID, p.Rev)))
		},
		View: func(s *Server, w http.ResponseWriter, r *http.Request, p *Page, rev int64) bool {
			if !r.URL.Query().Has("who") {
				return false
			}
			s.who(w, r, p, rev)
			return true
		}})
}

// ---- Who wrote which words
//
// Each version keeps, for its words in order, the version that first wrote
// them: runs of (number of words, version). A save works out its runs from the
// runs of the text before it, so showing them takes one read. Versions that
// came in bulk have no runs until the page is next saved; they are worked out
// from the page's history when someone asks.

const whoSchema = `create table if not exists words(rev integer primary key, page integer not null, runs blob not null);
create index if not exists words_page on words(page);
`

const (
	inARow   = 6       // words in a row that must agree before text counts as brought back
	lookBack = 20      // earlier versions to look for such text in
	lookMost = 1 << 20 // and at most this many bytes of them
)

type querier interface {
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

// credited is a text cut into words, each with the version that wrote it.
type credited struct {
	text  string
	words []string
	by    []int64
}

// eachWord finds the words of a text: letters and digits in a row. Scripts
// written without spaces count each sign as a word.
func eachWord(text string, f func(from, to int)) {
	from := -1
	for i, r := range text {
		alone := r >= 0x0e00 && unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Thai)
		in := unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)
		if from >= 0 && (alone || !in) {
			f(from, i)
			from = -1
		}
		if alone {
			f(i, i+utf8.RuneLen(r))
		} else if in && from < 0 {
			from = i
		}
	}
	if from >= 0 {
		f(from, len(text))
	}
}
func wordsOf(text string) (out []string) {
	eachWord(text, func(from, to int) { out = append(out, text[from:to]) })
	return
}

func packRuns(by []int64) (b []byte) {
	b = []byte{}
	for i := 0; i < len(by); {
		j := i
		for j < len(by) && by[j] == by[i] {
			j++
		}
		b = binary.AppendUvarint(binary.AppendUvarint(b, uint64(j-i)), uint64(by[i]))
		i = j
	}
	return
}
func unpackRuns(b []byte, words int) ([]int64, bool) {
	by := make([]int64, 0, words)
	for len(b) > 0 {
		n, k := binary.Uvarint(b)
		if k <= 0 || n > uint64(words-len(by)) {
			return nil, false
		}
		rev, m := binary.Uvarint(b[k:])
		if m <= 0 {
			return nil, false
		}
		for ; n > 0; n-- {
			by = append(by, int64(rev))
		}
		b = b[k+m:]
	}
	return by, len(by) == words
}

// credit works out who wrote the words of a text saved as rev on top of base.
// Kept words keep their writer. New words that stood in base or in a recent
// version (moved, or brought back by an undo) go to whoever wrote them there.
func credit(text string, rev int64, base *credited, earlier func(int) *credited) *credited {
	c := &credited{text: text, words: wordsOf(text)}
	c.by = make([]int64, len(c.words))
	if base == nil {
		for i := range c.by {
			c.by[i] = rev
		}
		return c
	}
	// Lines first, then the words in the lines that changed.
	at, was := 0, 0
	var del []string
	flush := func(add []string) {
		a, b := wordsOf(strings.Join(del, "\n")), wordsOf(strings.Join(add, "\n"))
		edits(a, b, func(op byte, s []string) {
			switch op {
			case '=':
				copy(c.by[at:], base.by[was:was+len(s)])
				at, was = at+len(s), was+len(s)
			case '-':
				was += len(s)
			default:
				at += len(s)
			}
		})
		del = nil
	}
	edits(strings.Split(base.text, "\n"), strings.Split(text, "\n"), func(op byte, s []string) {
		switch op {
		case '-':
			flush(nil)
			del = s
		case '+':
			flush(s)
		default:
			flush(nil)
			n := 0
			for _, l := range s {
				n += len(wordsOf(l))
			}
			copy(c.by[at:], base.by[was:was+n])
			at, was = at+n, was+n
		}
	})
	flush(nil)
	bringBack(c, base, earlier)
	for i, b := range c.by {
		if b == 0 {
			c.by[i] = rev
		}
	}
	return c
}

var seed = maphash.MakeSeed()

// grams calls f with a hash of each group of words, and the place of its first
// word. Windows reach past both ends, so the first and last words count too.
func grams(words []string, f func(at int, h uint64)) {
	h := make([]uint64, len(words)+2*(inARow-1))
	for i, w := range words {
		h[i+inARow-1] = maphash.String(seed, w)
	}
	const m = 1099511628211
	var x, out uint64 = 0, 1
	for range inARow {
		out *= m
	}
	for _, y := range h[:inARow-1] {
		x = x*m + y
	}
	for i := 0; i+inARow <= len(h); i++ {
		x = x*m + h[i+inARow-1]
		if i > 0 {
			x -= out * h[i-1]
		}
		f(i-inARow+1, x)
	}
}

func bringBack(c, base *credited, earlier func(int) *credited) {
	open := 0
	want := map[uint64][]int{}
	var may [1 << 14]bool // most hashes are not wanted, and this says so faster than the map
	near := -inARow       // where the last word without a writer stands
	next := slices.Index(c.by, 0)
	for _, b := range c.by {
		if b == 0 {
			open++
		}
	}
	if open == 0 {
		return
	}
	grams(c.words, func(at int, h uint64) {
		for next >= 0 && next < at+inARow {
			near = next
			if k := slices.Index(c.by[next+1:], 0); k < 0 {
				next = -1
			} else {
				next += 1 + k
			}
		}
		if near >= at {
			want[h] = append(want[h], at)
			may[h>>50] = true
		}
	})
	for k, from := 0, base; from != nil && open > 0; k++ {
		grams(from.words, func(at int, h uint64) {
			if !may[h>>50] {
				return
			}
			for _, to := range want[h] {
				for i := 0; i < inARow; i++ {
					if a, z := to+i, at+i; a >= 0 && a < len(c.by) && z >= 0 && z < len(from.by) && c.by[a] == 0 && c.words[a] == from.words[z] {
						c.by[a] = from.by[z]
						open--
					}
				}
			}
		})
		from = nil
		if earlier != nil {
			from = earlier(k)
		}
	}
}

// earlierOf reads the versions of a page before rev, the newest first.
func earlierOf(q querier, page, rev int64) func(int) *credited {
	var ids []int64
	read := 0
	return func(k int) *credited {
		if ids == nil {
			ids = []int64{}
			rows, err := q.Query(`select r.id from words w join revisions r on r.id=w.rev where w.page=? and r.id<>? order by r.id desc limit ?`, page, rev, lookBack)
			if err != nil {
				return nil
			}
			for rows.Next() {
				var id int64
				rows.Scan(&id)
				ids = append(ids, id)
			}
			rows.Close()
		}
		if k >= len(ids) || read > lookMost {
			return nil
		}
		c, err := stored(q, ids[k])
		if err != nil {
			return nil
		}
		read += len(c.text)
		return c
	}
}

// stored reads a version and its runs. It gives sql.ErrNoRows if they were not worked out yet.
func stored(q querier, rev int64) (*credited, error) {
	var t, b []byte
	if err := q.QueryRow(`select r.text, w.runs from words w join revisions r on r.id=w.rev where w.rev=?`, rev).Scan(&t, &b); err != nil {
		return nil, err
	}
	text, err := unpack(t)
	if err != nil {
		return nil, err
	}
	c := &credited{text: text, words: wordsOf(text)}
	var ok bool
	if c.by, ok = unpackRuns(b, len(c.words)); !ok {
		return nil, sql.ErrNoRows
	}
	return c, nil
}

// credits gives the writers of a version, from what is stored or from the page's history.
// Each version it has to work out goes to keep.
func credits(q querier, page, rev int64, keep func(int64, *credited) error) (*credited, error) {
	if c, err := stored(q, rev); err != sql.ErrNoRows {
		return c, err
	}
	rows, err := q.Query(`select r.id from revisions r where page=? order by r.id`, page)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	var c *credited
	var past []*credited
	for _, id := range ids {
		var b []byte
		if err := q.QueryRow(`select text from revisions where id=?`, id).Scan(&b); err != nil {
			return nil, err
		}
		text, err := unpack(b)
		if err != nil {
			return nil, err
		}
		read := 0
		c = credit(text, id, c, func(k int) *credited {
			if k = len(past) - 2 - k; k < 0 || read > lookMost {
				return nil
			}
			read += len(past[k].text)
			return past[k]
		})
		if past = append(past, c); len(past) > lookBack {
			past = past[1:]
		}
		if keep != nil {
			if err := keep(id, c); err != nil {
				return nil, err
			}
		}
		if id == rev {
			return c, nil
		}
	}
	return nil, sql.ErrNoRows
}

func keepWords(tx *sql.Tx, page int64) func(int64, *credited) error {
	return func(rev int64, c *credited) error {
		_, err := tx.Exec(`insert or replace into words(rev,page,runs) values(?,?,?)`, rev, page, packRuns(c.by))
		return err
	}
}

// ---- Showing it

// span is a piece of the source text, in bytes, by one writer.
type span struct {
	from, to int
	rev      int64
}

// spans turns the writers of words into pieces of text, from byte skip on.
// What stands between two words by the same writer belongs to them too.
func (c *credited) spans(skip int) (out []span) {
	i := 0
	eachWord(c.text, func(at, end int) {
		by := c.by[i]
		i++
		if at < skip {
			return
		}
		for end < len(c.text) && strings.IndexByte(".,;:!?)'\"", c.text[end]) >= 0 {
			end++
		}
		if k := len(out) - 1; k >= 0 && out[k].rev == by {
			out[k].to = end - skip
		} else {
			out = append(out, span{at - skip, end - skip, by})
		}
	})
	return
}

// Writer is one entry of the key above the text: an editor, or a published source.
type Writer struct {
	Name  string
	Class string
	Words int
	Share int
}

type wrote struct {
	spans []span
	about map[int64]string // version -> attributes of its words
}

const writerColors = 8

type version struct {
	author, comment string
	time            int64
}

func (s *Store) version(rev int64) (v version) {
	s.r.QueryRow(`select author, comment, time from revisions where id=?`, rev).Scan(&v.author, &v.comment, &v.time)
	return
}

func (s *Server) who(w http.ResponseWriter, r *http.Request, p *Page, rev int64) {
	c, err := credits(s.r, p.ID, rev, nil)
	if err != nil {
		fail(w, err)
		return
	}
	_, body := split(p.Text)
	o := wrote{c.spans(len(p.Text) - len(body)), map[int64]string{}}
	words, name, seen := map[string]*Writer{}, map[int64]string{}, map[int64]version{}
	for _, by := range c.by {
		n, ok := name[by]
		if !ok {
			v := s.version(by)
			seen[by] = v
			if n = v.author; n == "import" {
				n = "Imported"
			}
			name[by] = n
		}
		if words[n] == nil {
			words[n] = &Writer{Name: n}
		}
		words[n].Words++
	}
	var key []*Writer
	for _, k := range words {
		k.Share = (100*k.Words + len(c.by)/2) / len(c.by)
		key = append(key, k)
	}
	sort.Slice(key, func(i, j int) bool {
		return key[i].Words > key[j].Words || key[i].Words == key[j].Words && key[i].Name < key[j].Name
	})
	for i, k := range key {
		k.Class = fmt.Sprintf("w%d", min(i, writerColors))
	}
	for by, v := range seen {
		tip := name[by] + ", " + time.Unix(v.time, 0).UTC().Format("2 January 2006")
		if v.comment != "" {
			tip += ": " + v.comment
		}
		o.about[by] = fmt.Sprintf(` class="by %s" data-rev="%d" title="%s"`, words[name[by]].Class, by, template.HTMLEscapeString(tip))
	}
	html, err := s.render(p.Text, func(body, src string) goldmark.Option {
		o.after(body, src)
		return goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(&o, 100)))
	})
	if err != nil {
		fail(w, err)
		return
	}
	s.html(w, r, "who", "Who wrote "+p.Title, map[string]any{"P": p, "Body": html, "Key": key, "Old": rev != p.Rev, "Heading": !strings.Contains("\n"+p.Text, "\n# ")})
}

// after moves the spans to where the text stands once tables() has put a \ before some bars.
func (o *wrote) after(from, to string) {
	if len(from) == len(to) {
		return
	}
	i, j, k := 0, 0, 0
	move := func(p int) int { // p only grows
		for i < p {
			if from[i] != to[j] {
				j++
			}
			i, j = i+1, j+1
		}
		return j
	}
	for ; k < len(o.spans); k++ {
		o.spans[k].from = move(o.spans[k].from)
		o.spans[k].to = move(o.spans[k].to)
	}
}

func (o *wrote) RegisterFuncs(r renderer.NodeRendererFuncRegisterer) {
	r.Register(ast.KindText, o.text)
}

func (o *wrote) text(w util.BufWriter, src []byte, node ast.Node, enter bool) (ast.WalkStatus, error) {
	if !enter {
		return ast.WalkContinue, nil
	}
	n := node.(*ast.Text)
	at, end := n.Segment.Start, n.Segment.Stop
	put := func(to int) {
		if n.IsRaw() {
			gmhtml.DefaultWriter.RawWrite(w, src[at:to])
		} else {
			gmhtml.DefaultWriter.Write(w, src[at:to])
		}
		at = to
	}
	for i := sort.Search(len(o.spans), func(i int) bool { return o.spans[i].to > at }); at < end && i < len(o.spans) && o.spans[i].from < end; i++ {
		if s := o.spans[i]; s.from > at {
			put(s.from)
		}
		w.WriteString("<span" + o.about[o.spans[i].rev] + ">")
		put(min(end, o.spans[i].to))
		w.WriteString("</span>")
	}
	if at < end {
		put(end)
	}
	if n.HardLineBreak() {
		w.WriteString("<br>\n")
	} else if n.SoftLineBreak() {
		w.WriteByte('\n')
	}
	return ast.WalkContinue, nil
}

// edits pairs up the equal parts of two lists. Lists too large to compare count as wholly changed.
func edits(a, b []string, emit func(op byte, s []string)) {
	x := 0
	for x < len(a) && x < len(b) && a[x] == b[x] {
		x++
	}
	y := 0
	for y < len(a)-x && y < len(b)-x && a[len(a)-1-y] == b[len(b)-1-y] {
		y++
	}
	put := func(op byte, s []string) {
		if len(s) > 0 {
			emit(op, s)
		}
	}
	put('=', a[:x])
	m, n := a[x:len(a)-y], b[x:len(b)-y]
	if len(m)*len(n) > 9_000_000 {
		put('-', m)
		put('+', n)
	} else {
		w := len(n) + 1
		l := make([]int32, (len(m)+1)*w)
		for i := len(m) - 1; i >= 0; i-- {
			for j := len(n) - 1; j >= 0; j-- {
				if m[i] == n[j] {
					l[i*w+j] = l[(i+1)*w+j+1] + 1
				} else {
					l[i*w+j] = max(l[(i+1)*w+j], l[i*w+j+1])
				}
			}
		}
		i, j := 0, 0
		for i < len(m) || j < len(n) {
			i0, j0 := i, j
			for i < len(m) && j < len(n) && m[i] == n[j] {
				i, j = i+1, j+1
			}
			put('=', m[i0:i])
			i0, j0 = i, j
			for i < len(m) && (j == len(n) || m[i] != n[j] && l[(i+1)*w+j] >= l[i*w+j+1]) {
				i++
			}
			put('-', m[i0:i])
			for j < len(n) && (i == len(m) || m[i] != n[j] && l[(i+1)*w+j] < l[i*w+j+1]) {
				j++
			}
			put('+', n[j0:j])
		}
	}
	put('=', a[len(a)-y:])
}
