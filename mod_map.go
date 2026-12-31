//go:build !no_map

package main

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/klauspost/compress/zstd"
	"github.com/yuin/goldmark/util"
)

// ---- Map
//
// The block [!map], which stands on the page about a published work, shows all pages under it as one picture: every article as
// a run of cells as long as its text, in the order of the printed work, with a link to each. A subwiki
// with several editions has a view for each, and one of all of them side by side. Its charter can name
// articles that readers can follow from edition to edition, "follow: Anatomy; America + United States".

const (
	mapUnit       = 64        // bytes of text for each step of a length
	mapDefinition = 200       // words, counted as for the pages of definitions: anything shorter is one
	mapPlain      = 6_000     // bytes, about 1,000 words: from here on an article is as long as its text, below it one cell
	mapLong       = 60_000    // bytes, about 10,000 words: a treatise, on one page or divided into several
	mapHuge       = 300_000   // bytes, about 50,000 words
	mapAge        = time.Hour // a map is made again at most this often, and only after an edit
)

func init() {
	liveBlocks["map"] = mapBlock
	register(Module{Name: "map",
		Sends: map[string]Sent{"/s/map/": Quiet},
		Routes: func(s *Server, m *http.ServeMux) {
			go s.warm()
			m.HandleFunc("GET /s/map/{name}", s.sendMap)
			m.HandleFunc("POST /s/map/{name}", s.renewMap)
			m.HandleFunc("GET /s/static/map.js", func(w http.ResponseWriter, r *http.Request) {
				b, _ := static.ReadFile("mods/map/map.js")
				w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
				w.Header().Set("Cache-Control", "no-cache")
				w.Write(b)
			})
		}})
}

// mapView is one picture. Sizes and Kinds have one entry for each article, in order.
type mapView struct {
	Views  []mapName  `json:"views"` // all pictures of this subwiki
	View   int        `json:"view"`
	Prefix string     `json:"prefix"` // what the address of every article begins with
	Unit   int        `json:"unit"`
	Groups []mapGroup `json:"groups"`
	Sizes  []int      `json:"sizes"`
	Kinds  string     `json:"kinds"` // a letter: a short article, b part of a treatise, c its start, d and e the same over 50,000 words, f definition, g article from 1,000 words
	Parts  []mapPart  `json:"parts"` // the treatises: articles of any length that are divided into pages
	Follow []mapTopic `json:"follow,omitempty"`
	titles []string
}

type mapName struct {
	Name  string `json:"name"`
	Years string `json:"years"`
	At    string `json:"at"` // for ?at=, to open the article as this edition has it
	N     int    `json:"n"`
	Kind  string `json:"kind"` // "all" editions one after another, or nothing
	// What the addresses of this picture begin with, where it shows another subwiki.
	Prefix string `json:"prefix,omitempty"`
}

type mapGroup struct {
	Name  string `json:"name"`
	N     int    `json:"n"`
	After string `json:"after"` // where it starts in the list of all pages
	View  int    `json:"view"`  // the picture of it alone, if there is one
}

type mapPart struct {
	Name string `json:"name"`
	From int    `json:"from"`
	N    int    `json:"n"`
}

// mapTopic is a subject that readers can follow through the editions, under one title or several.
type mapTopic struct {
	Name   string    `json:"name"`
	At     []mapPart `json:"at"` // where the picture has it
	titles []string
}

// placed is the text of one page in one edition.
type placed struct {
	page, rev       int64
	title           string // without the subwiki
	asof            string
	size            int
	edition         string
	vol, leaf       int
	parent, group   string
	letter          rune
	key             string // for the order by title
	treatise, found bool
	opens, huge     bool   // the first page of a treatise; one over 50,000 words
	of              string // the treatise it is a part of
	words           int    // how many it has, where all of it is short; else 0
	head            string // the capitals it opens with
	bare, subject   string // of its title: Mortier and Chimie in Mortier (Chimie)
}

