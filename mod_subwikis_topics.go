//go:build !no_subwikis

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
)

type concordanceRecord struct {
	Topic     string              `json:"topic"`
	Canonical string              `json:"canonical"`
	Mode      string              `json:"mode"`
	Sources   []concordanceSource `json:"sources"`
}

type concordanceSource struct {
	Subwiki  string  `json:"subwiki"`
	Title    string  `json:"title"`
	Bare     string  `json:"bare"`
	Lang     string  `json:"lang"`
	License  string  `json:"license"`
	Bytes    int     `json:"bytes"`
	Salience float64 `json:"salience"`
	Date     string  `json:"date"`
	Brief    string  `json:"brief"`
}

func coldConcordance(s *Store, topic string) (concordanceRecord, bool, error) {
	return coldConcordanceCtx(context.Background(), s, topic, true)
}

func coldConcordanceCtx(ctx context.Context, s *Store, topic string, includeRemote bool) (concordanceRecord, bool, error) {
	raws, err := coldGetAllRaw(ctx, s, "d:concordance/"+fold(topic), includeRemote)
	if len(raws) == 0 {
		return concordanceRecord{}, false, err
	}
	var merged concordanceRecord
	seen := map[string]bool{}
	for _, raw := range raws {
		if raw == "" {
			continue
		}
		var rec concordanceRecord
		if err := json.Unmarshal([]byte(raw), &rec); err != nil || len(rec.Sources) == 0 {
			continue
		}
		if merged.Topic == "" {
			merged.Topic = rec.Topic
		}
		if merged.Canonical == "" {
			merged.Canonical = rec.Canonical
		}
		if merged.Mode == "" {
			merged.Mode = rec.Mode
		}
		for _, src := range rec.Sources {
			k := fold(src.Title)
			if k == "" || seen[k] {
				continue
			}
			seen[k] = true
			merged.Sources = append(merged.Sources, src)
		}
	}
	if len(merged.Sources) == 0 {
		return concordanceRecord{}, false, err
	}
	slices.SortStableFunc(merged.Sources, func(a, b concordanceSource) int {
		if a.Salience > b.Salience {
			return -1
		}
		if a.Salience < b.Salience {
			return 1
		}
		return 0
	})
	return merged, true, err
}

// ---- Topic overviews
//
// No page lives at /Crops. An address that names no subwiki gives an overview of the topic, made from the
// pages that have this title:
//
//	none         related titles and tags, a search box, and where to start an article
//	one          that page, below a line that says which subwiki holds it
//	one leads    the page with four times the salience of the next, and a line that names the others
//	none leads   the pages beside each other: a line for each, and then as much of each as there is room for
//
// Salience is log10(length) - 2, and at least 0: 1 for a text of 1,000 bytes, 2 for 10,000. The title, the
// settings and the line that says where a text comes from don't count.

const (
	leading  = 4  // times the salience of the next
	fewPages = 10 // below this, the overview has the lead section of each; up to twice as many, the first paragraph
)

func salience(size int) float64 { return max(0, math.Log10(float64(max(size, 1)))-2) }

// withoutNotes leaves out the title and the lines that say where a text comes from.
func withoutNotes(body string) string {
	var keep []string
	for _, p := range strings.Split(strings.TrimSpace(body), "\n\n") {
		if p = strings.TrimSpace(p); len(keep) == 0 {
			if strings.HasPrefix(p, "# ") {
				_, p, _ = strings.Cut(p, "\n")
				p = strings.TrimSpace(p)
			}
			if p == "" || strings.HasPrefix(p, "*") && strings.HasSuffix(p, "*") && !strings.HasPrefix(p, "**") || strings.HasPrefix(p, "[[") && strings.Contains(p, ". Published ") || citeLine.MatchString(p) {
				continue
			}
		}
		keep = append(keep, p)
	}
	return strings.Join(keep, "\n\n")
}

// instance is one page of a topic.
type instance struct {
	Title, Name string // Name is its title inside its subwiki
	Place, At   string // the subwiki, and the address of its landing page
	Source      bool
	Years       []string
	Words       int
	Salience    float64
	Line        string // its first sentence
	Text        template.HTML
	page        *Page
	briefOnly   bool
}

