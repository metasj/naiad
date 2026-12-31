//go:build !no_hold && !no_join

package main

import (
	"encoding/json"
	"errors"
	"html/template"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// ---- Doubtful edits are looked at before others see them
//
// Everyone can sign up and save at once. Saves by a doubtful account stay in the table held and never
// touch pages, histories, lists or search, so neither the text nor the name leaves a trace. Their
// author sees them in place, with a note that says so. A moderator, or two other editors who agree,
// put an edit into its page or refuse it. A refused edit can be brought before earlier newcomers once.

const holdSchema = `
create table if not exists held(id integer primary key, name text not null, title text not null, base integer not null, time integer not null,
  comment text not null, text blob not null, state text not null default 'waiting', why text not null default '', plea text not null default '');
create unique index if not exists held_open on held(name, title) where state<>'added';
create index if not exists held_state on held(state, id);
create table if not exists heldvotes(held integer not null, name text not null, round integer not null, yes integer not null, why text not null, time integer not null, primary key(held, name, round)) without rowid;
create trigger if not exists held_gone after delete on held begin delete from heldvotes where held=old.id; end;
create table if not exists standing(name text primary key, class text not null, why text not null, time integer not null) without rowid;
create table if not exists watchover(since integer not null, until integer not null);`

const (
	rushIn    = 10 * time.Minute // so many accounts made in this time are a rush
	rushOf    = 5
	fastSaves = 4  // saves in a minute
	tooFast   = 10 // saves in a minute that no person makes
	fewLeft   = 5  // so many waiting edits are added unseen when an account turns out clean
	agree     = 2  // editors who have to agree
	goodRun   = 3  // edits added, none refused: the account is clean
	badRun    = 3  // edits refused: only moderators see the rest
	peerAfter = time.Hour
	oneWeek   = 7 * 24 * time.Hour
	keepHeld  = 30 * 24 * time.Hour // an edit that was refused, or that nobody judged
	mostHeld  = 100 << 20           // bytes for all of them together; beyond that, those of messy accounts go first
)

// The classes of an account. A clean one has "".
const (
	uncertain = "uncertain"
	messy     = "messy"
)

func init() {
	distrust = func(s *Server, name string) error {
		return s.setClass(name, messy, "A moderator took out its edits")
	}
	register(Module{Name: "hold",
		Sends: map[string]Sent{"/s/review": Checked, "/s/waiting": Checked},
		Pages: []SpecialPage{{"tasks", 2, "review", "Edits to review", "editors"}, {"home", 3, "waiting", "Your edits that wait for a review", "editors"}},
		Typing: func(s *Server, u *User, _, _, _ string) error {
			if u == nil || u.Moderator {
				return nil
			}
			if class, _ := s.class(u.Name); class != "" {
				return Refused("Your first edits are being looked at. Edit the page normally until one of your edits has been added.")
			}
			return nil
		},
		Schema: holdSchema, Take: takeHeld, Own: ownHeld, Guard: holdGuard, Data: holdData,
		Start: func(s *Store) error {
			var n int64
			_, err := s.w.Exec(`delete from held where time<?`, time.Now().Add(-keepHeld).Unix())
			if err == nil {
				_, err = s.w.Exec(`delete from heldvotes where held not in (select id from held)`)
			}
			if err == nil {
				err = s.r.QueryRow(`select coalesce(sum(length(text)),0) from held`).Scan(&n)
				heldBytes.Store(n)
			}
			return err
		},
		Routes: func(s *Server, m *http.ServeMux) {
			m.HandleFunc("GET /s/review", s.review)
			m.HandleFunc("POST /s/review", s.judge)
			m.HandleFunc("GET /s/waiting", s.waiting)
			m.HandleFunc("POST /s/waiting", s.appeal)
		}})
}

// class says how an account is treated, and why.
func (s *Server) class(name string) (class, why string) {
	if s.r.QueryRow(`select class, why from standing where name=?`, name).Scan(&class, &why) == nil {
		return
	}
	var made int64
	if s.r.QueryRow(`select made from joined where name=? and state=''`, name).Scan(&made) != nil || made == 0 {
		return "", ""
	}
	var yes bool
	if s.r.QueryRow(`select exists(select 1 from watchover where since<=?1 and until>=?1)`, made).Scan(&yes); yes {
		return uncertain, "Joined while moderators watched all new accounts"
	}
	if _, fresh := accountState(s.r, name); !fresh {
		return "", ""
	}
	var n int
	in := int64(rushIn / time.Second)
	if s.r.QueryRow(`select count(*) from joined where made between ? and ?`, made-in, made+in).Scan(&n); n >= rushOf {
		return uncertain, "Joined in a rush of new accounts"
	}
	return "", ""
}

func (s *Server) setClass(name, class, why string) error {
	_, err := s.w.Exec(`insert into standing values(?,?,?,?) on conflict(name) do update set class=excluded.class, why=excluded.why, time=excluded.time`, name, class, why, time.Now().Unix())
	return err
}

// lately counts the saves of an account in the last minute.
func (s *Server) lately(name string) (n int) {
	s.r.QueryRow(`select (select count(*) from revisions where author=?1 and author<>'import' and time>?2)+(select count(*) from held where name=?1 and state<>'added' and time>?2)`, name, time.Now().Add(-time.Minute).Unix()).Scan(&n)
	return
}

// doubt looks at one save by a new account, and says what is doubtful about it.
func (s *Server) doubt(name, title, text string) string {
	n := s.lately(name)
	if n >= fastSaves-1 {
		return "Many saves in a minute"
	}
	old := ""
	if p, err := s.find(title); err == nil {
		old, _, _ = s.text(p.Rev)
	}
	if len(old) > 400 && len(text) < len(old)/2 {
		return "Took out most of a page"
	}
	had := map[string]bool{}
	for _, l := range elsewhere.FindAllString(old, -1) {
		had[l] = true
	}
	n = 0
	for _, l := range elsewhere.FindAllString(text, -1) {
		if !had[l] {
			n++
		}
	}
	if n >= 2 {
		return "Added links to other sites"
	}
	return ""
}

func takeHeld(s *Server, u *User, title, text, comment string, base int64) (bool, error) {
	if u.Moderator {
		return false, nil
	}
	class, _ := s.class(u.Name)
	if class == uncertain {
		if n := s.lately(u.Name); n >= tooFast {
			if err := s.setClass(u.Name, messy, "More than "+strconv.Itoa(tooFast)+" saves in a minute"); err != nil {
				return false, err
			}
		}
	}
	if class == "" {
		var judged bool
		s.r.QueryRow(`select exists(select 1 from standing where name=?)`, u.Name).Scan(&judged)
		if _, fresh := accountState(s.r, u.Name); !fresh || judged {
			return false, nil
		}
		why := s.doubt(u.Name, title, text)
		if why == "" {
			return false, nil
		}
		if err := s.setClass(u.Name, uncertain, why); err != nil {
			return false, err
		}
	}
	title = cleanTitle(title)
	if !validTitle(title) {
		return false, ErrTitle
	}
	if err := tooLarge(text); err != nil {
		return false, err
	}
	if p, err := s.find(title); err == nil {
		if p.Deleted {
			return false, ErrDeleted
		}
		title = p.Title
	}
	packed := pack(text)
	// One row for each page, so that a page saved ten times is judged once.
	tx, err := s.w.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`delete from heldvotes where held in (select id from held where name=? and title=? and state<>'added')`, u.Name, title); err != nil {
		return false, err
	}
	if _, err = tx.Exec(`insert into held(name,title,base,time,comment,text) values(?,?,?,?,?,?)
		on conflict(name,title) where state<>'added' do update set base=excluded.base, time=excluded.time, comment=excluded.comment, text=excluded.text, state='waiting', why='', plea=''`,
		u.Name, title, base, time.Now().Unix(), comment, packed); err != nil {
		return false, err
	}
	if err = tx.Commit(); err == nil && heldBytes.Add(int64(len(packed))) > mostHeld {
		err = s.shrinkHeld(mostHeld * 9 / 10)
	}
	return true, err
}

