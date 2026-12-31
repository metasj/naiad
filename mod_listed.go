//go:build !no_listed && !no_subwikis && !no_cites

package main

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// ---- Listed contents
//
// A work can stand in another archive, article by article. Then the wiki needs only its contents: a title, a
// place in the work and the end of an address, some 100 bytes each. The rest of the address stands once, at the
// top of the source's page d:source/KEY:
//
//	article: https://en.wikisource.org/wiki/1911_Encyclopædia_Britannica/{}
//	text: https://en.wikisource.org/w/api.php?action=parse&prop=text&format=json&formatversion=2&redirects=1&page=1911_Encyclopædia_Britannica/{}
//	copy: no
//
// A title is in one of four states. Listed: it is in the contents, in links and in the search box. Opened: its
// address here shows where the text is, and nothing is stored. Taken up: somebody wanted to comment on the text or
// to clean it up, so the wiki fetched it, and its first version is the archive's. Annotated: the source says
// "copy: no", so the page holds only what editors write about the text, which stays in the archive.

const listedSchema = `
create table if not exists listed(name integer primary key, topic integer not null, title text not null, place text not null, at text not null, file integer not null);
create index if not exists listed_topic on listed(topic);
create table if not exists listed_files(id integer primary key autoincrement, parent text not null, key text not null, time integer not null);`

func init() {
	listedIn, isListed, startListed = listedUnder, onList, startOnList
	register(Module{Name: "listed",
		Sends:  map[string]Sent{"/s/listed/take": Shown},
		Schema: listedSchema, Exist: listedExist, Suggest: suggestListed, Missing: openListed, Data: listedData,
		Routes: func(s *Server, m *http.ServeMux) { m.HandleFunc("POST /s/listed/take", s.takeUp) },
		Usage: `  listed load PAGE KEY FILE   list what is under PAGE in the source d:source/KEY, from lines
                              "title TAB place TAB end of the address"; replaces the list before
  listed drop PAGE            take that list out; pages stay
  listed                      count the titles by list
`,
		Commands: map[string]func(*Server, []string) error{"listed": listedCommand}})
}

type listing struct {
	Title, Place, At, Key string
	Parent                string
}

const listedRow = `select f.parent, f.key, n.name, l.title, l.place, l.at from listed l join names n on n.id=l.name join listed_files f on f.id=l.file `

const noPage = ` not exists(select 1 from pages p where p.name=l.name and p.deleted=0)`

func scanItem(rows interface{ Scan(...any) error }) (x listing, err error) {
	var name string
	if err = rows.Scan(&x.Parent, &x.Key, &name, &x.Title, &x.Place, &x.At); err != nil {
		return
	}
	if x.Title == "" {
		x.Title = withCapital(name[len(fold(x.Parent))+1:])
	}
	if x.At == "" {
		x.At = x.Title
	}
	x.Title = x.Parent + "/" + x.Title
	return
}

func withCapital(name string) string {
	r, n := utf8.DecodeRuneInString(name)
	return strings.ToUpper(string(r)) + name[n:]
}

// item gives what the lists say of a title, whether it has a page or not.
func (s *Store) item(q queryer, title string) (*listing, error) {
	rows, err := q.Query(listedRow+`where n.name=?`, fold(title))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, rows.Err()
	}
	x, err := scanItem(rows)
	return &x, err
}

func onList(q queryer, title string) bool {
	x, err := (*Store)(nil).item(q, title)
	return err == nil && x != nil
}

// listedUnder gives titles without a page, by name from at on.
func listedUnder(s *Store, at, end string, limit int) (l []entry, err error) {
	rows, err := s.r.Query(listedRow+`where n.name>=? and n.name<? and`+noPage+` order by n.name limit ?`, at, end, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		x, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		l = append(l, entry{title: x.Title, name: fold(x.Title), away: true})
	}
	return l, rows.Err()
}

