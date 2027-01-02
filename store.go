package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/epiclabs-io/diff3"
	"github.com/klauspost/compress/zstd"
	_ "github.com/mattn/go-sqlite3"
)

// A title is matched exactly first, then without regard to capitals ("name").
// Every name that is linked or used gets a row in names, so a link to a page
// that does not exist yet costs the same as any other link.
const schema = `
create table if not exists names(id integer primary key, name text not null unique);
create table if not exists pages(id integer primary key, title text not null unique, name integer not null,
  rev integer not null, deleted integer not null default 0);
create index if not exists pages_name on pages(name);
create index if not exists pages_deleted on pages(id) where deleted=1;
create table if not exists revisions(id integer primary key, page integer not null, time integer not null,
  author text not null, comment text not null, size integer not null, text blob not null, hidden integer not null default 0);
create index if not exists revisions_page on revisions(page, id);
create index if not exists revisions_own on revisions(id) where author<>'import';
create table if not exists links(name integer not null, page integer not null, primary key(name, page)) without rowid;
create index if not exists links_page on links(page);
create table if not exists tags(tag text not null, page integer not null, primary key(tag, page)) without rowid;
create index if not exists tags_page on tags(page);
create virtual table if not exists search using fts5(title, body, content='', contentless_delete=1, tokenize="unicode61 remove_diacritics 2");
create table if not exists users(name text primary key, hash text not null, admin integer not null default 0);
create table if not exists moderators(name text primary key) without rowid;
create table if not exists sessions(token text primary key, user text not null, expires integer not null);
create index if not exists sessions_expires on sessions(expires);
`

type Store struct {
	r, w *sql.DB
}

// coldGetRaw resolves a page from mounted cold packs when the cold module is compiled in.
// err distinguishes "not in pack" (ok=false, err=nil) from "could not be read" (err!=nil).
var coldGetRaw = func(s *Store, title string) (canonical, text string, ok bool, err error) {
	return "", "", false, nil
}

// coldGetAllRaw returns raw texts for a title across mounted cold packs (for multi-pack concordance merging).
// When includeRemote is false, HTTP-backed packs are skipped.
var coldGetAllRaw = func(ctx context.Context, s *Store, title string, includeRemote bool) ([]string, error) {
	return nil, nil
}

// coldPrepareSave checks mounted cold packs before a write transaction begins so remote I/O
// never blocks SQLite's sole writer connection. It returns the pack's canonical title and text,
// whether the title exists in a pack, and any read error.
var coldPrepareSave = func(s *Store, title string, needRemote bool) (canonical, text string, found bool, err error) {
	return "", "", false, nil
}

// coldMounted reports whether any cold pack is mounted on s.
var coldMounted = func(s *Store) bool { return false }

// needColdBeforeSave reports whether saving a new page under title needs a remote cold-pack check
// before opening the write transaction (set by mod_subwikis for kind: published subwikis).
var needColdBeforeSave = func(s *Store, title string) bool { return false }

// Unavailable is a temporary refusal (such as an unreachable remote pack); web answers 503.
type Unavailable string

func (e Unavailable) Error() string { return string(e) }

type Page struct {
	ID, Name, Rev int64
	Title, Text   string
	Deleted       bool
	Form          url.Values // what came with a save, beside the text
	FromCold      bool       // true when a new save promotes an existing cold-pack entry
	ColdErr       error      // non-nil when checking the cold pack before save failed
}

var (
	zw, _       = zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault))
	zr, _       = zstd.NewReader(nil)
	ErrConflict = errors.New("Someone else changed the same lines. Your text is still here: copy it, reload, and add your change again.")
	ErrTitle    = errors.New("A title needs 1 to 250 bytes and cannot contain [ ] | # < > or line breaks.")
	ErrDeleted  = errors.New("This page was deleted. A moderator can restore it.")
)

func pack(s string) []byte { return zw.EncodeAll([]byte(s), nil) }
func unpack(b []byte) (string, error) {
	o, err := zr.DecodeAll(b, nil)
	return string(o), err
}

const readers = 8 // connections that read at the same time