var (
	mapVolume  = regexp.MustCompile(`(?i)\bvol(?:ume|\.)?\s+([IVXLC]+|\d+)\b`)
	mapLeaf    = regexp.MustCompile(`\b(?:pp?\.|pages?)\s+(?:\[(?:\[[^\]|]*\|)?(?:scan )?)?(\d+)`)
	mapParent  = regexp.MustCompile(`^\[\[([^\]|]+)(?:\|[^\]]*)?\]\]\. \[[\[@]`)
	mapCite    = regexp.MustCompile(`^(?:\[\[[^\]]+\]\]\. )*\[@[^\s,\]]+,? (?:(\d+):|\pL[^:\],]*:)?(\d+)[^\]]*\]`) // [@eb3, 4:861]
	mapSubject = regexp.MustCompile(` \([^()]*, ([^()]+)\)$`)
	mapNote    = regexp.MustCompile(` \((?:[^(),]*, )?([^()]+)\)$`) // also (Chimie) alone
)

// place reads from the first lines of a text where its source has it: "[[Work]], vol. 4, p. [861](...)".
// The lines up to there are the wiki's own, so they don't count for the length.
func (p *placed) place(text string) {
	_, body := split(text)
	for _, l := range strings.SplitN(body, "\n", 24) {
		leaf, vol := mapLeaf.FindStringSubmatch(l), mapVolume.FindStringSubmatch(l)
		if m := mapCite.FindStringSubmatch(l); m != nil {
			leaf, vol = []string{"", m[2]}, []string{"", m[1]}
		} else if !strings.HasPrefix(l, "[[") || leaf == nil && vol == nil {
			continue
		}
		p.found = true
		if i := strings.Index(text, l); p.size > i+len(l) {
			p.size -= i + len(l)
		}
		if leaf != nil {
			p.leaf, _ = strconv.Atoi(leaf[1])
		}
		if vol != nil {
			if p.vol, _ = strconv.Atoi(vol[1]); p.vol == 0 {
				p.vol = roman(strings.ToUpper(vol[1]))
			}
		}
		if m := mapParent.FindStringSubmatch(l); m != nil {
			p.parent = m[1]
		}
		return
	}
}

func roman(s string) (n int) {
	of := map[byte]int{'I': 1, 'V': 5, 'X': 10, 'L': 50, 'C': 100}
	for i := range len(s) {
		if i+1 < len(s) && of[s[i]] < of[s[i+1]] {
			n -= of[s[i]]
		} else {
			n += of[s[i]]
		}
	}
	return
}

// unaccent takes the accents off the letters that open titles in western languages.
var unaccent = strings.NewReplacer("à", "a", "á", "a", "â", "a", "ä", "a", "å", "a", "æ", "ae", "ç", "c", "è", "e", "é", "e", "ê", "e", "ë", "e",
	"ì", "i", "í", "i", "î", "i", "ï", "i", "ñ", "n", "ò", "o", "ó", "o", "ô", "o", "ö", "o", "ø", "o", "œ", "oe", "ù", "u", "ú", "u", "û", "u", "ü", "u", "ß", "ss", "ḥ", "h", "ṣ", "s", "’", "", "'", "", "‘", "")

// readSubjects takes the subject that stands behind each title: Chimie in Mortier (Chimie). One behind a comma counts
// everywhere, and a single word only in a work made of dictionaries, where nearly all titles have one.
func readSubjects(all []*placed) {
	n, re := 0, mapSubject
	for _, p := range all {
		if mapNote.MatchString(p.title) {
			n++
		}
	}
	if n*10 >= len(all)*9 {
		re = mapNote
	}
	for _, p := range all {
		if m := re.FindStringSubmatchIndex(p.title); m != nil {
			p.bare, p.subject = p.title[:m[0]], p.title[m[2]:m[3]]
		} else {
			p.bare = p.title
		}
	}
}

// bareTitle is a title without the language in front.
func bareTitle(t string) string {
	if i := strings.IndexByte(t, '/'); i == 2 {
		t = t[3:]
	}
	return t
}

func initial(key string) rune {
	r, _ := utf8.DecodeRuneInString(key)
	return unicode.ToUpper(r)
}

