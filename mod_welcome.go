//go:build !no_welcome && !no_join

package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ---- A first task for a new account
//
// A new account can edit at once. /s/welcome offers it something to do first: look at three edits by
// others, or at passages, and say what it thinks. The answers change nothing. After an hour
// moderators see how they fit with what became of those edits.

const (
	tasks     = 3  // to look at after joining
	tasksADay = 50 // for those who ask for more
	keepQuiet = time.Hour
	keepTasks = 90 * 24 * time.Hour
)

const welcomeSchema = `create table if not exists tasks(name text not null, rev integer not null, part integer not null, answer text not null,
  time integer not null, took integer not null, primary key(name, rev, part)) without rowid;`

func init() {
	register(Module{Name: "welcome",
		Sends:  map[string]Sent{"/s/welcome": Quiet},
		Pages:  []SpecialPage{{"tasks", 1, "welcome", "First tasks", "editors"}},
		Schema: welcomeSchema,
		Start: func(s *Store) error {
			_, err := s.w.Exec(`delete from tasks where time<?`, time.Now().Add(-keepTasks).Unix())
			return err
		},
		Routes: func(s *Server, m *http.ServeMux) {
			m.HandleFunc("GET /s/welcome", s.welcome)
			m.HandleFunc("POST /s/welcome", s.welcome)
		}})
	afterJoin = func(next string) string { return "/s/welcome?next=" + url.QueryEscape(next) }
	noted = (*Server).tasksOf
}

// A task is an edit to judge, or a passage of a page (part 1, 2, ...) to check for mistakes.
type task struct {
	Rev                         int64
	Part, Nth, Of               int
	Title, Removed, Added, Text string
	Shown, Sign                 string
}

func (t *task) sign(name string) string {
	m := hmac.New(sha256.New, joinKey)
	fmt.Fprint(m, "task ", t.Rev, " ", t.Part, " ", t.Shown, " ", name)
	return hex.EncodeToString(m.Sum(nil)[:12])
}

