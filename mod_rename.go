//go:build !no_rename

package main

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

func init() {
	register(Module{Name: "rename",
		Sends: map[string]Sent{"/s/rename": Shown},
		Usage: `  rename FILE         give pages new titles, from lines "old title TAB new title"; a title given already is passed over
`,
		Commands: map[string]func(*Server, []string) error{"rename": renameList}, Routes: func(s *Server, m *http.ServeMux) { m.HandleFunc("POST /s/rename", s.renamePage) },
		View: func(s *Server, w http.ResponseWriter, r *http.Request, p *Page, _ int64) bool {
			if !r.URL.Query().Has("rename") {
				return false
			}
			s.renameForm(w, r, p, p.Title, nil)
			return true
		}})
}

var (
	errTaken = errors.New("There is already a page with this title.")
	errFixed = errors.New("Pictures and tag pages can't be renamed, because their names are used in other pages.")
)

// fixedTitle tells whether other pages use a title in more ways than in links.
func fixedTitle(t string) bool {
	return imageRe.MatchString(t) || strings.HasSuffix(fold(t), ".txt") || strings.HasPrefix(fold(t), "t:")
}

// rename gives a page a new title. The page keeps its history, and a page at the old title leads to it.
func (s *Store) rename(from, to, author string) (string, error) {
	from, to = cleanTitle(from), cleanTitle(to)
	if !validTitle(to) {
		return "", ErrTitle
	}
	if fixedTitle(from) || fixedTitle(to) {
		return "", errFixed
	}
	if from == to {
		return to, nil
	}
	tx, err := s.w.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	p, err := pageIn(tx, `p.title=?`, from)
	if err != nil {
		return "", err
	}
	if p.Deleted {
		return "", ErrDeleted
	}
	there, err := pageIn(tx, `p.name=(select id from names where name=?) and p.id<>? limit 1`, fold(to), p.ID)
	if err == sql.ErrNoRows {
		there = nil
	} else if err != nil {
		return "", err
	} else if m := redirectRe.FindStringSubmatch(there.Text); there.Deleted || there.Title != to || m == nil || fold(m[1]) != fold(from) || !isRedirect(there.Text) {
		return "", errTaken
	}
	// A page that only led here changes places with this one, so a page can go back to a title it had.
	if there != nil {
		if _, err = tx.Exec(`update pages set title='' where id=?`, there.ID); err != nil {
			return "", err
		}
	}
	if err = retitle(tx, p, to); err != nil {
		return "", err
	}
	text := p.Text
	front := text[:len(text)-len(body(text))]
	if first, rest, _ := strings.Cut(strings.TrimLeft(body(text), "\n"), "\n"); headingRe.ReplaceAllString(first, "") == from && first != from {
		text = front + "# " + to + "\n" + rest
	}
	if err = put(tx, p, text, author, "Renamed from "+from); err != nil {
		return "", err
	}
	if fold(from) != fold(to) {
		if there == nil {
			there = &Page{}
			r, err := tx.Exec(`insert into pages(title,name,rev) values(?,?,0)`, from, 0)
			if err != nil {
				return "", err
			}
			there.ID, _ = r.LastInsertId()
		}
		if err = retitle(tx, there, from); err != nil {
			return "", err
		}
		if err = put(tx, there, "---\ntags: redirect\n---\nSee [["+to+"]].\n", author, "Renamed to "+to); err != nil {
			return "", err
		}
	}
	for _, m := range modules {
		if m.Renamed != nil {
			if err = m.Renamed(tx, p, from); err != nil {
				return "", err
			}
		}
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	for _, m := range modules {
		if m.AfterRename != nil {
			m.AfterRename(s, p, from)
		}
	}
	return to, nil
}

// renameList renames the pages that a file names. Each keeps its history and its comments. Running it again changes nothing.
func renameList(s *Server, args []string) error {
	if len(args) != 1 {
		return errors.New("give a file")
	}
	b, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	n := 0
	for i, l := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		old, title, ok := strings.Cut(strings.TrimSuffix(l, "\r"), "\t")
		if !ok {
			return fmt.Errorf("line %d has no tab", i+1)
		}
		p, err := pageAt(s.Store, old)
		if err != nil {
			return fmt.Errorf("%s: %w", old, err)
		}
		if t, _ := redirectOf(p.Text); t != "" && fold(t) == fold(title) {
			continue
		}
		if _, err = s.rename(old, title, "import"); err != nil {
			return fmt.Errorf("%s: %w", old, err)
		}
		n++
	}
	fmt.Println(n, "pages renamed")
	return nil
}

func pageAt(s *Store, title string) (*Page, error) {
	p, err := s.find(title)
	if err == nil {
		p.Text, _, err = s.text(p.Rev)
	}
	return p, err
}

var headingRe = regexp.MustCompile(`^#\s+|\s+$`)

func body(text string) string { _, b := split(text); return b }

func isRedirect(text string) bool {
	for _, t := range tagsOf(text) {
		if t == "redirect" {
			return true
		}
	}
	return false
}

func pageIn(tx *sql.Tx, where string, args ...any) (*Page, error) {
	p := &Page{}
	var b []byte
	err := tx.QueryRow(`select `+pageCols+`, r.text from pages p join revisions r on r.id=p.rev where `+where, args...).Scan(&p.ID, &p.Name, &p.Rev, &p.Title, &p.Deleted, &b)
	if err == nil {
		p.Text, err = unpack(b)
	}
	return p, err
}

func retitle(tx *sql.Tx, p *Page, title string) (err error) {
	if p.Name, err = nameID(tx, fold(title)); err == nil {
		p.Title = title
		_, err = tx.Exec(`update pages set title=?, name=? where id=?`, title, p.Name, p.ID)
	}
	return
}

// put adds a version of p, as save does.
func put(tx *sql.Tx, p *Page, text, author, comment string) error {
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

func (s *Server) renameForm(w http.ResponseWriter, r *http.Request, p *Page, to string, why error) {
	if s.user(r) == nil {
		http.Error(w, "Sign in first.", http.StatusUnauthorized)
		return
	}
	if why != nil {
		w.WriteHeader(http.StatusConflict)
	}
	s.html(w, r, "rename", "Rename "+p.Title, map[string]any{"P": p, "To": to, "Why": why})
}

func (s *Server) renamePage(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == nil {
		http.Error(w, "Sign in first.", http.StatusUnauthorized)
		return
	}
	p, err := s.find(r.PostFormValue("title"))
	if err != nil || p.Deleted {
		http.NotFound(w, r)
		return
	}
	to, err := s.rename(p.Title, r.PostFormValue("to"), u.Name)
	switch err {
	case nil:
		http.Redirect(w, r, pageURL(to), http.StatusSeeOther)
	case ErrTitle, ErrDeleted, errTaken, errFixed:
		s.renameForm(w, r, p, r.PostFormValue("to"), err)
	default:
		if errors.As(err, new(Refused)) {
			s.renameForm(w, r, p, r.PostFormValue("to"), err)
			return
		}
		fail(w, err)
	}
}
