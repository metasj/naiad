//go:build !no_join

package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/crypto/bcrypt"
)

// ---- Visitors make their own accounts
//
// An account needs a name and a password. For its first day and its first ten edits it has limits,
// which keep a program from filling the wiki. Addresses are counted in memory only. An admin can
// lift the limits of an account, or block it.

const joinSchema = `
create table if not exists joined(name text primary key, made integer not null default 0, state text not null default '') without rowid;
create index if not exists revisions_author on revisions(author, time) where author<>'import';
insert or ignore into moderators select name from joined where state='moderator'; -- as older versions kept them
update joined set state='trusted' where state='moderator';`

const (
	newFor      = 24 * time.Hour // an account is new until it is this old
	newEdits    = 10             // and has made this many edits
	newSends    = 30             // saves, comments and uploads an hour, while new
	newPages    = 5              // new pages an hour, while new
	newFiles    = 5              // uploads an hour, while new
	newBytes    = 300 << 10      // the most that one save or preview may hold, while new
	newLinks    = 3              // links to other sites added by one edit, while new
	perAddress  = 3              // accounts a day from one address
	perDay      = 300            // accounts a day in all
	minPassword = 8
)

// Things a module can do in place of the basic version.
var (
	afterJoin = func(next string) string { return next }          // where a new account goes first; next is the page it came from
	distrust  = func(s *Server, name string) error { return nil } // hold: the account's next edits wait for a review
	noted     = func(s *Server, name string) string { return "" } // what moderators should know about an account
)

func init() {
	isFreshAccount = func(r *sql.DB, name string) bool {
		_, fresh := accountState(r, name)
		return fresh
	}
	livePushChecks = append(livePushChecks, joinLiveCheck)
	register(Module{Name: "join", Schema: joinSchema, Guard: joinGuard, Saved: joinSaved,
		Routes: func(s *Server, m *http.ServeMux) {
			m.HandleFunc("GET /s/join", s.join)
			m.HandleFunc("POST /s/join", s.join)
			m.HandleFunc("GET /s/accounts", s.accounts)
			m.HandleFunc("POST /s/accounts", s.changeAccount)
			m.HandleFunc("GET /s/edits/{name}", s.editsOf)
		}})
}

// counter counts events by name in a stretch of time. It lives in memory only.
type counter struct {
	sync.Mutex
	n     map[string]int
	since time.Time
	every time.Duration
}

func (c *counter) add(name string) int {
	c.Lock()
	defer c.Unlock()
	if time.Since(c.since) > c.every || len(c.n) > 100000 {
		c.n, c.since = map[string]int{}, time.Now()
	}
	c.n[name]++
	return c.n[name]
}

func (c *counter) get(name string) int {
	c.Lock()
	defer c.Unlock()
	if time.Since(c.since) > c.every {
		return 0
	}
	return c.n[name]
}

var joins, sends = &counter{every: 24 * time.Hour}, &counter{every: time.Hour}

// accountState says whether an account is blocked, and whether the limits for new ones hold for it.
func accountState(q interface {
	QueryRow(string, ...any) *sql.Row
}, name string) (blocked, fresh bool) {
	var made int64
	var state string
	if q.QueryRow(`select made, case when state='' and name in moderators then 'trusted' else state end from joined where name=?`, name).Scan(&made, &state) != nil {
		return false, false // an admin made it
	}
	if state != "" || made == 0 {
		return state == "blocked", false
	}
	if time.Since(time.Unix(made, 0)) < newFor {
		return false, true
	}
	var n int
	q.QueryRow(`select count(*) from (select 1 from revisions where author=? and author<>'import' and hidden=0 limit ?)`, name, newEdits).Scan(&n)
	return false, n < newEdits
}

func joinGuard(s *Server, r *http.Request, u *User) error {
	if u == nil || u.Moderator || r.URL.Path == "/s/logout" || r.URL.Path == "/s/login" {
		return nil
	}
	blocked, fresh := accountState(s.r, u.Name)
	if blocked {
		return Refused("An admin has blocked this account, so it can only read.")
	}
	isUploadStart := r.URL.Path == "/s/upload" || r.URL.Path == "/s/uploads"
	isUploadChunk := strings.HasPrefix(r.URL.Path, "/s/uploads/")
	if fresh && !isUploadStart && !isUploadChunk && (r.ContentLength < 0 || r.ContentLength > newBytes) {
		return Refused("A new account can send pages of up to " + strconv.Itoa(newBytes>>10) + " KB. Your text is still here: make it shorter, or ask an admin to lift the limits.")
	}
	if !fresh || isUploadChunk || r.URL.Path == "/s/preview" || r.URL.Path == "/s/exists" || r.URL.Path == "/s/welcome" || strings.HasPrefix(r.URL.Path, "/s/draft/") || r.URL.Path == "/s/live/push" || r.URL.Path == "/s/live/cursor" {
		return nil
	}
	if sends.add(u.Name) > newSends {
		return Refused("Not saved: a new account can save and comment " + strconv.Itoa(newSends) + " times an hour. Your text is still here, so try again later.")
	}
	if isUploadStart && sends.add(u.Name+" files") > newFiles {
		return Refused("A new account can upload " + strconv.Itoa(newFiles) + " files an hour. Please try again later.")
	}
	return nil
}

