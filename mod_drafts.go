//go:build !no_drafts

package main

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/epiclabs-io/diff3"
)

func init() {
	merge = func(rev int64, old, now, mine string) (string, error) {
		if tooManyLines(old, now, mine) {
			return "", &Conflict{rev, []Part{{Now: strings.Split(now, "\n"), Mine: strings.Split(mine, "\n"), Both: true}}}
		}
		if old == "" && now != "" {
			return "", &Conflict{rev, apart(now, mine)}
		}
		t, parts := merge3(old, now, mine)
		if parts != nil {
			return "", &Conflict{rev, parts}
		}
		return t, nil
	}
	register(Module{Name: "drafts",
		Sends:  map[string]Sent{"/s/draft/": Quiet},
		Pages:  []SpecialPage{{"home", 1, "drafts", "Your drafts", "editors"}},
		Schema: mineSchema, Data: draftData,
		Wrote: func(s *Server, r *http.Request, u *User, p *Page) error {
			if r.Method != "POST" || r.PathValue("title") == "" { // a tool, or a correction of an older text, does not publish the draft
				return nil
			}
			return s.dropMine(u.Name, p.Title)
		},
		Renamed: func(tx *sql.Tx, p *Page, old string) error {
			if _, err := tx.Exec(`delete from mine where gone=1 and name=? and user in (select user from mine where title=?)`, fold(p.Title), old); err != nil {
				return err
			}
			_, err := tx.Exec(`update or ignore mine set name=?, title=? where title=?`, fold(p.Title), p.Title, old)
			return err
		},
		Routes: func(s *Server, m *http.ServeMux) {
			m.HandleFunc("GET /s/draft/{title...}", s.showDraft)
			m.HandleFunc("PUT /s/draft/{title...}", s.draft)
			m.HandleFunc("DELETE /s/draft/{title...}", s.draft)
			m.HandleFunc("GET /s/drafts", s.myDrafts)
		}})
}

// draftData counts someone's drafts for the top of the page, opens the editor with their draft, and lists all drafts of a page in its history.
func draftData(s *Server, _ *http.Request, u *User, page string, d map[string]any) (err error) {
	if u != nil {
		var n int
		if err = s.r.QueryRow(`select count(*) from mine where user=? and gone=0`, u.Name).Scan(&n); err != nil {
			return
		}
		d["Drafts"] = n
	}
	switch page {
	case "edit":
		p := d["P"].(*Page)
		if d["Action"] != nil { // another text than the page's own, so its draft doesn't belong here
			return
		}
		if m, e := s.mine(u.Name, p.Title); e == nil && !m.Gone {
			d["Mine"], d["Base"], p.Text = m, m.Base, m.Text
			delete(d, "EditSection") // the draft is one of the whole page, so all of it is edited
			delete(d, "Summary")
		}
	case "history":
		d["Mine"], err = s.draftsOf(d["P"].(*Page).Title)
	}
	return
}

// ---- Personal drafts
//
// The editor saves what someone is writing as their draft of the page. A draft
// remembers the version it was started from, so that publishing it later merges
// it with what others changed in between. It is not part of the page's history.
// Anyone can read a draft, marked as unfinished, but search and lists leave it out.

const mineSchema = `create table if not exists mine(user text not null, name text not null, title text not null, base integer not null,
  time integer not null, text blob not null, gone integer not null default 0, primary key(user, name)) without rowid;
create index if not exists mine_name on mine(name) where gone=0;
`

type Mine struct {
	Title, Text, User string
	Base, Time        int64
	Since             int  // versions others added after Base
	New               bool // no such page yet
	Gone              bool // discarded: only moderators can read it
}

