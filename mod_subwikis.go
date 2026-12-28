//go:build !no_subwikis

package main

import (
	"bufio"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// ---- Subwikis
//
// A subwiki is a group of pages under one name: Britannica/Wheat is the page Wheat of the subwiki
// Britannica. It exists when it has a charter, the page Britannica with a line "kind:" at the top.
// "kind: open" is for pages written here. "kind: published" says that the pages hold texts published
// elsewhere: every edit is a correction of the transcription and keeps the date of the text.
// "kind: view" is for a look at other subwikis, with "draws: Britannica, Encyclopedie" and "before: 1800".
// Older wikis had the charter at subwiki:Britannica, and "kind: source" for published texts.
//
// Pages with the same title in different subwikis are about one topic. /w/Wheat leads to the topic
// when the wiki has no page Wheat outside the subwikis.

const subwikiSchema = `
create table if not exists topics(name integer not null, page integer not null, primary key(name, page)) without rowid;
create index if not exists topics_page on topics(page);
create table if not exists charters(page integer primary key);`

func init() {
	mayCorrect = func(s *Server, u *User, title string) error {
		all, err := s.subwikis()
		if w, _ := within(all, title); w != nil && err == nil {
			err = w.refuses(u)
		}
		return err
	}
	funcs["skip"] = func(n int, t string) string { return t[min(n, len(t)):] }
	leads = subwikiLeads
	placesIn = subwikiPlaces
	insideOf = func(s *Store, page string) string {
		all, err := s.subwikis()
		if w := home(all, page); w != nil && err == nil {
			return w.Name + "/"
		}
		return ""
	}
	suggestOthers = func(s *Store, start, inside string) ([]string, error) {
		rows, err := s.r.Query(`select p.title from names n join pages p on p.name=n.id where n.name>=?1 and n.name<?2 and p.deleted=0
			union all select p.title from names n join topics t on t.name=n.id join pages p on p.id=t.page where n.name>=?1 and n.name<?2 and p.deleted=0 and not (p.title>?3 and p.title<?4) limit 12`,
			start, start+"\U0010FFFF", inside, strings.TrimSuffix(inside, "/")+"0")
		if err != nil {
			return nil, err
		}
		return titlesOf(rows)
	}
	notArticles = `select page from charters`
	oldPrefix["subwiki"], oldCharters = "", moveCharters
	register(Module{Name: "subwikis", Schema: subwikiSchema,
		Index: indexTopic, Exist: topicsExist, Suggest: suggestTopics, Missing: showTopic, Data: subwikiData, View: subwikiView,
		Saved: func(tx *sql.Tx, p *Page, was int64) error {
			all, err := subwikis(tx)
			if err != nil {
				return err
			}
			u := &User{}
			tx.QueryRow(`select u.name, u.admin from users u join revisions r on r.author=u.name where r.id=?`, p.Rev).Scan(&u.Name, &u.Admin)
			w, _ := within(all, p.Title)
			if w != nil && w.View {
				return Refused(w.Shown() + " is a view of other subwikis and has no pages of its own.")
			}
			if w != nil && w.Source {
				if was == 0 && !(u.Admin && mayAdd(p)) {
					return Refused("Pages of " + w.Name + " are only added in bulk, from a source.")
				}
				if err = w.refuses(u); err != nil {
					return err
				}
				if was == 0 {
					return nil
				}
				return keepDate(tx, p.Rev, was)
			}
			is, err := isCharter(tx, p.ID)
			if err != nil {
				return err
			}
			if !is && was != 0 && !strings.Contains(p.Title, "/") { // it may have been one until now
				var b []byte
				if err = tx.QueryRow(`select text from revisions where id=?`, was).Scan(&b); err != nil {
					return err
				}
				old, err := unpack(b)
				if err != nil {
					return err
				}
				is = charterText(p.Title, old)
			}
			if is && !u.Admin {
				return Refused("Only admins can start a subwiki, or change the page that says what it is for. The line \"kind:\" at the top makes a page such a one.")
			}
			if is && strings.IndexFunc(p.Title, func(r rune) bool {
				return r > 126 || !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != ' ' && r != '-'
			}) >= 0 {
				var older bool // one from before this rule stays as it is
				if err = tx.QueryRow(`select exists(select 1 from revisions where page=? and id<?)`, p.ID, p.Rev).Scan(&older); err != nil || !older {
					return Refused("The name of a subwiki has only the letters a to z, digits, spaces and hyphens, because it stands in all addresses. Its full name can follow at the top of its page: \"title: Encyclopédie méthodique\".")
				}
			}
			if is && len(p.Title) == 1 {
				return Refused("A subwiki needs a name of more than one letter: /d/ and /t/ are for collections and tags.")
			}
			return nil
		},
		Renamed: func(tx *sql.Tx, p *Page, old string) error {
			all, err := subwikis(tx)
			if err != nil {
				return err
			}
			for _, t := range []string{old, p.Title} {
				if w, _ := within(all, t); w != nil && w.Source {
					return Refused("The pages of " + w.Name + " keep the titles of their source.")
				}
			}
			is, err := isCharter(tx, p.ID)
			if is && err == nil {
				err = Refused("This page can't be renamed, because its title names the subwiki.")
			}
			return err
		},
		Routes: func(s *Server, m *http.ServeMux) {
			m.HandleFunc("GET /subwikis", s.listSubwikis)
			m.HandleFunc("/{title...}", s.everywhere)
			m.HandleFunc("POST /elsewhere", func(w http.ResponseWriter, r *http.Request) {
				c := &http.Cookie{Name: "elsewhere", Value: "1", Path: "/", MaxAge: 365 * 24 * 3600, SameSite: http.SameSiteLaxMode, HttpOnly: true}
				if r.FormValue("on") != "1" {
					c.MaxAge = -1
				}
				http.SetCookie(w, c)
				http.Redirect(w, r, nextPage(r.FormValue("next")), http.StatusSeeOther)
			})
			m.HandleFunc("GET /subwikis/{name}", s.listSubwiki)
		},
		Usage: `  subwikis FILE ...   move or load versions into the subwikis that a .jsonl or .jsonl.gz file names; needs their charters
  rename-subwiki OLD NEW [LANGUAGE]
                      give all its pages a new first name, and with LANGUAGE (fr) take fr/ out of their titles
`,
		Commands: map[string]func(*Server, []string) error{"subwikis": sortFiles, "rename-subwiki": renameSubwiki}})
}

type Subwiki struct {
	Name     string
	Full     string // its name in full, if the title is a shorter or plainer one: Methodique, Encyclopédie méthodique
	Language string // of its pages, if not English: fr
	Source   bool
	View     bool     // it has no pages of its own, and shows those of others
	Curators []string // who may correct its texts; everyone signed in if empty
	DrawsOn  []string // the subwikis that an overlay puts together
	Before   string   // it takes from them only texts older than this, such as 1800
	Rules    string   // the first paragraph of its charter
	Pages    int
}

// refuses says why someone can't correct a source text.
func (w Subwiki) refuses(u *User) error {
	if !w.Source || len(w.Curators) == 0 || u.Admin || slices.ContainsFunc(w.Curators, func(n string) bool { return strings.EqualFold(n, u.Name) }) {
		return nil
	}
	return Refused("Only its curators can correct the texts of " + w.Name + ". Say in a comment what is wrong.")
}

// Shown is the name that readers see.
func (w Subwiki) Shown() string {
	if w.Full != "" {
		return w.Full
	}
	return w.Name
}

// Charter is the title of the page that says what the subwiki is for.
func (w Subwiki) Charter() string { return w.Name }

// charterText tells whether a page with this title and text makes a subwiki.
func charterText(title, text string) bool {
	head, _ := split(text)
	return !strings.Contains(title, "/") && charterRe.MatchString(head)
}

func isCharter(tx *sql.Tx, page int64) (is bool, err error) {
	err = tx.QueryRow(`select exists(select 1 from charters where page=?)`, page).Scan(&is)
	return
}

// moveCharters says at the top of each charter of an older wiki that it is one. moveNames then gives it its new title.
func moveCharters(tx *sql.Tx) error {
	rows, err := tx.Query(`select p.id, r.text from names n join pages p on p.name=n.id join revisions r on r.id=p.rev where n.name>'subwiki:' and n.name<'subwiki;'`)
	if err != nil {
		return err
	}
	texts := map[int64]string{}
	for rows.Next() {
		var id int64
		var b []byte
		if err = rows.Scan(&id, &b); err != nil {
			return err
		}
		if texts[id], err = unpack(b); err != nil {
			return err
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for id, old := range texts {
		text := newSettings(old)
		if text != old {
			r, err := tx.Exec(`insert into revisions(page,time,author,comment,size,text) values(?,?,'import','New names of settings',?,?)`, id, time.Now().Unix(), len(text), pack(text))
			if err != nil {
				return err
			}
			rev, _ := r.LastInsertId()
			if _, err = tx.Exec(`update pages set rev=? where id=?`, rev, id); err != nil {
				return err
			}
		}
		if _, err = tx.Exec(`insert or ignore into charters values(?)`, id); err != nil {
			return err
		}
	}
	return nil
}

var oldKindRe = regexp.MustCompile(`(?m)^kind:.*\n`)
var oldDrawsRe = regexp.MustCompile(`(?m)^draws on:`)
var oldColumnsRe = regexp.MustCompile(`(?m)^definitions under:[ \t]*(\d+).*$`)
var charterTagRe = regexp.MustCompile(`(?m)^tags:[ \t]*\[?charter\]?[ \t]*\n`)

// newSettings writes the top of an older charter in the words used now.
func newSettings(text string) string {
	head, body := split(text)
	kind := "open"
	if kindRe.MatchString(head) {
		kind = "published"
	} else if viewRe.MatchString(head) {
		kind = "view"
	}
	head = strings.TrimSpace(oldKindRe.ReplaceAllString(head+"\n", ""))
	head = oldColumnsRe.ReplaceAllString(oldDrawsRe.ReplaceAllString(head, "draws:"), "columns: $1")
	head = charterTagRe.ReplaceAllString(head+"\n", "")
	return "---\nkind: " + kind + "\n" + strings.TrimLeft(head, "\n") + "---\n" + strings.TrimLeft(body, "\n")
}

var charterRe = regexp.MustCompile(`(?m)^kind:[ \t]*(published|open|view|source|overlay)[ \t]*$`)
var kindRe = regexp.MustCompile(`(?m)^kind:[ \t]*(published|source)[ \t]*$`)
var viewRe = regexp.MustCompile(`(?m)^kind:[ \t]*(view|overlay)[ \t]*$`)
var curatorsRe = regexp.MustCompile(`(?m)^curators:[ \t]*(.+)$`)
var drawsOnRe = regexp.MustCompile(`(?m)^draws(?: on)?:[ \t]*(.+)$`)
var beforeRe = regexp.MustCompile(`(?m)^before:[ \t]*["']?(\d{4})\b`)

// commaList reads "ann, bob" or [ann, bob] from the line of a charter.
func commaList(m []string) (l []string) {
	if m == nil {
		return
	}
	for _, n := range strings.Split(strings.Trim(strings.TrimSpace(m[1]), "[]"), ",") {
		if n = strings.Trim(n, ` "'`); n != "" {
			l = append(l, n)
		}
	}
	return
}

var fullRe = regexp.MustCompile(`(?m)^title:[ \t]*(.+)$`)
var languageRe = regexp.MustCompile(`(?m)^language:[ \t]*(.+)$`)

func oneSetting(re *regexp.Regexp, head string) string {
	if m := re.FindStringSubmatch(head); m != nil {
		return strings.Trim(m[1], ` "'`)
	}
	return ""
}

type queryer interface {
	Query(string, ...any) (*sql.Rows, error)
}

func subwikis(q queryer) (l []Subwiki, err error) {
	rows, err := q.Query(`select p.title, r.text from ` + charters)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var t string
		var b []byte
		if err = rows.Scan(&t, &b); err != nil {
			return
		}
		w, err := readCharter(t, b)
		if err != nil {
			return nil, err
		}
		l = append(l, w)
	}
	return l, rows.Err()
}

// "cross join" keeps SQLite from starting with all pages.
const charters = `charters c cross join pages p on p.id=c.page cross join names n on n.id=p.name cross join revisions r on r.id=p.rev where p.deleted=0 order by n.name`

func readCharter(title string, packed []byte) (w Subwiki, err error) {
	text, err := unpack(packed)
	if err != nil {
		return
	}
	head, body := split(text)
	w = Subwiki{Name: title, Full: oneSetting(fullRe, head), Language: oneSetting(languageRe, head), Source: kindRe.MatchString(head), View: viewRe.MatchString(head), Rules: lead(body),
		Curators: commaList(curatorsRe.FindStringSubmatch(head)), DrawsOn: commaList(drawsOnRe.FindStringSubmatch(head))}
	if m := beforeRe.FindStringSubmatch(head); m != nil {
		w.Before = m[1]
	}
	return
}

// charterCache keeps the charters that were read last, for each open wiki. Every view needs them. The
// titles and versions are still asked for each time, because a command can change the file meanwhile.
var charterCache sync.Map // *sql.DB to *keptCharters

type keptCharters struct {
	key string
	l   []Subwiki
}

// subwikis is subwikis(s.r), but it reads the charters only when one of them has changed.
func (s *Store) subwikis() ([]Subwiki, error) {
	rows, err := s.r.Query(`select p.title, p.rev from ` + charters)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var key strings.Builder
	for rows.Next() {
		var t string
		var rev int64
		if err = rows.Scan(&t, &rev); err != nil {
			return nil, err
		}
		fmt.Fprintf(&key, "%d %s\n", rev, t)
	}
	if err = rows.Err(); err != nil || key.Len() == 0 {
		return nil, err
	}
	rows.Close()
	if x, ok := charterCache.Load(s.r); ok && x.(*keptCharters).key == key.String() {
		return slices.Clone(x.(*keptCharters).l), nil
	}
	l, err := subwikis(s.r)
	if err == nil {
		charterCache.Store(s.r, &keptCharters{key.String(), slices.Clone(l)})
	}
	return l, err
}

// within finds the subwiki of a page, and the page's title inside it. In a subwiki with "language: fr" the
// title Mort comes back as fr/Mort, because it is not about the same thing as an English title Mort.
func within(all []Subwiki, title string) (*Subwiki, string) {
	for i, w := range all {
		if n := len(w.Name); len(title) > n+1 && title[n] == '/' && strings.EqualFold(title[:n], w.Name) {
			bare := title[n+1:]
			if l := w.Language; l != "" && l != "en" && !folderRe.MatchString(bare) {
				bare = l + "/" + bare
			}
			return &all[i], bare
		}
	}
	return nil, title
}

// home is the subwiki in which a page is read: its own, also for the page that is its landing page.
func home(all []Subwiki, title string) *Subwiki {
	w, _ := within(all, title)
	for i := range all {
		if w == nil && fold(all[i].Name) == fold(title) {
			w = &all[i]
		}
	}
	return w
}

var folderRe = regexp.MustCompile(`^[a-z]{2}/.`)

func subwikiPlaces(s *Store) (func(string) (string, string), func(string) string, error) {
	all, err := s.subwikis()
	return func(title string) (group, lang string) {
			if rest, ok := strings.CutPrefix(title, "d/"); ok {
				if c, _, ok := strings.Cut(rest, "/"); ok {
					return "d/" + c, ""
				}
				return noGroup, ""
			}
			w, bare := within(all, title)
			if group = noGroup; w != nil {
				if group = w.Name; w.View {
					return "", ""
				}
			}
			if lang = "en"; folderRe.MatchString(bare) && languageNamed(bare[:2]) != "" {
				lang = bare[:2]
			}
			return
		}, func(group string) string {
			for _, w := range all {
				if w.Name == group {
					return w.Shown()
				}
			}
			return strings.TrimPrefix(group, "d/")
		}, err
}

// plainBare is a title as it reads inside its subwiki.
func (w *Subwiki) plainBare(bare string) string {
	if w != nil && w.Language != "" {
		return strings.TrimPrefix(bare, w.Language+"/")
	}
	return bare
}

// unaccented writes é as e. A name in a link can be typed either way.
func unaccented(t string) string {
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, norm.NFD.String(t))
}

// renamed gives the title now of a page that a link calls by an older one: Encyclopédie/fr/Mort is
// Encyclopedie/Mort since that subwiki has a plain name and says its language itself.
func renamed(all []Subwiki, title string) string {
	first, rest, inside := strings.Cut(title, "/")
	f := fold(unaccented(first))
	for _, w := range all {
		if f != fold(unaccented(w.Name)) && f != fold(unaccented(w.Full)) {
			continue
		}
		if !inside {
			return w.Name
		}
		if w.Language != "" {
			rest = strings.TrimPrefix(rest, w.Language+"/")
		}
		return w.Name + "/" + rest
	}
	return title
}

func indexTopic(tx *sql.Tx, page int64, title, text string) error {
	if _, err := tx.Exec(`delete from charters where page=?`, page); err != nil {
		return err
	}
	if charterText(title, text) { // its pages may have been here before it
		if _, err := tx.Exec(`insert into charters values(?)`, page); err != nil {
			return err
		}
		f := fold(title) + "/"
		rows, err := tx.Query(`select p.id, p.title from names n join pages p on p.name=n.id where n.name>? and n.name<?`, f, f[:len(f)-1]+"0")
		if err != nil {
			return err
		}
		ids, titles := []int64{}, []string{}
		for rows.Next() {
			var id int64
			var t string
			rows.Scan(&id, &t)
			ids, titles = append(ids, id), append(titles, t[len(f):])
		}
		rows.Close()
		for i := range ids {
			var has bool
			if err = tx.QueryRow(`select exists(select 1 from topics where page=?)`, ids[i]).Scan(&has); err != nil {
				return err
			} else if has {
				continue
			}
			if l := ownLanguage(text); l != "" && l != "en" && !folderRe.MatchString(titles[i]) {
				titles[i] = l + "/" + titles[i]
			}
			if err = addTopic(tx, ids[i], titles[i]); err != nil {
				return err
			}
		}
		return nil
	}
	if _, err := tx.Exec(`delete from topics where page=?`, page); err != nil || !strings.Contains(title, "/") {
		return err
	}
	all, err := subwikis(tx)
	if err != nil {
		return err
	}
	if w, bare := within(all, title); w != nil {
		// Its links count for the pages of its own subwiki.
		if _, err = tx.Exec(`insert or ignore into links(name, page) select n.id, l.page from links l join names o on o.id=l.name join names n on n.name=?1||o.name or ?2<>'' and n.name=?1||substr(o.name,4) and o.name>?2||'/' and o.name<?2||'0' where l.page=?3`, fold(w.Name)+"/", w.Language, page); err != nil {
			return err
		}
		if own := ownLanguage(text); own != "" { // the page is not in the language of its subwiki
			if bare = w.plainBare(bare); own != "en" && !folderRe.MatchString(bare) {
				bare = own + "/" + bare
			}
		}
		return addTopic(tx, page, bare)
	}
	return nil
}

func ownLanguage(text string) string {
	head, _ := split(text)
	return oneSetting(languageRe, head)
}

func addTopic(tx *sql.Tx, page int64, bare string) error {
	n, err := nameID(tx, fold(bare))
	if err == nil {
		_, err = tx.Exec(`insert or ignore into topics values(?,?)`, n, page)
	}
	return err
}

// Topic is a title, folded, with its pages in the subwikis. Main says that there is one outside them too.
type Topic struct {
	Pages []string
	Main  bool
}

// topics finds those of the titles that subwikis have.
func (s *Store) topics(names []string) (map[string]*Topic, error) {
	out := map[string]*Topic{}
	all, err := s.subwikis()
	if err != nil {
		return nil, err
	}
	for len(names) > 0 {
		n := min(len(names), 512)
		in, args := listed(names[:n])
		names = names[n:]
		rows, err := s.r.Query(`select n.name, p.title, exists(select 1 from pages q where q.name=n.id and q.deleted=0) from names n join topics t on t.name=n.id join pages p on p.id=t.page where p.deleted=0 and n.name in (`+in+`) order by p.title`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var name, title string
			var main bool
			rows.Scan(&name, &title, &main)
			if w, _ := within(all, title); w != nil && w.View { // pages from before it was a view
				continue
			}
			if out[name] == nil {
				out[name] = &Topic{Main: main}
			}
			out[name].Pages = append(out[name].Pages, title)
		}
		rows.Close()
	}
	return out, nil
}

func topicsExist(s *Store, names []string, have map[string]bool) error {
	t, err := s.topics(names)
	for n := range t {
		have[n] = true
	}
	return err
}

// subwikiLeads leads a link to the page of the same subwiki, then to a page outside all of them, then to
// the topic, or straight to its page where there is only one.
func subwikiLeads(s *Server, names []string) (map[string]bool, map[string]string, error) {
	exist, err := s.exist(names, "subwikis")
	if err != nil {
		return nil, nil, err
	}
	all, err := s.subwikis()
	if err != nil || len(all) == 0 {
		return exist, nil, err
	}
	home := home(all, s.page)
	out := map[string]string{}
	// Names that a page has under a title a little different: in its own subwiki, or since a renaming.
	other := map[string][]string{} // that title to the names
	for _, n := range names {
		if home != nil && !home.View {
			t := fold(home.Name) + "/" + home.plainBare(n)
			other[t] = append(other[t], n)
		}
		if t := fold(renamed(all, n)); t != n && !exist[n] {
			other[t] = append(other[t], n)
		}
	}
	if len(other) > 0 {
		have, err := s.titled(slices.Collect(maps.Keys(other)))
		if err != nil {
			return nil, nil, err
		}
		for name, title := range have {
			for _, n := range other[name] {
				out[n] = title
			}
		}
	}
	to, err := s.topics(names)
	if err != nil {
		return nil, nil, err
	}
	for n := range out {
		exist[n] = true
	}
	for n := range to {
		exist[n] = true
	}
	for n, x := range to {
		if out[n] != "" {
			continue
		}
		if len(x.Pages) == 1 && !x.Main {
			out[n] = x.Pages[0]
		}
		for _, t := range x.Pages {
			if w, _ := within(all, t); w != nil && home != nil && w.Name == home.Name {
				out[n] = t
			}
		}
	}
	return exist, out, nil
}

// titled gives the titles of the pages that have these names.
func (s *Store) titled(names []string) (map[string]string, error) {
	out := map[string]string{}
	for len(names) > 0 {
		n := min(len(names), 512)
		in, args := listed(names[:n])
		names = names[n:]
		rows, err := s.r.Query(`select n.name, p.title from names n join pages p on p.name=n.id where p.deleted=0 and n.name in (`+in+`) order by p.id desc`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var n, t string
			if err = rows.Scan(&n, &t); err != nil {
				rows.Close()
				return nil, err
			}
			out[n] = t
		}
		rows.Close()
	}
	return out, nil
}

func suggestTopics(s *Store, start string) (out []string, err error) {
	rows, err := s.r.Query(`select n.name, p.title from names n join topics t on t.name=n.id join pages p on p.id=t.page where n.name>=? and n.name<? and p.deleted=0
		and not exists(select 1 from pages q where q.name=n.id and q.deleted=0) order by n.name limit 40`, start, start+"\U0010FFFF")
	if err != nil {
		return
	}
	defer rows.Close()
	last := ""
	for rows.Next() {
		var n, t string
		rows.Scan(&n, &t)
		if n != last {
			out = append(out, t[max(0, len(t)-len(n)):])
		}
		last = n
	}
	return out, rows.Err()
}

// lead gives the first real paragraph of a text, without the lines that say where it comes from.
func lead(body string) string {
	for _, p := range strings.Split(body, "\n\n") {
		var keep []string
		for _, l := range strings.Split(strings.TrimSpace(p), "\n") {
			if l != "" && !strings.ContainsAny(l[:1], "#|>:!") && !(l[0] == '*' && strings.HasSuffix(l, "*")) && !strings.Contains(l, ". Published ") {
				keep = append(keep, l)
			}
		}
		if t := strings.Join(keep, "\n"); t != "" {
			if len(t) > 700 {
				if i := strings.LastIndex(t[:700], ". "); i > 100 {
					t = t[:i+1] + " …"
				}
			}
			return t
		}
	}
	return ""
}

type topicRow struct {
	Subwiki
	Title  string
	Called string // the title there, if it is another one
	Lead   template.HTML
	Years  []string
}

// showTopic answers a title that only subwikis have, which is also what an address from before the subwikis looks like.
func showTopic(s *Server, w http.ResponseWriter, r *http.Request, title string) bool {
	if showInView(s, w, r, title) {
		return true
	}
	q := r.URL.Query()
	if q.Has("edit") || r.Method != "GET" && r.Method != "HEAD" {
		return false
	}
	if all, err := s.subwikis(); err == nil {
		if now := renamed(all, title); fold(now) != fold(title) {
			if p, err := s.find(now); err == nil && !p.Deleted {
				to := pageURL(p.Title)
				if r.URL.RawQuery != "" {
					to += "?" + r.URL.RawQuery
				}
				http.Redirect(w, r, to, http.StatusFound)
				return true
			}
		}
	}
	t, err := s.topics([]string{fold(title)})
	if err != nil || t[fold(title)] == nil {
		return false
	}
	l := t[fold(title)].Pages
	if key := q.Get("rev"); keyRe.MatchString(key) {
		http.Redirect(w, r, "/v/"+url.PathEscape(key), http.StatusFound)
		return true
	}
	if len(l) == 1 {
		to := pageURL(l[0])
		if r.URL.RawQuery != "" {
			to += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, to, http.StatusFound)
		return true
	}
	if q.Has("raw") {
		return false
	}
	http.Redirect(w, r, "/"+strings.ReplaceAll(inPath(title), "%20", "_"), http.StatusFound)
	return true
}

// sameTitle gives the pages that have a title, in all subwikis and outside them, whatever their language.
func (s *Store) sameTitle(all []Subwiki, title string) (l []string, err error) {
	n := fold(title)
	names := []string{n}
	for _, x := range all {
		if k := x.Language + "/" + n; x.Language != "" && x.Language != "en" && !x.View && !slices.Contains(names, k) {
			names = append(names, k)
		}
	}
	if p, err := s.find(title); err == nil && !p.Deleted && n != "index" {
		l = append(l, p.Title)
	}
	t, err := s.topics(names)
	for _, k := range names {
		if x := t[k]; x != nil {
			l = append(l, x.Pages...)
		}
	}
	return
}

// alsoCalled gives the pages in other languages on the same subjects as some names. The module languages has it.
var alsoCalled = func(s *Store, names []string) ([]string, error) { return nil, nil }

// showInView answers an address such as /w/Before_1800/Wheat: what the subwikis that the view draws on say
// about wheat, in their newest texts from before its year.
func showInView(s *Server, w http.ResponseWriter, r *http.Request, title string) bool {
	if q := r.URL.Query(); r.Method != "GET" && r.Method != "HEAD" || q.Has("raw") || q.Has("history") || q.Has("rev") {
		return false
	}
	all, err := s.subwikis()
	view, bare := within(all, title)
	if err != nil || view == nil || !view.View {
		return false
	}
	t, err := s.topics([]string{fold(bare)})
	if err != nil {
		fail(w, err)
		return true
	}
	var titles []string
	if x := t[fold(bare)]; x != nil {
		titles = x.Pages
	}
	more, err := alsoCalled(s.Store, []string{fold(bare)})
	if err != nil {
		fail(w, err)
		return true
	}
	var rows []topicRow
	for _, t := range append(slices.Clone(titles), more...) {
		in, name := within(all, t)
		if in == nil || !slices.ContainsFunc(view.DrawsOn, func(n string) bool { return fold(renamed(all, n)) == fold(in.Name) }) ||
			slices.ContainsFunc(rows, func(x topicRow) bool { return x.Title == t }) {
			continue
		}
		var b []byte
		x := topicRow{Subwiki: *in, Title: t}
		var year string
		err := s.r.QueryRow(`select r.text, substr(r.asof,1,4) from pages p join revisions r on r.page=p.id where p.title=? and p.deleted=0 and r.hidden=0 and r.asof is not null and (?2='' or r.asof<?2) order by r.asof desc, r.id desc limit 1`, t, view.Before).Scan(&b, &year)
		if err == sql.ErrNoRows {
			continue
		}
		var text string
		if err == nil {
			text, err = unpack(b)
		}
		if err == nil {
			_, body := split(text)
			x.Years = []string{year}
			if n := in.plainBare(name); fold(n) != fold(bare) {
				x.Called = n
			}
			x.Lead, err = s.on(t).render(lead(body))
		}
		if err != nil {
			fail(w, err)
			return true
		}
		rows = append(rows, x)
	}
	s.html(w, r, "topic", bare+" · "+view.Shown(), map[string]any{"Topic": bare, "Rows": rows, "View": view})
	return true
}

func (s *Store) years(page int64) (l []string, err error) {
	rows, err := s.r.Query(`select distinct substr(asof,1,4) from revisions where page=? and asof is not null and hidden=0 order by 1`, page)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var y string
		rows.Scan(&y)
		l = append(l, y)
	}
	return l, rows.Err()
}