var vouched sync.Map // names of new accounts with an edit that others have just approved, so that the limits below don't hold for it

var elsewhere = regexp.MustCompile(`(?i)\bhttps?://[^\s)\]>"]+`)

func joinSaved(tx *sql.Tx, p *Page, was int64) error {
	var author, now string
	var b []byte
	if err := tx.QueryRow(`select author, text from revisions where id=?`, p.Rev).Scan(&author, &b); err != nil {
		return err
	}
	if _, fresh := accountState(tx, author); !fresh {
		return nil
	}
	if _, ok := vouched.Load(author); ok {
		return nil
	}
	now, err := unpack(b)
	if err != nil {
		return err
	}
	had := map[string]bool{}
	if was != 0 {
		if err = tx.QueryRow(`select text from revisions where id=?`, was).Scan(&b); err != nil {
			return err
		}
		old, err := unpack(b)
		if err != nil {
			return err
		}
		for _, l := range elsewhere.FindAllString(old, -1) {
			had[l] = true
		}
	} else {
		var n int
		if err = tx.QueryRow(`select count(*) from revisions r where author=? and author<>'import' and time>? and not exists(select 1 from revisions x where x.page=r.page and x.id<r.id)`, author, time.Now().Add(-time.Hour).Unix()).Scan(&n); err != nil {
			return err
		}
		if n > newPages {
			return Refused("Not saved: a new account can start " + strconv.Itoa(newPages) + " pages an hour. Your text is still here, so try again later.")
		}
	}
	added := 0
	for _, l := range elsewhere.FindAllString(now, -1) {
		if !had[l] {
			had[l] = true
			added++
		}
	}
	if added > newLinks {
		return Refused("Not saved: a new account can add " + strconv.Itoa(newLinks) + " links to other sites in one edit. Take some out and save again.")
	}
	return nil
}

// joinLiveCheck enforces the same blocked/size/external-link limits on a live scratchpad push
// that joinGuard and joinSaved enforce on an ordinary page save.
func joinLiveCheck(s *Server, u *User, _ string, baseText, nextText string) error {
	if u == nil || u.Moderator {
		return nil
	}
	blocked, fresh := accountState(s.r, u.Name)
	if blocked {
		return Refused("An admin has blocked this account, so it can only read.")
	}
	if !fresh {
		return nil
	}
	if len(nextText) > newBytes {
		return Refused("A new account can send pages of up to " + strconv.Itoa(newBytes>>10) + " KB. Your text is still here: make it shorter, or ask an admin to lift the limits.")
	}
	had := map[string]bool{}
	for _, l := range elsewhere.FindAllString(baseText, -1) {
		had[l] = true
	}
	added := 0
	for _, l := range elsewhere.FindAllString(nextText, -1) {
		if !had[l] {
			had[l] = true
			added++
		}
	}
	if added > newLinks {
		return Refused("Not saved: a new account can add " + strconv.Itoa(newLinks) + " links to other sites in one edit. Take some out and try again.")
	}
	return nil
}

// ---- The form

var joinKey = func() []byte { b := make([]byte, 32); rand.Read(b); return b }()

// stamp says when a form was shown, so that an answer within two seconds can be told apart: that is a program.
func stamp(t int64) string {
	m := hmac.New(sha256.New, joinKey)
	s := strconv.FormatInt(t, 10)
	m.Write([]byte(s))
	return s + "." + hex.EncodeToString(m.Sum(nil)[:12])
}

func stampAge(s string) (time.Duration, bool) {
	a, _, _ := strings.Cut(s, ".")
	t, err := strconv.ParseInt(a, 10, 64)
	return time.Since(time.Unix(t, 0)), err == nil && hmac.Equal([]byte(stamp(t)), []byte(s))
}

var reserved = map[string]bool{"import": true, "admin": true, "administrator": true, "moderator": true, "system": true, "naiad": true, "claude": true, "anthropic": true, "anonymous": true, "editor": true}

