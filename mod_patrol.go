//go:build !no_patrol

package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---- For moderators
//
// A moderator is an account that may block, clean up and slow down, and nothing else an admin can do.
// GET /patrol shows the accounts to check, once each however much they write. POST /patrol cleans up
// after an account in one step, slows all new accounts down together, or pauses sign-ups.

func init() {
	register(Module{Name: "patrol", Guard: patrolGuard,
		Data: func(s *Server, r *http.Request, u *User, page string, d map[string]any) error {
			d["Moderates"] = u != nil && s.moderates(u) // for the link in the top line
			return nil
		},
		Routes: func(s *Server, m *http.ServeMux) {
			m.HandleFunc("GET /patrol", s.patrol)
			m.HandleFunc("POST /patrol", s.patrolDo)
		},
		Usage: "  moderator NAME      let an account block others and clean up after them\n",
		Commands: map[string]func(*Server, []string) error{"moderator": func(s *Server, a []string) error {
			if len(a) != 1 {
				return errors.New("naiad moderator NAME")
			}
			x, err := s.w.Exec(`insert into joined(name,state) select name,'moderator' from users where name=? on conflict(name) do update set state='moderator'`, a[0])
			if err == nil {
				if n, _ := x.RowsAffected(); n == 0 {
					err = errors.New("there is no such account")
				}
			}
			return err
		}}})
}

func (s *Server) moderates(u *User) bool {
	if u == nil || u.Admin {
		return u != nil
	}
	var state string
	s.r.QueryRow(`select state from joined where name=?`, u.Name).Scan(&state)
	return state == "moderator"
}

// brake holds the limits a moderator has set. They end by themselves, and with the program.
var brake struct {
	sync.Mutex
	slow, closed time.Time
	share        int // saves a minute, for all new accounts together
	minute       int64
	used         int
}

func patrolGuard(s *Server, r *http.Request, u *User) error {
	now := time.Now()
	if u == nil {
		brake.Lock()
		defer brake.Unlock()
		if r.URL.Path == "/join" && now.Before(brake.closed) {
			return Refused("New accounts are paused for a short while, because of vandalism. Please try again in " + strconv.Itoa(int(time.Until(brake.closed).Minutes())+1) + " minutes.")
		}
		return nil
	}
	if u.Admin || r.URL.Path == "/logout" || r.URL.Path == "/login" || r.URL.Path == "/exists" {
		return nil
	}
	brake.Lock()
	on := now.Before(brake.slow)
	brake.Unlock()
	if !on {
		return nil
	}
	if blocked, fresh := accountState(s.r, u.Name); blocked || !fresh {
		return nil // a blocked account is refused by the module join
	}
	brake.Lock()
	defer brake.Unlock()
	if m := now.Unix() / 60; m != brake.minute {
		brake.minute, brake.used = m, 0
	}
	if brake.used >= brake.share {
		return Refused("Not saved: new accounts are slowed down for a short while, because of vandalism. Your text is still here, so try again in a minute.")
	}
	brake.used++
	return nil
}

type watched struct {
	Name   string        `json:"name"`
	Made   int64         `json:"made"`
	Edits  int           `json:"edits"`
	Pages  int           `json:"new_pages"`
	New    bool          `json:"-"`
	Latest []watchedEdit `json:"latest"`
}
type watchedEdit struct {
	ID      int64  `json:"id"`
	Title   string `json:"title"`
	Comment string `json:"comment,omitempty"`
	Before  int    `json:"before"` // bytes
	After   int    `json:"after"`
	Removed string `json:"removed,omitempty"`
	Added   string `json:"added,omitempty"`
}

func shorten(s string, n int) string {
	if len(s) > n {
		return strings.ToValidUTF8(s[:n], "") + " [...]"
	}
	return s
}