// open opens the wiki file. The cache is for all connections together, so that many readers at once
// do not need more memory than one.
func open(path string, cacheMB int) (*Store, error) {
	w, err := sql.Open("sqlite3", dsn(path, "&_txlock=immediate&_stmt_cache_size=40", max(2, cacheMB/4)))
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)
	if _, err = w.Exec(schema); err != nil {
		return nil, err
	}
	for _, m := range modules {
		if _, err = w.Exec(m.Schema); err != nil {
			return nil, err
		}
	}
	for _, m := range modules {
		if m.Start != nil {
			if err = m.Start(&Store{r: w, w: w}); err != nil {
				return nil, err
			}
		}
	}
	if err = catchUp(w); err != nil {
		return nil, err
	}
	r, err := openReaders(path, cacheMB*3/4, readers)
	return &Store{r: r, w: w}, err
}

func (s *Store) Close() error {
	return errors.Join(seenAll(s.w), s.r.Close(), s.w.Close())
}

func dsn(path, extra string, cache int) string {
	return fmt.Sprintf("file:%s?_journal_mode=WAL&_synchronous=NORMAL&_busy_timeout=10000&_cache_size=-%d%s", path, cache*1024, extra)
}

func openReaders(path string, cacheMB, n int) (*sql.DB, error) {
	r, err := sql.Open("sqlite3", dsn(path, "&_query_only=true&_stmt_cache_size=40", max(1, cacheMB/n)))
	if err == nil {
		r.SetMaxOpenConns(n)
		r.SetMaxIdleConns(n)
	}
	return r, err
}

// fold gives the name under which a title is found, whatever its capitals. D:Ream is a page, so its name must
// not read like that of an item.
func fold(t string) string {
	t = cleanTitle(t)
	if l := strings.ToLower(t); !hasShort(l) || hasShort(t) {
		return l
	} else {
		return l[:1] + " " + l[1:]
	}
}

func cleanTitle(t string) string {
	clean := len(t) > 0 && t[0] > ' ' && t[len(t)-1] > ' '
	for i := 0; clean && i < len(t); i++ {
		if c := t[i]; c == '_' || c >= 0x80 || c < ' ' || (c == ' ' && t[i-1] == ' ') {
			clean = false
		}
	}
	if !clean {
		t = strings.Join(strings.Fields(strings.ReplaceAll(t, "_", " ")), " ")
	}
	return newPrefix(t)
}
func validTitle(t string) bool {
	return t != "" && len(t) <= 250 && !strings.ContainsAny(t, "[]|#<>") && strings.IndexFunc(t, unicode.IsControl) < 0
}

const pageCols = `p.id, p.name, p.rev, p.title, p.deleted`

func (s *Store) find(title string) (*Page, error) { return findIn(s.r, title) }

// findIn finds the page a title means. Reading and saving both ask here, so that they always mean the same page.
func findIn(db interface {
	QueryRow(string, ...any) *sql.Row
}, title string) (*Page, error) {
	p := &Page{}
	t := cleanTitle(title)
	err := db.QueryRow(`select `+pageCols+` from pages p where title=?`, t).Scan(&p.ID, &p.Name, &p.Rev, &p.Title, &p.Deleted)
	if err == sql.ErrNoRows {
		err = db.QueryRow(`select `+pageCols+` from pages p where name=(select id from names where name=?) order by deleted, id limit 1`, fold(t)).
			Scan(&p.ID, &p.Name, &p.Rev, &p.Title, &p.Deleted)
	}
	return p, err
}

func (s *Store) text(rev int64) (string, bool, error) {
	var b []byte
	var hidden bool
	if err := s.r.QueryRow(`select text, hidden from revisions where id=?`, rev).Scan(&b, &hidden); err != nil {
		return "", false, err
	}
	t, err := unpack(b)
	return t, hidden, err
}

func (s *Store) load(title string) (*Page, error) {
	p, err := s.find(title)
	if err != nil {
		return p, err
	}
	p.Text, _, err = s.text(p.Rev)
	return p, err
}

// listed gives the marks and values for "in (...)". It repeats the last value to reach 8, 16, 32 and so on,
// so that there are only a few different queries, which the connections keep.
func listed[T any](vals []T) (string, []any) {
	n := 8
	for n < len(vals) {
		n *= 2
	}
	args := make([]any, n)
	for i := range args {
		args[i] = vals[min(i, len(vals)-1)]
	}
	return "?" + strings.Repeat(",?", n-1), args
}

