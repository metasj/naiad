// Sandbox hosts saved versions of Naiad beside each other, each with its own copy of a wiki.
//
//	sandbox -dir FOLDER
//
// FOLDER/v1 holds the program (naiad), its own pages (own) and one line about it (about.txt).
// Its wiki is made from FOLDER/base/pages.db and those pages when this program starts, every day at
// resetHour, and when edits have filled much space. Nothing written there is kept.
//
// Everyone can sign in, as guest or as admin. The wikis have secret passwords, new each time, and the
// sign-in form takes the names as passwords. No page of a wiki can change a password.
//
// Its pages are at /sandbox/v1/TITLE and the rest of it at /sandbox/v1/-/. The programs run
// unchanged: they believe they are at / and this one translates their addresses.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const prefix = "/sandbox/"

type version struct {
	Name, About string // "v1"
	base        string // "/sandbox/v1/"
	home        string // the page shown there: "/w/Welcome_Visitors"
	html, js    *strings.Replacer
	proxy       *httputil.ReverseProxy

	mu   sync.Mutex
	pass map[string]string // the wiki's own passwords of the shared accounts
}

const (
	resetHour = 11        // UTC, which is 3 in the night in Los Angeles, 4 in summer
	maxGrowth = 300 << 20 // bytes of edits, then the wiki is made anew at once
	maxBody   = 1 << 20   // bytes in one request
)

const notice = `</nav><p style="margin:0;padding:5px 16px;border-bottom:1px solid;font:14px/1.5 system-ui,sans-serif"><b>Sandbox.</b> Try anything: sign in as <b>guest</b> (password guest) or <b>admin</b> (password admin). Changes are not kept. This wiki is recreated from scratch every day at 11:00 UTC, or sooner.</p>`

// secret puts the wiki's own password into the form of someone who signs in to a shared account.
func (v *version) secret(form string) string {
	f, err := url.ParseQuery(form)
	if err != nil {
		return form
	}
	name := strings.ToLower(strings.TrimSpace(f.Get("name")))
	v.mu.Lock()
	defer v.mu.Unlock()
	if p := v.pass[name]; p != "" && f.Get("password") == name {
		f.Set("name", name)
		f.Set("password", p)
	}
	return f.Encode()
}

// out turns an address inside a program into the one that browsers see.
func (v *version) out(p string) string {
	switch {
	case p == "/" || p == v.home:
		return v.base
	case strings.HasPrefix(p, "/w/"):
		return v.base + p[3:]
	case strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//"):
		return v.base + "-" + p
	}
	return p
}

// in is the way back.
func (v *version) in(p string) string {
	p = "/" + strings.TrimPrefix(p, v.base)
	if p == "/" {
		return v.home
	}
	if rest, ok := strings.CutPrefix(p, "/-/"); ok {
		return "/" + rest
	}
	return "/w" + p
}

// Paths that the scripts of Naiad's versions ask for.
var asked = strings.Fields("s suggest exists preview draft f upload files note")