// subwikiData names the subwiki of a page and where else its topic has a page.
func subwikiData(s *Server, r *http.Request, u *User, page string, d map[string]any) error {
	p, _ := d["P"].(*Page)
	if p == nil {
		if in, _ := d["In"].(string); in != "" {
			if all, err := s.subwikis(); err == nil {
				d["InName"] = home(all, in).Shown()
			}
		}
		return nil
	}
	all, err := s.subwikis()
	if err != nil {
		return err
	}
	in, bare := within(all, p.Title)
	if w := home(all, p.Title); w != nil {
		d["InName"] = w.Shown()
	}
	if in != nil {
		d["Subwiki"], d["Keeps"] = in, in.Source
		d["Fixed"] = in.View || in.Source && (p.ID == 0 || u != nil && in.refuses(u) != nil)
		d["Title"] = in.plainBare(bare) + " · " + in.Shown()
	} else if slices.ContainsFunc(all, func(w Subwiki) bool { return w.Name == p.Title }) {
		d["Charter"] = p.Title
		for _, w := range all {
			if w.Name == p.Title {
				d["CharterName"], d["IsView"] = w.Shown(), w.View
			}
		}
	}
	if page == "view" && fold(p.Title) != "index" { // the front page is not about a subject
		titles, err := s.sameTitle(all, in.plainBare(bare))
		if err != nil {
			return err
		}
		type also struct{ Name, Title string }
		var l []also
		for _, t := range titles {
			if w, _ := within(all, t); t == p.Title {
				continue
			} else if w != nil {
				l = append(l, also{w.Shown(), t})
			} else if !slices.ContainsFunc(all, func(x Subwiki) bool { return x.Name == t }) {
				l = append(l, also{"a page outside the subwikis", t})
			}
		}
		if c, err := r.Cookie("elsewhere"); err == nil && c.Value == "1" {
			d["Elsewhere"] = true
		}
		if d["Topic"] = in.plainBare(bare); d["Elsewhere"] == true || d["Charter"] != nil {
			d["AlsoIn"] = l
		}
		d["SameTitle"] = len(l)
	}
	return nil
}

