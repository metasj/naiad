package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"html/template"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Markdown can be written so that a short text costs minutes or gigabytes: a table with a thousand
// columns and rows, or a hundred thousand open brackets. A text that may do so, and any long one, is
// laid out by a second process with limits of its own. If that one fails, the wiki goes on.

const (
	mostText  = 2 << 20 // bytes in a text that someone saves; the longest real one, Scotland, has 1.3 MB
	mostLinks = 20000   // different links in it; the longest index has 4,500
	mostTags  = 500

	plainText   = 100 << 10 // up to here, and with few marks, a text is laid out by the server itself
	plainMarks  = 8000
	plainCells  = 100000
	plainOutput = 8 << 20

	layoutCPU    = 5         // seconds
	layoutData   = 256 << 20 // bytes the second process may ask for
	layoutOutput = 16 << 20
	layoutWait   = 20 * time.Second
)

// Refused is an error that tells an editor why they may not do something.
type Refused string

func (e Refused) Error() string { return string(e) }

// tooLarge says why a text can't be saved.
func tooLarge(text string) error {
	switch {
	case len(text) > mostText:
		return Refused("Not saved: a page can hold 2 MB of text. Your text is still here: please divide it over more pages.")
	case strings.Count(text, "[[") > mostLinks && len(linksOf(text)) > mostLinks:
		return Refused("Not saved: a page can link to 20,000 others. Your text is still here: please divide it over more pages.")
	case len(tagsOf(text)) > mostTags:
		return Refused("Not saved: a page can have 500 tags.")
	}
	return nil
}

// heavy says whether laying out a text might take long or much memory. It reads the text once.
func heavy(text string) bool {
	if len(text) > plainText {
		return true
	}
	marks, cells, width, target := 0, 0, 0, 0
	for line := range strings.Lines(text) {
		for i := 0; i < len(line); i++ {
			switch line[i] {
			case '[', ']', '*', '_', '~', '`', '<', '>', '\\', '&':
				marks++
			}
		}
		l := strings.TrimLeft(line, " \t>*+0123456789.)")
		if strings.Contains(line, "]:") { // each use of a reference repeats its address
			target = max(target, len(line))
		}
		switch {
		case strings.TrimSpace(line) == "":
			width = 0
		case strings.Contains(l, "-") && strings.Trim(l, "|-: \t\r\n") == "": // every row of a table is filled up to its width
			width = max(width, strings.Count(l, "|")+1)
		}
		cells += width
	}
	return marks > plainMarks || cells > plainCells || target*marks/2 > plainOutput
}

var (
	oneLayout  = make(chan bool, 1) // second processes at a time
	someAtOnce = make(chan bool, 4) // texts the server itself lays out at a time
	failed     sync.Map             // for an hour, the hashes of texts that were too heavy
)

const (
	tooHeavy = `<p class="dim">This page is too heavy to show with its layout. <a href="?raw">Read its plain text</a>.</p>`
	tooBusy  = `<p class="dim">The server is busy with other long pages. Please load this one again in a moment.</p>`
)

// aside lays out a text in a second process.
func (s *Server) aside(text string) (template.HTML, error) {
	key := sha256.Sum256([]byte(text))
	if _, ok := failed.Load(key); ok {
		return tooHeavy, nil
	}
	ctx, stop := context.WithTimeout(context.Background(), layoutWait)
	defer stop()
	select {
	case oneLayout <- true:
		defer func() { <-oneLayout }()
	case <-ctx.Done():
		return tooBusy, nil
	}
	var db string
	if err := s.r.QueryRow(`select file from pragma_database_list where name='main'`).Scan(&db); err != nil {
		return "", err
	}
	program, err := os.Executable()
	if err != nil {
		return "", err
	}
	c := exec.CommandContext(ctx, program, "-db", db, "-files", s.files, "layout", s.page)
	c.Env = append(os.Environ(), "GOMEMLIMIT="+strconv.Itoa(layoutData-96<<20), "NAIAD_LAYOUT=1")
	c.Stdin = strings.NewReader(text)
	out, err := c.Output()
	if err == nil {
		return template.HTML(out), nil
	}
	log.Printf("%q could not be laid out: %v", s.page, err)
	if ctx.Err() != nil {
		return tooBusy, nil
	}
	failed.Store(key, true)
	time.AfterFunc(time.Hour, func() { failed.Delete(key) })
	return tooHeavy, nil
}

// layout is the second process: it reads a text and writes HTML. Its own errors stay out of the log,
// because running out of memory prints a page of them.
func layout(db, files, page string) error {
	if err := limits(); err != nil {
		return err
	}
	r, err := openReaders(db, 4, 1)
	if err != nil {
		return err
	}
	text, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}
	h, err := (&Server{Store: &Store{r, r}, files: files, page: page}).layOut(string(text))
	if err != nil || len(h) > layoutOutput {
		return errors.Join(err, errors.New("no layout"))
	}
	_, err = io.WriteString(os.Stdout, string(h))
	return err
}

// largeOnes are the requests with a large text that are read at a time.
var largeOnes = make(chan bool, 3)

// bounded limits what a request may hold: little from someone without an account, and only a few large texts at once.
func (s *Server) bounded(w http.ResponseWriter, r *http.Request, serve func()) {
	if r.URL.Path == "/upload" || r.URL.Path == "/drafts" { // these have limits of their own
		serve()
		return
	}
	if s.user(r) == nil {
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	} else if r.ContentLength < 0 || r.ContentLength > 1<<20 {
		select {
		case largeOnes <- true:
			defer func() { <-largeOnes }()
		default:
			http.Error(w, "The server is busy with other large texts. Your text is still here, so try again in a moment.", http.StatusServiceUnavailable)
			return
		}
	}
	serve()
}