// editionOf splits "Encyclopædia Britannica, third edition, Agriculture" into the edition and the treatise.
func editionOf(source string) (string, string) {
	l := strings.SplitN(source, ", ", 3)
	if len(l) == 3 {
		return l[0] + ", " + l[1], l[2]
	}
	return source, ""
}

// book is one edition, in the order of print.
type book struct {
	mapName
	in   string // the subwiki that has it
	list []*placed
}

// makeMap draws up the pictures of a subwiki. A view shows what it draws on: every edition
// from before its year, with links to the articles where they are.
func makeMap(q queryer, w Subwiki) ([]*mapView, error) {
	topics, err := readTopics(q, w)
	if err != nil {
		return nil, err
	}
	var books []book
	if !w.View {
		if books, err = readBooks(q, w.Name, ""); err != nil {
			return nil, err
		}
	}
	all, err := subwikis(q)
	if err != nil {
		return nil, err
	}
	mixed := false
	for _, from := range w.DrawsOn {
		from = renamed(all, from)
		if fold(from) == fold(w.Name) {
			continue
		}
		l, err := readBooks(q, from, w.Before)
		if err != nil {
			return nil, err
		}
		for _, b := range l {
			b.Prefix = b.in + "/"
			if !strings.Contains(fold(b.Name), fold(from)) {
				b.Name = from + ", " + strings.ToLower(b.Name[:1]) + b.Name[1:]
			}
			books = append(books, b)
			mixed = true
		}
	}
	if mixed {
		for i := range books {
			if fold(books[i].Name) == fold(w.Name) {
				books[i].Name = "Combined pages"
			}
		}
		slices.SortStableFunc(books, func(a, b book) int { return cmp.Compare(a.At, b.At) })
	}

	// One picture for each edition, in the order of time.
	var views []*mapView
	var list []mapName
	for _, b := range books {
		views = append(views, drawing(b.in, b.list, topics))
		list = append(list, b.mapName)
	}
	if len(books) > 1 {
		var every []*placed
		for _, b := range books {
			for _, p := range b.list {
				x := *p
				x.group = b.Name
				every = append(every, &x)
			}
		}
		each := drawing(w.Name, every, topics)
		for i := range each.Groups {
			each.Groups[i].After, each.Groups[i].View = "", i+1
		}
		all := mapName{Name: "All editions", N: len(every), Kind: "all"}
		if mixed {
			all.Name = "All works"
		}
		views, list = append([]*mapView{each}, views...), append([]mapName{all}, list...)
	}
	for i, v := range views {
		v.Views, v.View = list, i
	}
	return views, nil
}

var followLine = regexp.MustCompile(`(?m)^(?:> ?)?follow:[ \t]*(.+)$`)