func newVersion(name, about, home, addr string) *version {
	v := &version{Name: name, About: about, base: prefix + name + "/", home: "/w/" + home}
	// Quotes in the text of a page are escaped, so these stand only in the program's own markup.
	var h, j []string
	for _, a := range []string{` href="`, ` src="`, ` action="`} {
		h = append(h, a+`//`, a+`//`, a+`/w/`, a+v.base, a+`/"`, a+v.base+`"`, a+`/`, a+v.base+`-/`)
	}
	h = append(h, ` srcset="/f/`, ` srcset="`+v.base+`-/f/`, `w, /f/`, `w, `+v.base+`-/f/`)
	for _, q := range []string{`"`, "'", "`"} {
		j = append(j, q+"/w/", q+v.base)
		for _, p := range asked {
			for _, end := range []string{"/", "?", q} {
				j = append(j, q+"/"+p+end, q+v.base+"-/"+p+end)
			}
		}
	}
	h = append(h, `</nav>`, notice)
	v.html, v.js = strings.NewReplacer(h...), strings.NewReplacer(j...)
	to := &url.URL{Scheme: "http", Host: addr}
	cookie := "naiad-" + name
	v.proxy = &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			esc := v.in(r.In.URL.EscapedPath())
			r.Out.URL.RawPath = esc
			r.Out.URL.Path, _ = url.PathUnescape(esc)
			r.Out.URL.Scheme, r.Out.URL.Host = to.Scheme, to.Host
			r.Out.Host = r.In.Host
			r.Out.Header.Set("X-Forwarded-Proto", r.In.Header.Get("X-Forwarded-Proto"))
			r.Out.Header["X-Forwarded-For"] = r.In.Header["X-Forwarded-For"] // the version counts wrong passwords by address
			r.Out.Header.Del("Accept-Encoding")
			r.Out.Header.Del("Authorization")
			if r.In.Method == "POST" && (r.Out.URL.Path == "/s/login" || r.Out.URL.Path == "/login") { // the second in versions before 0.1
				b, _ := io.ReadAll(r.In.Body)
				f := v.secret(string(b))
				r.Out.Body, r.Out.ContentLength = io.NopCloser(strings.NewReader(f)), int64(len(f))
				r.Out.Header.Set("Content-Length", strconv.Itoa(len(f)))
			}
			// A version gets its own sign-in only, never that of the live wiki.
			r.Out.Header.Del("Cookie")
			if c, err := r.In.Cookie(cookie); err == nil {
				r.Out.AddCookie(&http.Cookie{Name: "naiad", Value: c.Value})
			}
		},
		ModifyResponse: func(r *http.Response) error {
			for _, k := range []string{"Location", "X-Page"} {
				if l := r.Header.Get(k); l != "" {
					r.Header.Set(k, v.out(l))
				}
			}
			cookies := r.Cookies()
			r.Header.Del("Set-Cookie")
			for _, c := range cookies {
				c.Name, c.Path = cookie, v.base
				r.Header.Add("Set-Cookie", c.String())
			}
			r.Header.Set("X-Robots-Tag", "noindex")
			re, kind := v.html, r.Header.Get("Content-Type")
			if strings.Contains(kind, "javascript") {
				re = v.js
			} else if !strings.HasPrefix(kind, "text/html") {
				return nil
			}
			if r.Request.Method == "HEAD" || r.StatusCode == http.StatusNotModified || r.StatusCode == http.StatusNoContent {
				return nil
			}
			b, err := io.ReadAll(r.Body)
			r.Body.Close()
			if err != nil {
				return err
			}
			t := re.Replace(string(b))
			r.Body, r.ContentLength = io.NopCloser(strings.NewReader(t)), int64(len(t))
			r.Header.Set("Content-Length", strconv.Itoa(len(t)))
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if errors.As(err, new(*http.MaxBytesError)) {
				http.Error(w, "The sandbox takes 1 MB at a time.", http.StatusRequestEntityTooLarge)
				return
			}
			log.Print(name, ": ", err)
			http.Error(w, "This version is not answering. It starts again by itself.", http.StatusBadGateway)
		},
	}
	return v
}

// make builds the wiki of a version from scratch in dir/next.
func (v *version) make(dir string) (map[string]string, error) {
	next := filepath.Join(dir, "next")
	if err := errors.Join(os.RemoveAll(next), os.Mkdir(next, 0o750)); err != nil {
		return nil, err
	}
	in, err := os.Open(filepath.Join(dir, "..", "base", "pages.db"))
	if err != nil {
		return nil, err
	}
	defer in.Close()
	out, err := os.Create(filepath.Join(next, "wiki.db"))
	if err != nil {
		return nil, err
	}
	_, err = io.Copy(out, in)
	if err = errors.Join(err, out.Close()); err != nil {
		return nil, err
	}
	naiad := func(args ...string) (string, error) {
		c := exec.Command("./naiad", append([]string{"-db", "next/wiki.db", "-cache", "16"}, args...)...)
		c.Dir, c.Stderr = dir, os.Stderr
		b, err := c.Output()
		return strings.TrimSpace(string(b)), err
	}
	_, e1 := naiad("import", "own")
	guest, e2 := naiad("user", "guest")
	admin, e3 := naiad("user", "admin", "admin")
	return map[string]string{"guest": guest, "admin": admin}, errors.Join(e1, e2, e3)
}

// swap puts the wiki that was made into place, while the program is off.
func (v *version) swap(dir string, pass map[string]string) error {
	now := filepath.Join(dir, "now")
	if err := errors.Join(os.RemoveAll(now), os.Rename(filepath.Join(dir, "next"), now)); err != nil {
		return err
	}
	v.mu.Lock()
	v.pass = pass
	v.mu.Unlock()
	return nil
}

func size(folder string) (n int64) {
	l, _ := os.ReadDir(folder)
	for _, f := range l {
		if i, err := f.Info(); err == nil {
			n += i.Size()
		}
	}
	return
}