// overview is what is kept of a topic until one of its pages changes.
type overview struct {
	key       string
	extraRevs map[int64]int64 // SQLite page ID -> Rev for concordance-matched hot pages
	Topic     string
	L         []*instance // the most salient first
	Main      *instance   // the only one, or the one that leads
	Body      template.HTML
	Show      string // how much of each there is: section, paragraph or sentence
	Subwiki   string // the title is also the name of a subwiki
	Tag       bool   // and of a tag
	CanDerive bool   // true when a pack-backed topic has no native top-level page yet
	Others    []otherName
	Related   []string
	Tags      []string
	Open      []otherName // the subwikis in which an article can be started
}

type otherName struct{ Place, Name, Title string }

var (
	overviews    = map[string]*overview{} // the wiki and the title
	overviewSize int
	overviewLock sync.Mutex
)

const overviewsKept = 32 << 20 // bytes

var sentenceEnd = regexp.MustCompile(`[.!?](?: |$)`)

// firstSentence cuts at a full stop that is not behind an abbreviation, and at 200 letters.
func firstSentence(t string) string {
	t = unspace.Replace(strings.Join(strings.Fields(plain(unseen.ReplaceAllString(t, " "))), " "))
	for _, m := range sentenceEnd.FindAllStringIndex(t, 20) {
		w := t[strings.LastIndexByte(t[:m[0]], ' ')+1 : m[0]]
		if m[0] >= 25 && len(w) > 3 && strings.Count(t[:m[0]], "(") <= strings.Count(t[:m[0]+1], ")") {
			t = t[:m[0]+1]
			break
		}
	}
	if r := []rune(t); len(r) > 200 {
		t = string(r[:200])
		t = t[:max(strings.LastIndexByte(t, ' '), 100)] + " …"
	}
	return t
}

// leadSection is the text before the first heading inside it.
func leadSection(body string) string {
	out := ""
	for _, p := range strings.Split(body, "\n\n") {
		if strings.HasPrefix(p, "#") && out != "" || len(out) > 6000 {
			break
		}
		if !strings.HasPrefix(p, "#") {
			out += p + "\n\n"
		}
	}
	return out
}

// extraRevsMatch checks whether every SQLite page pulled into a cached overview via Concordance
// still has the same live revision (so CoW updates invalidate cached overviews immediately).
func (s *Store) extraRevsMatch(want map[int64]int64) bool {
	if len(want) == 0 {
		return true
	}
	ids := make([]any, 0, len(want))
	var q strings.Builder
	q.WriteString(`select id, rev, deleted from pages where id in (`)
	for id := range want {
		if len(ids) > 0 {
			q.WriteByte(',')
		}
		q.WriteByte('?')
		ids = append(ids, id)
	}
	q.WriteByte(')')
	rows, err := s.r.Query(q.String(), ids...)
	if err != nil {
		return false
	}
	defer rows.Close()
	matched := 0
	for rows.Next() {
		var id, rev int64
		var deleted bool
		if err := rows.Scan(&id, &rev, &deleted); err != nil {
			return false
		}
		if deleted || want[id] != rev {
			return false
		}
		matched++
	}
	return rows.Err() == nil && matched == len(want)
}

// everywhere answers an address without a subwiki, such as /Crops.
func (s *Server) everywhere(w http.ResponseWriter, r *http.Request) {
	title := cleanTitle(r.PathValue("title"))
	if r.Method != "GET" && r.Method != "HEAD" || !validTitle(title) {
		http.NotFound(w, r)
		return
	}
	if hasShort(title) || fold(title) == "contents" { // a tag or a collection
		http.Redirect(w, r, pageURL(title), http.StatusFound)
		return
	}
	all, err := s.subwikis()
	if err != nil {
		fail(w, err)
		return
	}
	if in, _ := within(all, renamed(all, title)); in != nil { // it does name a subwiki
		http.Redirect(w, r, pageURL(renamed(all, title)), http.StatusFound)
		return
	}
	o, to, err := s.overview(all, title)
	switch {
	case err != nil:
		fail(w, err)
		return
	case to != "":
		http.Redirect(w, r, to, http.StatusFound)
		return
	}
	d := map[string]any{"O": o}
	if len(o.L) == 0 {
		d["Missing"] = true
	}
	s.html(w, r, "overview", o.Topic, d)
}