func (s *Store) mine(user, title string) (*Mine, error) {
	m, b := &Mine{User: user}, []byte{}
	if err := s.r.QueryRow(`select title, base, time, text, gone from mine where user=? and name=?`, user, fold(title)).Scan(&m.Title, &m.Base, &m.Time, &b, &m.Gone); err != nil {
		return nil, err
	}
	var err error
	m.Text, err = unpack(b)
	s.r.QueryRow(`select count(*) from revisions r join pages p on p.id=r.page where p.title=? and r.id>?`, m.Title, m.Base).Scan(&m.Since)
	return m, err
}

func (s *Store) allMine(user string) (l []Mine, err error) {
	rows, err := s.r.Query(`select m.title, m.base, m.time, (select count(*) from revisions r where r.page=p.id and r.id>m.base), p.id is null from mine m left join pages p on p.title=m.title where m.user=? and m.gone=0 order by m.time desc`, user)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var m Mine
		if err = rows.Scan(&m.Title, &m.Base, &m.Time, &m.Since, &m.New); err != nil {
			return
		}
		l = append(l, m)
	}
	return l, rows.Err()
}

// draftsOf lists who has a draft of a page.
func (s *Store) draftsOf(title string) (l []Mine, err error) {
	rows, err := s.r.Query(`select user, title, time from mine where name=? and gone=0 order by time desc limit 50`, fold(title))
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var m Mine
		if err = rows.Scan(&m.User, &m.Title, &m.Time); err != nil {
			return
		}
		l = append(l, m)
	}
	return l, rows.Err()
}

// showDraft lets anyone read a draft.
func (s *Server) showDraft(w http.ResponseWriter, r *http.Request) {
	m, err := s.mine(r.FormValue("by"), r.PathValue("title"))
	u := s.user(r)
	mod := u != nil && u.Moderator
	if err == nil && !mod {
		if p, e := s.find(m.Title); m.Gone || e == nil && p.Deleted {
			err = sql.ErrNoRows
		}
	}
	if err == sql.ErrNoRows {
		http.Error(w, "There is no such draft. It may have been published or discarded.", http.StatusNotFound)
		return
	} else if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("X-Robots-Tag", "noindex")
	h, err := s.on(m.Title).render(m.Text)
	if err != nil {
		fail(w, err)
		return
	}
	s.html(w, r, "draft", "Draft of "+m.Title, map[string]any{"M": m, "Body": h})
}

func (s *Store) dropMine(user, title string) error {
	_, err := s.w.Exec(`delete from mine where user=? and name=?`, user, fold(title))
	return err
}

// draft keeps (PUT) or throws away (DELETE) someone's draft of a page.
func (s *Server) draft(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == nil {
		http.Error(w, "Sign in first.", http.StatusUnauthorized)
		return
	}
	title := cleanTitle(r.PathValue("title"))
	if !validTitle(title) {
		http.Error(w, ErrTitle.Error(), http.StatusBadRequest)
		return
	}
	if r.Method == "DELETE" {
		if _, err := s.w.Exec(`update mine set gone=1 where user=? and name=?`, u.Name, fold(title)); err != nil {
			fail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<20))
	if err != nil {
		http.Error(w, "The page is larger than 8 MB.", http.StatusRequestEntityTooLarge)
		return
	}
	base, _ := strconv.ParseInt(strings.Trim(r.Header.Get("If-Match"), `"`), 10, 64)
	text := strings.ReplaceAll(strings.ToValidUTF8(string(b), "\uFFFD"), "\r\n", "\n")
	_, err = s.w.Exec(`insert into mine(user,name,title,base,time,text) values(?,?,?,?,?,?)
		on conflict do update set title=excluded.title, base=excluded.base, time=excluded.time, text=excluded.text, gone=0`, u.Name, fold(title), title, base, time.Now().Unix(), pack(text))
	if err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) myDrafts(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == nil {
		http.Redirect(w, r, "/s/login?next=/s/drafts", http.StatusSeeOther)
		return
	}
	l, err := s.allMine(u.Name)
	if err != nil {
		fail(w, err)
		return
	}
	s.html(w, r, "mine", "Your drafts", map[string]any{"Rows": l})
}