func subwikiView(s *Server, w http.ResponseWriter, r *http.Request, p *Page, _ int64) bool {
	if showInView(s, w, r, p.Title) {
		return true
	}
	if !r.URL.Query().Has("edit") {
		return false
	}
	if u := s.user(r); u != nil {
		if err := mayCorrect(s, u, p.Title); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return true
		}
	}
	return false
}

func (s *Server) listSubwikis(w http.ResponseWriter, r *http.Request) {
	l, err := s.subwikis()
	type row struct {
		Subwiki
		About template.HTML
	}
	var rows []row
	for _, x := range l {
		f := fold(x.Name)
		if err == nil {
			err = s.r.QueryRow(`select count(*) from names n join pages p on p.name=n.id where n.name>? and n.name<? and p.deleted=0`, f+"/", f+"0").Scan(&x.Pages)
		}
		h, e := s.on(x.Charter()).render(x.Rules)
		err = errors.Join(err, e)
		rows = append(rows, row{x, h})
	}
	if err != nil {
		fail(w, err)
		return
	}
	s.html(w, r, "subwikis", "Subwikis", map[string]any{"Rows": rows})
}

func (s *Server) listSubwiki(w http.ResponseWriter, r *http.Request) {
	all, _ := s.subwikis()
	for _, x := range all {
		if now := renamed(all, r.PathValue("name")); fold(x.Name) == fold(now) && x.View {
			http.Redirect(w, r, pageURL(x.Name), http.StatusFound)
			return
		} else if fold(x.Name) == fold(now) && fold(now) != fold(r.PathValue("name")) {
			http.Redirect(w, r, "/subwikis/"+inPath(x.Name), http.StatusFound)
			return
		}
	}
	after, f := r.URL.Query().Get("after"), fold(r.PathValue("name"))
	const n = 300
	rows, err := s.r.Query(`select p.title, n.name from names n join pages p on p.name=n.id where n.name>? and n.name<? and p.deleted=0 order by n.name limit ?`, max(f+"/", after), f+"0", n)
	if err != nil {
		fail(w, err)
		return
	}
	defer rows.Close()
	var l []string
	next := ""
	for rows.Next() {
		var t string
		rows.Scan(&t, &next)
		l = append(l, t)
	}
	if len(l) < n {
		next = ""
	}
	s.html(w, r, "subwiki", "Pages of "+cleanTitle(r.PathValue("name")), map[string]any{"L": l, "Next": next, "Skip": len(f) + 1})
}

