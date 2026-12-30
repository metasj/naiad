package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"html/template"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Markdown can be written so that a short text costs minutes or gigabytes: a table with a thousand
// columns and rows, or a hundred thousand open brackets. A text that may do so, and any long one, is
// laid out by a second process with limits of its own. If that one fails, the wiki goes on.

const (
	mostText  = 2 << 20 // bytes in a text that someone saves; the longest real one, Scotland, has 1.3 MB
	mostLinks = 20000   // different links in it; the longest index has 4,500
	mostTags  = 500

	plainText   = 100 << 10 // up to here, and with few marks, a text is laid out by the server itself
	plainMarks  = 8000
	plainCells  = 100000
	plainOutput = 8 << 20

	layoutCPU    = 5         // seconds
	layoutData   = 256 << 20 // bytes the second process may ask for
	layoutOutput = 16 << 20
	layoutWait   = 20 * time.Second
)

// Refused is an error that tells an editor why they may not do something.
type Refused string

func (e Refused) Error() string { return string(e) }

// tooLarge says why a text can't be saved.
func tooLarge(text string) error {
	switch {
	case len(text) > mostText:
		return Refused("Not saved: a page can hold 2 MB of text. Your text is still here: please divide it over more pages.")
	case strings.Count(text, "[[") > mostLinks && len(linksOf(text)) > mostLinks:
		return Refused("Not saved: a page can link to 20,000 others. Your text is still here: please divide it over more pages.")
	case len(tagsOf(text)) > mostTags:
		return Refused("Not saved: a page can have 500 tags.")
	}
	return nil
}

// heavy says whether laying out a text might take long or much memory. It reads the text once.
func heavy(text string) bool {
	if len(text) > plainText {
		return true
	}
	sheets := hasModule("sheets")
	if sheets {
		if strings.Contains(text, "![[d:") {
			return true
		}
		if head, _ := split(text); strings.Contains(head, "columns:") {
			return true
		}
	}
	marks, cells, width, target := 0, 0, 0, 0
	for line := range strings.Lines(text) {
		for i := 0; i < len(line); i++ {
			switch line[i] {
			case '[', ']', '*', '_', '~', '`', '<', '>', '\\', '&':
				marks++
			}
		}
		if strings.Contains(line, "]:") { // each use of a reference repeats its address
			target = max(target, len(line))
		}
		switch {
		case strings.TrimSpace(line) == "":
			width = 0
		case strings.ContainsRune(line, '-'):
			if l := strings.TrimLeft(line, " \t>*+0123456789.)"); strings.Trim(l, "|-: \t\r\n") == "" {
				width = max(width, strings.Count(l, "|")+1)
			}
		}
		if sheets && width > 0 && strings.Contains(line, "`=") {
			return true
		}
		cells += width
	}
	return marks > plainMarks || cells > plainCells || target*marks/2 > plainOutput
}

var (
	oneLayout  = make(chan bool, 1) // second processes at a time
	someAtOnce = make(chan bool, 4) // texts the server itself lays out at a time
	failed     sync.Map             // for an hour, the hashes of texts that were too heavy
)

type asideKey struct {
	hash  [32]byte
	page  string // modules lead links by the page they stand on
	pages string
	data  string // versions of any d: tables shown on the page (point 6.3)
}

// pageSet changes whenever a page is made, deleted or brought back, by this program or by an import beside it.
func (s *Store) pageSet() (x string, err error) {
	err = s.r.QueryRow(`select (select ifnull(max(id),0) from pages)||' '||(select count(*)||' '||total(id) from pages where deleted=1)`).Scan(&x)
	return
}