func (s *Server) welcome(w http.ResponseWriter, r *http.Request) {
	next := nextPage(r.FormValue("next"))
	u := s.user(r)
	if u == nil {
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	// Newcomers get three to warm up with. Whoever asks for more, or has edited for longer, gets one after the other.
	_, fresh := accountState(s.r, u.Name)
	more := !fresh || r.Form.Has("more")
	most := tasks
	if inSection(r) {
		more, next = true, "/s/tasks"
	}
	if more {
		most = tasksADay
	}
	d := map[string]any{"Next": next, "Fresh": fresh, "More": more}
	if next == "/s/tasks" {
		d["Back"] = "the open tasks"
	} else if next != "/" {
		d["Back"], _ = url.PathUnescape(strings.ReplaceAll(strings.TrimPrefix(next, "/w/"), "_", " "))
	}
	var n int
	s.r.QueryRow(`select count(*) from tasks where name=? and time>?`, u.Name, time.Now().Add(-24*time.Hour).Unix()).Scan(&n)
	if answer := r.PostFormValue("answer"); r.Method == "POST" && n < most && (answer == "good" || answer == "bad" || answer == "unsure") {
		t := task{Shown: r.PostFormValue("shown")}
		t.Rev, _ = strconv.ParseInt(r.PostFormValue("rev"), 10, 64)
		t.Part, _ = strconv.Atoi(r.PostFormValue("part"))
		if age, ok := stampAge(t.Shown); ok && hmac.Equal([]byte(t.sign(u.Name)), []byte(r.PostFormValue("sign"))) {
			x, err := s.w.Exec(`insert or ignore into tasks values(?,?,?,?,?,?)`, u.Name, t.Rev, t.Part, answer, time.Now().Unix(), int(age.Seconds()))
			if err != nil {
				fail(w, err)
				return
			}
			if k, _ := x.RowsAffected(); k > 0 {
				n++
			}
			d["Said"] = s.became(t)
		}
	}
	if n < most {
		t, err := s.newTask(u.Name)
		if err != nil {
			fail(w, err)
			return
		}
		if t != nil {
			t.Nth, t.Of, t.Shown = n+1, tasks, stamp(time.Now().Unix())
			t.Sign = t.sign(u.Name)
			d["Task"] = t
		}
	}
	if d["Task"] == nil { // the passages with mistakes, which can now be put right
		rows, err := s.r.Query(`select distinct p.title from tasks t join revisions r on r.id=t.rev join pages p on p.id=r.page where t.name=? and t.part>0 and t.answer='bad' and p.deleted=0`, u.Name)
		if err != nil {
			fail(w, err)
			return
		}
		defer rows.Close()
		var l []string
		for rows.Next() {
			var x string
			rows.Scan(&x)
			l = append(l, x)
		}
		d["Mistakes"], d["Done"] = l, n
	}
	w.Header().Set("Cache-Control", "no-store")
	s.html(w, r, "welcome", "First tasks", d)
}

// newTask picks an edit that is at least an hour old, so that nobody is shown vandalism that has just come in.
// Where there are few edits it picks a passage.
func (s *Server) newTask(name string) (*task, error) {
	rows, err := s.r.Query(`select r.id, r.page, p.title, r.hidden or p.deleted or r.time>? or r.author=? or coalesce(j.state,'')='blocked' or exists(select 1 from tasks where name=? and rev=r.id)
		from revisions r join pages p on p.id=r.page left join joined j on j.name=r.author where r.author<>'import' order by r.id desc limit 300`, time.Now().Add(-keepQuiet).Unix(), name, name)
	if err != nil {
		return nil, err
	}
	type edit struct {
		task
		page int64
	}
	var l []edit
	for rows.Next() {
		var e edit
		var no bool
		if rows.Scan(&e.Rev, &e.page, &e.Title, &no); !no {
			l = append(l, e)
		}
	}
	rows.Close()
	rand.Shuffle(len(l), func(i, j int) { l[i], l[j] = l[j], l[i] })
	for _, e := range l[:min(len(l), 5)] {
		was, err := s.below(e.page, e.Rev)
		if err != nil {
			return nil, err
		}
		if _, _, e.Removed, e.Added, err = s.change(was, e.Rev); err != nil {
			return nil, err
		}
		if n := len(e.Removed) + len(e.Added); n > 10 && n < 2000 {
			return &e.task, nil
		}
	}
	var most int64
	s.r.QueryRow(`select coalesce(max(id),0) from pages`).Scan(&most)
	for range 8 {
		var t task
		if s.r.QueryRow(`select p.rev, p.title from pages p join revisions r on r.id=p.rev where p.id>=? and p.deleted=0 and r.author='import' and r.size<200000 limit 1`, rand.Int64N(most+1)).Scan(&t.Rev, &t.Title) != nil {
			continue
		}
		text, _, err := s.text(t.Rev)
		if err != nil {
			return nil, err
		}
		var fit []int
		ps := strings.Split(text, "\n\n")
		for i, p := range ps {
			if p = plainWords(p); len(p) > 120 && len(p) < 700 && prose.MatchString(p) {
				fit = append(fit, i)
			}
		}
		if len(fit) == 0 {
			continue
		}
		i := fit[rand.IntN(len(fit))]
		t.Part, t.Text = i+1, plainWords(ps[i])
		var had bool
		if s.r.QueryRow(`select exists(select 1 from tasks where name=? and rev=? and part=?)`, name, t.Rev, t.Part).Scan(&had); !had {
			return &t, nil
		}
	}
	return nil, nil
}

var (
	linked = regexp.MustCompile(`\[\[(?:[^\]|]*\|)?([^\]|]*)\]\]`)
	prose  = regexp.MustCompile("^[\\p{L}\"“‘(][^<>{}|$`#\\[\\]]*[.!?:;\"”’)]$")
)

func plainWords(p string) string {
	return strings.TrimSpace(strings.ReplaceAll(linked.ReplaceAllString(p, "$1"), "*", ""))
}

// stands says whether an edit is still in its page: whether some line that it added is there, or none that it took out.
func (s *Server) stands(rev int64) bool {
	var page, now int64
	var gone bool
	if s.r.QueryRow(`select r.page, p.rev, r.hidden or p.deleted from revisions r join pages p on p.id=r.page where r.id=?`, rev).Scan(&page, &now, &gone) != nil || gone {
		return false
	}
	was, err := s.below(page, rev)
	if err != nil {
		return false
	}
	_, _, removed, added, err := s.change(was, rev)
	if err != nil {
		return false
	}
	text, _, _ := s.text(now)
	have := map[string]bool{}
	for _, l := range strings.Split(text, "\n") {
		have[l] = true
	}
	some := func(lines string) bool {
		for _, l := range strings.Split(lines, "\n") {
			if strings.TrimSpace(l) != "" && have[l] {
				return true
			}
		}
		return false
	}
	if strings.TrimSpace(added) != "" {
		return some(added)
	}
	return !some(removed)
}

// became tells a newcomer what happened to the edit they judged.
func (s *Server) became(t task) string {
	if t.Part > 0 {
		return "Thank you."
	}
	if s.stands(t.Rev) {
		return "Thank you. That edit is still in the page."
	}
	return "Thank you. That edit is no longer in the page: someone changed it or took it out."
}

// tasksOf tells moderators what an account answered, once an hour has passed.
func (s *Server) tasksOf(name string) string {
	var made int64
	if s.r.QueryRow(`select made from joined where name=?`, name).Scan(&made) != nil || made < time.Now().Add(-keepTasks).Unix() || time.Since(time.Unix(made, 0)) < keepQuiet {
		return ""
	}
	rows, err := s.r.Query(`select rev, part, answer, took from tasks where name=? and time<?`, name, time.Now().Add(-keepQuiet).Unix())
	if err != nil {
		return ""
	}
	var l []task
	var said []string
	n, took := 0, 0
	for rows.Next() {
		var t task
		var a string
		var s int
		rows.Scan(&t.Rev, &t.Part, &a, &s)
		n, took = n+1, took+s
		if t.Part == 0 && a != "unsure" {
			l, said = append(l, t), append(said, a)
		}
	}
	rows.Close()
	if n == 0 {
		return "Skipped the first task."
	}
	fit := 0
	for i, t := range l {
		if s.stands(t.Rev) == (said[i] == "good") {
			fit++
		}
	}
	out := fmt.Sprintf("First task: %d of %d answered, %d seconds each", n, max(n, tasks), took/n)
	if len(l) > 0 {
		out += fmt.Sprintf("; %d of %d answers on edits fit what became of them", fit, len(l))
	}
	return out + "."
}