// ---- Merging

// Part is a piece of merged text, in lines: Same, or a passage that both sides changed.
type Part struct {
	Same []string `json:"same,omitempty"`
	Now  []string `json:"now,omitempty"`
	Mine []string `json:"mine,omitempty"`
	Both bool     `json:"both,omitempty"`
}

// Conflict is what stands in the way of a save: the page now has version Rev, and Parts holds both texts.
type Conflict struct {
	Rev   int64  `json:"rev"`
	Parts []Part `json:"parts"`
}

// ServeHTTP tells the editor what clashed.
func (c *Conflict) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusConflict)
	json.NewEncoder(w).Encode(c)
}

func (*Conflict) Error() string   { return ErrConflict.Error() }
func (*Conflict) Is(e error) bool { return e == ErrConflict }

var sentenceRe = regexp.MustCompile(`(?s).*?(?:[.!?]["')\]]*\s+|\||\n)|.+$`)

// merge3 takes each change that only one side made to old. Where both changed the
// same lines it looks at sentences. What then still clashes is a Part with both texts.
func merge3(old, now, mine string) (string, []Part) {
	var parts []Part
	var out []string
	clash := false
	for _, x := range diff3.Diff3MergeWithOptions(strings.Split(mine, "\n"), strings.Split(old, "\n"), strings.Split(now, "\n"), diff3.MergeOptions{Algorithm: diff3.DiffAlgorithmMyers, ExcludeFalseConflicts: true}) {
		same := x.Ok
		if c := x.Conflict; c != nil {
			var ok bool
			if same, ok = sentences(c.O, c.B, c.A); !ok {
				clash = true
				parts = append(parts, Part{Now: c.B, Mine: c.A, Both: true})
				continue
			}
		}
		out = append(out, same...)
		if n := len(parts); n > 0 && !parts[n-1].Both {
			parts[n-1].Same = append(parts[n-1].Same, same...)
		} else {
			parts = append(parts, Part{Same: append([]string{}, same...)})
		}
	}
	if clash {
		return "", parts
	}
	return strings.Join(out, "\n"), nil
}

// apart compares two texts whose common start isn't known, or is hidden: each passage that differs is for the editor to choose.
func apart(now, mine string) (parts []Part) {
	edits(strings.Split(now, "\n"), strings.Split(mine, "\n"), func(op byte, l []string) {
		n := len(parts)
		if op == '=' {
			parts = append(parts, Part{Same: l})
			return
		}
		if n == 0 || !parts[n-1].Both {
			parts = append(parts, Part{Both: true})
			n++
		}
		if op == '-' {
			parts[n-1].Now = append(parts[n-1].Now, l...)
		} else {
			parts[n-1].Mine = append(parts[n-1].Mine, l...)
		}
	})
	return
}

const mostSentences = 32 << 10 // bytes in lines that clash; joining 100 KB of them by sentences can take 1.5 seconds

func sentences(old, now, mine []string) ([]string, bool) {
	if len(old) == 0 {
		return nil, false // both added something here: the order is for the editor to say
	}
	size := 0
	for _, t := range slices.Concat(old, now, mine) {
		size += len(t) + 1
	}
	if size > mostSentences {
		return nil, false
	}
	// An empty string after each sentence keeps changes to two neighbors apart.
	cut := func(l []string) (out []string) {
		for _, t := range sentenceRe.FindAllString(strings.Join(l, "\n"), -1) {
			out = append(out, t, "")
		}
		return
	}
	var b strings.Builder
	for _, x := range diff3.Diff3MergeWithOptions(cut(mine), cut(old), cut(now), diff3.MergeOptions{Algorithm: diff3.DiffAlgorithmMyers, ExcludeFalseConflicts: true}) {
		if x.Conflict != nil {
			return nil, false
		}
		for _, t := range x.Ok {
			b.WriteString(t)
		}
	}
	return strings.Split(b.String(), "\n"), true
}