func listedExist(s *Store, names []string, have map[string]bool) error {
	var ask []any
	for _, n := range names {
		if !have[n] && strings.Contains(n, "/") {
			ask = append(ask, n)
		}
	}
	for len(ask) > 0 {
		n := min(len(ask), 500)
		rows, err := s.r.Query(`select n.name from names n join listed l on l.name=n.id where n.name in (?`+strings.Repeat(",?", n-1)+`)`, ask[:n]...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var x string
			rows.Scan(&x)
			have[x] = true
		}
		if err = errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		ask = ask[n:]
	}
	return nil
}

func suggestListed(s *Store, start string) (out []string, err error) {
	if !strings.Contains(start, "/") {
		return
	}
	l, err := listedUnder(s, start, start+"\U0010FFFF", 12)
	for _, x := range l {
		out = append(out, x.title)
	}
	return
}

// ---- The archive

type archive struct {
	Name, Article, Search, Text string // addresses with {}, but the name
	NoCopy                      bool
}

var archiveLine = regexp.MustCompile(`(?m)^(article|search|text|copy):[ \t]*"?(.+?)"?[ \t]*$`)

// archive reads the top of the source's page. Only moderators can change these lines.
func (s *Store) archive(key string) (a archive, err error) {
	p, err := s.find(sourcePages + key)
	if err == sql.ErrNoRows || err == nil && p.Deleted {
		return a, nil
	} else if err != nil {
		return a, err
	}
	t, hidden, err := s.text(p.Rev)
	if err != nil || hidden {
		return a, err
	}
	a = readArchive(t)
	return
}

func readArchive(t string) (a archive) {
	head, _ := split(t)
	for _, m := range archiveLine.FindAllStringSubmatch(head, -1) {
		switch u, err := url.Parse(m[2]); {
		case m[1] == "copy":
			a.NoCopy = strings.EqualFold(m[2], "no")
		case err != nil || u.Scheme != "https" || u.Host == "" || strings.Contains(u.Host, "{") || !strings.Contains(m[2], "{}"):
		case m[1] == "article":
			a.Article, a.Name = m[2], strings.TrimPrefix(u.Host, "www.")
		case m[1] == "search":
			a.Search = m[2]
		default:
			a.Text = m[2]
		}
	}
	return
}

// address of a text for readers: its page there or, when the list isn't sure which that is ("?"), a search.
func (a *archive) address(at string) string {
	pattern := a.Article
	if words, unsure := strings.CutPrefix(at, "?"); unsure {
		pattern, at = a.Search, words
	}
	if pattern == "" {
		return ""
	}
	return fill(pattern, at)
}

func fill(pattern, at string) string {
	var b strings.Builder // the pattern may hold letters such as æ, which servers refuse in an address
	for i := range len(pattern) {
		if c := pattern[i]; c <= ' ' || c > '~' {
			fmt.Fprintf(&b, "%%%02X", c)
		} else {
			b.WriteByte(c)
		}
	}
	return strings.ReplaceAll(b.String(), "{}", strings.ReplaceAll(url.QueryEscape(at), "+", "%20"))
}

// ---- Opening a title that has no page

func (x *listing) bare() string { return strings.TrimPrefix(x.Title, x.Parent+"/") }

func (x *listing) cite() string {
	if x.Place == "" {
		return "[@" + x.Key + "]"
	}
	return "[@" + x.Key + ", " + x.Place + "]"
}

func openListed(s *Server, w http.ResponseWriter, r *http.Request, title string) bool {
	if r.URL.Query().Has("edit") || r.Method != "GET" && r.Method != "HEAD" {
		return false
	}
	x, err := s.item(s.r, title)
	if err != nil || x == nil {
		return false
	}
	d, err := s.whence(x)
	if err != nil {
		fail(w, err)
		return true
	}
	d["Listed"] = x
	s.on(x.Title).html(w, r, "listed", x.bare(), d)
	return true
}