// overview gives the one that is kept, if no page of the topic has changed since. to is an address that
// answers better.
func (s *Server) overview(all []Subwiki, title string) (o *overview, to string, err error) {
	titles, err := s.sameTitle(all, title)
	if err != nil {
		return nil, "", err
	}
	o = &overview{Topic: title}
	var pages []*Page
	var key strings.Builder
	now, err := chartersNow(s.r)
	if err != nil {
		return nil, "", err
	}
	fmt.Fprint(&key, now)
	leadsTo := ""
	for _, t := range titles {
		if in, _ := within(all, t); in != nil && in.View {
			continue
		}
		p, err := s.find(t)
		if err != nil {
			return nil, "", err
		}
		fmt.Fprintf(&key, "\n%d %d", p.ID, p.Rev)
		pages = append(pages, p)
	}
	if len(pages) == 0 || coldMounted(s.Store) {
		var ps string
		if s.r.QueryRow(`select (select ifnull(max(id),0) from pages)||' '||(select count(*)||' '||total(id) from pages where deleted=1)`).Scan(&ps) == nil {
			fmt.Fprintf(&key, "\nps %s", ps)
		}
	}
	o.key = key.String()
	name := fmt.Sprintf("%p %s", s.r, fold(title))
	overviewLock.Lock()
	kept := overviews[name]
	overviewLock.Unlock()
	if kept != nil && kept.key == o.key && s.extraRevsMatch(kept.extraRevs) {
		return kept, "", nil
	}
	hotSeen := map[string]bool{}
	for _, p := range pages {
		hotSeen[fold(p.Title)] = true
		if p.Text, _, err = s.text(p.Rev); err != nil {
			return nil, "", err
		}
		if w := named(all, p.Title); w != nil {
			if o.Subwiki = p.Title; w.Source || w.View { // its page says what the work is, not the topic
				continue
			}
		}
		if t, _ := redirectOf(p.Text); t != "" && isRedirectText(p.Text) {
			if leadsTo == "" && fold(t) != fold(title) {
				leadsTo = t
			}
			continue
		}
		x, err := s.instance(all, p)
		if err != nil {
			return nil, "", err
		}
		if fold(x.Name) == fold(title) {
			o.Topic = x.Name
		}
		o.L = append(o.L, x)
	}
	readFailed := false
	hasColdSource := false
	var extraRevs map[int64]int64
	conc, concOK, concErr := coldConcordance(s.Store, title)
	if concErr != nil {
		readFailed = true
	}
	if concOK {
		if conc.Canonical != "" && fold(conc.Canonical) == fold(title) {
			o.Topic = conc.Canonical
		}
		// Pre-filter eligible sources: use SQLite text whenever a Concordance page has been corrected locally.
		var coldSrcs []concordanceSource
		for _, src := range conc.Sources {
			if hotSeen[fold(src.Title)] || isNCLicense(src.License) {
				continue
			}
			if hp, herr := s.find(src.Title); herr == nil {
				if hp.Deleted {
					continue
				}
				txt, hidden, terr := s.text(hp.Rev)
				if terr != nil {
					return nil, "", terr
				}
				if hidden {
					continue
				}
				hp.Text = txt
				x, err := s.instance(all, hp)
				if err != nil {
					return nil, "", err
				}
				if len(x.Years) == 0 && len(src.Date) >= 4 {
					x.Years = []string{src.Date[:4]}
				}
				if extraRevs == nil {
					extraRevs = map[int64]int64{}
				}
				extraRevs[hp.ID] = hp.Rev
				hasColdSource = true
				hotSeen[fold(src.Title)] = true
				o.L = append(o.L, x)
				continue
			}
			coldSrcs = append(coldSrcs, src)
		}
		fastSummaryOnly := len(o.L)+len(coldSrcs) > 2*fewPages
		for _, src := range coldSrcs {
			hasColdSource = true
			var ct, cx string
			var haveText bool
			if !fastSummaryOnly {
				var rerr error
				ct, cx, haveText, rerr = coldGetRaw(s.Store, src.Title)
				if rerr != nil {
					readFailed = true
				}
			}
			if !haveText {
				ct, cx = src.Title, src.Brief
			}
			p := &Page{Title: ct, Text: cx}
			x, err := s.instance(all, p)
			if err != nil {
				return nil, "", err
			}
			x.briefOnly = !haveText
			if in, _ := within(all, ct); in == nil {
				x.Place, x.At, x.Source = src.Subwiki, pageURL(src.Subwiki), true
				if src.Bare != "" {
					x.Name = src.Bare
				}
			}
			if !haveText {
				if src.Salience > 0 {
					x.Salience = src.Salience
				}
				if src.Bytes > 0 && x.Words < src.Bytes/7 {
					x.Words = max(1, src.Bytes/6)
				}
			}
			if x.Line == "" && src.Brief != "" {
				x.Line = src.Brief
			}
			if len(src.Date) >= 4 {
				x.Years = []string{src.Date[:4]}
			}
			o.L = append(o.L, x)
		}
	}
	if len(o.L) == 0 {
		if leadsTo == "" {
			if have, l, err := leadOn(s.on(""), []string{fold(title)}); err == nil && have[fold(title)] {
				leadsTo, _, _ = strings.Cut(l[fold(title)], "#") // a redirect from a list
			}
		}
		if _, bare := within(all, leadsTo); leadsTo != "" && fold(bare) != fold(title) {
			if _, plain := languageFolder(bare); plain != "" {
				bare = plain
			}
			return nil, topicURL(bare), nil
		}
		if o.Subwiki != "" {
			return nil, pageURL(o.Subwiki), nil
		}
		if err = s.otherNames(all, o); err != nil {
			return nil, "", err
		}
		return o, "", s.relatedTo(all, o)
	}
	// CanDerive is true when the topic draws from cold packs and has no native top-level page yet.
	o.CanDerive = hasColdSource
	for _, x := range o.L {
		if x.At == "" {
			o.CanDerive = false
			break
		}
	}
	slices.SortStableFunc(o.L, func(a, b *instance) int {
		if a.Salience > b.Salience {
			return -1
		} else if a.Salience < b.Salience {
			return 1
		}
		return 0
	})
	if len(o.L) == 1 || o.L[0].Salience > 0 && o.L[0].Salience >= leading*o.L[1].Salience {
		o.Main = o.L[0]
		if o.Main.page != nil && o.Main.page.ID == 0 && o.Main.briefOnly {
			ct, cx, ok, rerr := coldGetRaw(s.Store, o.Main.Title)
			if rerr != nil {
				readFailed = true
			} else if ok {
				o.Main.page = &Page{Title: ct, Text: cx}
				o.Main.briefOnly = false
			}
		}
		if o.Body, err = s.on(o.Main.Title).render(laidOut(s, o.Main.page)); err != nil {
			return nil, "", err
		}
	} else {
		n := len(o.L)
		switch {
		case n < fewPages:
			o.Show = "section"
		case n <= 2*fewPages:
			o.Show = "paragraph"
		default:
			o.Show = "sentence"
		}
		if o.Show != "sentence" {
			for _, x := range o.L {
				_, body := split(x.page.Text)
				body = withoutNotes(body)
				if o.Show == "section" {
					body = leadSection(body)
				} else {
					body = lead(body)
				}
				if body != "" {
					if x.Text, err = s.on(x.Title).render(body); err != nil {
						return nil, "", err
					}
				}
			}
		}
	}
	if err = s.otherNames(all, o); err != nil {
		return nil, "", err
	}
	for _, x := range o.L {
		x.page = nil // the texts need not stay in memory
	}
	have, err := s.exist([]string{"t:" + fold(title)})
	o.Tag = have["t:"+fold(title)]
	o.extraRevs = extraRevs
	size := 1000 + len(o.Body)
	for _, x := range o.L {
		size += 500 + len(x.Text)
	}
	if !readFailed && size <= overviewsKept/32 {
		overviewLock.Lock()
		if overviewSize += size; overviewSize > overviewsKept {
			clear(overviews)
			overviewSize = size
		}
		overviews[name] = o
		overviewLock.Unlock()
	}
	return o, "", err
}

