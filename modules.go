package main

import (
	"bytes"
	"database/sql"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/yuin/goldmark"
)

// ---- Modules
//
// A module adds one feature. It is a file mod_NAME.go and a folder mods/NAME, and build.sh can leave
// it out. It fills in only the hooks it needs. mods/README.md says how to write one.

type Module struct {
	Name        string
	Schema      string                                                                           // its own tables
	Start       func(s *Store) error                                                             // brings an older wiki file up to date
	Stop        func(s *Store)                                                                   // flushes state and closes streams when the server stops
	Deleted     func(s *Store, p *Page)                                                          // p has just been deleted
	Index       func(tx *sql.Tx, page int64, title, text string) error                           // the current text of a page has gone into links, tags and search
	Exist       func(s *Store, names []string, have map[string]bool) error                       // marks more names as having something to show
	Follow      func(*Server, []string, map[string]bool, map[string]string) error                // adds to what leads found: the title, or title#section, that a name stands for
	Under       func(tx *sql.Tx, page int64) error                                               // a version has gone into the history below others
	Markdown    func(s *Server, exist map[string]bool) []goldmark.Option                         // more syntax
	Saved       func(tx *sql.Tx, p *Page, was int64) error                                       // a new version of p is in, on top of version was; an error undoes the save
	Renamed     func(tx *sql.Tx, p *Page, old string) error                                      // p has a new title; old is the one before (inside tx)
	AfterRename func(s *Store, p *Page, old string)                                              // called after rename tx commits (safe for in-memory hubs)
	Wrote       func(s *Server, r *http.Request, u *User, p *Page) error                         // someone saved p from the editor or a tool
	View        func(s *Server, w http.ResponseWriter, r *http.Request, p *Page, rev int64) bool // answers /w/TITLE?something itself
	Missing     func(s *Server, w http.ResponseWriter, r *http.Request, title string) bool       // answers /w/TITLE when there is no such page
	Take        func(s *Server, u *User, title, text, comment string, base int64) (bool, error)  // keeps a save by u aside instead of putting it into the page
	Own         func(s *Server, r *http.Request, u *User, p *Page) bool                          // puts into p a text that only u gets to see, and the version it was made on
	Suggest     func(s *Store, start string) ([]string, error)                                   // more titles for the search box and for links
	Data        func(s *Server, r *http.Request, u *User, page string, d map[string]any) error   // adds to what a template gets
	Guard       func(s *Server, r *http.Request, u *User) error                                  // why someone may not send this just now; u is nil without an account
	CSP         map[string]string                                                                // extra Content-Security-Policy values from allowedCSP, e.g. {"media-src": "'self'"}
	Routes      func(s *Server, m *http.ServeMux)
	Usage       string                                          // its lines in the list of commands
	Commands    map[string]func(s *Server, args []string) error // commands beside serve, import and the others
}

var (
	modules        []Module
	livePushChecks []func(s *Server, u *User, page, baseText, nextText string) error
)

func register(m Module) { modules = append(modules, m) }

func hasModule(name string) bool {
	return slices.ContainsFunc(modules, func(m Module) bool { return m.Name == name })
}

// baseCSP is the default Content-Security-Policy. Modules widen permitted directives via Module.CSP.
var baseCSP = [][2]string{
	{"default-src", "'none'"},
	{"script-src", "'self'"},
	{"style-src", "'self' 'unsafe-inline'"},
	{"img-src", "'self' https: data: blob:"},
	{"font-src", "'self' data:"},
	{"connect-src", "'self'"},
	{"form-action", "'self'"},
	{"base-uri", "'none'"},
	{"frame-ancestors", "'none'"},
}

// allowedCSP lists the only directives and tokens a module may widen.
var allowedCSP = map[string][]string{
	"media-src":  {"'self'", "blob:", "https:"},
	"worker-src": {"'self'", "blob:"},
	"script-src": {"'wasm-unsafe-eval'"},
}

// cspPolicy merges every module's allowed CSP additions into baseCSP without duplicating directives or tokens.
func cspPolicy() string {
	order := make([]string, 0, len(baseCSP))
	vals := make(map[string][]string, len(baseCSP))
	for _, d := range baseCSP {
		order = append(order, d[0])
		vals[d[0]] = strings.Fields(d[1])
	}
	var extra []string
	for _, m := range modules {
		for k, v := range m.CSP {
			dir := strings.ToLower(strings.TrimSpace(k))
			allow := allowedCSP[dir]
			if len(allow) == 0 || strings.ContainsAny(v, ";\r\n") {
				continue
			}
			for _, tok := range strings.Fields(v) {
				if !slices.Contains(allow, tok) {
					continue
				}
				if _, ok := vals[dir]; !ok {
					extra = append(extra, dir)
				}
				if !slices.Contains(vals[dir], tok) {
					vals[dir] = append(vals[dir], tok)
				}
			}
		}
	}
	slices.Sort(extra)
	order = append(order, extra...)
	parts := make([]string, 0, len(order))
	for _, dir := range order {
		parts = append(parts, dir+" "+strings.Join(vals[dir], " "))
	}
	return strings.Join(parts, "; ")
}