// heldBytes is the size of the texts in held, or more: a text saved over another one counts twice until it is worked out again.
var heldBytes atomic.Int64

// shrinkHeld takes out the oldest edits of messy accounts, then the oldest refused ones, until the rest fits into size.
func (s *Server) shrinkHeld(size int64) error {
	for _, which := range []string{`name in (select name from standing where class='messy')`, `state in ('refused','final','redo','added')`, `1`} {
		for {
			var n int64
			if err := s.w.QueryRow(`select coalesce(sum(length(text)),0) from held`).Scan(&n); err != nil {
				return err
			}
			if heldBytes.Store(n); n <= size {
				return nil
			}
			x, err := s.w.Exec(`delete from held where id in (select id from held where ` + which + ` order by id limit max(100,(select count(*)/20 from held)))`)
			if err != nil {
				return err
			}
			if k, _ := x.RowsAffected(); k == 0 {
				break
			}
		}
	}
	return nil
}

type heldEdit struct {
	ID      int64         `json:"id"`
	Name    string        `json:"name"`
	Title   string        `json:"title"`
	Base    int64         `json:"-"`
	Time    int64         `json:"time"`
	Comment string        `json:"comment,omitempty"`
	State   string        `json:"state"`
	Why     string        `json:"why,omitempty"`
	Plea    string        `json:"plea,omitempty"`
	Before  int           `json:"before"`
	After   int           `json:"after"`
	Removed string        `json:"removed,omitempty"`
	Added   string        `json:"added,omitempty"`
	Text    string        `json:"-"`
	Diff    template.HTML `json:"-"`
}