// ---- Moving versions into subwikis

type sorted struct {
	Dated
	Subwiki string `json:"subwiki"`
}

func slugOf(s string) string { return strings.ReplaceAll(fold(s), " ", "-") }

func sortFiles(s *Server, files []string) error {
	if len(files) == 0 {
		return errors.New("name at least one file")
	}
	signal.Ignore(syscall.SIGPIPE) // nobody has to stay and watch
	charters, err := s.subwikis()
	if err != nil {
		return err
	}
	names := map[string]*Subwiki{}
	for i, c := range charters {
		if !c.View {
			names[slugOf(c.Name)] = &charters[i]
		}
	}
	// The texts can be larger than the memory of a small server, so they wait in a file beside the
	// wiki, and only the place of each line is kept here.
	var wiki string
	if err = s.r.QueryRow(`select file from pragma_database_list where name='main'`).Scan(&wiki); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(wiki), ".loading-*")
	if err != nil {
		return err
	}
	defer tmp.Close()
	os.Remove(tmp.Name()) // it goes when the program ends, however that happens
	type line struct{ at, size int64 }
	lines, order := map[string][]line{}, []string{}
	var size, read, end int64
	for _, name := range files {
		i, err := os.Stat(name)
		if err != nil {
			return err
		}
		size += i.Size()
	}
	show := newProgress("Reading the files", size)
	out := bufio.NewWriterSize(tmp, 1<<20)
	take := func(name string) error {
		f, err := os.Open(name)
		if err != nil {
			return err
		}
		defer f.Close()
		var in io.Reader = bufio.NewReaderSize(f, 1<<18)
		if strings.HasSuffix(name, ".gz") {
			if in, err = gzip.NewReader(in); err != nil {
				return err
			}
		}
		for dec, n := json.NewDecoder(in), 1; ; n++ {
			var raw json.RawMessage
			var d sorted
			if err = dec.Decode(&raw); err == io.EOF {
				break
			} else if err == nil {
				err = json.Unmarshal(raw, &d)
			}
			if err != nil {
				return fmt.Errorf("%s, entry %d: %w", name, n, err)
			}
			if names[slugOf(d.Subwiki)] == nil {
				return fmt.Errorf("%s, entry %d: there is no charter for the subwiki %q", name, n, d.Subwiki)
			}
			t := cleanTitle(d.Title)
			if lines[t] == nil {
				order = append(order, t)
			}
			lines[t] = append(lines[t], line{end, int64(len(raw))})
			end += int64(len(raw))
			if _, err = out.Write(raw); err != nil {
				return err
			}
			if n%500 == 0 {
				at, _ := f.Seek(0, io.SeekCurrent)
				show.at(read+at, "")
			}
		}
		at, _ := f.Seek(0, io.SeekCurrent)
		read += at
		return nil
	}
	for _, name := range files {
		if err = take(name); err != nil {
			return err
		}
	}
	if err = out.Flush(); err != nil {
		return err
	}
	show.at(size, "")

	var moved, added int
	var done int64
	show = newProgress("Loading the texts", end)
	for i := 0; i < len(order); i += 1000 {
		tx, err := s.w.Begin()
		if err != nil {
			return err
		}
		for k, t := range order[i:min(i+1000, len(order))] {
			l := make([]sorted, len(lines[t]))
			for j, x := range lines[t] {
				raw := make([]byte, x.size)
				if _, err = tmp.ReadAt(raw, x.at); err == nil {
					err = json.Unmarshal(raw, &l[j])
				}
				if err != nil {
					tx.Rollback()
					return fmt.Errorf("%s: %w", t, err)
				}
				l[j].Title = t
				done += x.size
			}
			m, a, err := sortPage(tx, names, t, l)
			if err != nil {
				tx.Rollback()
				return fmt.Errorf("%s: %w", t, err)
			}
			moved, added = moved+m, added+a
			if k%50 == 0 {
				show.at(done, fmt.Sprintf("%d of %d titles", i+k+1, len(order)))
			}
		}
		if err = tx.Commit(); err != nil {
			return err
		}
	}
	show.at(end, fmt.Sprintf("%d of %d titles", len(order), len(order)))
	fmt.Printf("%d titles: %d versions moved, %d added\n", len(order), moved, added)
	reportClashes()
	return nil
}