// whence says where the text of a listed title is.
func (s *Server) whence(x *listing) (map[string]any, error) {
	a, err := s.archive(x.Key)
	if err != nil {
		return nil, err
	}
	rec, err := s.record(x.Key)
	if err != nil {
		return nil, err
	}
	d := map[string]any{"X": x, "Archive": a, "Source": sourcePages + x.Key}
	d["Address"] = a.address(x.At)
	if strings.HasPrefix(x.At, "?") {
		d["Unsure"], a.Text = true, ""
		d["Archive"] = a
	}
	if rec != nil {
		line := rec.Says
		if x.Place != "" {
			place, _ := rec.place(x.Place)
			line = strings.TrimSuffix(line, ".") + ", " + place + "."
		}
		if d["Line"], err = s.renderInside(line); err != nil {
			return nil, err
		}
	}
	return d, nil
}

// startOnList is what the editor begins with on a listed title: its heading and where it comes from.
func startOnList(s *Store, title string) string {
	x, err := s.item(s.r, title)
	if err != nil || x == nil {
		return ""
	}
	return "# " + x.bare() + "\n\n" + x.cite() + "\n\n"
}

// listedData gives a page that was on a list the link to its text in the archive, and an overview the titles on lists.
func listedData(s *Server, _ *http.Request, _ *User, page string, d map[string]any) error {
	if o, ok := d["O"].(*overview); ok && page == "overview" {
		rows, err := s.r.Query(listedRow+`where l.topic=(select id from names where name=?) and`+noPage+` limit 21`, fold(o.Topic))
		if err != nil {
			return err
		}
		defer rows.Close()
		var l []listing
		for rows.Next() {
			x, err := scanItem(rows)
			if err != nil {
				return err
			}
			l = append(l, x)
		}
		d["OnLists"] = l
		return rows.Err()
	}
	p, _ := d["P"].(*Page)
	if p == nil || p.ID == 0 || d["Back"] == nil || !strings.Contains(p.Title, "/") {
		return nil
	}
	x, err := s.item(s.r, p.Title)
	if err != nil || x == nil {
		return err
	}
	d["Taken"], err = s.whence(x)
	return err
}

// ---- Taking a text up

func (s *Server) takeUp(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == nil {
		http.Error(w, "Sign in first.", http.StatusForbidden)
		return
	}
	x, err := s.item(s.r, cleanTitle(r.PostFormValue("title")))
	if err == nil && x == nil {
		http.NotFound(w, r)
		return
	}
	var a archive
	if err == nil {
		a, err = s.archive(x.Key)
	}
	if err != nil {
		fail(w, err)
		return
	}
	if p, err := s.find(x.Title); err == nil && !p.Deleted { // somebody was faster
		http.Redirect(w, r, pageURL(p.Title), http.StatusSeeOther)
		return
	}
	if a.NoCopy || a.Text == "" || strings.HasPrefix(x.At, "?") {
		http.Redirect(w, r, pageURL(x.Title)+"?edit", http.StatusSeeOther)
		return
	}
	from := fill(a.Text, x.At)
	text, err := fetchText(r, from)
	if err != nil {
		http.Error(w, "The archive did not give the text: "+err.Error()+". Nothing was saved. You can try again, or copy the text by hand into "+pageURL(x.Title)+"?edit", http.StatusBadGateway)
		return
	}
	show := from
	if a.Article != "" {
		show = a.address(x.At)
	}
	p, _, err := s.save(x.Title, startOnList(s.Store, x.Title)+text, u.Name, "The text as "+show+" has it", 0)
	if err != nil {
		if errors.As(err, new(Refused)) || err == ErrTitle || err == ErrDeleted {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		fail(w, err)
		return
	}
	http.Redirect(w, r, pageURL(p.Title), http.StatusSeeOther)
}

const mostFetched = 2 << 20

var (
	fetching = make(chan bool, 2) // so that the wiki is a quiet guest
	isPublic = func(ip netip.Addr) bool {
		return ip.IsGlobalUnicast() && !ip.IsPrivate() && !sharedNet.Contains(ip)
	}
	sharedNet = netip.MustParsePrefix("100.64.0.0/10")
	fetcher   = &http.Client{Timeout: 20 * time.Second,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) > 3 || r.URL.Scheme != "https" || r.URL.Host != via[0].URL.Host {
				return errors.New("it leads to another place")
			}
			return nil
		},
		Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, MaxIdleConns: 2, IdleConnTimeout: time.Minute, DialContext: (&net.Dialer{Timeout: 8 * time.Second,
			Control: func(_, address string, _ syscall.RawConn) error { // no address inside the server's own network
				if to, err := netip.ParseAddrPort(address); err != nil || !isPublic(to.Addr().Unmap()) && os.Getenv("HTTPS_PROXY") == "" {
					return errors.New("that address is not public")
				}
				return nil
			}}).DialContext}}
	wikiHeading = regexp.MustCompile(`(?m)^(={2,6}) *(.+?) *={2,6}$`)
)