// goodName says what is wrong with a name, if anything is.
func goodName(s *Store, name string) error {
	n := 0
	scripts := map[*unicode.RangeTable]bool{}
	for _, c := range name {
		n++
		if !unicode.IsLetter(c) && !unicode.IsMark(c) && !unicode.IsDigit(c) && !strings.ContainsRune(" -_.'", c) {
			return errors.New("A name has letters, digits, spaces and - _ . ' only.")
		}
		for _, t := range []*unicode.RangeTable{unicode.Latin, unicode.Cyrillic, unicode.Greek} {
			if unicode.Is(t, c) {
				scripts[t] = true
			}
		}
	}
	first := []rune(name + " ")[0]
	if n < 2 || n > 40 || !unicode.IsLetter(first) && !unicode.IsDigit(first) {
		return errors.New("A name has 2 to 40 characters and starts with a letter or a digit.")
	}
	if len(scripts) > 1 {
		return errors.New("Please write the name in one alphabet, so that nobody can take it for another one.")
	}
	taken := reserved[fold(name)]
	if !taken {
		s.r.QueryRow(`select exists(select 1 from users where name=? collate nocase) or exists(select 1 from revisions where author=? and author<>'import')`, name, name).Scan(&taken)
	}
	if !taken { // other alphabets have capitals too
		rows, err := s.r.Query(`select name from users where length(name)=length(?)`, name)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x string
			rows.Scan(&x)
			taken = taken || fold(x) == fold(name)
		}
	}
	if taken {
		return errors.New("This name is taken. Please choose another one.")
	}
	return nil
}