// readTopics reads from the page about the work, at its top or in its map block, what readers can follow: "follow: Anatomy; America + United States".
func readTopics(q queryer, w Subwiki) (l []mapTopic, err error) {
	rows, err := q.Query(`select r.text from names n join pages p on p.name=n.id join revisions r on r.id=p.rev where n.name=? and p.deleted=0`, fold(w.Charter()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var b []byte
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		text, err := unpack(b)
		if err != nil {
			return nil, err
		}
		m := followLine.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		for _, one := range strings.Split(strings.Trim(strings.TrimSpace(m[1]), `"'`), ";") {
			var t mapTopic
			var names []string
			for _, n := range strings.Split(one, "+") {
				if n = strings.TrimSpace(n); n != "" {
					names, t.titles = append(names, n), append(t.titles, fold(n))
				}
			}
			if t.Name = strings.Join(names, ", "); t.Name != "" && len(l) < 12 {
				l = append(l, t)
			}
		}
	}
	return l, rows.Err()
}

// find gives the places of a topic among articles in their order: whole treatises, or articles on one page.
func (t mapTopic) find(l []*placed) mapTopic {
	at := []mapPart{}
	for i := 0; i < len(l); i++ {
		name, from := cmp.Or(l[i].of, l[i].title), i
		for l[i].of != "" && i+1 < len(l) && l[i+1].of == l[i].of && l[i+1].group == l[i].group {
			i++
		}
		if slices.Contains(t.titles, fold(name)) {
			at = append(at, mapPart{name, from, i - from + 1})
		}
	}
	return mapTopic{Name: t.Name, At: at}
}

// readBooks reads the editions of a subwiki, or those of them that are older than a year.
func readBooks(q queryer, name, before string) ([]book, error) {
	f := fold(name)
	skip := map[int64]bool{}
	rows, err := q.Query(`select page from tags where tag in ('redirect','file','image','disambiguation','not an article')`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		skip[id] = true
	}
	rows.Close()

	// The newest text of every edition of every page. Joined texts have no source of their own, and
	// count only where nothing in the subwiki has one.
	rows, err = q.Query(`select p.id, p.title, r.id, coalesce(r.asof,''), r.size, coalesce(r.source,''), r.id=p.rev from names n join pages p on p.name=n.id join revisions r on r.page=p.id
		where n.name>? and n.name<? and p.deleted=0 and r.hidden=0 order by p.id, coalesce(r.asof,''), r.id`, f+"/", f+"0")
	if err != nil {
		return nil, err
	}
	var all []*placed
	var newestOnes []*placed
	sourced := false
	years := map[string][2]string{}
	at := map[string]*placed{}
	last := int64(0)
	for rows.Next() {
		p := &placed{}
		var source string
		var now bool
		if err = rows.Scan(&p.page, &p.title, &p.rev, &p.asof, &p.size, &source, &now); err != nil {
			rows.Close()
			return nil, err
		}
		p.title = p.title[len(f)+1:]
		if skip[p.page] || strings.Contains(p.title, ".pdf/") {
			continue
		}
		if p.page != last {
			clear(at)
			last = p.page
		}
		if now {
			newestOnes = append(newestOnes, p)
		}
		if source == "" || p.asof == "" || before != "" && p.asof >= before {
			continue
		}
		sourced = true
		x := *p
		x.edition, x.parent = editionOf(source)
		if y := years[x.edition]; y[0] == "" {
			years[x.edition] = [2]string{p.asof, p.asof}
		} else {
			years[x.edition] = [2]string{min(y[0], p.asof), max(y[1], p.asof)}
		}
		if o := at[x.edition]; o != nil {
			*o = x
		} else {
			at[x.edition] = &x
			all = append(all, &x)
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if !sourced {
		if all = newestOnes; before != "" {
			all = slices.DeleteFunc(all, func(p *placed) bool { return p.asof == "" || p.asof >= before })
		}
	}
	newestOnes = nil
	readSubjects(all)

	if all, err = readPlaces(q, all, sourced); err != nil {
		return nil, err
	}
	for _, p := range all {
		p.key = unaccent.Replace(fold(bareTitle(p.bare)))
		p.letter = initial(p.key)
	}
	bySubject(all)

	// A handful of pages that are left of an edition is no picture of it.
	count := map[string]int{}
	for _, p := range all {
		count[p.edition]++
	}
	total := len(all)
	all = slices.DeleteFunc(all, func(p *placed) bool { return count[p.edition]*1000 < total })

	of := map[string][]*placed{}
	for _, p := range all {
		of[p.edition] = append(of[p.edition], p)
	}
	var names []string
	for e := range of {
		names = append(names, e)
	}
	slices.SortFunc(names, func(a, b string) int { return cmp.Or(cmp.Compare(years[a][1], years[b][1]), cmp.Compare(a, b)) })
	var books []book
	for _, e := range names {
		l := printOrder(of[e])
		n := mapName{Name: cmp.Or(e, name), N: len(l)}
		if _, rest, ok := strings.Cut(e, ", "); ok {
			n.Name = rest
		}
		n.Name = capital(n.Name)
		if y := years[e]; y[1] != "" {
			n.Years, n.At = y[0][:4], y[1][:4]
			if n.At != n.Years {
				n.Years += "–" + n.At
			}
		}
		books = append(books, book{n, name, l})
	}
	return books, nil
}

func capital(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}

// readPlaces reads the head of each text. Where texts have a source, it leaves out those without a place in it.
func readPlaces(q queryer, all []*placed, sourced bool) ([]*placed, error) {
	d, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true))
	if err != nil {
		return nil, err
	}
	defer d.Close()
	head := make([]byte, 4096)
	keep := all[:0]
	const step = 256
	for i := 0; i < len(all); i += step {
		some := all[i:min(i+step, len(all))]
		texts := map[int64]string{}
		args := make([]any, len(some))
		for j, p := range some {
			args[j] = p.rev
		}
		rows, err := q.Query(`select id, text from revisions where id in (?`+strings.Repeat(",?", len(some)-1)+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			var b sql.RawBytes
			if err = rows.Scan(&id, &b); err == nil {
				err = d.Reset(bytes.NewReader(b))
			}
			if err != nil {
				rows.Close()
				return nil, err
			}
			n := 0
			for n < len(head) {
				k, err := d.Read(head[n:])
				if n += k; err != nil {
					break
				}
			}
			texts[id] = string(head[:n])
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return nil, err
		}
		for _, p := range some {
			t := texts[p.rev]
			if p.place(t); len(t) < len(head) {
				p.words, p.head = shortWords(t)
			}
			if sourced && !p.found && p.subject == "" {
				continue // a list, or a page about a volume; an article of a subject may have no page number
			}
			keep = append(keep, p)
		}
	}
	clear(all[len(keep):])
	return keep, nil
}

// bySubject gives the articles of a work made of dictionaries their subject, where nearly all titles name one.
func bySubject(all []*placed) {
	n := 0
	for _, p := range all {
		if p.subject != "" {
			n++
		}
	}
	if n*10 < len(all)*9 {
		return
	}
	for _, p := range all {
		p.group = cmp.Or(p.subject, "Other")
	}
}

// printOrder puts the texts of one edition in the order of print: by volume and page, with the pages of a
// treatise after the one that opens it, or by title where the places don't follow the alphabet.
func printOrder(l []*placed) []*placed {
	by := map[string]*placed{}
	for _, p := range l {
		by[fold(p.title)] = p
	}
	// A page whose source names its treatise, and that has the treatise's own title, opens it.
	root := func(p *placed) *placed {
		for range 5 {
			o := by[fold(p.parent)]
			if o == nil || o == p {
				break
			}
			p = o
		}
		return p
	}
	kids := map[*placed][]*placed{}
	var top []*placed
	for _, p := range l {
		if r := root(p); r != p {
			kids[r] = append(kids[r], p)
		} else {
			top = append(top, p)
		}
	}
	for _, p := range top {
		n := p.size
		for _, c := range kids[p] {
			n += c.size
		}
		p.opens, p.huge = n > mapLong, n > mapHuge
		if p.treatise = n > mapLong; kids[p] != nil {
			p.of = p.title
		}
	}
	print := func(a, b *placed) int {
		return cmp.Or(cmp.Compare(a.vol, b.vol), cmp.Compare(a.leaf, b.leaf), cmp.Compare(a.key, b.key))
	}
	groups := map[string][]*placed{}
	var names []string
	for _, p := range top {
		if groups[p.group] == nil {
			names = append(names, p.group)
		}
		groups[p.group] = append(groups[p.group], p)
	}
	slices.SortFunc(names, func(a, b string) int { return cmp.Compare(unaccent.Replace(fold(a)), unaccent.Replace(fold(b))) })
	out := make([]*placed, 0, len(l))
	for _, n := range names {
		g := groups[n]
		slices.SortFunc(g, print)
		if n == "" && !letters(g) || n != "" {
			slices.SortFunc(g, func(a, b *placed) int { return cmp.Or(cmp.Compare(a.key, b.key), cmp.Compare(a.rev, b.rev)) })
			if n == "" {
				for _, p := range g {
					p.group = letterName(p.letter)
				}
			}
		}
		for _, p := range g {
			out = append(out, p)
			k := kids[p]
			slices.SortFunc(k, print)
			for _, c := range k {
				c.group, c.of, c.treatise, c.huge = p.group, p.of, p.treatise, p.huge
			}
			out = append(out, k...)
		}
	}
	return out
}

func letterName(r rune) string {
	if r < 'A' || r > 'Z' {
		return "0–9"
	}
	return string(r)
}

// letters divides articles in the order of print into those of A, B and so on. The titles of persons
// begin with another name than the entry in the book, so each border goes where most titles agree. It
// says false, and does nothing, when too few agree.
func letters(l []*placed) bool {
	var count [27]int
	at := func(p *placed) int {
		if p.letter < 'A' || p.letter > 'Z' {
			return -1
		}
		return int(p.letter - 'A')
	}
	for _, p := range l {
		count[at(p)+1]++
	}
	total := len(l)
	from := make([]int, 27)
	from[26] = total
	for c := 1; c < 26; c++ { // the border before letter c
		later := 0
		for _, n := range count[c+1:] {
			later += n
		}
		best, score, before, after := 0, -1, 0, later
		for i := 0; i <= total; i++ {
			if before+after > score {
				best, score = i, before+after
			}
			if i < total {
				if at(l[i]) < c {
					before++
				} else {
					after--
				}
			}
		}
		from[c] = max(best, from[c-1])
	}
	good := 0
	for c := range 26 {
		for _, p := range l[from[c]:max(from[c], from[c+1])] {
			if at(p) == c {
				good++
			}
		}
	}
	if good*3 < total*2 {
		return false
	}
	for c := range 26 {
		for _, p := range l[from[c]:max(from[c], from[c+1])] {
			p.group = string(rune('A' + c))
		}
	}
	for _, two := range []string{"IJ", "UV"} { // old books take them for one letter
		c, out := int(two[0]-'A'), 0
		for _, p := range l[from[c]:from[c+2]] {
			if at(p) == c && p.group == two[1:] || at(p) == c+1 && p.group == two[:1] {
				out++
			}
		}
		if out*4 > min(count[c+1], count[c+2]) {
			for _, p := range l[from[c]:from[c+2]] {
				p.group = two[:1] + " " + two[1:]
			}
		}
	}
	return true
}

// drawing writes the articles down.
func drawing(name string, l []*placed, topics []mapTopic) *mapView {
	v := &mapView{Prefix: name + "/", Unit: mapUnit, Groups: []mapGroup{}, Sizes: make([]int, len(l)), Parts: []mapPart{}, titles: make([]string, len(l))}
	kinds := make([]byte, len(l))
	for i, p := range l {
		v.Sizes[i] = (p.size + mapUnit - 1) / mapUnit
		v.titles[i] = p.title
		k := byte('a')
		if p.treatise {
			k++
		}
		if p.opens {
			k++
		}
		if p.huge {
			k += 2
		}
		if !p.treatise && p.size >= mapPlain {
			k = 'g'
		} else if !p.treatise && p.words > 0 && p.words < mapDefinition {
			k = 'f'
		}
		kinds[i] = k
		if n := len(v.Parts); p.of != "" {
			if n > 0 && v.Parts[n-1].Name == p.of {
				v.Parts[n-1].N++
			} else {
				v.Parts = append(v.Parts, mapPart{p.of, i, 1})
			}
		}
		if n := len(v.Groups); n == 0 || v.Groups[n-1].Name != p.group {
			g := mapGroup{Name: p.group}
			if len(p.group) == 1 {
				g.After = fold(name) + "/" + strings.ToLower(p.group)
				if strings.IndexByte(p.title, '/') == 2 { // fr/Abeille
					g.After = fold(name) + "/" + p.title[:3] + strings.ToLower(p.group)
				}
			}
			v.Groups = append(v.Groups, g)
		}
		v.Groups[len(v.Groups)-1].N++
	}
	v.Kinds = string(kinds)
	for _, t := range topics {
		if t = t.find(l); len(t.At) > 0 {
			v.Follow = append(v.Follow, t)
		}
	}
	return v
}

// pack writes a picture as one line of JSON, which is enough to draw it, and then a line for each title.
func (v *mapView) pack() ([]byte, error) {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	if err := json.NewEncoder(z).Encode(v); err != nil {
		return nil, err
	}
	z.Flush()
	for _, t := range v.titles {
		fmt.Fprintln(z, t)
	}
	err := z.Close()
	return b.Bytes(), err
}

// ---- Keeping them

type keptMap struct {
	mu    sync.Mutex // held while it is made
	views atomic.Pointer[[][]byte]
	state [2]int64 // the newest version in the wiki and how many there were, when it was made
	made  atomic.Int64
}

var (
	keptMaps sync.Map   // the wiki and the subwiki, to *keptMap
	making   sync.Mutex // one at a time, so that a small server keeps its memory
)

// mapOf gives the pictures of a subwiki, compressed. Only the first reader ever waits: later ones get
// the old pictures while new ones are made.
func (s *Server) mapOf(sub Subwiki) ([][]byte, error) {
	x, _ := keptMaps.LoadOrStore(fmt.Sprintf("%p %s", s.r, fold(sub.Name)), &keptMap{})
	k := x.(*keptMap)
	if v := k.views.Load(); v != nil {
		if time.Since(time.Unix(k.made.Load(), 0)) > mapAge && k.mu.TryLock() {
			go func() {
				defer k.mu.Unlock()
				if err := k.make(s, sub); err != nil {
					log.Print("map of ", sub.Name, ": ", err)
				}
			}()
		}
		return *v, nil
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.views.Load() == nil {
		if err := k.make(s, sub); err != nil {
			return nil, err
		}
	}
	return *k.views.Load(), nil
}

// sparing keeps memory low during a job that reads every text and leaves much waste behind. The function
// that it gives ends that, and hands back what the job had.
func sparing() func() {
	was := debug.SetGCPercent(25)
	return func() {
		debug.SetGCPercent(was)
		debug.FreeOSMemory()
	}
}

func (k *keptMap) make(s *Server, sub Subwiki) error {
	making.Lock()
	defer making.Unlock()
	var now [2]int64 // an edition that is taken out leaves the newest version as it was
	if err := s.r.QueryRow(`select coalesce(max(id),0), count(*) from revisions`).Scan(&now[0], &now[1]); err != nil {
		return err
	}
	if k.views.Load() == nil || now != k.state {
		defer sparing()()
		l, err := makeMap(s.r, sub)
		if err != nil {
			return err
		}
		views := make([][]byte, len(l))
		for i, v := range l {
			if views[i], err = v.pack(); err != nil {
				return err
			}
		}
		k.views.Store(&views)
		k.state = now
	}
	k.made.Store(time.Now().Unix())
	return nil
}

// warm makes all maps soon after the start, so that no reader waits for one.
func (s *Server) warm() {
	time.Sleep(15 * time.Second)
	all, _ := s.subwikis()
	for _, w := range all {
		if w.Source || w.View { // others are made when someone looks
			s.mapOf(w)
		}
	}
}

// mapBlock is where the picture goes. The standard block goes below the first paragraph.
func mapBlock(s *Server, w util.BufWriter, of string, set map[string]string) error {
	all, err := s.subwikis()
	if err != nil {
		return err
	}
	h := func(t string) string { return string(util.EscapeHTML([]byte(t))) }
	x := named(all, of)
	if x == nil {
		fmt.Fprintf(w, "<p class=\"dim\">There is no map of %s, because no pages stand under it.</p>\n", h(cmp.Or(of, "the whole wiki")))
		return nil
	}
	if n, err := s.countUnder(x.Name); err != nil {
		return err
	} else if n == 0 { // only titles from a list, so there are no lengths to draw
		return contentsBlock(s, w, x.Name, map[string]string{"show": "60"})
	}
	place := ""
	if s.asStandard {
		place = ` data-place="first"`
	}
	fmt.Fprintf(w, `<figure id="map" data-name="%s" data-edition="%s"%s></figure><script src="/s/static/map.js"></script>`, h(x.Name), h(set["edition"]), place)
	fmt.Fprintf(w, `<form class="again" method="post" action="/s/map/%s"><input type="hidden" name="next" value="%s"><button title="It is made again by itself, at most an hour after an edit">Make the map again</button></form>`+"\n", h(inPath(x.Name)), h(pageURL(s.page)))
	return nil
}

// renewMap makes a map at once. Otherwise it is made again at most once in an hour.
func (s *Server) renewMap(w http.ResponseWriter, r *http.Request) {
	next := nextPage(r.FormValue("next"))
	if s.user(r) == nil {
		http.Redirect(w, r, "/s/login?next="+url.QueryEscape(next), http.StatusSeeOther)
		return
	}
	all, err := s.subwikis()
	x := named(all, cleanTitle(r.PathValue("name")))
	if err == nil && x == nil {
		http.NotFound(w, r)
		return
	}
	if err == nil {
		_, err = s.mapOf(*x)
	}
	if v, ok := keptMaps.Load(fmt.Sprintf("%p %s", s.r, fold(r.PathValue("name")))); ok && err == nil {
		if k := v.(*keptMap); time.Since(time.Unix(k.made.Load(), 0)) > 10*time.Second && k.mu.TryLock() {
			err = k.make(s, *x)
			k.mu.Unlock()
		}
	}
	if err != nil {
		fail(w, err)
		return
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (s *Server) sendMap(w http.ResponseWriter, r *http.Request) {
	all, err := s.subwikis()
	if err != nil {
		fail(w, err)
		return
	}
	x := named(all, cleanTitle(r.PathValue("name")))
	if x == nil { // no map of anything else, or strangers could fill the memory with them
		http.NotFound(w, r)
		return
	}
	views, err := s.mapOf(*x)
	if err != nil {
		fail(w, err)
		return
	}
	n, _ := strconv.Atoi(r.URL.Query().Get("view"))
	if n < 0 || n >= len(views) {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Cache-Control", "public, max-age=600")
	h.Set("Vary", "Accept-Encoding")
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		h.Set("Content-Encoding", "gzip")
		w.Write(views[n])
		return
	}
	z, err := gzip.NewReader(bytes.NewReader(views[n]))
	if err == nil {
		_, err = io.Copy(w, z)
	}
	if err != nil {
		fail(w, err)
	}
}

var leafLink = regexp.MustCompile(`\b(?:pp?\.|pages?)\s+(\[\[[^\]]*\]\]|\[[^\]]*\]\([^)\s]*\)|\d+)`)

// afterPlace gives a text without the lines that say where it comes from, and the link to its printed page.
func afterPlace(text string) (body, leaf string) {
	_, body = split(text)
	lines := strings.Split(body, "\n")
	for i, l := range lines[:min(24, len(lines))] {
		if !mapCite.MatchString(l) && (!strings.HasPrefix(l, "[[") || mapLeaf.FindString(l) == "" && mapVolume.FindString(l) == "") {
			continue
		}
		if m := leafLink.FindStringSubmatch(l); m != nil {
			leaf = m[1]
		}
		return strings.TrimSpace(strings.Join(lines[i+1:], "\n")), leaf
	}
	return strings.TrimSpace(body), ""
}

var capitals = regexp.MustCompile(`^(?:\p{Lu}[\p{Lu}'’\-]+|\p{Lu}\.?)(?:[ -]+\p{Lu}[\p{Lu}'’\-]+)*`)

// opening finds the capitals at the start of the first paragraph, below any headings: its headword in print.
func opening(body string) string {
	for strings.HasPrefix(body, "#") {
		_, body, _ = strings.Cut(body, "\n")
		body = strings.TrimSpace(body)
	}
	m := capitals.FindString(body)
	if rest := body[len(m):]; len(m) < 2 || rest != "" && rest[0] >= 'a' && rest[0] <= 'z' { // STERN-Mast
		if i := strings.LastIndexAny(m, " -"); i > 1 {
			return m[:i]
		}
		return ""
	}
	return m
}

func shortWords(text string) (int, string) {
	body, _ := afterPlace(text)
	return len(strings.Fields(plain(body))), opening(body)
}