const heldCols = `h.id, h.name, h.title, h.base, h.time, h.comment, h.state, h.why, h.plea, h.text`

func (s *Store) heldEdits(where string, args ...any) (l []heldEdit, err error) {
	rows, err := s.r.Query(`select `+heldCols+` from held h where `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var h heldEdit
		var b []byte
		if err = rows.Scan(&h.ID, &h.Name, &h.Title, &h.Base, &h.Time, &h.Comment, &h.State, &h.Why, &h.Plea, &b); err != nil {
			return nil, err
		}
		if h.Text, err = unpack(b); err != nil {
			return nil, err
		}
		l = append(l, h)
	}
	return l, rows.Err()
}

// differs fills in what an edit changes in the version it was made on. That number came with the edit,
// so it only counts if it is a version of this page that everybody can read.
func (s *Store) differs(h *heldEdit) {
	old := ""
	var ok bool
	if s.r.QueryRow(`select exists(select 1 from revisions r join pages p on p.id=r.page where r.id=? and r.hidden=0 and p.deleted=0 and p.title=?)`, h.Base, h.Title).Scan(&ok); ok {
		old, _, _ = s.text(h.Base)
	}
	if h.Before, h.After = len(old), len(h.Text); h.Before+h.After >= 1<<20 {
		return
	}
	var del, add strings.Builder
	edits(strings.SplitAfter(old, "\n"), strings.SplitAfter(h.Text, "\n"), func(op byte, l []string) {
		switch op {
		case '-':
			del.WriteString(strings.Join(l, ""))
		case '+':
			add.WriteString(strings.Join(l, ""))
		}
	})
	cut := func(s string) string {
		if len(s) > 1500 {
			return strings.ToValidUTF8(s[:1500], "") + " [...]"
		}
		return s
	}
	h.Removed, h.Added = cut(del.String()), cut(add.String())
}

func (s *Store) heldOf(name, title string) *heldEdit {
	l, err := s.heldEdits(`h.name=? and h.title=? and h.state<>'added'`, name, title)
	if err != nil || len(l) == 0 {
		return nil
	}
	return &l[0]
}