func (s *Server) join(w http.ResponseWriter, r *http.Request) {
	next := nextPage(r.FormValue("next"))
	name := cleanTitle(strings.ToValidUTF8(r.PostFormValue("name"), ""))
	show := func(code int, bad string) {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(code)
		s.html(w, r, "join", "Create an account", map[string]any{"Next": next, "Bad": bad, "Name": name, "Stamp": stamp(time.Now().Unix()),
			"Sends": newSends, "Links": newLinks, "Pages": newPages, "Edits": newEdits, "Min": minPassword})
	}
	if s.user(r) != nil {
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	if r.Method != "POST" {
		show(200, "")
		return
	}
	age, ok := stampAge(r.PostFormValue("shown"))
	if !ok || age > 24*time.Hour || age < 2*time.Second || r.PostFormValue("website") != "" {
		show(http.StatusBadRequest, "Please check the form and send it once more.")
		return
	}
	password := r.PostFormValue("password")
	if err := goodName(s.Store, name); err != nil {
		show(http.StatusBadRequest, err.Error())
		return
	}
	if len([]rune(password)) < minPassword || len(password) > 72 || fold(password) == fold(name) {
		show(http.StatusBadRequest, "Please choose a password of "+strconv.Itoa(minPassword)+" to 72 characters that is not your name.")
		return
	}
	if joins.get("all") >= perDay || joins.add("from "+from(r)) > perAddress {
		show(http.StatusTooManyRequests, "Too many accounts were made today, here or from your address. Please try again tomorrow, or ask an admin for one.")
		return
	}
	h, err := bcrypt.GenerateFromPassword([]byte(password), 10)
	if err != nil {
		fail(w, err)
		return
	}
	tx, err := s.w.Begin()
	if err != nil {
		fail(w, err)
		return
	}
	defer tx.Rollback()
	x, err := tx.Exec(`insert or ignore into users values(?,?,0)`, name, string(h))
	if err != nil {
		fail(w, err)
		return
	}
	if n, _ := x.RowsAffected(); n == 0 {
		tx.Rollback()
		show(http.StatusBadRequest, "This name is taken. Please choose another one.")
		return
	}
	if _, err = tx.Exec(`insert or replace into joined values(?,?,'')`, name, time.Now().Unix()); err == nil {
		err = tx.Commit()
	}
	if err != nil {
		fail(w, err)
		return
	}
	joins.add("all")
	t, err := s.newSession(name, 60*24*time.Hour)
	if err != nil {
		fail(w, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "naiad", Value: t, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: r.Header.Get("X-Forwarded-Proto") == "https", MaxAge: 60 * 24 * 3600})
	http.Redirect(w, r, afterJoin(next), http.StatusSeeOther)
}

// ---- For moderators, and blocking for admins

type visitor struct {
	Name, State string
	Made        int64
	Edits       int
	New         bool
}

func (s *Server) accounts(w http.ResponseWriter, r *http.Request) {
	if u := s.user(r); u == nil || !u.Moderator {
		http.Error(w, "Only moderators can see this.", http.StatusForbidden)
		return
	}
	before, err := strconv.ParseInt(r.FormValue("before"), 10, 64)
	if err != nil {
		before = 1<<62 - 1
	}
	rows, err := s.r.Query(`select name, made, state, (select count(*) from revisions where author=j.name and author<>'import') from joined j where made<? order by made desc limit 200`, before)
	if err != nil {
		fail(w, err)
		return
	}
	var l []visitor
	for rows.Next() {
		var a visitor
		rows.Scan(&a.Name, &a.Made, &a.State, &a.Edits)
		l = append(l, a)
	}
	rows.Close()
	for i := range l {
		_, l[i].New = accountState(s.r, l[i].Name)
	}
	d := map[string]any{"L": l}
	if len(l) == 200 {
		d["Older"] = l[199].Made
	}
	s.html(w, r, "accounts", "Accounts", d)
}

func (s *Server) changeAccount(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if do := r.PostFormValue("do"); u == nil || !u.Admin && (do != "trust" || !u.Moderator) {
		http.Error(w, "Only admins can do this.", http.StatusForbidden)
		return
	}
	name, state := r.PostFormValue("name"), map[string]string{"block": "blocked", "unblock": "", "trust": "trusted"}[r.PostFormValue("do")]
	var admin bool
	if s.r.QueryRow(`select admin from users where name=?`, name).Scan(&admin) != nil || admin {
		http.Error(w, "There is no such account, or it is an admin's.", http.StatusBadRequest)
		return
	}
	if !u.Admin {
		if blocked, _ := accountState(s.r, name); blocked {
			http.Error(w, "Only admins can unblock an account.", http.StatusForbidden)
			return
		}
	}
	if state == "blocked" {
		if _, err := s.w.Exec(`delete from moderators where name=?`, name); err != nil {
			fail(w, err)
			return
		}
	}
	if _, err := s.w.Exec(`insert into joined(name,state) values(?,?) on conflict(name) do update set state=excluded.state`, name, state); err != nil {
		fail(w, err)
		return
	}
	http.Redirect(w, r, "/s/edits/"+urlPath(name), http.StatusSeeOther)
}

func urlPath(name string) string { return strings.TrimPrefix(pageURL(name), "/w/") }

// editsOf lists what someone has written, for everyone.
func (s *Server) editsOf(w http.ResponseWriter, r *http.Request) {
	name := cleanTitle(r.PathValue("name"))
	var a visitor
	if name == "import" || s.r.QueryRow(`select u.name, coalesce(j.state,'') from users u left join joined j on j.name=u.name where u.name=? collate nocase`, name).Scan(&a.Name, &a.State) != nil {
		http.NotFound(w, r)
		return
	}
	rows, err := s.r.Query(`select r.id, p.title, r.comment, r.time from revisions r join pages p on p.id=r.page where r.author=? and r.author<>'import' and r.hidden=0 and p.deleted=0 order by r.time desc, r.id desc limit 200`, a.Name)
	if err != nil {
		fail(w, err)
		return
	}
	defer rows.Close()
	type edit struct {
		ID, Time       int64
		Title, Comment string
	}
	var l []edit
	for rows.Next() {
		var x edit
		rows.Scan(&x.ID, &x.Title, &x.Comment, &x.Time)
		l = append(l, x)
	}
	if u := s.user(r); len(l) == 0 && (u == nil || !u.Moderator && u.Name != a.Name) {
		http.NotFound(w, r) // nothing by it is to be seen, so its name need not be either
		return
	}
	undo := false
	for _, m := range modules {
		undo = undo || m.Name == "undo"
	}
	s.html(w, r, "edits", "Edits by "+a.Name, map[string]any{"A": a, "L": l, "Undo": undo})
}

// below gives the version that rev was made on: the next one in the page's own order, where dated texts have their place. 0 if there is none.
func (s *Server) below(page, rev int64) (id int64, err error) {
	rows, err := s.r.Query(`select r.id from revisions r where r.page=? order by `+newest, page)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		rows.Scan(&id)
		if id == rev {
			if id = 0; rows.Next() {
				rows.Scan(&id)
			}
			return id, rows.Err()
		}
	}
	return 0, rows.Err()
}

// change gives what version rev changed on version was (0 for a new page): the sizes in bytes and the lines taken out and put in.
// Of a huge page it gives only the sizes, and so it does where one of the two is hidden.
func (s *Server) change(was, rev int64) (before, after int, removed, added string, err error) {
	now, secret, err := s.text(rev)
	if err != nil {
		return
	}
	old, oldSecret := "", false
	if was != 0 {
		if old, oldSecret, err = s.text(was); err != nil {
			return
		}
	}
	if before, after = len(old), len(now); before+after >= 1<<20 || secret || oldSecret {
		return
	}
	var del, add strings.Builder
	edits(strings.SplitAfter(old, "\n"), strings.SplitAfter(now, "\n"), func(op byte, l []string) {
		switch op {
		case '-':
			del.WriteString(strings.Join(l, ""))
		case '+':
			add.WriteString(strings.Join(l, ""))
		}
	})
	return before, after, del.String(), add.String(), nil
}