// progress shows how far a long command is, and about how long it still takes: one line that changes
// on a terminal, elsewhere a line now and then.
type progress struct {
	what          string
	total         int64
	start, last   time.Time
	step          int64 // the last tenth that got a line
	screen, ended bool
}

func newProgress(what string, total int64) *progress {
	i, err := os.Stdout.Stat()
	p := &progress{what: what, total: max(total, 1), start: time.Now(), screen: err == nil && i.Mode()&os.ModeCharDevice != 0}
	if !p.screen {
		fmt.Println(what + " ...")
	}
	return p
}

func (p *progress) at(done int64, note string) {
	now := time.Now()
	end := done >= p.total
	tenth := done * 10 / p.total
	if p.ended || !end && now.Sub(p.last) < time.Second/4 || !p.screen && !end && tenth == p.step && now.Sub(p.last) < 30*time.Second {
		return
	}
	first := p.last.IsZero()
	p.last, p.step, p.ended = now, tenth, end
	if note != "" {
		note = ", " + note
	}
	spent := now.Sub(p.start)
	switch left := time.Duration(float64(spent) * float64(p.total-done) / float64(max(done, 1))); {
	case end:
		note += ", took " + spent.Round(time.Second).String()
	case spent < 3*time.Second: // too early to tell
	case left < 90*time.Second:
		note += fmt.Sprintf(", about %d seconds left", int(left.Seconds())/5*5+5)
	default:
		note += fmt.Sprintf(", about %d minutes left", int(left.Minutes()+0.5))
	}
	percent := int(done * 100 / p.total)
	if !p.screen {
		if !first || end {
			fmt.Printf("%s: %d%%%s\n", p.what, percent, note)
		}
		return
	}
	fmt.Printf("\r\x1b[K%s [%s%s] %d%%%s", p.what, strings.Repeat("#", percent/5), strings.Repeat(".", 20-percent/5), percent, note)
	if end {
		fmt.Println()
	}
}