// watch lists the accounts with edits after version after and time since, the busiest first, or new accounts before all others.
func (s *Server) watch(after, since int64, newFirst bool, skip, limit int) (l []watched, more bool, err error) {
	order := "3 desc, 1"
	if newFirst {
		order = "coalesce(j.made,0)<=" + strconv.FormatInt(time.Now().Add(-newFor).Unix(), 10) + ", 3 desc, 1"
	}
	rows, err := s.r.Query(`select r.author, coalesce(j.made,0), count(*), sum(not exists(select 1 from revisions x where x.page=r.page and x.id<r.id))
		from revisions r left join joined j on j.name=r.author join users u on u.name=r.author
		where r.id>? and r.time>=? and r.author<>'import' and r.hidden=0 and u.admin=0 and coalesce(j.state,'') not in ('blocked','moderator')
		group by r.author order by `+order+` limit ? offset ?`, after, since, limit+1, skip)
	if err != nil {
		return nil, false, err
	}
	l = []watched{}
	for rows.Next() {
		var a watched
		rows.Scan(&a.Name, &a.Made, &a.Edits, &a.Pages)
		l = append(l, a)
	}
	rows.Close()
	if len(l) > limit {
		l, more = l[:limit], true
	}
	return l, more, rows.Err()
}

// patrol shows moderators the accounts to check. ?json gives those that have edited after version ?after=,
// with their first six edits still standing.
func (s *Server) patrol(w http.ResponseWriter, r *http.Request) {
	if !s.moderates(s.user(r)) {
		http.Error(w, "Only moderators can see this.", http.StatusForbidden)
		return
	}
	if !r.URL.Query().Has("json") {
		s.patrolPage(w, r, "", nil)
		return
	}
	after, _ := strconv.ParseInt(r.FormValue("after"), 10, 64)
	l, _, err := s.watch(after, 0, false, 0, 200)
	for i := range l {
		if err == nil {
			err = s.latest(&l[i], after, 0, 6)
		}
	}
	if err != nil {
		fail(w, err)
		return
	}
	var last int64
	s.r.QueryRow(`select coalesce(max(id),0) from revisions`).Scan(&last)
	brake.Lock()
	d := map[string]any{"accounts": l, "last": last, "slow": time.Now().Before(brake.slow), "closed": time.Now().Before(brake.closed)}
	brake.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(d)
}

const patrolRows = 20 // accounts on one page

// patrolPage shows the accounts of the last day, those made in that day first, each with three edits.
func (s *Server) patrolPage(w http.ResponseWriter, r *http.Request, said string, left []string) {
	skip, _ := strconv.Atoi(r.URL.Query().Get("from"))
	skip = max(skip, 0)
	since := time.Now().Add(-newFor).Unix()
	l, more, err := s.watch(0, since, true, skip, patrolRows)
	for i := range l {
		l[i].New = l[i].Made > since
		if err == nil {
			err = s.latest(&l[i], 0, since, 3)
		}
	}
	if err != nil {
		fail(w, err)
		return
	}
	brake.Lock()
	d := map[string]any{"L": l, "Said": said, "Left": left, "Slow": minutesTo(brake.slow), "Closed": minutesTo(brake.closed), "Share": brake.share}
	brake.Unlock()
	if more {
		d["More"] = skip + patrolRows
	}
	w.Header().Set("Cache-Control", "no-store")
	s.html(w, r, "patrol", "Patrol", d)
}

func minutesTo(t time.Time) int {
	if d := time.Until(t); d > 0 {
		return int(d.Minutes()) + 1
	}
	return 0
}