// dataRevs returns a deterministic key of the current revisions of every d: page
// embedded via ![[d:...]] in text, so editing an embedded table invalidates cached layouts.
func (s *Store) dataRevs(text string) (string, error) {
	if !strings.Contains(text, "![[d:") {
		return "", nil
	}
	seen := map[string]bool{}
	var names []string
	rest := text
	for {
		_, after, ok := strings.Cut(rest, "![[d:")
		if !ok {
			break
		}
		target, tail, closed := strings.Cut(after, "]]")
		if !closed {
			break
		}
		rest = tail
		if i := strings.IndexAny(target, "|#\n"); i >= 0 {
			target = target[:i]
		}
		target = strings.TrimSuffix(target, `\`)
		if target == "" {
			continue
		}
		f := fold("d:" + target)
		if !seen[f] {
			seen[f] = true
			names = append(names, f)
		}
	}
	if len(names) == 0 {
		return "", nil
	}
	args := make([]any, len(names))
	for i, n := range names {
		args[i] = n
	}
	rows, err := s.r.Query(`select n.name, p.rev from pages p join names n on n.id=p.name where p.deleted=0 and n.name in (`+
		strings.TrimRight(strings.Repeat("?,", len(names)), ",")+`) order by n.name`, args...)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var name string
		var rev int64
		if err := rows.Scan(&name, &rev); err != nil {
			return "", err
		}
		b.WriteString(name)
		b.WriteByte('=')
		b.WriteString(strconv.FormatInt(rev, 10))
		b.WriteByte(';')
	}
	return b.String(), rows.Err()
}

// renderCache keeps rendered HTML of heavy pages so repeat views don't re-spawn a subprocess.
// Keyed by the text, the set of pages (on which redlinks depend), and embedded d: table versions.
type renderCache struct {
	sync.Mutex
	m     map[asideKey]template.HTML
	order []asideKey
	bytes int
}

const (
	asideMaxEntries = 64
	asideMaxBytes   = 16 << 20
	asideMaxItem    = 4 << 20
)

func (c *renderCache) get(k asideKey) (template.HTML, bool) {
	c.Lock()
	defer c.Unlock()
	h, ok := c.m[k]
	return h, ok
}

func (c *renderCache) put(k asideKey, h template.HTML) {
	if len(h) > asideMaxItem {
		return
	}
	c.Lock()
	defer c.Unlock()
	if c.m == nil {
		c.m = map[asideKey]template.HTML{}
	}
	if _, exists := c.m[k]; exists {
		return
	}
	for len(c.order) >= asideMaxEntries || (len(c.order) > 0 && c.bytes+len(h) > asideMaxBytes) {
		old := c.order[0]
		c.order = c.order[1:]
		c.bytes -= len(c.m[old])
		delete(c.m, old)
	}
	c.m[k] = h
	c.order = append(c.order, k)
	c.bytes += len(h)
}

const (
	tooHeavy = `<p class="dim">This page is too heavy to show with its layout. <a href="?raw">Read its plain text</a>.</p>`
	tooBusy  = `<p class="dim">The server is busy with other long pages. Please load this one again in a moment.</p>`
)

// aside lays out a text in a second process.
func (s *Server) aside(text string) (template.HTML, error) {
	key := sha256.Sum256([]byte(text))
	if _, ok := failed.Load(key); ok {
		return tooHeavy, nil
	}
	set, err := s.pageSet()
	if err != nil {
		return "", err
	}
	data, err := s.dataRevs(text)
	if err != nil {
		return "", err
	}
	ck := asideKey{key, s.page, set, data}
	if h, ok := s.asideCache.get(ck); ok {
		return h, nil
	}
	ctx, stop := context.WithTimeout(context.Background(), layoutWait)
	defer stop()
	select {
	case oneLayout <- true:
		defer func() { <-oneLayout }()
	case <-ctx.Done():
		return tooBusy, nil
	}
	if h, ok := s.asideCache.get(ck); ok {
		return h, nil
	}
	var db string
	if err := s.r.QueryRow(`select file from pragma_database_list where name='main'`).Scan(&db); err != nil {
		return "", err
	}
	program, err := os.Executable()
	if err != nil {
		return "", err
	}
	c := exec.CommandContext(ctx, program, "-db", db, "-files", s.files, "layout", s.page)
	c.Env = append(os.Environ(), "GOMEMLIMIT="+strconv.Itoa(layoutData-96<<20), "NAIAD_LAYOUT=1")
	c.Stdin = strings.NewReader(text)
	out, err := c.Output()
	if err == nil {
		h := template.HTML(out)
		if now, _ := s.pageSet(); now == set {
			if nowData, err := s.dataRevs(text); err == nil && nowData == data {
				s.asideCache.put(ck, h)
			}
		}
		return h, nil
	}
	log.Printf("%q could not be laid out: %v", s.page, err)
	if ctx.Err() != nil {
		return tooBusy, nil
	}
	failed.Store(key, true)
	time.AfterFunc(time.Hour, func() { failed.Delete(key) })
	return tooHeavy, nil
}

// layout is the second process: it reads a text and writes HTML. Its own errors stay out of the log,
// because running out of memory prints a page of them.
func layout(db, files, page string) error {
	if err := limits(); err != nil {
		return err
	}
	r, err := openReaders(db, 4, 1)
	if err != nil {
		return err
	}
	defer r.Close()
	text, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}
	h, err := (&Server{Store: &Store{r: r, w: r}, files: files, page: page}).layOut(string(text))
	if err != nil || len(h) > layoutOutput {
		return errors.Join(err, errors.New("no layout"))
	}
	_, err = io.WriteString(os.Stdout, string(h))
	return err
}

// largeOnes are the requests with a large text that are worked on at a time.
var largeOnes = make(chan bool, 3)

const (
	largeText   = 1 << 20
	mostBody    = 8 << 20
	mostArrive  = 8 // large texts of one account that may be on their way at a time
	largeWait   = 20 * time.Second
	slowestBody = 1 << 10 // bytes a second, after the first two minutes
)

// bodyStall is how long nothing at all may arrive of what someone sends.
var bodyStall = time.Minute

// arriving counts the large texts on their way, by account.
var arriving = struct {
	sync.Mutex
	n map[string]int
}{n: map[string]int{}}

// bounded limits what a request may hold: little from someone without an account, and only a few large texts at once.
func (s *Server) bounded(w http.ResponseWriter, r *http.Request, serve func()) {
	if r.URL.Path == "/s/upload" || r.URL.Path == "/s/batch" { // these have limits of their own
		serve()
		return
	}
	u := s.user(r)
	if u == nil {
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	} else if r.ContentLength < 0 || r.ContentLength > largeText {
		s.large(w, r, u, serve)
		return
	}
	serve()
}

// large lets a large text wait on disk until all of it is here, so that a slow connection holds up nobody else.
func (s *Server) large(w http.ResponseWriter, r *http.Request, u *User, serve func()) {
	arriving.Lock()
	many := arriving.n[u.Name] >= mostArrive
	if !many {
		arriving.n[u.Name]++
	}
	arriving.Unlock()
	if many {
		http.Error(w, "You are sending many large texts already. Your text is still here, so try again when they are done.", http.StatusTooManyRequests)
		return
	}
	defer func() {
		arriving.Lock()
		defer arriving.Unlock()
		if arriving.n[u.Name]--; arriving.n[u.Name] == 0 {
			delete(arriving.n, u.Name)
		}
	}()
	f, err := os.CreateTemp("", "naiad-text-")
	if err != nil {
		fail(w, err)
		return
	}
	defer os.Remove(f.Name())
	defer f.Close()
	n, err := io.Copy(f, http.MaxBytesReader(w, r.Body, mostBody))
	switch {
	case errors.As(err, new(*http.MaxBytesError)):
		http.Error(w, "The page is larger than 8 MB.", http.StatusRequestEntityTooLarge)
		return
	case errors.As(err, new(*os.PathError)): // the disk, not the connection
		fail(w, err)
		return
	case err != nil:
		http.Error(w, "The connection was too slow or broke off. Your text is still here, so try again.", http.StatusRequestTimeout)
		return
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		fail(w, err)
		return
	}
	r.Body = f
	if n > largeText {
		select {
		case largeOnes <- true:
			defer func() { <-largeOnes }()
		case <-time.After(largeWait):
			http.Error(w, "The server is busy with other large texts. Your text is still here, so try again in a moment.", http.StatusServiceUnavailable)
			return
		}
	}
	serve()
}

// paced is what someone sends. It may come slowly, but not stop: each piece that arrives gives time for the next.
type paced struct {
	io.ReadCloser
	c     *http.ResponseController
	start time.Time
	n     int64
}

func pace(w http.ResponseWriter, r *http.Request) {
	if r.Body == nil || r.Body == http.NoBody {
		return
	}
	p := &paced{r.Body, http.NewResponseController(w), time.Now(), 0}
	p.more() // also for a body that is never read, which the server itself takes in at the end
	r.Body = p
}

func (p *paced) more() {
	end := p.start.Add(2*time.Minute + time.Duration(p.n/slowestBody)*time.Second)
	if t := time.Now().Add(bodyStall); t.Before(end) {
		end = t
	}
	p.c.SetReadDeadline(end)
}

func (p *paced) Read(b []byte) (int, error) {
	n, err := p.ReadCloser.Read(b)
	p.n += int64(n)
	if err == nil {
		p.more()
	} else if err == io.EOF {
		p.c.SetReadDeadline(time.Time{}) // all is here, and the work on it may take its time
	}
	return n, err
}