// ownHeld shows an account its own version of a page. A refused one only at ?mine.
func ownHeld(s *Server, r *http.Request, u *User, p *Page) bool {
	h := s.heldOf(u.Name, p.Title)
	if h == nil || h.State != "waiting" && h.State != "appealed" && !r.URL.Query().Has("mine") {
		return false
	}
	p.Text = h.Text
	if h.State != "redo" { // that one is to be made again on the page as it is now
		p.Rev = h.Base
	}
	return true
}

func holdData(s *Server, r *http.Request, u *User, page string, d map[string]any) error {
	if u == nil {
		return nil
	}
	if p, ok := d["P"].(*Page); ok && page == "view" && d["Old"] != true {
		if h := s.heldOf(u.Name, p.Title); h != nil {
			d["Held"] = h
		}
	}
	if level, _ := s.reviewer(u); level > 0 {
		var n int
		where, args := s.toJudge(u, level)
		s.r.QueryRow(`select count(*) from (select 1 from held h where `+where+` limit 100)`, args...).Scan(&n)
		d["ToReview"] = n
	}
	return nil
}

func holdGuard(s *Server, r *http.Request, u *User) error {
	if u == nil || u.Moderator {
		return nil
	}
	if k := sentTo(r.URL.Path); k == Shown || k == File || k == Piece {
		if class, _ := s.class(u.Name); class != "" {
			return Refused("Your first edits are being looked at. You can go on editing pages meanwhile. Comments, pictures and undoing open once one of your edits has been added.")
		}
	}
	return nil
}

// ---- Judging

// reviewer says how much u's judgement counts: 2 for moderators, 1 for clean accounts whose first edit
// has stood for an hour. senior is true for accounts older than a week, who also hear appeals.
func (s *Server) reviewer(u *User) (level int, senior bool) {
	if u != nil && u.Moderator {
		return 2, true
	}
	if class, _ := s.class(u.Name); class != "" {
		return 0, false
	}
	if blocked, _ := accountState(s.r, u.Name); blocked {
		return 0, false
	}
	var stood bool
	s.r.QueryRow(`select exists(select 1 from revisions where author=? and author<>'import' and hidden=0 and time<?)`, u.Name, time.Now().Add(-peerAfter).Unix()).Scan(&stood)
	if !stood {
		return 0, false
	}
	var made int64
	s.r.QueryRow(`select made from joined where name=?`, u.Name).Scan(&made)
	return 1, time.Since(time.Unix(made, 0)) > oneWeek
}

const notBlocked = `not exists(select 1 from joined where name=h.name and state='blocked')`

// toJudge gives the condition for the edits that u can judge now.
func (s *Server) toJudge(u *User, level int) (string, []any) {
	if level == 2 {
		return `h.state in ('waiting','appealed') and ` + notBlocked, nil
	}
	_, senior := s.reviewer(u)
	return notBlocked + ` and h.name<>? and (h.state='waiting' and not exists(select 1 from standing where name=h.name and class='messy') or ? and h.state='appealed')
		and not exists(select 1 from heldvotes where held=h.id and name=?)`, []any{u.Name, senior, u.Name}
}

var reasons = []string{"It needs a source.", "It seems to have a mistake.", "It does not fit this page.", "It takes out something useful.", "It harms the page."}

type heldAccount struct {
	Name    string     `json:"name"`
	Class   string     `json:"class"`
	Why     string     `json:"why"`
	Waiting int        `json:"waiting"`
	Edits   []heldEdit `json:"edits"`
}