func (s *Server) latest(a *watched, after, since int64, limit int) error {
	rows, err := s.r.Query(`select r.id, p.title, r.comment, r.page
		from revisions r join pages p on p.id=r.page where r.author=? and r.author<>'import' and r.hidden=0 and r.id>? and r.time>=? order by r.time, r.id limit ?`, a.Name, after, since, limit)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var e watchedEdit
		var page int64
		rows.Scan(&e.ID, &e.Title, &e.Comment, &page)
		was, err := s.below(page, e.ID)
		if err != nil {
			return err
		}
		now, _, err := s.text(e.ID)
		if err != nil {
			return err
		}
		old := ""
		if was != 0 {
			if old, _, err = s.text(was); err != nil {
				return err
			}
		}
		e.Before, e.After = len(old), len(now)
		if len(old)+len(now) < 1<<20 { // a huge page is suspicious by its size alone
			var del, add strings.Builder
			edits(strings.SplitAfter(old, "\n"), strings.SplitAfter(now, "\n"), func(op byte, l []string) {
				switch op {
				case '-':
					del.WriteString(strings.Join(l, ""))
				case '+':
					add.WriteString(strings.Join(l, ""))
				}
			})
			e.Removed, e.Added = shorten(del.String(), 700), shorten(add.String(), 700)
		}
		a.Latest = append(a.Latest, e)
	}
	return rows.Err()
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

type cleaned struct {
	Undone, Restored, Deleted int
	Left                      []string // pages to repair by hand
}

