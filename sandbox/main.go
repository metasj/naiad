// Sandbox hosts saved versions of Naiad beside each other, each with its own copy of a wiki.
//
//	sandbox -dir FOLDER
//
// FOLDER/v1 holds the program (naiad), its wiki (wiki.db) and one line about it (about.txt).
// Its pages are at /sandbox/v1/TITLE and the rest of it at /sandbox/v1/-/. The programs run
// unchanged: they believe they are at / and this one translates their addresses.
package main

import (
	"bytes"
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
	"time"
)

const prefix = "/sandbox/"

type version struct {
	Name, About string // "v1"
	base        string // "/sandbox/v1/"
	home        string // the page shown there: "/w/Welcome_Visitors"
	html, js    *strings.Replacer
	proxy       *httputil.ReverseProxy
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
var asked = strings.Fields("suggest exists preview draft f upload files note")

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
			log.Print(name, ": ", err)
			http.Error(w, "This version is not answering. It starts again by itself.", http.StatusBadGateway)
		},
	}
	return v
}

// run keeps the program of a version going.
func run(dir, addr, title string) {
	for {
		c := exec.Command("./naiad", "-db", "wiki.db", "-files", "files", "-cache", "16", "-name", title, "-addr", addr, "serve")
		c.Dir, c.Stdout, c.Stderr = dir, os.Stdout, os.Stderr
		log.Print(dir, " ended: ", c.Run())
		time.Sleep(3 * time.Second)
	}
}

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
<h1>Naiad versions</h1><p>Each has its own copy of the pages. Edits made here do not reach the live wiki.</p><ul>{{range .}}<li><a href="{{.Name}}/">{{.Name}}</a> {{.About}}</li>{{end}}</ul>`))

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
		l = append(l, newVersion(name, strings.TrimSpace(string(about)), strings.TrimSpace(string(home)), a))
		go run(d, a, "Naiad "+name)
	}
	fmt.Println(len(l), "versions")
	log.Fatal((&http.Server{Addr: *addr, Handler: handler(l), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}).ListenAndServe())
}