// review lists edits to judge. No account gets more than three places, so that a busy one can't bury the others.
func (s *Server) review(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	level := 0
	if u != nil {
		level, _ = s.reviewer(u)
	}
	if level == 0 {
		http.Error(w, "You can judge edits by others once an edit of your own has stood for an hour.", http.StatusForbidden)
		return
	}
	where, args := s.toJudge(u, level)
	most := map[int]int{1: 5, 2: 200}[level]
	if inSection(r) {
		most = 2
	}
	rows, err := s.r.Query(`select h.name, count(*) from held h where `+where+` group by h.name order by max(h.state='appealed') desc, exists(select 1 from standing where name=h.name and class='messy'), count(*), min(h.id) limit ?`, append(args, most)...)
	if err != nil {
		fail(w, err)
		return
	}
	l := []heldAccount{}
	for rows.Next() {
		var a heldAccount
		rows.Scan(&a.Name, &a.Waiting)
		l = append(l, a)
	}
	rows.Close()
	for i := range l {
		l[i].Class, l[i].Why = s.class(l[i].Name)
		if l[i].Edits, err = s.heldEdits(where+` and h.name=? order by h.state, h.id limit 3`, append(args, l[i].Name)...); err != nil {
			fail(w, err)
			return
		}
		for j := range l[i].Edits {
			s.differs(&l[i].Edits[j])
		}
	}
	if r.URL.Query().Has("json") {
		var made int
		s.r.QueryRow(`select count(*) from joined where made>?`, time.Now().Add(-rushIn).Unix()).Scan(&made)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"accounts": l, "made": made})
		return
	}
	var until int64
	s.r.QueryRow(`select coalesce(max(until),0) from watchover where until>?`, time.Now().Unix()).Scan(&until)
	w.Header().Set("Cache-Control", "no-store")
	s.html(w, r, "review", "Review", map[string]any{"L": l, "Moderator": level == 2, "Reasons": reasons, "Agree": agree, "Until": until})
}

var errLate = Refused("Somebody has judged this edit already.")

// judge takes an answer to one edit, and from moderators also to all edits of an account or a class of accounts.
func (s *Server) judge(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	level := 0
	if u != nil {
		level, _ = s.reviewer(u)
	}
	if level == 0 {
		http.Error(w, "You can't judge edits yet.", http.StatusForbidden)
		return
	}
	r.ParseForm()
	do, why := r.PostFormValue("do"), r.PostFormValue("why")
	known := false
	for _, x := range reasons {
		known = known || x == why
	}
	if !known {
		why = ""
	}
	var err error
	switch name := r.PostFormValue("name"); {
	case do == "yes" || do == "no":
		id, _ := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
		err = s.vote(u, level, id, do == "yes", why)
	case level < 2:
		http.Error(w, "Only moderators can do this.", http.StatusForbidden)
		return
	case do == "clean":
		for _, name := range r.PostForm["name"] {
			if err = s.setClass(name, "", "A moderator looked at it"); err == nil {
				err = s.addAll(name)
			}
		}
	case do == "refuse":
		for _, name = range r.PostForm["name"] {
			if err = s.setClass(name, messy, "A moderator refused its edits"); err == nil {
				_, err = s.w.Exec(`update held set state=case state when 'appealed' then 'final' else 'refused' end, why=? where name=? and state in ('waiting','appealed')`, why, name)
			}
		}
	case do == "watch": // all accounts of the last day, and of the next hour
		_, err = s.w.Exec(`insert into watchover values(?,?)`, time.Now().Add(-24*time.Hour).Unix(), time.Now().Add(time.Hour).Unix())
	case do == "unwatch":
		_, err = s.w.Exec(`update watchover set until=? where until>?`, time.Now().Unix(), time.Now().Unix())
	default:
		http.Error(w, "There is no such action.", http.StatusBadRequest)
		return
	}
	if errors.As(err, new(Refused)) {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	} else if err != nil {
		fail(w, err)
		return
	}
	backTo(w, r, "/s/review")
}