// sortPage gives the versions of the page title to the subwikis. The page itself, with its comments,
// goes to the first of them. Versions that no line names, such as later edits, stay at the old title.
func sortPage(tx *sql.Tx, names map[string]*Subwiki, title string, l []sorted) (moved, added int, err error) {
	var old int64
	if err = tx.QueryRow(`select id from pages where title=?`, title).Scan(&old); err != nil && err != sql.ErrNoRows {
		return
	}
	err = nil
	at := map[string]int64{} // subwiki: page
	touched, changed := map[int64]string{}, false
	place := func(sub string) (id int64, err error) {
		if id = at[sub]; id != 0 {
			return
		}
		to := sub + "/" + title
		if !validTitle(to) {
			return 0, ErrTitle
		}
		err = tx.QueryRow(`select id from pages where title=?`, to).Scan(&id)
		if err == sql.ErrNoRows {
			var name int64
			if name, err = nameID(tx, fold(to)); err != nil {
				return
			}
			if old != 0 && len(at) == 0 {
				id, changed = old, true
				_, err = tx.Exec(`update pages set title=?, name=? where id=?`, to, name, id)
				if err == nil {
					for _, m := range modules {
						if m.Renamed != nil && m.Name != "subwikis" && err == nil {
							err = m.Renamed(tx, &Page{ID: id, Title: to}, title)
						}
					}
				}
			} else {
				var r sql.Result
				if r, err = tx.Exec(`insert into pages(title,name,rev) values(?,?,0)`, to, name); err == nil {
					id, err = r.LastInsertId()
				}
			}
		}
		if err == nil {
			at[sub], touched[id] = id, to
		}
		return
	}
	var fresh []sorted
	for _, d := range l {
		d.Subwiki = names[slugOf(d.Subwiki)].Name
		var rev, page int64
		if d.ID != "" {
			if err = tx.QueryRow(`select id, page from revisions where key=?`, d.ID).Scan(&rev, &page); err != nil && err != sql.ErrNoRows {
				return
			}
		}
		err = nil
		if rev == 0 {
			fresh = append(fresh, d)
			continue
		}
		to, e := place(d.Subwiki)
		if e != nil {
			return 0, 0, e
		}
		if to != page {
			if _, err = tx.Exec(`update revisions set page=? where id=?`, to, rev); err != nil {
				return
			}
			changed = true
			moved++
		}
	}
	if id := old; changed && touched[id] != "" { // what nobody named goes back to the old title
		keys := make([]any, 0, len(l)+1)
		keys = append(keys, id)
		for _, d := range l {
			keys = append(keys, d.ID)
		}
		var n int
		where := ` where page=? and key not in (?` + strings.Repeat(",?", len(l)-1) + `)`
		if err = tx.QueryRow(`select count(*) from revisions`+where, keys...).Scan(&n); err != nil {
			return
		}
		if n > 0 {
			name, e := nameID(tx, fold(title))
			if e != nil {
				return 0, 0, e
			}
			r, e := tx.Exec(`insert into pages(title,name,rev) values(?,?,0)`, title, name)
			if e != nil {
				return 0, 0, e
			}
			stay, _ := r.LastInsertId()
			if _, err = tx.Exec(`update revisions set page=`+strconv.FormatInt(stay, 10)+where, keys...); err != nil {
				return
			}
			touched[stay] = title
		}
	}
	for id, t := range touched {
		if !changed {
			break
		}
		if err = refresh(tx, id, t); err != nil {
			return
		}
	}
	for _, d := range fresh {
		d.Title = d.Subwiki + "/" + d.Title
		n, _, e := addDated(tx, d.Dated)
		if e != nil {
			return 0, 0, e
		}
		if n {
			added++
		}
	}
	return
}

