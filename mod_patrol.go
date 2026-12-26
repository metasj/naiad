//go:build !no_patrol

package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---- For moderators
//
// A moderator is an account that may block, clean up and slow down, and nothing else an admin can do.
// GET /patrol lists new accounts, one line each however much they write. POST /patrol cleans up
// after an account in one step, slows all new accounts down together, or pauses sign-ups.

func init() {
	register(Module{Name: "patrol", Guard: patrolGuard,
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

// patrol lists the accounts that have edited after version ?after=, with their first three edits still standing.
func (s *Server) patrol(w http.ResponseWriter, r *http.Request) {
	if !s.moderates(s.user(r)) {
		http.Error(w, "Only moderators can see this.", http.StatusForbidden)
		return
	}
	after, _ := strconv.ParseInt(r.FormValue("after"), 10, 64)
	rows, err := s.r.Query(`select r.author, coalesce(j.made,0), count(*), sum(not exists(select 1 from revisions x where x.page=r.page and x.id<r.id))
		from revisions r left join joined j on j.name=r.author join users u on u.name=r.author
		where r.id>? and r.author<>'import' and r.hidden=0 and u.admin=0 and coalesce(j.state,'') not in ('blocked','moderator') group by r.author order by count(*) desc limit 200`, after)
	if err != nil {
		fail(w, err)
		return
	}
	l := []watched{}
	for rows.Next() {
		var a watched
		rows.Scan(&a.Name, &a.Made, &a.Edits, &a.Pages)
		l = append(l, a)
	}
	rows.Close()
	for i := range l {
		if err = s.latest(&l[i], after); err != nil {
			fail(w, err)
			return
		}
	}
	var last int64
	s.r.QueryRow(`select coalesce(max(id),0) from revisions`).Scan(&last)
	brake.Lock()
	d := map[string]any{"accounts": l, "last": last, "slow": time.Now().Before(brake.slow), "closed": time.Now().Before(brake.closed)}
	brake.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(d)
}

func (s *Server) latest(a *watched, after int64) error {
	rows, err := s.r.Query(`select r.id, p.title, r.comment, coalesce((select max(x.id) from revisions x where x.page=r.page and x.id<r.id),0)
		from revisions r join pages p on p.id=r.page where r.author=? and r.author<>'import' and r.hidden=0 and r.id>? order by r.time, r.id limit 3`, a.Name, after)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var e watchedEdit
		var was int64
		rows.Scan(&e.ID, &e.Title, &e.Comment, &was)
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
	n, _ := strconv.Atoi(r.PostFormValue("minutes"))
	until := time.Now().Add(time.Duration(min(max(n, 0), 60)) * time.Minute)
	var out any = "ok"
	switch r.PostFormValue("do") {
	case "slow":
		share, _ := strconv.Atoi(r.PostFormValue("share"))
		brake.Lock()
		brake.slow, brake.share = until, share
		brake.Unlock()
	case "close":
		brake.Lock()
		brake.closed = until
		brake.Unlock()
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
		out = c
	default:
		http.Error(w, "There is no such action.", http.StatusBadRequest)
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
	tx, err := s.w.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, x := range work {
		if err = cleanPage(tx, name, u, x, c); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// cleanPage writes the page again without the versions by name: the text before the first of them,
// with what everybody else changed since then put on top, step by step.
func cleanPage(tx *sql.Tx, name string, u *User, page int64, c *cleaned) error {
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
	type step struct {
		id  int64
		bad bool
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
	// One text after the other, because a long page can have hundreds of versions.
	text, err := textOf(tx, l[0].id)
	if err != nil {
		return err
	}
	for i := 1; i < len(l); i++ {
		if l[i].bad {
			continue
		}
		before, err := textOf(tx, l[i-1].id)
		if err != nil {
			return err
		}
		after, err := textOf(tx, l[i].id)
		if err != nil {
			return err
		}
		if text == before || text == after {
			text = after
		} else if text, err = merge(l[i].id, before, text, after); err != nil {
			c.Left = append(c.Left, p.Title)
			return nil
		}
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

func textOf(tx *sql.Tx, rev int64) (string, error) {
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