func (s *Server) vote(u *User, level int, id int64, yes bool, why string) error {
	where, args := s.toJudge(u, level)
	l, err := s.heldEdits(where+` and h.id=?`, append(args, id)...)
	if err != nil {
		return err
	}
	if len(l) == 0 {
		return errLate
	}
	h, round := l[0], 1
	if h.State == "appealed" {
		round = 2
	}
	if _, err = s.w.Exec(`insert or replace into heldvotes values(?,?,?,?,?,?)`, id, u.Name, round, yes, why, time.Now().Unix()); err != nil {
		return err
	}
	var n int
	if s.r.QueryRow(`select count(*) from heldvotes where held=? and round=? and yes=?`, id, round, yes).Scan(&n); n < agree && level < 2 {
		return nil
	}
	if yes {
		if err = s.add(h); err != nil {
			return err
		}
	} else {
		state := "refused"
		if round == 2 {
			state = "final"
		}
		if _, err = s.w.Exec(`update held set state=?, why=? where id=? and state=?`, state, why, id, h.State); err != nil {
			return err
		}
	}
	return s.learn(h.Name)
}

// learn changes the class of an account by how its edits were judged.
func (s *Server) learn(name string) error {
	var good, bad, left int
	if err := s.r.QueryRow(`select coalesce(sum(state='added'),0), coalesce(sum(state in ('refused','final')),0), coalesce(sum(state='waiting'),0) from held where name=?`, name).Scan(&good, &bad, &left); err != nil {
		return err
	}
	switch {
	case bad >= badRun:
		return s.setClass(name, messy, strconv.Itoa(bad)+" edits refused")
	case good >= goodRun && bad == 0 && left <= fewLeft:
		if err := s.setClass(name, "", strconv.Itoa(good)+" edits added"); err != nil {
			return err
		}
		return s.addAll(name)
	}
	return nil
}

// add puts a held edit into its page. What others changed in the page since is kept.
func (s *Server) add(h heldEdit) error {
	x, err := s.w.Exec(`update held set state='added', why='' where id=? and state=?`, h.ID, h.State)
	if err != nil {
		return err
	}
	if n, _ := x.RowsAffected(); n == 0 {
		return errLate
	}
	vouched.Store(h.Name, true)
	defer vouched.Delete(h.Name)
	_, _, err = s.save(h.Title, h.Text, h.Name, h.Comment, h.Base)
	if err == nil {
		_, err = s.w.Exec(`update held set text=? where id=?`, pack(""), h.ID) // it is in the page now
		return err
	}
	why := "Somebody else has changed the same words since. Please look at the page and put your change in again."
	if errors.As(err, new(Refused)) {
		why = err.Error()
	} else if !errors.Is(err, ErrConflict) && err != ErrDeleted {
		why = ""
	}
	if why == "" { // not the edit's fault
		s.w.Exec(`update held set state=? where id=?`, h.State, h.ID)
		return err
	}
	_, err = s.w.Exec(`update held set state='redo', why=? where id=?`, why, h.ID)
	return err
}

func (s *Server) addAll(name string) error {
	l, err := s.heldEdits(`h.name=? and h.state='waiting' order by h.id`, name)
	for _, h := range l {
		if e := s.add(h); e != nil && e != errLate {
			log.Print(e)
			err = e
		}
	}
	return err
}

// ---- For the author

func (s *Server) waiting(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == nil {
		http.Redirect(w, r, "/s/login?next=/s/waiting", http.StatusSeeOther)
		return
	}
	l, err := s.heldEdits(`h.name=? order by h.time desc limit 200`, u.Name)
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.html(w, r, "waiting", "Your edits", map[string]any{"L": l})
}

func (s *Server) appeal(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == nil {
		http.Error(w, "Sign in first.", http.StatusUnauthorized)
		return
	}
	plea := []rune(strings.TrimSpace(r.PostFormValue("plea")))
	x, err := s.w.Exec(`update held set state='appealed', plea=?, time=? where id=? and name=? and state='refused' and not exists(select 1 from held where name=? and state='appealed')`, string(plea[:min(len(plea), 500)]), time.Now().Unix(), r.PostFormValue("id"), u.Name, u.Name)
	if err != nil {
		fail(w, err)
		return
	}
	if n, _ := x.RowsAffected(); n == 0 {
		http.Error(w, "This edit can't be looked at again, or another one of yours is being looked at already.", http.StatusConflict)
		return
	}
	backTo(w, r, "/s/waiting")
}