func nextReset(t time.Time) time.Time {
	t = t.UTC()
	r := time.Date(t.Year(), t.Month(), t.Day(), resetHour, 0, 0, 0, time.UTC)
	if !r.After(t) {
		r = r.AddDate(0, 0, 1)
	}
	return r
}

// run keeps the program of a version going and makes its wiki anew when it is time.
func (v *version) run(dir, addr string) {
	var pass map[string]string // of a wiki that is made and waits in dir/next
	var err error
	for {
		if pass, err = v.make(dir); err == nil {
			err = v.swap(dir, pass)
		}
		if err == nil {
			break
		}
		log.Print(dir, ": the wiki could not be made: ", err)
		time.Sleep(time.Minute)
	}
	clean, reset := size(filepath.Join(dir, "now")), nextReset(time.Now())
	for {
		c := exec.Command("./naiad", "-db", "now/wiki.db", "-files", "files", "-cache", "16", "-name", "Naiad "+v.Name, "-addr", addr, "serve")
		c.Dir, c.Stdout, c.Stderr = dir, os.Stdout, os.Stderr
		ended := make(chan error, 1)
		if err := c.Start(); err != nil {
			ended <- err
		} else {
			go func() { ended <- c.Wait() }()
		}
		for on := true; on; {
			select {
			case err := <-ended:
				log.Print(dir, " ended: ", err)
				time.Sleep(3 * time.Second)
				on = false
			case <-time.After(checkEvery):
				if time.Now().Before(reset) && size(filepath.Join(dir, "now")) < clean+maxGrowth {
					continue
				}
				if pass, err = v.make(dir); err != nil { // the old one goes on
					log.Print(dir, ": the wiki could not be made anew: ", err)
					reset = time.Now().Add(time.Hour)
					continue
				}
				c.Process.Kill()
				<-ended
				if err = v.swap(dir, pass); err != nil {
					log.Fatal(err) // systemd starts everything again
				}
				reset, on = nextReset(time.Now()), false
				log.Print(dir, ": made anew")
			}
		}
	}
}

var checkEvery = 20 * time.Second

func freeAddr() string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

var index = template.Must(template.New("").Parse(`<!DOCTYPE html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>Naiad versions</title>
<style>:root{color-scheme:light dark}body{max-width:44rem;margin:0 auto;padding:16px;font:17px/1.55 Georgia,serif}</style>
<h1>Naiad versions</h1><p>Each has its own copy of the pages. Everyone can sign in and edit, as guest or as admin. Changes are not kept: each wiki is recreated from scratch every day.</p><ul>{{range .}}<li><a href="{{.Name}}/">{{.Name}}</a> {{.About}}</li>{{end}}</ul>`))

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*$`)

func handler(l []*version) http.Handler {
	byName := map[string]*version{}
	for _, v := range l {
		byName[v.Name] = v
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rest, ok := strings.CutPrefix(r.URL.Path, prefix)
		name, _, page := strings.Cut(rest, "/")
		v := byName[name]
		switch {
		case ok && rest == "":
			var b bytes.Buffer
			index.Execute(&b, l)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("X-Robots-Tag", "noindex")
			w.Write(b.Bytes())
		case !ok || v == nil:
			http.NotFound(w, r)
		case !page:
			http.Redirect(w, r, v.base, http.StatusMovedPermanently)
		default:
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
			v.proxy.ServeHTTP(w, r)
		}
	})
}

func main() {
	dir := flag.String("dir", "/srv/naiad-sandbox", "folder with the versions")
	addr := flag.String("addr", "127.0.0.1:3100", "address to serve on")
	flag.Parse()
	found, _ := filepath.Glob(filepath.Join(*dir, "*", "naiad"))
	var l []*version
	for _, f := range found {
		d := filepath.Dir(f)
		name := filepath.Base(d)
		if !nameRe.MatchString(name) {
			continue
		}
		about, _ := os.ReadFile(filepath.Join(d, "about.txt"))
		home, _ := os.ReadFile(filepath.Join(d, "home.txt"))
		if len(bytes.TrimSpace(home)) == 0 {
			home = []byte("index")
		}
		a := freeAddr()
		v := newVersion(name, strings.TrimSpace(string(about)), strings.TrimSpace(string(home)), a)
		l = append(l, v)
		go v.run(d, a)
	}
	fmt.Println(len(l), "versions")
	log.Fatal((&http.Server{Addr: *addr, Handler: handler(l), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}).ListenAndServe())
}