// exist says which of the linked names have a page, with one query. The module named in but is not asked.
func (s *Store) exist(names []string, but ...string) (map[string]bool, error) {
	out, all := map[string]bool{}, names
	for len(names) > 0 {
		n := min(len(names), 512)
		in, args := listed(names[:n])
		names = names[n:]
		rows, err := s.r.Query(`select n.name from names n where n.name in (`+in+`)
			and exists(select 1 from pages p where p.name=n.id and p.deleted=0)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var x string
			rows.Scan(&x)
			out[x] = true
		}
		rows.Close()
	}
	for _, m := range modules {
		if m.Exist != nil && !slices.Contains(but, m.Name) {
			if err := m.Exist(s, all, out); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

var (
	linkRe  = regexp.MustCompile(`\[\[([^\[\]|#\n\\]+)(?:\\?#[^|\n]*?)?(?:\\?\|[^\n]*?)?\]\]`)
	tagLine = regexp.MustCompile(`(?m)^tags:[ \t]*(.*(?:\n[ \t]*- .*)*)`)
	markup  = regexp.MustCompile(`\[\[[^\[\]|\n]*\||[\[\]*_#|]+`)
)

func split(text string) (head, body string) {
	s := strings.TrimPrefix(text, "\uFEFF")
	first, rest, ok := strings.Cut(s, "\n")
	if !ok || strings.TrimRight(first, " \t") != "---" {
		return "", text
	}
	for pos := 0; pos < len(rest); {
		nl := strings.IndexByte(rest[pos:], '\n')
		if nl < 0 {
			break
		}
		end := pos + nl
		if strings.TrimRight(rest[pos:end], " \t") == "---" {
			return strings.TrimSuffix(rest[:pos], "\n"), rest[end+1:]
		}
		pos = end + 1
	}
	return "", text
}

func unquoteTag(s string) string {
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}

func splitTags(s string) (out []string) {
	for i, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if i > 0 {
			if line = strings.TrimSpace(strings.TrimPrefix(line, "-")); line != "" {
				out = append(out, unquoteTag(line))
			}
			continue
		}
		if strings.HasPrefix(line, "[") {
			line, _, _ = strings.Cut(line[1:], "] #") // what follows is a comment
			line = strings.TrimSuffix(line, "]")
		}
		for line != "" {
			if line = strings.TrimSpace(line); line == "" {
				break
			}
			if q := line[0]; q == '"' || q == '\'' {
				if end := strings.IndexByte(line[1:], q); end >= 0 {
					out = append(out, line[1:1+end])
					_, line, _ = strings.Cut(line[2+end:], ",")
					continue
				}
			}
			var item string
			item, line, _ = strings.Cut(line, ",")
			out = append(out, unquoteTag(strings.TrimSpace(item)))
		}
	}
	return
}

func tagsOf(text string) (out []string) {
	head, _ := split(text)
	m := tagLine.FindStringSubmatch(head)
	if m == nil {
		return
	}
	seen := map[string]bool{}
	for _, t := range splitTags(m[1]) {
		if t = cleanTitle(t); t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return
}

// fence tracks an open Markdown fenced code block across lines.
type fence struct {
	ch byte
	n  int
}

func (f *fence) step(line string) bool {
	s := line
	for range 3 {
		if !strings.HasPrefix(s, " ") {
			break
		}
		s = s[1:]
	}
	if len(s) >= 3 && (s[0] == '`' || s[0] == '~') {
		c, k := s[0], runLen(s, 0, s[0])
		if rest := s[k:]; k >= 3 {
			if f.ch == 0 && (c == '~' || !strings.ContainsRune(rest, '`')) {
				f.ch, f.n = c, k
				return true
			}
			if c == f.ch && k >= f.n && strings.TrimSpace(rest) == "" {
				*f = fence{}
				return true
			}
		}
	}
	return f.ch != 0
}

func runLen(s string, i int, c byte) int {
	k := 0
	for i+k < len(s) && s[i+k] == c {
		k++
	}
	return k
}

// stripCode removes code, so that examples in it don't count as links.
func stripCode(body string) string {
	if !strings.ContainsAny(body, "`~") {
		return body
	}
	var b strings.Builder
	var f fence
	for line := range strings.Lines(body) {
		if !f.step(line) {
			b.WriteString(line)
		}
	}
	return codeSpan.ReplaceAllString(b.String(), " ")
}

var codeSpan = regexp.MustCompile("``[^\n]+?``|`[^`\n]+`")

func linksOf(text string) (out []string) {
	if !strings.Contains(text, "[[") {
		return nil
	}
	// Picture pages name their work, plate and article in the properties at the top.
	head, body := split(text)
	return linksIn(head + "\n" + stripCode(body))
}

// linksIn lists the pages that a text names in [[ ]], also inside code.
func linksIn(text string) (out []string) {
	seen := map[string]bool{}
	for _, m := range linkRe.FindAllStringSubmatch(text, -1) {
		if n := fold(m[1]); n != "" && len(n) <= 250 && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return
}
func plain(text string) string {
	_, b := split(text)
	return markup.ReplaceAllString(b, " ")
}

func scanTitles(rows *sql.Rows, err error) (out []string, last int64, e error) {
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var t string
		rows.Scan(&last, &t)
		out = append(out, t)
	}
	return out, last, rows.Err()
}

func nameID(tx *sql.Tx, name string) (id int64, err error) {
	err = tx.QueryRow(`select id from names where name=?`, name).Scan(&id)
	if err == sql.ErrNoRows {
		var r sql.Result
		if r, err = tx.Exec(`insert into names(name) values(?)`, name); err == nil {
			id, err = r.LastInsertId()
		}
	}
	return
}

func unindex(tx *sql.Tx, id int64) error {
	for _, q := range []string{`delete from links where page=?`, `delete from tags where page=?`, `delete from search where rowid=?`} {
		if _, err := tx.Exec(q, id); err != nil {
			return err
		}
	}
	return nil
}
func index(tx *sql.Tx, id int64, title, text string) error {
	for _, l := range linksOf(text) {
		n, err := nameID(tx, l)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(`insert or ignore into links values(?,?)`, n, id); err != nil {
			return err
		}
	}
	for _, t := range tagsOf(text) {
		if _, err := tx.Exec(`insert or ignore into tags values(?,?)`, fold(t), id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`insert into search(rowid,title,body) values(?,?,?)`, id, title, plain(text)); err != nil {
		return err
	}
	for _, m := range modules {
		if m.Index != nil {
			if err := m.Index(tx, id, title, text); err != nil {
				return err
			}
		}
	}
	return nil
}

// tidy gives a text the form that every stored text has: valid UTF-8 without BOM, lines that end with \n, and one at the end.
func tidy(text string) string {
	text = strings.TrimPrefix(strings.ToValidUTF8(text, "\uFFFD"), "\uFEFF")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	if head, body := split(text); head != "" || (strings.HasPrefix(text, "---") && body != text) {
		if head == "" {
			text = "---\n---\n" + body
		} else {
			text = "---\n" + head + "\n---\n" + body
		}
	}
	return text
}

func (s *Store) baseText(pageID, curRev, rev int64) (string, error) {
	var b []byte
	// Not a hidden version: whether a merge with it succeeds would tell what is in it.
	if err := s.r.QueryRow(`select text from revisions where id=? and page=? and (hidden=0 or id=?)`, rev, pageID, curRev).Scan(&b); err != nil {
		return "", err
	}
	return unpack(b)
}

// save stores a new revision. base is the revision the author started from
// (0 for a new page). If the page moved on since then, the changes are merged.
// A title that differs only in capitals from a page's is that page, as in find.
// form is what else came with the text, for modules.
func (s *Store) save(title, text, author, comment string, base int64, form ...url.Values) (p *Page, merged bool, err error) {
	title, text = cleanTitle(title), tidy(text)
	if !validTitle(title) {
		return nil, false, ErrTitle
	}
	if err = tooLarge(text); err != nil {
		return nil, false, err
	}
	var fromCold bool
	var coldText string
	var coldErr error
	if coldMounted(s) {
		if _, ferr := s.find(title); ferr == sql.ErrNoRows {
			canon, packed, found, cerr := coldPrepareSave(s, title, needColdBeforeSave(s, title))
			if cerr != nil {
				coldErr = cerr
			} else if found {
				if canon != "" {
					title = canon
				}
				fromCold, coldText = true, packed
			}
		}
	}
	tx, err := s.w.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	// Not a hidden version: whether a merge with it succeeds would tell what is in it.
	version := func(rev int64) (string, error) {
		var b []byte
		if err := tx.QueryRow(`select text from revisions where id=? and page=? and (hidden=0 or id=?)`, rev, p.ID, p.Rev).Scan(&b); err != nil {
			return "", err
		}
		return unpack(b)
	}
	if p, err = findIn(tx, title); err == nil {
		if p.Deleted {
			return nil, false, ErrDeleted
		}
		now, err := version(p.Rev)
		if err != nil {
			return nil, false, err
		}
		if base != p.Rev && now != text {
			old, err := version(base)
			if err != nil && err != sql.ErrNoRows { // without a base, the hook merge says what clashes
				return nil, false, ErrConflict
			}
			if text, err = merge(p.Rev, old, now, text); err != nil {
				return nil, false, err
			}
			text, merged = tidy(text), true
			if err = tooLarge(text); err != nil {
				return nil, false, err
			}
		}
		if now == text {
			p.Text = text
			return p, merged, nil
		}
	} else if err != sql.ErrNoRows {
		return nil, false, err
	}
	// The archive's text becomes the first version, so that history, undo and a clean-up after
	// a vandal have it to go back to.
	if fromCold && p.ID == 0 {
		if err = store(tx, p, title, coldText, "import", "From the archive"); err != nil {
			return nil, false, err
		}
	}
	was := p.Rev
	if err = store(tx, p, title, text, author, comment); err != nil {
		return nil, false, err
	}
	if len(form) > 0 {
		p.Form = form[0]
	}
	p.FromCold = fromCold
	p.ColdErr = coldErr
	for _, m := range modules {
		if m.Saved != nil {
			if err = m.Saved(tx, p, was); err != nil {
				return nil, false, err
			}
		}
	}
	return p, merged, tx.Commit()
}

// basicMerge joins two edits of old line by line. rev is the version that holds now. Very long ones that differ everywhere
// would take seconds, in which nobody else could save.
func basicMerge(rev int64, old, now, mine string) (string, error) {
	if tooManyLines(old, now, mine) || old == "" && now != "" {
		return "", ErrConflict
	}
	m, err := diff3.MergeWithOptions(strings.NewReader(mine), strings.NewReader(old), strings.NewReader(now), diff3.MergeOptions{Algorithm: diff3.DiffAlgorithmMyers, ExcludeFalseConflicts: true})
	if err != nil || m.Conflicts {
		return "", ErrConflict
	}
	b, err := io.ReadAll(m.Result)
	return string(b), err
}

func tooManyLines(texts ...string) bool {
	return slices.ContainsFunc(texts, func(t string) bool { return strings.Count(t, "\n") > mostMerged })
}

// store writes a new version of p, which is a new page if it has no number yet.
func store(tx *sql.Tx, p *Page, title, text, author, comment string) (err error) {
	if p.ID == 0 {
		if p.Name, err = nameID(tx, fold(title)); err != nil {
			return err
		}
		r, err := tx.Exec(`insert into pages(title,name,rev) values(?,?,0)`, title, p.Name)
		if err != nil {
			return err
		}
		p.Title = title
		p.ID, _ = r.LastInsertId()
	} else if err = unindex(tx, p.ID); err != nil {
		return err
	}
	r, err := tx.Exec(`insert into revisions(page,time,author,comment,size,text) values(?,?,?,?,?,?)`, p.ID, time.Now().Unix(), author, comment, len(text), pack(text))
	if err != nil {
		return err
	}
	p.Rev, _ = r.LastInsertId()
	if _, err = tx.Exec(`update pages set rev=?, deleted=0 where id=?`, p.Rev, p.ID); err != nil {
		return err
	}
	p.Text = text
	return index(tx, p.ID, p.Title, text)
}

// basicSigned gives the name to show for a version, and its day unless the name says when.
func basicSigned(s *Store, rev int64) (name, day string) {
	var t int64
	if s.r.QueryRow(`select author, time from revisions where id=?`, rev).Scan(&name, &t); name == "import" {
		name = "Imported"
	}
	return name, time.Unix(t, 0).UTC().Format("2 January 2006")
}

// setDeleted hides a page from everyone but moderators, or brings it back.
func (s *Store) setDeleted(p *Page, del bool) error {
	tx, err := s.w.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`update pages set deleted=? where id=?`, del, p.ID); err != nil {
		return err
	}
	if err = unindex(tx, p.ID); err != nil {
		return err
	}
	if !del {
		var b []byte
		if err = tx.QueryRow(`select r.text from pages p join revisions r on r.id=p.rev where p.id=?`, p.ID).Scan(&b); err != nil {
			return err
		}
		text, err := unpack(b)
		if err != nil {
			return err
		}
		if err = index(tx, p.ID, p.Title, text); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if del {
		for _, m := range modules {
			if m.Deleted != nil {
				m.Deleted(s, p)
			}
		}
	}
	return nil
}

// ftsQuery turns what someone typed into a safe search: words are all
// required, "quoted text" is a phrase, and a trailing * matches beginnings.
func ftsQuery(q string) string {
	var out []string
	for i, part := range strings.Split(q, `"`) {
		words := strings.FieldsFunc(part, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r) && r != '*'
		})
		if i%2 == 1 && len(words) > 0 {
			out = append(out, `"`+strings.ReplaceAll(strings.Join(words, " "), "*", "")+`"`)
			continue
		}
		for _, w := range words {
			star := strings.HasSuffix(w, "*") && len(w) > 3
			if w = strings.ReplaceAll(w, "*", ""); w == "" {
				continue
			}
			w = `"` + w + `"`
			if star {
				w += "*"
			}
			out = append(out, w)
		}
	}
	return strings.Join(out, " ")
}

const rankCap = 20000 // at most this many matches are ranked, so common words stay fast

type Hit struct{ Title, Text string }

// search ranks pages with the words in the title first, then pages with them in the text.
func (s *Store) search(q string, limit int, inside string) (hits []Hit, n int, err error) {
	m := ftsQuery(q)
	if m == "" {
		return
	}
	ids, seen := []int64{}, map[int64]bool{}
	run := func(match string, count bool) error {
		query := `select rowid, 0 from (select rowid, bm25(search,8,1) b from search where search match ?1 and (?4='' or exists(select 1 from pages p where p.id=search.rowid and p.title>?4 and p.title<?5)) limit ?2) order by b limit ?3`
		if count {
			query = `select rowid, count(*) over () from (select rowid, bm25(search,8,1) b from search where search match ?1 and (?4='' or exists(select 1 from pages p where p.id=search.rowid and p.title>?4 and p.title<?5)) limit ?2) order by b limit ?3`
		}
		rows, err := s.r.Query(query, match, rankCap, limit, inside, strings.TrimSuffix(inside, "/")+"0")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var c int
			rows.Scan(&id, &c)
			if count {
				n = c
			}
			if !seen[id] && len(ids) < limit {
				seen[id] = true
				ids = append(ids, id)
			}
		}
		return rows.Err()
	}
	if p, e := s.find(inside + q); e == nil && !p.Deleted {
		seen[p.ID] = true
		ids = append(ids, p.ID)
	}
	if err = run("title : ("+m+")", false); err == nil {
		err = run(m, true)
	}
	if err != nil || len(ids) == 0 {
		return
	}
	in, args := listed(ids)
	rows, e := s.r.Query(`select p.id, p.title, r.text from pages p join revisions r on r.id=p.rev where p.id in (`+in+`) and p.deleted=0`, args...)
	if e != nil {
		return nil, 0, e
	}
	defer rows.Close()
	byID := make(map[int64]Hit, len(ids))
	for rows.Next() {
		var id int64
		var h Hit
		var b []byte
		if rows.Scan(&id, &h.Title, &b) == nil {
			h.Text, _ = unpack(b)
			byID[id] = h
		}
	}
	for _, id := range ids {
		if h, ok := byID[id]; ok {
			hits = append(hits, h)
		}
	}
	return
}

// suggest lists titles that begin with q, from the index of names.
// Inside a subwiki its own come first, by their bare names; those of others have their full titles.
func (s *Store) suggest(q, inside string) ([]string, error) {
	f := fold(q)
	out := []string{}
	if f == "" {
		return out, nil
	}
	if inside != "" {
		rows, err := s.r.Query(`select p.title from names n join pages p on p.name=n.id where n.name>=? and n.name<? and p.deleted=0 order by n.name limit 12`, fold(inside)+f, fold(inside)+f+"\U0010FFFF")
		if err != nil {
			return nil, err
		}
		if out, err = titlesOf(rows); err != nil {
			return nil, err
		}
		for i := range out {
			out[i] = strings.TrimPrefix(out[i], inside)
		}
		l, err := suggestOthers(s, f, inside)
		out = append(out, l...)
		return out[:min(len(out), 12)], err
	}
	rows, err := s.r.Query(`select p.title from names n join pages p on p.name=n.id where n.name>=? and n.name<? and p.deleted=0 order by n.name limit 12`, f, f+"\U0010FFFF")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var t string
		rows.Scan(&t)
		out = append(out, t)
	}
	for _, m := range modules {
		if m.Suggest != nil && err == nil && len(out) < 12 {
			var l []string
			l, err = m.Suggest(s, f)
			out = append(out, l...)
		}
	}
	return out[:min(len(out), 12)], errors.Join(err, rows.Err())
}

func titlesOf(rows *sql.Rows) ([]string, error) {
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