// refresh makes the first version in the page's order the current one, after versions came or went.
func refresh(tx *sql.Tx, id int64, title string) error {
	var rev int64
	var b []byte
	if err := tx.QueryRow(`select r.id, r.text from revisions r where page=? and hidden=0 order by `+newest+` limit 1`, id).Scan(&rev, &b); err != nil {
		return err
	}
	text, err := unpack(b)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`update pages set rev=? where id=?`, rev, id); err != nil {
		return err
	}
	if err = unindex(tx, id); err != nil {
		return err
	}
	if err = index(tx, id, title, text); err != nil {
		return err
	}
	for _, m := range modules {
		if m.Under != nil {
			if err = m.Under(tx, id); err != nil {
				return err
			}
		}
	}
	return nil
}

// ---- Plain names

// renameSubwiki gives a subwiki a plain name and takes the folder of its language out of the titles.
// The full name and the language go to the top of its page, so that links with the old titles still lead right.
func renameSubwiki(s *Server, args []string) error {
	if len(args) < 2 || len(args) > 3 {
		return errors.New("give the old name, the new one and, if its pages stand in a folder such as fr/, the language")
	}
	old, name, lang := cleanTitle(args[0]), cleanTitle(args[1]), ""
	if len(args) == 3 {
		if lang = args[2]; len(lang) != 2 {
			return errors.New("a language has two letters, such as fr")
		}
	}
	tx, err := s.w.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	p, err := findIn(tx, old)
	if err != nil {
		return fmt.Errorf("%s: %w", old, err)
	}
	if is, err := isCharter(tx, p.ID); err != nil || !is {
		return fmt.Errorf("%s is not a subwiki", old)
	}
	old = p.Title
	if fold(old) != fold(name) {
		if _, err = findIn(tx, name); err != sql.ErrNoRows {
			return fmt.Errorf("there is a page %s", name)
		}
	}
	var b []byte
	if err = tx.QueryRow(`select text from revisions where id=?`, p.Rev).Scan(&b); err != nil {
		return err
	}
	text, err := unpack(b)
	if err != nil {
		return err
	}
	more := ""
	if head, _ := split(text); name != old && !fullRe.MatchString(head) {
		more = "title: " + old + "\n"
	}
	if lang != "" {
		more += "language: " + lang + "\n"
	}
	text = strings.Replace(text, "---\n", "---\n"+more, 1)

	// All names first: links and lists lead to them by number, so they follow by themselves.
	from, to := fold(old)+"/", fold(name)+"/"
	cut := func(col string) string { // ?1 is what the title begins with, ?2 what it gets instead, ?3 "fr/"
		return `?2 || case when ?3<>'/' and substr(` + col + `, length(?1)+1, 3)=?3 then substr(` + col + `, length(?1)+4) else substr(` + col + `, length(?1)+1) end`
	}
	low, high := from, from[:len(from)-1]+"0"
	rows, err := tx.Query(`select n.id, n.name, `+cut("n.name")+` from names n where n.name>?4 and n.name<?5`, from, to, lang+"/", low, high)
	if err != nil {
		return err
	}
	type row struct {
		id       int64
		was, now string
	}
	var l []row
	for rows.Next() {
		var x row
		if err = rows.Scan(&x.id, &x.was, &x.now); err != nil {
			return err
		}
		if x.was != x.now {
			l = append(l, x)
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, x := range l {
		var taken int64
		if err = tx.QueryRow(`select id from names where name=?`, x.now).Scan(&taken); err == sql.ErrNoRows {
			_, err = tx.Exec(`update names set name=? where id=?`, x.now, x.id)
		} else if err == nil { // only linked until now, or a real clash
			var both bool
			if err = tx.QueryRow(`select exists(select 1 from pages where name=?) and exists(select 1 from pages where name=?)`, taken, x.id).Scan(&both); err == nil && both {
				return fmt.Errorf("%s and %s would have the same title, so nothing was changed", x.was, x.now)
			}
			for _, q := range []string{`insert or ignore into links select ?1, page from links where name=?2`, `delete from links where name=?2 and ?1<>0`, `update pages set name=?1 where name=?2`} {
				if err == nil {
					_, err = tx.Exec(q, taken, x.id)
				}
			}
		}
		if err != nil {
			return err
		}
	}
	r, err := tx.Exec(`update pages set title=`+cut("title")+` where id in (select p.id from names n join pages p on p.name=n.id where n.name>?4 and n.name<?5) and lower(substr(title,1,length(?1)))=lower(?1)`,
		old+"/", name+"/", lang+"/", to, to[:len(to)-1]+"0")
	if err != nil {
		return err
	}
	n, _ := r.RowsAffected()
	if err = retitleRaw(tx, p, name); err != nil {
		return err
	}
	x, err := tx.Exec(`insert into revisions(page,time,author,comment,size,text) values(?,?,'import',?,?,?)`, p.ID, time.Now().Unix(), "Renamed from "+old, len(text), pack(text))
	if err != nil {
		return err
	}
	rev, _ := x.LastInsertId()
	if _, err = tx.Exec(`update pages set rev=? where id=?`, rev, p.ID); err != nil {
		return err
	}
	if err = unindex(tx, p.ID); err != nil {
		return err
	}
	if err = index(tx, p.ID, name, text); err != nil {
		return err
	}
	if err = tx.Commit(); err == nil {
		fmt.Printf("%s is %s now, with %s pages. Links with the old titles still work.\n", old, name, number(int(n)))
	}
	return err
}

func retitleRaw(tx *sql.Tx, p *Page, title string) error {
	n, err := nameID(tx, fold(title))
	if err == nil {
		_, err = tx.Exec(`update pages set title=?, name=? where id=?`, title, n, p.ID)
	}
	return err
}