// fetchText reads one text: plain text, Markdown, a web page, or JSON with one of them in a field text, extract or content.
func fetchText(r *http.Request, from string) (string, error) {
	select {
	case fetching <- true:
		defer func() { <-fetching }()
	case <-time.After(10 * time.Second):
		return "", errors.New("too many texts are being fetched just now")
	}
	q, err := http.NewRequestWithContext(r.Context(), "GET", from, nil)
	if err != nil {
		return "", errors.New("its address is not right")
	}
	q.Header.Set("User-Agent", "Naiad wiki")
	a, err := fetcher.Do(q)
	if err != nil {
		return "", errors.New("it can't be reached")
	}
	if n, _ := strconv.Atoi(a.Header.Get("Retry-After")); a.StatusCode == http.StatusTooManyRequests {
		a.Body.Close()
		if n < 1 || n > 5 {
			return "", fmt.Errorf("it is busy and asks to wait %d seconds", map[bool]int{true: n, false: 60}[n > 0])
		}
		time.Sleep(time.Duration(n) * time.Second)
		if a, err = fetcher.Do(q); err != nil {
			return "", errors.New("it can't be reached")
		}
	}
	defer a.Body.Close()
	if a.StatusCode != http.StatusOK {
		return "", fmt.Errorf("it answered %d", a.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(a.Body, mostFetched+1))
	if err != nil {
		return "", errors.New("it broke off")
	}
	if len(b) > mostFetched {
		return "", errors.New("it is over 2 MB")
	}
	kind, _, _ := strings.Cut(a.Header.Get("Content-Type"), ";")
	text := string(b)
	switch kind = strings.TrimSpace(kind); {
	case kind == "text/html" || kind == "application/xhtml+xml":
		if text, err = textOfPage(text); err != nil {
			return "", errors.New("its page can't be read")
		}
	case kind == "application/json" || strings.HasSuffix(kind, "+json"):
		var v any
		if json.Unmarshal(b, &v) != nil {
			return "", errors.New("its answer can't be read")
		}
		if text = textIn(v, 0); strings.HasPrefix(strings.TrimSpace(text), "<") {
			if text, err = textOfPage(text); err != nil {
				return "", errors.New("its page can't be read")
			}
			break
		}
		text = wikiHeading.ReplaceAllStringFunc(text, func(h string) string {
			m := wikiHeading.FindStringSubmatch(h)
			return strings.Repeat("#", len(m[1])) + " " + m[2]
		})
	case !strings.HasPrefix(kind, "text/"):
		return "", errors.New("it sends a file that is not a text")
	}
	if text = strings.TrimSpace(text); text == "" || !utf8.ValidString(text) {
		return "", errors.New("it has no text there")
	}
	return text + "\n", nil
}

// textIn finds the first text in a JSON answer.
func textIn(v any, deep int) string {
	switch v := v.(type) {
	case map[string]any:
		for _, k := range []string{"text", "extract", "content"} {
			if t, ok := v[k].(string); ok && t != "" {
				return t
			}
		}
		var keys []string
		for k := range v {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if t := textIn(v[k], deep+1); t != "" && deep < 8 {
				return t
			}
		}
	case []any:
		for _, x := range v {
			if t := textIn(x, deep+1); t != "" && deep < 8 {
				return t
			}
		}
	}
	return ""
}

// ---- The lists

func listedCommand(s *Server, args []string) error {
	switch {
	case len(args) == 0:
		rows, err := s.r.Query(`select f.parent, f.key, count(l.name) from listed_files f left join listed l on l.file=f.id group by f.id order by f.id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var parent, key string
			var n int
			rows.Scan(&parent, &key, &n)
			fmt.Printf("%9d  %s, from %s\n", n, parent, sourcePages+key)
		}
		return rows.Err()
	case args[0] == "drop" && len(args) == 2:
		n, err := s.dropListed(cleanTitle(args[1]), 0)
		fmt.Println(n, "titles taken out")
		return err
	case args[0] == "load" && len(args) == 4:
		f, err := os.Open(args[3])
		if err != nil {
			return err
		}
		defer f.Close()
		n, left, err := s.loadListed(cleanTitle(args[1]), args[2], f)
		fmt.Println(n, "titles listed under", cleanTitle(args[1]))
		for _, l := range left {
			fmt.Println("left out:", l)
		}
		return err
	}
	return errors.New("use: listed [load PAGE KEY FILE | drop PAGE]")
}

// dropListed takes out the lists of a page but one, a step at a time so that others can save.
func (s *Store) dropListed(parent string, but int64) (n int64, err error) {
	for {
		r, err := s.w.Exec(`delete from listed where name in (select name from listed where file in (select id from listed_files where parent=? and id<>?) limit 5000)`, parent, but)
		if err != nil {
			return n, err
		}
		k, _ := r.RowsAffected()
		if n += k; k == 0 {
			_, err = s.w.Exec(`delete from listed_files where parent=? and id<>?`, parent, but)
			return n, err
		}
	}
}

func (s *Store) loadListed(parent, key string, in io.Reader) (n int, left []string, err error) {
	p, err := s.find(parent)
	if err != nil || p.Deleted {
		return 0, nil, fmt.Errorf("write the page %q first: it is where its contents begin", parent)
	}
	parent = p.Title
	if x, err := s.record(key); err != nil || x == nil {
		return 0, nil, fmt.Errorf("write the page %q first: it says where the texts are", sourcePages+key)
	}
	r, err := s.w.Exec(`insert into listed_files(parent,key,time) values(?,?,?)`, parent, key, time.Now().Unix())
	if err != nil {
		return 0, nil, err
	}
	file, _ := r.LastInsertId()
	lines, seen := bufio.NewScanner(in), map[string]bool{}
	for more := true; more; {
		tx, err := s.w.Begin()
		if err != nil {
			return n, left, err
		}
		for range 5000 {
			if more = lines.Scan(); !more {
				break
			}
			f := append(strings.Split(strings.TrimRight(lines.Text(), "\r\n"), "\t"), "", "")
			t := cleanTitle(f[0])
			name := fold(t)
			if t == "" {
				continue
			}
			if !validTitle(parent+"/"+t) || isContents(t) || seen[name] {
				left = append(left, lines.Text())
				continue
			}
			seen[name] = true
			at := strings.TrimSpace(f[2])
			if at == t {
				at = ""
			}
			id, err := nameID(tx, fold(parent)+"/"+name)
			var topic int64
			if err == nil {
				topic, err = nameID(tx, name)
			}
			if withCapital(name) == t {
				t = ""
			}
			if err == nil {
				_, err = tx.Exec(`insert or replace into listed values(?,?,?,?,?,?)`, id, topic, t, strings.TrimSpace(f[1]), at, file)
			}
			if err != nil {
				tx.Rollback()
				return n, left, err
			}
			n++
		}
		if !more && n > 0 {
			if err = noteParent(tx, parent+"/x"); err != nil {
				tx.Rollback()
				return n, left, err
			}
		}
		if err = tx.Commit(); err != nil {
			return n, left, err
		}
	}
	if err = lines.Err(); err == nil {
		_, err = s.dropListed(parent, file)
	}
	return n, left, err
}
