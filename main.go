// Naiad: a small wiki. One program, one SQLite file.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const usage = `naiad [-db FILE] COMMAND
  serve               start the wiki
  import FOLDER       add every .md file; the path without .md is the title;
                      names the files it has to leave out
  export FOLDER       write every page as a .md file
  backup FILE         write a complete copy while the wiki keeps running
  user NAME [admin]   add an account or change its password; prints the password
  moderator NAME [off]  let an account delete, restore and hide, and set up published
                      works; only admins block accounts
  token NAME          print a one-year access token for an agent or a tool
`

func main() {
	db := flag.String("db", "naiad.db", "wiki file")
	addr := flag.String("addr", "127.0.0.1:3000", "address to serve on")
	files := flag.String("files", "", "folder with images")
	name := flag.String("name", "Naiad", "name of the wiki")
	cache := flag.Int("cache", 32, "database cache in MB, for all readers together")
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage+moreUsage()); flag.PrintDefaults() }
	flag.Parse()
	if flag.Arg(0) == "layout" { // the server starts this itself, see layout.go
		if layout(*db, *files, flag.Arg(1)) != nil {
			os.Exit(1)
		}
		return
	}
	st, err := open(*db, *cache)
	check(err)
	s := &Server{Store: st, name: *name, files: *files}
	switch flag.Arg(0) {
	case "serve":
		log.Printf("serving %s on http://%s", *db, *addr)
		h := &http.Server{Addr: *addr, Handler: s.handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
		log.Fatal(h.ListenAndServe())
	case "import":
		root := flag.Arg(1)
		n, out := 0, 0
		b := st.bulk()
		check(filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && strings.HasPrefix(d.Name(), ".") && p != root {
				return filepath.SkipDir
			}
			if d.IsDir() || !strings.HasSuffix(p, ".md") {
				return nil
			}
			text, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, strings.TrimSuffix(p, ".md"))
			err = b.add(titleOfFile(filepath.ToSlash(rel)), string(text))
			if err == ErrTitle || errors.As(err, new(Refused)) {
				out++
				why, _, _ := strings.Cut(strings.TrimPrefix(err.Error(), "Not saved: "), ". ")
				fmt.Fprintf(os.Stderr, "left out %s: %s\n", p, why)
				return nil
			}
			n++
			return err
		}))
		check(b.done())
		fmt.Println(n, "pages")
		if out > 0 {
			fmt.Println(out, "files left out, named above")
		}
	case "export":
		rows, err := st.r.Query(`select p.title, r.text from pages p join revisions r on r.id=p.rev where p.deleted=0`)
		check(err)
		for rows.Next() {
			var t string
			var b []byte
			check(rows.Scan(&t, &b))
			text, err := unpack(b)
			check(err)
			t = fileOf(t)
			if !filepath.IsLocal(t + ".md") {
				log.Printf("skipped %q: not a usable file name", t)
				continue
			}
			p := filepath.Join(flag.Arg(1), filepath.FromSlash(t)+".md")
			check(os.MkdirAll(filepath.Dir(p), 0o755))
			check(os.WriteFile(p, []byte(text), 0o644))
		}
		check(rows.Err())
	case "backup":
		_, err := st.w.Exec(`vacuum into ?`, flag.Arg(1))
		check(err)
	case "user":
		pw := secret()[:20]
		h, err := bcrypt.GenerateFromPassword([]byte(pw), 10)
		check(err)
		_, err = st.w.Exec(`insert into users values(?,?,?) on conflict(name) do update set hash=excluded.hash, admin=excluded.admin`, flag.Arg(1), string(h), flag.Arg(2) == "admin")
		check(err)
		fmt.Println(pw)
	case "moderator":
		q := `insert or ignore into moderators select name from users where name=?`
		if flag.Arg(2) == "off" {
			q = `delete from moderators where name=?`
		}
		_, err := st.w.Exec(q, flag.Arg(1))
		check(err)
		var is bool
		check(st.r.QueryRow(`select admin or name in moderators from users where name=?`, flag.Arg(1)).Scan(&is))
		fmt.Println(map[bool]string{true: "may moderate", false: "may not moderate"}[is])
	case "token":
		var n string
		check(st.r.QueryRow(`select name from users where name=?`, flag.Arg(1)).Scan(&n))
		t, err := s.newSession(n, 365*24*time.Hour)
		check(err)
		fmt.Println(t)
	default:
		for _, m := range modules {
			if f := m.Commands[flag.Arg(0)]; f != nil {
				check(f(s, flag.Args()[1:]))
				return
			}
		}
		flag.Usage()
		os.Exit(2)
	}
}

func moreUsage() (t string) {
	for _, m := range modules {
		t += m.Usage
	}
	return
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
