// Naiad: a small wiki. One program, one SQLite file.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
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

var errUsage = errors.New("usage")

func validateArgs(args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	switch args[0] {
	case "serve":
		return nil
	case "import", "export", "backup", "token":
		if len(args) >= 2 && args[1] != "" {
			return nil
		}
	case "user":
		if len(args) >= 2 && args[1] != "" && (len(args) == 2 || len(args) == 3 && args[2] == "admin") {
			return nil
		}
	case "moderator":
		if len(args) >= 2 && args[1] != "" && (len(args) == 2 || len(args) == 3 && args[2] == "off") {
			return nil
		}
	}
	for _, m := range modules {
		if m.Commands[args[0]] != nil {
			return nil
		}
	}
	return errUsage
}

func main() {
	db := flag.String("db", "naiad.db", "wiki file")
	addr := flag.String("addr", "127.0.0.1:3000", "address to serve on")
	files := flag.String("files", "", "folder with images")
	name := flag.String("name", "Naiad", "name of the wiki")
	cache := flag.Int("cache", 32, "database cache in MB, for all readers together")
	uploadMax := flag.Int("upload-max", defaultUploadMaxMB, "largest chunked upload in MB (0 disables)")
	uploadDaily := flag.Int("upload-daily", defaultUploadDailyMB, "daily upload limit per account in MB (0 disables)")
	uploadMinFree := flag.Int("upload-min-free", defaultUploadMinFreePct, "keep at least this percent of the disk free on uploads (0 disables)")
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage+moreUsage()); flag.PrintDefaults() }
	flag.Parse()
	if flag.Arg(0) == "layout" { // the server starts this itself, see layout.go
		if layout(*db, *files, flag.Arg(1)) != nil {
			os.Exit(1)
		}
		return
	}
	setUploadLimits(*uploadMax, *uploadDaily, *uploadMinFree)
	err := runCLI(flag.Args(), *db, *addr, *files, *name, *cache)
	if errors.Is(err, errUsage) {
		flag.Usage()
		os.Exit(2)
	}
	check(err)
}

func runCLI(args []string, db, addr, files, name string, cache int) error {
	if err := validateArgs(args); err != nil {
		return err
	}
	st, err := open(db, cache)
	if err != nil {
		return err
	}
	defer st.Close()
	s := &Server{
		Store:         st,
		name:          name,
		files:         files,
		uploadMax:     cliUploadMax,
		uploadDaily:   cliUploadDaily,
		uploadMinFree: cliUploadMinFree,
	}
	switch args[0] {
	case "serve":
		if _, err := static.ReadFile("static/editor.js"); err != nil {
			log.Print("warning: static/editor.js is not embedded; visual editor unavailable (run: sh build.sh)")
		}
		log.Printf("serving %s on http://%s", db, addr)
		h := &http.Server{Addr: addr, Handler: s.handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		errCh := make(chan error, 1)
		go func() {
			if err := h.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- err
			}
			close(errCh)
		}()
		select {
		case err := <-errCh:
			return err
		case <-ctx.Done():
			for _, m := range modules {
				if m.Stop != nil {
					m.Stop(st)
				}
			}
			shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := h.Shutdown(shutCtx); err != nil {
				return err
			}
			return <-errCh
		}
	case "import":
		return importDir(st, args[1])
	case "export":
		return exportDir(st, args[1])
	case "backup":
		_, err := st.w.Exec(`vacuum into ?`, args[1])
		return err
	case "user":
		admin := len(args) > 2 && args[2] == "admin"
		pw := secret()[:20]
		h, err := bcrypt.GenerateFromPassword([]byte(pw), 10)
		if err != nil {
			return err
		}
		if _, err = st.w.Exec(`insert into users values(?,?,?) on conflict(name) do update set hash=excluded.hash, admin=excluded.admin`, args[1], string(h), admin); err != nil {
			return err
		}
		fmt.Println(pw)
		return nil
	case "moderator":
		q := `insert or ignore into moderators select name from users where name=?`
		if len(args) > 2 && args[2] == "off" {
			q = `delete from moderators where name=?`
		}
		if _, err := st.w.Exec(q, args[1]); err != nil {
			return err
		}
		var is bool
		if err := st.r.QueryRow(`select admin or name in moderators from users where name=?`, args[1]).Scan(&is); err != nil {
			return err
		}
		fmt.Println(map[bool]string{true: "may moderate", false: "may not moderate"}[is])
		return nil
	case "token":
		var n string
		if err := st.r.QueryRow(`select name from users where name=?`, args[1]).Scan(&n); err != nil {
			return err
		}
		t, err := s.newSession(n, 365*24*time.Hour)
		if err != nil {
			return err
		}
		fmt.Println(t)
		return nil
	default:
		for _, m := range modules {
			if f := m.Commands[args[0]]; f != nil {
				return f(s, args[1:])
			}
		}
		return errUsage
	}
}

func importDir(st *Store, root string) error {
	n, out := 0, 0
	reasons := map[string]int{}
	b := st.bulk()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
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
			reasons[why]++
			fmt.Fprintf(os.Stderr, "left out %s: %s\n", p, why)
			return nil
		}
		n++
		return err
	})
	if err != nil {
		return err
	}
	if err := b.done(); err != nil {
		return err
	}
	for _, d := range b.Dupes {
		fmt.Fprintf(os.Stderr, "warning: %q differs only in case from %q\n", d[0], d[1])
	}
	fmt.Println(n, "pages")
	if out > 0 {
		var parts []string
		for why, count := range reasons {
			parts = append(parts, fmt.Sprintf("%d %s", count, why))
		}
		fmt.Printf("%d files left out (%s)\n", out, strings.Join(parts, ", "))
	}
	if len(b.Dupes) > 0 {
		fmt.Printf("%d pages differ only in case from an earlier page, named above\n", len(b.Dupes))
	}
	return nil
}

func exportDir(st *Store, dir string) error {
	rows, err := st.r.Query(`select p.title, r.text from pages p join revisions r on r.id=p.rev where p.deleted=0`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var t string
		var b []byte
		if err := rows.Scan(&t, &b); err != nil {
			return err
		}
		text, err := unpack(b)
		if err != nil {
			return err
		}
		t = fileOf(t)
		if !filepath.IsLocal(t + ".md") {
			log.Printf("skipped %q: not a usable file name", t)
			continue
		}
		p := filepath.Join(dir, filepath.FromSlash(t)+".md")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			return err
		}
	}
	return rows.Err()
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