func isRedirectText(text string) bool { return slices.Contains(tagsOf(text), "redirect") }

func languageFolder(bare string) (code, plain string) {
	if folderRe.MatchString(bare) && languageNamed(bare[:2]) != "" {
		return bare[:2], bare[3:]
	}
	return "", ""
}

func (s *Server) instance(all []Subwiki, p *Page) (*instance, error) {
	x := &instance{Title: p.Title, Name: p.Title, Place: "a page of its own", page: p}
	if in, bare := within(all, p.Title); in != nil {
		x.Name, x.Place, x.At, x.Source = in.plainBare(bare), in.Shown(), pageURL(in.Charter()), in.Source
	}
	_, body := split(p.Text)
	body = withoutNotes(body)
	x.Words, x.Line = len(strings.Fields(plain(body))), firstSentence(lead(body))
	x.Salience = salience(len(body))
	if p.ID == 0 {
		return x, nil
	}
	var err error
	x.Years, err = s.years(p.ID)
	return x, err
}

// otherNames finds what the topic is called in other subwikis, and in those of other languages that
// have a page of this title too: in each, the most salient of its articles on it.
func (s *Server) otherNames(all []Subwiki, o *overview) error {
	more, err := alsoCalled(s.Store, []string{fold(o.Topic)})
	if err != nil || len(more) == 0 {
		return err
	}
	in, args := listed(more)
	rows, err := s.r.Query(`select p.title, r.size from pages p join revisions r on r.id=p.rev where p.title in (`+in+`) and p.deleted=0 order by r.size desc, p.id`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() { // the longest first
		var t string
		var size int
		if err = rows.Scan(&t, &size); err != nil {
			return err
		}
		in, bare := within(all, t)
		if in == nil || in.View || seen[in.Name] || slices.ContainsFunc(o.L, func(x *instance) bool {
			return x.Title == t || x.Place == in.Shown() && (in.Language == "" || in.Language == "en")
		}) {
			continue
		}
		seen[in.Name] = true
		o.Others = append(o.Others, otherName{in.Shown(), in.plainBare(bare), t})
	}
	return rows.Err()
}

// relatedTo fills the overview of a topic that no page has.
func (s *Server) relatedTo(all []Subwiki, o *overview) error {
	add := func(t string) {
		_, bare := within(all, t)
		if _, plain := languageFolder(bare); plain != "" {
			bare = plain
		}
		if fold(bare) != fold(o.Topic) && !hasShort(bare) && len(o.Related) < 12 && !slices.ContainsFunc(o.Related, func(x string) bool { return fold(x) == fold(bare) }) {
			o.Related = append(o.Related, bare)
		}
	}
	l, err := s.suggest(o.Topic, "")
	if err != nil {
		return err
	}
	for _, t := range l {
		add(t)
	}
	hits, _, err := s.search(o.Topic, 12, "")
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, h := range hits {
		if in, _ := within(all, h.Title); in != nil && in.View {
			continue
		}
		add(h.Title)
		for _, t := range tagsOf(h.Text) { // what these pages are about
			if f := fold(t); !seen[f] && len(o.Tags) < 8 {
				if seen[f] = true; s.topical(f) {
					o.Tags = append(o.Tags, f)
				}
			}
		}
	}
	for _, word := range strings.Fields(o.Topic) { // titles that begin with one of its words
		if len(o.Related) >= 6 || len([]rune(word)) < 4 || word == o.Topic {
			continue
		}
		if l, err = s.suggest(word, ""); err != nil {
			return err
		}
		for _, t := range l {
			add(t)
		}
	}
	for _, x := range all {
		if !x.Source && !x.View && len(o.Open) < 6 {
			o.Open = append(o.Open, otherName{x.Shown(), o.Topic, x.Name + "/" + o.Topic})
		}
	}
	return nil
}

// topical tells whether a tag says what a page is about, and not where it comes from.
func (s *Store) topical(tag string) bool {
	if tag == "redirect" || strings.HasPrefix(tag, "needs-") {
		return false
	}
	have := false
	if s.r.QueryRow(`select not exists(select 1 from tagtree where parent='structural' and child=?)`, tag).Scan(&have) != nil {
		return true // the module tags is not here
	}
	return have
}
