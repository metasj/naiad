package main

import (
	"database/sql"
	"errors"
	"fmt"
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
`

type Store struct{ r, w *sql.DB }

type Page struct {
	ID, Name, Rev int64
	Title, Text   string
	Deleted       bool
	Form          url.Values // what came with a save, beside the text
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
	w, err := sql.Open("sqlite3", dsn(path, "&_txlock=immediate", max(2, cacheMB/4)))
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
	if err = (&Store{w, w}).move(true); err != nil {
		return nil, err
	}
	for _, m := range modules {
		if m.Start != nil {
			if err = m.Start(&Store{w, w}); err != nil {
				return nil, err
			}
		}
	}
	if err = (&Store{w, w}).move(false); err != nil {
		return nil, err
	}
	r, err := openReaders(path, cacheMB*3/4, readers)
	return &Store{r, w}, err
}

// move brings the names in an older wiki file up to date: first the titles, which modules read when they
// start, and then what modules themselves have to move.
func (s *Store) move(titles bool) error {
	tx, err := s.w.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if titles {
		if err = oldCharters(tx); err == nil { // it still needs the old names
			err = moveNames(tx)
		}
		if err != nil {
			return err
		}
		return tx.Commit()
	}
	for _, m := range modules {
		if m.Move != nil {
			if err = m.Move(tx); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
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
	return newPrefix(strings.Join(strings.Fields(strings.ReplaceAll(t, "_", " ")), " "))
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

// listed gives the marks and values for "in (...)". It repeats the last name to reach 8, 16, 32 and so on,
// so that there are only a few different queries, which the connections keep.
func listed(names []string) (string, []any) {
	n := 8
	for n < len(names) {
		n *= 2
	}
	args := make([]any, n)
	for i := range args {
		args[i] = names[min(i, len(names)-1)]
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
	linkRe  = regexp.MustCompile(`\[\[([^\]|#\n\\]+)`)
	tagLine = regexp.MustCompile(`(?m)^tags:[ \t]*(.*(?:\n[ \t]*- .*)*)`)
	markup  = regexp.MustCompile(`\[\[[^\[\]|\n]*\||[\[\]*_#|]+`)
)

func split(text string) (head, body string) {
	if strings.HasPrefix(text, "---\n") {
		if i := strings.Index(text[3:], "\n---\n"); i >= 0 {
			return text[4 : 4+i], text[3+i+5:]
		}
	}
	return "", text
}
func tagsOf(text string) (out []string) {
	head, _ := split(text)
	m := tagLine.FindStringSubmatch(head)
	if m == nil {
		return
	}
	seen := map[string]bool{}
	for _, t := range strings.FieldsFunc(strings.ReplaceAll(m[1], "- ", ","), func(r rune) bool { return strings.ContainsRune("[],\n\"'", r) }) {
		if t = cleanTitle(t); t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return
}
func linksOf(text string) (out []string) {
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

// tidy gives a text the form that every stored text has: valid UTF-8, lines that end with \n, and one at the end.
func tidy(text string) string {
	text = strings.ReplaceAll(strings.ToValidUTF8(text, "\uFFFD"), "\r\n", "\n")
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text
}

// save stores a new revision. base is the revision the author started from
// (0 for a new page). If the page moved on since then, the changes are merged.
// A title that differs only in capitals from a page's is that page, as in find.
// form is what else came with the text, for modules.
func (s *Store) save(title, text, author, comment string, base int64, form ...url.Values) (*Page, bool, error) {
	title = cleanTitle(title)
	if !validTitle(title) {
		return nil, false, ErrTitle
	}
	text = tidy(text)
	if err := tooLarge(text); err != nil {
		return nil, false, err
	}
	tx, err := s.w.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	merged, fresh := false, false
	p, err := findIn(tx, title)
	if err == sql.ErrNoRows {
		fresh, p.Title = true, title
		if p.Name, err = nameID(tx, fold(title)); err != nil {
			return nil, false, err
		}
		r, err := tx.Exec(`insert into pages(title,name,rev) values(?,?,0)`, title, p.Name)
		if err != nil {
			return nil, false, err
		}
		p.ID, _ = r.LastInsertId()
	} else if err != nil {
		return nil, false, err
	}
	if p.Deleted {
		return nil, false, ErrDeleted
	}
	if !fresh {
		get := func(rev int64) (string, error) {
			var b []byte
			// Not a hidden version: whether a merge with it succeeds would tell what is in it.
			if err := tx.QueryRow(`select text from revisions where id=? and page=? and (hidden=0 or id=?)`, rev, p.ID, p.Rev).Scan(&b); err != nil {
				return "", err
			}
			return unpack(b)
		}
		now, err := get(p.Rev)
		if err != nil {
			return nil, false, err
		}
		if base != p.Rev && now != text {
			old, err := get(base)
			if err != nil && err != sql.ErrNoRows { // without a version to start from, old is "" and nothing is joined by itself
				return nil, false, err
			}
			if text, err = merge(p.Rev, old, now, text); err != nil {
				return nil, false, err
			}
			if err = tooLarge(text); err != nil {
				return nil, false, err
			}
			merged = true
			if text != "" && !strings.HasSuffix(text, "\n") {
				text += "\n"
			}
		}
		if now == text {
			p.Text = text
			return p, merged, nil
		}
		if err := unindex(tx, p.ID); err != nil {
			return nil, false, err
		}
	}
	r, err := tx.Exec(`insert into revisions(page,time,author,comment,size,text) values(?,?,?,?,?,?)`, p.ID, time.Now().Unix(), author, comment, len(text), pack(text))
	if err != nil {
		return nil, false, err
	}
	was := p.Rev
	p.Rev, _ = r.LastInsertId()
	if _, err = tx.Exec(`update pages set rev=? where id=?`, p.Rev, p.ID); err != nil {
		return nil, false, err
	}
	if err = index(tx, p.ID, p.Title, text); err != nil {
		return nil, false, err
	}
	if p.Text = text; len(form) > 0 {
		p.Form = form[0]
	}
	for _, m := range modules {
		if m.Saved != nil {
			if err = m.Saved(tx, p, was); err != nil {
				return nil, false, err
			}
		}
	}
	return p, merged, tx.Commit()
}

// basicMerge joins two edits of old line by line. rev is the version that holds now.
func basicMerge(rev int64, old, now, mine string) (string, error) {
	if old == "" && now != "" {
		return "", ErrConflict
	}
	m, err := diff3.Merge(strings.NewReader(mine), strings.NewReader(old), strings.NewReader(now), false, "", "")
	if err != nil || m.Conflicts {
		return "", ErrConflict
	}
	var b strings.Builder
	err = copyAll(&b, m.Result)
	return b.String(), err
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
	return tx.Commit()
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
		rows, err := s.r.Query(`select rowid, count(*) over () from (select rowid, bm25(search,8,1) b from search where search match ?1 and (?4='' or exists(select 1 from pages p where p.id=search.rowid and p.title>?4 and p.title<?5)) limit ?2) order by b limit ?3`,
			match, rankCap, limit, inside, strings.TrimSuffix(inside, "/")+"0")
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
	for _, id := range ids {
		var h Hit
		var b []byte
		if e := s.r.QueryRow(`select p.title, r.text from pages p join revisions r on r.id=p.rev where p.id=? and p.deleted=0`, id).Scan(&h.Title, &b); e == nil {
			h.Text, _ = unpack(b)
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