// languageNamed gives the name of a language that is a folder in titles, as fr in Encyclopédie/fr/Blé.
var languageNamed = func(code string) string { return "" }

// insideOf gives what the titles of a subwiki begin with, "Britannica/", if the page is one of its pages or
// its landing page. There, its own pages are meant and shown by their bare names.
var insideOf = func(s *Store, page string) string { return "" }

// suggestOthers gives titles outside a subwiki that begin with start, in full.
var suggestOthers = func(s *Store, start, inside string) ([]string, error) { return nil, nil }

// placesIn gives a function that tells the subwiki of a title, or noGroup, and its language.
// An empty group is for a page that lists leave out. shown gives the name of a group that readers see.
var placesIn func(s *Store) (place func(title string) (group, lang string), shown func(group string) string, err error)

const noGroup = "-" // pages outside the subwikis and collections

// Things a module can do in place of the basic version.
var (
	embedImage  = basicImage                                           // writes ![[file.jpg|label]]
	sendImage   = basicFile                                            // answers /f/NAME
	nowCalled   = func(_ *Store, title string) string { return title } // gives the title since a renaming, for files that have the old one
	plainBoxes  = basicBoxes                                           // writes out > [!infobox] blocks as lines
	merge       = basicMerge                                           // joins two edits of the same version
	pick        = basicPick                                            // finds the version that ?rev= asks for
	newest      = "r.id desc"                                          // puts the versions r of a page in order, the current one first
	signed      = basicSigned                                          // says who wrote a version
	dated       = basicDated                                           // gives the date of a text published long ago; "" for an ordinary one
	leads       = basicLeads                                           // says which names that s.page links to exist, and which of them lead to another title than they say
	longNotes   = func(_ *Store, text string) string { return text }   // writes citations above an article as longer notes
	laidOut     = basicLaidOut                                         // gives the text that a view of p lays out
	mayAdd      = func(p *Page) bool { return false }                  // whether admins may add p by hand where pages come in bulk
	startText   = basicStart                                           // what the editor begins with on a new page
	notArticles = "0"                                                  // the pages that no topical tag is missing from, in SQL
)

func basicLaidOut(s *Server, p *Page) string { return p.Text }

func basicDated(s *Store, rev int64) string { return "" }

func basicLeads(s *Server, names []string) (map[string]bool, map[string]string, error) {
	exist, err := s.exist(names)
	return exist, nil, err
}

// leadOn is leads, and then asks the modules where the names lead that no page has.
func leadOn(s *Server, names []string) (map[string]bool, map[string]string, error) {
	exist, to, err := leads(s, names)
	for _, m := range modules {
		if m.Follow != nil && err == nil {
			if to == nil {
				to = map[string]string{}
			}
			err = m.Follow(s, names, exist, to)
		}
	}
	return exist, to, err
}

//go:generate sh build.sh

var tpl *template.Template

// loadPages reads the templates. {{slot "nav" .}} shows the template NAME/nav of every module that has one.
func loadPages() *template.Template {
	var t *template.Template
	funcs["slot"] = func(name string, data any) (template.HTML, error) {
		var b bytes.Buffer
		for _, m := range modules {
			if x := t.Lookup(m.Name + "/" + name); x != nil {
				if err := x.Execute(&b, data); err != nil {
					return "", err
				}
			}
		}
		return template.HTML(b.String()), nil
	}
	css, _ := asset("app.css") // in the page itself: a slow line then waits one round trip less
	funcs["css"] = func() template.CSS { return template.CSS(css) }
	t = template.Must(template.New("").Funcs(funcs).ParseFS(static, "static/*.html"))
	for _, m := range modules {
		if l, _ := fs.Glob(static, "mods/"+m.Name+"/*.html"); len(l) > 0 {
			template.Must(t.ParseFS(static, l...))
		}
	}
	return t
}

// asset gives a file from static, with the style.css and page.js of the modules joined to app.css and app.js.
func asset(name string) ([]byte, bool) {
	b, err := static.ReadFile("static/" + name)
	part := map[string]string{"app.css": "style.css", "app.js": "page.js"}[name]
	for _, m := range modules {
		if part != "" {
			if x, e := static.ReadFile(path.Join("mods", m.Name, part)); e == nil {
				if part == "page.js" {
					x = append(append([]byte("{\n"), x...), "}\n"...)
				}
				b = append(b, x...)
			}
		} else if err != nil && (path.Ext(name) == ".woff2" || (path.Ext(name) == ".js" && name != "page.js" && name != "editor.js")) {
			b, err = static.ReadFile(path.Join("mods", m.Name, name))
		}
	}
	return b, err == nil
}

// number writes 12,345.
func number(n int) string {
	t := fmt.Sprint(n)
	for i := len(t) - 3; i > 0; i -= 3 {
		t = t[:i] + "," + t[i:]
	}
	return t
}

func basicStart(s *Store, title string) string {
	return "# " + strings.TrimPrefix(title, insideOf(s, title)) + "\n\n"
}