func (s *Server) patrolDo(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if !s.moderates(u) {
		http.Error(w, "Only moderators can do this.", http.StatusForbidden)
		return
	}
	r.ParseForm()
	page := r.PostFormValue("page") != "" // sent from the page, not by a program
	said, left := "", []string(nil)
	n, _ := strconv.Atoi(r.PostFormValue("minutes"))
	until := time.Now().Add(time.Duration(min(max(n, 0), 60)) * time.Minute)
	var out any = "ok"
	switch r.PostFormValue("do") {
	case "slow":
		share, _ := strconv.Atoi(r.PostFormValue("share"))
		brake.Lock()
		brake.slow, brake.share = until, share
		brake.Unlock()
		if said = "New accounts are slowed down."; n <= 0 {
			said = "New accounts are not slowed down any more."
		}
	case "close":
		brake.Lock()
		brake.closed = until
		brake.Unlock()
		if said = "Nobody can make an account for now."; n <= 0 {
			said = "Visitors can make accounts again."
		}
	case "clean":
		var c cleaned
		for _, name := range r.PostForm["name"] {
			if err := s.clean(name, u, &c); err != nil {
				if errors.As(err, new(Refused)) {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				fail(w, err)
				return
			}
		}
		out, left = c, c.Left
		said = fmt.Sprintf("Blocked %s. Edits taken out: %d. Pages put back: %d. Pages deleted: %d.", strings.Join(r.PostForm["name"], ", "), c.Undone, c.Restored, c.Deleted)
	default:
		http.Error(w, "There is no such action.", http.StatusBadRequest)
		return
	}
	if page {
		s.patrolPage(w, r, said, left)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

// clean blocks an account and takes out everything it wrote. Edits by others stay. Admins can still read it all.
func (s *Server) clean(name string, u *User, c *cleaned) error {
	var admin bool
	var state string
	if s.r.QueryRow(`select u.admin, coalesce(j.state,'') from users u left join joined j on j.name=u.name where u.name=?`, name).Scan(&admin, &state) != nil || admin || state == "moderator" {
		return Refused("There is no such account, or it is an admin's or a moderator's.")
	}
	// Blocked first, so that nothing new comes in while the rest is done.
	if _, err := s.w.Exec(`insert into joined(name,state) values(?,'blocked') on conflict(name) do update set state='blocked'`, name); err != nil {
		return err
	}
	rows, err := s.r.Query(`select distinct page from revisions where author=? and author<>'import' and hidden=0`, name)
	if err != nil {
		return err
	}
	var work []int64
	for rows.Next() {
		var x int64
		rows.Scan(&x)
		work = append(work, x)
	}
	rows.Close()
	for len(work) > 0 { // a few pages at a time, so that others can save in between
		n := min(len(work), 50)
		if err = s.cleanPages(name, u, work[:n], c); err != nil {
			return err
		}
		work = work[n:]
	}
	return nil
}

func (s *Server) cleanPages(name string, u *User, work []int64, c *cleaned) error {
	var long []int64
	tx, err := s.w.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, x := range work {
		var n int
		if err = tx.QueryRow(`select count(*) from (select 1 from revisions where page=? limit ?)`, x, manySteps+1).Scan(&n); err != nil {
			return err
		}
		if n > manySteps {
			long = append(long, x)
		} else if err = cleanPage(tx, name, u, x, nil, c); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	for _, x := range long {
		if err = s.cleanLong(name, u, x, c); err != nil {
			return err
		}
	}
	return nil
}

// manySteps is how many versions a page can have for its text to be worked out while others wait to save.
const manySteps = 30

// cleanLong cleans a page with many versions. Its new text is worked out first, while others can save.
func (s *Server) cleanLong(name string, u *User, page int64, c *cleaned) error {
	ready := &rejoined{}
	for {
		was := *c
		tx, err := s.w.Begin()
		if err != nil {
			return err
		}
		if err = cleanPage(tx, name, u, page, ready, c); err == nil {
			return tx.Commit()
		}
		tx.Rollback()
		if err != errNotReady {
			return err
		}
		*c = was
		if ready.tries++; ready.tries > 3 { // somebody keeps editing it
			var title string
			err = s.r.QueryRow(`select title from pages where id=?`, page).Scan(&title)
			c.Left = append(c.Left, title)
			return err
		}
		ready.text, ready.err = rejoin(s.r, ready.steps)
	}
}

// step is a version of a page, bad if it is to be left out.
type step struct {
	id  int64
	bad bool
}

// rejoined is the text that rejoin gave for some steps.
type rejoined struct {
	steps []step
	text  string
	err   error
	tries int
}

var errNotReady = errors.New("the text has to be worked out first")

// rejoin gives the text of the last step without what the bad steps changed. It keeps note of where
// each line of a version is in the new text, so that most steps only touch the lines they changed.
func rejoin(db rowReader, l []step) (string, error) {
	first, err := textOf(db, l[0].id)
	if err != nil {
		return "", err
	}
	old := strings.Split(first, "\n") // the version before the step
	text := old                       // the new text up to there
	at := inOrder(len(old))           // for each line of old its place in text, or -1
	end := time.Now().Add(20 * time.Second)
	for _, x := range l[1:] {
		if time.Now().After(end) {
			return "", ErrConflict
		}
		now, err := textOf(db, x.id)
		if err != nil {
			return "", err
		}
		next := strings.Split(now, "\n")
		head, tail := sameEnds(old, next)
		fresh := next[head : len(next)-tail]
		places := make([]int, len(fresh))
		for i := range places {
			places[i] = -1
		}
		after := at[len(at)-tail:]
		if !x.bad {
			// The changed lines and one on each side have to be together in text as well.
			from, to, gone := 0, len(text), 0
			if head > 0 {
				from = at[head-1] + 1
			}
			if tail > 0 {
				to = after[0]
			}
			for i, p := range at[head : len(at)-tail] {
				if p == -1 {
					gone++
				} else if p != from+i {
					gone = -len(at)
				}
			}
			changed := len(at) - tail - head
			easy := (head == 0 || at[head-1] >= 0) && to >= 0 &&
				(gone == 0 && to-from == changed || len(fresh) == 0 && gone == changed && to == from)
			var joined []string
			if easy {
				joined = slices.Concat(text[:from], fresh, text[to:])
				for i := range places {
					places[i] = from + i
				}
			} else if slices.Equal(text, old) || slices.Equal(text, next) {
				joined = next
			} else {
				t, err := merge(x.id, strings.Join(old, "\n"), strings.Join(text, "\n"), now)
				if err != nil {
					return "", err
				}
				joined = strings.Split(t, "\n")
			}
			h, t := sameEnds(text, joined)
			for i, p := range at {
				if p >= len(text)-t {
					at[i] += len(joined) - len(text)
				} else if p >= h {
					at[i] = -1
				}
			}
			text = joined
		}
		if at = slices.Concat(at[:head], places, after); slices.Equal(text, next) {
			at = inOrder(len(next))
		}
		old = next
	}
	return strings.Join(text, "\n"), nil
}

func inOrder(n int) []int {
	l := make([]int, n)
	for i := range l {
		l[i] = i
	}
	return l
}

// sameEnds counts the lines that a and b share at the start and, after those, at the end.
func sameEnds(a, b []string) (head, tail int) {
	n := min(len(a), len(b))
	for head < n && a[head] == b[head] {
		head++
	}
	for tail < n-head && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}
	return
}

// cleanPage writes the page again without the versions by name: the text before the first of them,
// with what everybody else changed since then put on top, step by step.
// With ready it only takes a text worked out before, and gives errNotReady if that is for other versions.
func cleanPage(tx *sql.Tx, name string, u *User, page int64, ready *rejoined, c *cleaned) error {
	p := &Page{ID: page}
	if err := tx.QueryRow(`select rev, title, deleted from pages where id=?`, page).Scan(&p.Rev, &p.Title, &p.Deleted); err != nil {
		return err
	}
	// The module history gives versions a date (asof). They have an order of their own, below all undated ones.
	var dates bool
	if err := tx.QueryRow(`select count(*) from pragma_table_info('revisions') where name='asof'`).Scan(&dates); err != nil {
		return err
	}
	plain := ""
	if dates {
		if ok, err := cleanDated(tx, name, p, c); err != nil {
			return err
		} else if !ok {
			c.Left = append(c.Left, p.Title)
			return nil
		}
		plain = " and r.asof is null"
	}
	var first int64
	if err := tx.QueryRow(`select coalesce(min(r.id),0) from revisions r where r.page=? and r.author=? and r.hidden=0`+plain, page, name).Scan(&first); err != nil || first == 0 {
		return err
	}
	var l []step
	rows, err := tx.Query(`select r.id, r.author=? or r.hidden from revisions r where r.page=? and r.id>=coalesce((select max(r.id) from revisions r where r.page=? and r.id<?`+plain+`),0)`+plain+` order by r.id`, name, page, page, first)
	if err != nil {
		return err
	}
	for rows.Next() {
		var x step
		if err = rows.Scan(&x.id, &x.bad); err != nil {
			rows.Close()
			return err
		}
		l = append(l, x)
	}
	rows.Close()
	undone, others := 0, false
	for _, x := range l {
		if x.id >= first && x.bad {
			undone++
		} else if x.id > first {
			others = true
		}
	}
	hide := func() error {
		_, err := tx.Exec(`update revisions as r set hidden=1 where r.page=? and r.author=? and r.id>=?`+plain, page, name, first)
		c.Undone += undone
		return err
	}
	if l[0].id == first { // no undated version is older
		var below int64
		if dates {
			if err = tx.QueryRow(`select coalesce((select r.id from revisions r where r.page=? and r.hidden=0 and r.asof is not null order by `+newest+` limit 1),0)`, page).Scan(&below); err != nil {
				return err
			}
		}
		switch {
		case below != 0 && !others: // the dated text holds again
			if err = hide(); err == nil {
				c.Restored++
				err = goBack(tx, p, below)
			}
			return err
		case below != 0:
			l = append([]step{{below, false}}, l...)
		case others:
			c.Left = append(c.Left, p.Title)
			return nil
		default: // this account made the page
			if _, err = tx.Exec(`update pages set deleted=1 where id=?`, page); err == nil {
				if err = unindex(tx, page); err == nil {
					err = hide()
				}
			}
			c.Deleted++
			return err
		}
	}
	var text string
	if ready == nil {
		text, err = rejoin(tx, l)
	} else if !slices.Equal(ready.steps, l) {
		ready.steps = l
		return errNotReady
	} else {
		text, err = ready.text, ready.err
	}
	if errors.Is(err, ErrConflict) {
		c.Left = append(c.Left, p.Title)
		return nil
	} else if err != nil {
		return err
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	now, err := textOf(tx, l[len(l)-1].id)
	if err != nil {
		return err
	}
	if text != now || l[len(l)-1].bad {
		if err = putBack(tx, p, text, u.Name, "Took out edits by a blocked account"); err != nil {
			return err
		}
		c.Restored++
	}
	return hide()
}

// rowReader is the database, or a transaction in it.
type rowReader interface {
	QueryRow(string, ...any) *sql.Row
}

func textOf(tx rowReader, rev int64) (string, error) {
	var b []byte
	if err := tx.QueryRow(`select text from revisions where id=?`, rev).Scan(&b); err != nil {
		return "", err
	}
	return unpack(b)
}

// cleanDated hides the corrections by name of texts that have a date. The text before them holds again.
// It says no, and changes nothing, if somebody else has corrected one of these texts since.
func cleanDated(tx *sql.Tx, name string, p *Page, c *cleaned) (bool, error) {
	const mine = `from revisions r where r.page=? and r.author=? and r.hidden=0 and r.asof is not null`
	var n int
	var built bool
	if err := tx.QueryRow(`select count(*) `+mine, p.ID, name).Scan(&n); err != nil || n == 0 {
		return err == nil, err
	}
	if err := tx.QueryRow(`select exists(select 1 from revisions r join revisions x on x.page=r.page and substr(x.asof,1,10)=substr(r.asof,1,10)
		and coalesce(x.source,'')=coalesce(r.source,'') and (x.combines is null)=(r.combines is null) and x.asof>r.asof and x.author<>r.author and x.hidden=0
		where r.page=? and r.author=? and r.hidden=0 and r.asof is not null)`, p.ID, name).Scan(&built); err != nil || built {
		return false, err
	}
	if _, err := tx.Exec(`update revisions set hidden=1 where id in (select r.id `+mine+`)`, p.ID, name); err != nil {
		return false, err
	}
	c.Undone += n
	var best int64
	if err := tx.QueryRow(`select r.id from revisions r where r.page=? and r.hidden=0 order by `+newest+` limit 1`, p.ID).Scan(&best); err != nil {
		return false, err
	}
	if best == p.Rev {
		return true, nil
	}
	c.Restored++
	return true, goBack(tx, p, best)
}

// goBack makes an older version the current one again.
func goBack(tx *sql.Tx, p *Page, rev int64) error {
	text, err := textOf(tx, rev)
	if err != nil {
		return err
	}
	p.Rev, p.Text = rev, text
	if _, err = tx.Exec(`update pages set rev=? where id=?`, rev, p.ID); err != nil || p.Deleted {
		return err
	}
	if err = unindex(tx, p.ID); err != nil {
		return err
	}
	return index(tx, p.ID, p.Title, text)
}

// putBack adds a version of p, as save does.
func putBack(tx *sql.Tx, p *Page, text, author, comment string) error {
	r, err := tx.Exec(`insert into revisions(page,time,author,comment,size,text) values(?,?,?,?,?,?)`, p.ID, time.Now().Unix(), author, comment, len(text), pack(text))
	if err != nil {
		return err
	}
	was := p.Rev
	p.Text = text
	p.Rev, _ = r.LastInsertId()
	if _, err = tx.Exec(`update pages set rev=? where id=?`, p.Rev, p.ID); err != nil {
		return err
	}
	if p.Deleted {
		return nil
	}
	if err = unindex(tx, p.ID); err != nil {
		return err
	}
	if err = index(tx, p.ID, p.Title, text); err != nil {
		return err
	}
	for _, m := range modules {
		if m.Saved != nil {
			if err = m.Saved(tx, p, was); err != nil {
				return err
			}
		}
	}
	return nil
}
