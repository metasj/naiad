package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
	"go.abhg.dev/goldmark/wikilink"
	"golang.org/x/crypto/bcrypt"
)

//go:embed static
var static embed.FS

type Server struct {
	*Store
	name, files string
}

func pageURL(title string) string { return "/w/" + strings.ReplaceAll(inPath(title), "%20", "_") }

// inPath writes a title or a tag so that it can end an address, such as /list/links/ and the title.
// Templates have it too. Without it, a ? or # in the title would cut the address short.
func inPath(title string) string {
	parts := strings.Split(url.PathEscape(title), "%2F")
	out := ""
	for i, p := range parts {
		if i > 0 { // an empty or dotted part would be tidied away by browsers and servers
			if q := parts[i-1]; p == "" || p == "." || p == ".." || q == "" || q == "." || q == ".." {
				out += "%2F"
			} else {
				out += "/"
			}
		}
		out += p
	}
	return out
}

// ---- Markdown

type linkRenderer struct{}

func (l linkRenderer) RegisterFuncs(r renderer.NodeRendererFuncRegisterer) {
	r.Register(wikilink.Kind, l.render)
}

var imageRe = regexp.MustCompile(`(?i)\.(jpe?g|png|gif|webp)$`)

func (l linkRenderer) render(w util.BufWriter, src []byte, node ast.Node, enter bool) (ast.WalkStatus, error) {
	n := node.(*wikilink.Node)
	target := string(n.Target)
	if n.Embed && imageRe.MatchString(target) {
		if enter {
			size := ""
			if c := string(n.Text(src)); c != target {
				c, _, _ = strings.Cut(c, "|") // what follows the width is for programs that know more
				c = strings.TrimSuffix(c, `\`)
				if px, err := strconv.Atoi(c); err == nil && px > 0 {
					size = fmt.Sprintf(` width="%d"`, px)
				}
			}
			fmt.Fprintf(w, `<a href="%s"><img loading="lazy" alt="%s" src="/f/%s"%s></a>`, template.HTMLEscapeString(pageURL(target)),
				template.HTMLEscapeString(target), template.HTMLEscapeString(url.PathEscape(target)), size)
		}
		return ast.WalkSkipChildren, nil
	}
	if !enter {
		w.WriteString("</a>")
		return ast.WalkContinue, nil
	}
	href, class := "", ""
	if target != "" {
		href = pageURL(cleanTitle(target))
		if _, miss := n.AttributeString("missing"); miss {
			class = ` class="new"`
		}
	}
	if len(n.Fragment) > 0 {
		href += "#" + slug(string(n.Fragment))
	}
	fmt.Fprintf(w, `<a href="%s"%s>`, template.HTMLEscapeString(href), class)
	if n.Embed && target != "" {
		w.WriteString(template.HTMLEscapeString(target))
		return ast.WalkSkipChildren, nil
	}
	return ast.WalkContinue, nil
}

// fixedPrefixes lists page prefixes whose titles are referenced by other pages and cannot be renamed.
var fixedPrefixes = []string{"tag:", "source:", "captions:", "data:"}

func hasFixedPrefix(t string) bool {
	f := fold(t)
	for _, p := range fixedPrefixes {
		if strings.HasPrefix(f, p) {
			return true
		}
	}
	return false
}

func slug(s string) string {
	return strings.ReplaceAll(url.PathEscape(strings.ReplaceAll(cleanTitle(s), " ", "_")), "%2C", ",")
}

type headingIDs struct{ seen map[string]int }

func (h *headingIDs) Generate(v []byte, _ ast.NodeKind) []byte {
	s := strings.ReplaceAll(cleanTitle(markup.ReplaceAllString(string(v), " ")), " ", "_")
	h.seen[s]++
	if n := h.seen[s]; n > 1 {
		s += "_" + strconv.Itoa(n)
	}
	return []byte(s)
}
func (h *headingIDs) Put([]byte) {}

// In a table row every | inside [[Page|words]] or ![[pic.jpg|440|right]] must not end the cell.
var (
	tableDelim = regexp.MustCompile(`^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$`)
	tableStop  = regexp.MustCompile("^ {0,3}(#{1,6}\\s|>|```|~~~|[-*+]\\s)")
)

func escapeRowLinks(line string) string {
	if !strings.Contains(line, "[[") {
		return line
	}
	var b strings.Builder
	b.Grow(len(line) + 4)
	for len(line) > 0 {
		before, rest, ok := strings.Cut(line, "[[")
		b.WriteString(before)
		if !ok {
			break
		}
		inner, after, ok := strings.Cut(rest, "]]")
		if !ok {
			b.WriteString("[[")
			b.WriteString(rest)
			break
		}
		b.WriteString("[[")
		for j := 0; j < len(inner); j++ {
			if inner[j] == '|' && (j == 0 || inner[j-1] != '\\') {
				b.WriteByte('\\')
			}
			b.WriteByte(inner[j])
		}
		b.WriteString("]]")
		line = after
	}
	return b.String()
}

func tables(s string) string {
	if !strings.Contains(s, "[[") || !strings.Contains(s, "|") || !strings.Contains(s, "-") {
		return s
	}
	lines, changed := strings.Split(s, "\n"), false
	var f fence
	for i := 0; i < len(lines); i++ {
		if f.step(lines[i]) {
			continue
		}
		l := lines[i]
		if !strings.Contains(l, "|") || i+1 >= len(lines) {
			continue
		}
		if d := lines[i+1]; !strings.Contains(d, "|") || !tableDelim.MatchString(d) {
			continue
		}
		if e := escapeRowLinks(l); e != l {
			lines[i], changed = e, true
		}
		k := i + 2
		for ; k < len(lines); k++ {
			if strings.TrimSpace(lines[k]) == "" || tableStop.MatchString(lines[k]) {
				break
			}
			if e := escapeRowLinks(lines[k]); e != lines[k] {
				lines[k], changed = e, true
			}
		}
		i = k - 1
	}
	if !changed {
		return s
	}
	return strings.Join(lines, "\n")
}

// boxes handles :::kind ... ::: blocks outside code fences: either showing their plain lines
// (keepLines=true, for rendering) or omitting them (keepLines=false, for brief summaries).
func boxes(s string, keepLines bool) string {
	if !strings.Contains(s, ":::") {
		return s
	}
	lines, open, changed := strings.Split(s, "\n"), -1, false
	var f fence
	for i, l := range lines {
		if f.step(l) {
			continue
		}
		switch t := strings.TrimSpace(l); {
		case open < 0 && boxRe.MatchString(t):
			open = i
		case open >= 0 && t == ":::":
			for k := open + 1; k < i; k++ {
				if keepLines {
					lines[k] = strings.TrimRight(lines[k], " ") + "  " // two spaces keep the line
				} else {
					lines[k] = ""
				}
			}
			lines[open], lines[i], open, changed = "", "", -1, true
		}
	}
	if !changed {
		return s
	}
	return strings.Join(lines, "\n")
}

var boxRe = regexp.MustCompile(`^:::\s*[a-z]`)

// render turns Markdown into HTML.
func (s *Server) render(text string) (template.HTML, error) {
	if heavy(text) {
		return s.aside(text)
	}
	someAtOnce <- true
	defer func() { <-someAtOnce }()
	return s.layOut(text)
}

var md = goldmark.New(
	goldmark.WithExtensions(extension.Table, extension.Strikethrough, extension.Footnote, extension.TaskList),
	goldmark.WithParserOptions(
		parser.WithAutoHeadingID(),
		parser.WithInlineParsers(util.Prioritized(&wikilink.Parser{}, 199)),
	),
	goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(linkRenderer{}, 199))),
)

func (s *Server) layOut(srcText string) (template.HTML, error) {
	_, body := split(srcText)
	src := []byte(tables(boxes(body, true)))
	pc := parser.NewContext(parser.WithIDs(&headingIDs{map[string]int{}}))
	doc := md.Parser().Parse(text.NewReader(src), parser.WithContext(pc))
	type linkRef struct {
		node *wikilink.Node
		name string
	}
	var refs []linkRef
	var names []string
	seen := map[string]bool{}
	ast.Walk(doc, func(node ast.Node, enter bool) (ast.WalkStatus, error) {
		if !enter {
			return ast.WalkContinue, nil
		}
		switch n := node.(type) {
		case *ast.Image:
			d := string(n.Destination)
			if u, err := url.Parse(d); err == nil && u.Scheme == "" && u.Host == "" && !strings.HasPrefix(d, "/") && imageRe.MatchString(u.Path) {
				n.Destination = []byte("/f/" + url.PathEscape(path.Base(u.Path)))
			}
		case *wikilink.Node:
			// In a table the bar inside a link is written \|, and the backslash stays with the target.
			n.Target, n.Fragment = bytes.TrimSuffix(n.Target, []byte(`\`)), bytes.TrimSuffix(n.Fragment, []byte(`\`))
			target := string(n.Target)
			if !(n.Embed && imageRe.MatchString(target)) && target != "" {
				f := fold(target)
				refs = append(refs, linkRef{n, f})
				if !seen[f] {
					seen[f] = true
					names = append(names, f)
				}
			}
		}
		return ast.WalkContinue, nil
	})
	if len(names) > 0 {
		exist, err := s.exist(names)
		if err != nil {
			return "", err
		}
		for _, ref := range refs {
			if !exist[ref.name] {
				ref.node.SetAttributeString("missing", true)
			}
		}
	}
	var b bytes.Buffer
	err := md.Renderer().Render(&b, src, doc)
	return template.HTML(b.String()), err // raw HTML in a page is dropped by goldmark
}

// ---- Accounts

type User struct {
	Name  string
	Admin bool
}

type userCtxKey struct{}
type reqUser struct {
	done bool
	u    *User
}

func hash(t string) string { h := sha256.Sum256([]byte(t)); return hex.EncodeToString(h[:]) }
func secret() string       { b := make([]byte, 18); rand.Read(b); return hex.EncodeToString(b) }

func (s *Server) user(r *http.Request) *User {
	c, _ := r.Context().Value(userCtxKey{}).(*reqUser)
	if c != nil && c.done {
		return c.u
	}
	t := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if t == "" {
		if ck, err := r.Cookie("naiad"); err == nil {
			t = ck.Value
		}
	}
	var u *User
	if t != "" {
		var x User
		if s.r.QueryRow(`select name, admin from sessions join users on name=user where token=? and expires>?`, hash(t), time.Now().Unix()).Scan(&x.Name, &x.Admin) == nil {
			u = &x
		}
	}
	if c != nil {
		c.u, c.done = u, true
	}
	return u
}

func (s *Server) newSession(user string, d time.Duration) (string, error) {
	now := time.Now()
	s.w.Exec(`delete from sessions where expires<=?`, now.Unix())
	t := secret()
	_, err := s.w.Exec(`insert into sessions values(?,?,?)`, hash(t), user, now.Add(d).Unix())
	return t, err
}

var noHash, _ = bcrypt.GenerateFromPassword([]byte("x"), 10)

// wrong counts wrong passwords by address. After ten, the address waits a quarter of an hour.
var wrong = struct {
	sync.Mutex
	n     map[string]int
	since time.Time
}{n: map[string]int{}}

const mayTry = 10

func tries(from string, add int) int {
	wrong.Lock()
	defer wrong.Unlock()
	if time.Since(wrong.since) > 15*time.Minute || len(wrong.n) > 100000 {
		wrong.n, wrong.since = map[string]int{}, time.Now()
	}
	if wrong.n[from] += add; wrong.n[from] <= 0 {
		delete(wrong.n, from)
	}
	return wrong.n[from]
}

// from is the address a request comes from. Only a server in front on this machine is believed about it,
// and only its own word, the last one: a visitor can send this header too, even as lines of its own.
func from(r *http.Request) string {
	h, _, _ := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(h)
	if l := r.Header.Values("X-Forwarded-For"); ip.IsLoopback() && len(l) > 0 {
		f := l[len(l)-1]
		if p := net.ParseIP(strings.TrimSpace(f[strings.LastIndex(f, ",")+1:])); p != nil {
			ip = p
		}
	}
	if ip.To4() == nil && ip != nil {
		ip = ip.Mask(net.CIDRMask(64, 128)) // one home has all of these
	}
	return ip.String()
}

// nextPage gives the address to go to after signing in: a page of this wiki, or else the front page.
// The address is written anew, because http.Redirect shortens /w/../\x to /\x, which browsers read as another site.
func nextPage(next string) string {
	u, err := url.Parse(next)
	if err != nil || !strings.HasPrefix(next, "/w/") {
		return "/"
	}
	to := pageURL(strings.TrimPrefix(u.Path, "/w/"))
	if u.RawQuery != "" {
		to += "?" + u.RawQuery
	}
	return to
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	next := nextPage(r.FormValue("next"))
	bad := ""
	if r.Method == "POST" {
		// Counted before the check, so that many at once do not get past it.
		if f := from(r); tries(f, 1) > mayTry {
			w.WriteHeader(http.StatusTooManyRequests)
			s.html(w, r, "login", "Sign in", map[string]any{"Next": next, "Bad": "Too many wrong passwords from your address. Try again in 15 minutes."})
			return
		}
		var h, name string
		if s.r.QueryRow(`select hash, name from users where name=?`, r.PostFormValue("name")).Scan(&h, &name) != nil {
			h = string(noHash)
		}
		if bcrypt.CompareHashAndPassword([]byte(h), []byte(r.PostFormValue("password"))) == nil && name != "" {
			tries(from(r), -1)
			t, err := s.newSession(name, 60*24*time.Hour)
			if err != nil {
				fail(w, err)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "naiad", Value: t, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
				Secure: r.Header.Get("X-Forwarded-Proto") == "https", MaxAge: 60 * 24 * 3600})
			http.Redirect(w, r, next, http.StatusSeeOther)
			return
		}
		w.WriteHeader(http.StatusForbidden)
		bad = "That name and password do not match."
	}
	s.html(w, r, "login", "Sign in", map[string]any{"Next": next, "Bad": bad})
}

// ---- Pages

// appCSS is embedded into each page so a slow line waits one round trip less.
var appCSS = func() template.CSS {
	b, err := static.ReadFile("static/app.css")
	if err != nil {
		panic(err)
	}
	return template.CSS(b)
}()

var tpl = template.Must(template.New("").Funcs(template.FuncMap{
	"url": pageURL, "inpath": inPath, "esc": url.QueryEscape, "css": func() template.CSS { return appCSS },
	"date": func(t int64) string { return time.Unix(t, 0).UTC().Format("2006-01-02 15:04") },
}).ParseFS(static, "static/*.html"))

func (s *Server) html(w http.ResponseWriter, r *http.Request, name, title string, data map[string]any) {
	data["Wiki"], data["Title"], data["User"], data["Path"] = s.name, title, s.user(r), r.URL.EscapedPath()
	var b bytes.Buffer
	if err := tpl.ExecuteTemplate(&b, name+".html", data); err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(b.Bytes())
}

func fail(w http.ResponseWriter, err error) {
	log.Print(err)
	http.Error(w, "Something went wrong on the server.", http.StatusInternalServerError)
}

// unspace closes the gaps that links and bold words leave before a comma, a full stop or a bracket.
var unspace = strings.NewReplacer(" ,", ",", " .", ".", " )", ")")

// unseen are comments, which readers don't see on the page either. Search still finds their words.
var unseen = regexp.MustCompile(`(?s)<!--.*?-->`)

func snippet(text, q string) string {
	_, body := split(text)
	words := strings.Fields(strings.ToLower(strings.NewReplacer(`"`, "", "*", "").Replace(q)))
	if len(body) > 4096 {
		body = snippetWindow(body, words)
	}
	t := unspace.Replace(strings.Join(strings.Fields(markup.ReplaceAllString(unseen.ReplaceAllString(body, " "), " ")), " "))
	low := strings.ToLower(t)
	at := 0
	if len(low) == len(t) {
		for _, w := range words {
			if i := strings.Index(low, w); i > 80 {
				if sp := strings.IndexByte(low[i-80:i], ' '); sp >= 0 {
					at = i - 80 + sp + 1
				} else {
					at = i - 80
					for at < i && !utf8.RuneStart(t[at]) {
						at++
					}
				}
				break
			}
		}
	}
	x := []rune(strings.ToValidUTF8(t[at:min(len(t), at+900)], ""))
	return string(x[:min(len(x), 240)])
}

func nextComment(s string, i int) (segEnd, next int) {
	if c := strings.Index(s[i:], "<!--"); c >= 0 {
		if e := strings.Index(s[i+c+4:], "-->"); e >= 0 {
			return i + c, i + c + 4 + e + 3
		}
	}
	return len(s), len(s)
}

func sliceUTF8(s string, lo, hi int) string {
	lo, hi = max(0, lo), min(len(s), hi)
	for lo < hi && !utf8.RuneStart(s[lo]) {
		lo++
	}
	for hi > lo && hi < len(s) && !utf8.RuneStart(s[hi]) {
		hi--
	}
	return s[lo:hi]
}

// snippetWindow extracts a bounded non-comment slice around the first query term in a large body,
// avoiding multi-megabyte regex/slice allocations on large search hits.
func snippetWindow(body string, words []string) string {
	var head strings.Builder
	var tail string
	for i := 0; i < len(body); {
		segEnd, next := nextComment(body, i)
		seg := body[i:segEnd]
		if head.Len() < 4096 {
			head.WriteString(sliceUTF8(seg, 0, 4096-head.Len()))
			if next < len(body) && head.Len() < 4096 {
				head.WriteByte(' ')
			}
		}
		if len(words) == 0 && head.Len() >= 4096 {
			break
		}
		if len(words) > 0 && len(seg) > 0 {
			overlap := 0
			for _, w := range words {
				overlap = max(overlap, len(w))
			}
			chunk := max(4096, overlap*2+8)
			step := max(1, chunk-overlap-4)
			var lowBuf [4096]byte
			for off := 0; off < len(seg); off += step {
				lo := off
				for lo < len(seg) && !utf8.RuneStart(seg[lo]) {
					lo++
				}
				hi := min(len(seg), off+chunk)
				for hi > lo && hi < len(seg) && !utf8.RuneStart(seg[hi]) {
					hi--
				}
				piece := seg[lo:hi]
				var low string
				ascii := len(piece) <= len(lowBuf)
				if ascii {
					for k := 0; k < len(piece); k++ {
						c := piece[k]
						if c >= 0x80 {
							ascii = false
							break
						}
						if c >= 'A' && c <= 'Z' {
							c += 'a' - 'A'
						}
						lowBuf[k] = c
					}
				}
				if !ascii {
					low = strings.ToLower(piece)
				}
				for _, w := range words {
					var j int
					if ascii {
						j = bytes.Index(lowBuf[:len(piece)], []byte(w))
					} else {
						j = strings.Index(low, w)
					}
					if j >= 0 {
						pos := lo + min(j, len(piece))
						var win strings.Builder
						if pos < 512 {
							win.WriteString(tail)
							win.WriteString(sliceUTF8(seg, 0, pos))
						} else {
							win.WriteString(sliceUTF8(seg, pos-512, pos))
						}
						win.WriteString(sliceUTF8(seg, pos, pos+2048))
						for k := next; k < len(body) && win.Len() < 2560; {
							sEnd, nxt := nextComment(body, k)
							win.WriteByte(' ')
							win.WriteString(sliceUTF8(body[k:sEnd], 0, 2560-win.Len()))
							k = nxt
						}
						return win.String()
					}
				}
				if hi >= len(seg) {
					break
				}
			}
		}
		if len(seg) >= 512 {
			tail = sliceUTF8(seg, len(seg)-512, len(seg))
		} else {
			tail += seg
			if next < len(body) {
				tail += " "
			}
			if len(tail) > 512 {
				tail = sliceUTF8(tail, len(tail)-512, len(tail))
			}
		}
		i = next
	}
	return head.String()
}

var (
	sourceLine = regexp.MustCompile(`(?m)^source: *(.+)$`)
)

// brief gives the first line of a page's own text, passing over notes in italics, pictures, tables and boxes, and its source:
// the line "source:" at its top, or a line about a publication that comes before the text.
func brief(text string) (first, source string) {
	head, body := split(text)
	if m := sourceLine.FindStringSubmatch(head); m != nil {
		source = m[1]
	}
	for _, p := range strings.Split(unseen.ReplaceAllString(boxes(body, false), ""), "\n\n") {
		p = strings.TrimSpace(p)
		for strings.HasPrefix(p, "#") {
			_, p, _ = strings.Cut(p, "\n")
		}
		note := strings.HasPrefix(p, "*") && !strings.HasPrefix(p, "**") && !strings.HasPrefix(p, "* ") && strings.HasSuffix(p, "*")
		switch t := snippet(p, ""); {
		case t == "" || note || strings.HasPrefix(p, "![") || strings.HasPrefix(p, "|"):
		case strings.HasPrefix(p, "[[") && (strings.Contains(p, "Published ") || strings.Contains(p, "vol. ")):
			if source == "" {
				source = t
			}
		default:
			return t, source
		}
	}
	return
}

func (s *Server) view(w http.ResponseWriter, r *http.Request) {
	title, q := r.PathValue("title"), r.URL.Query()
	u := s.user(r)
	p, err := s.find(title)
	missing := err != nil || p.Deleted
	if err == nil && p.Deleted && u != nil && u.Admin {
		if q.Has("edit") {
			http.Redirect(w, r, pageURL(p.Title), http.StatusSeeOther)
			return
		}
		missing = false
	}
	if err != nil && err != sql.ErrNoRows {
		fail(w, err)
		return
	}
	if missing {
		p = &Page{Title: cleanTitle(title)}
	} else if clean := pageURL(p.Title); clean != pageURL(strings.TrimPrefix(r.URL.Path, "/w/")) && !q.Has("raw") {
		if r.URL.RawQuery != "" {
			clean += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, clean, http.StatusFound)
		return
	}
	rev := p.Rev
	if n, err := strconv.ParseInt(q.Get("rev"), 10, 64); err == nil && !missing {
		if s.r.QueryRow(`select id from revisions where id=? and page=?`, n, p.ID).Scan(&rev) != nil {
			http.NotFound(w, r)
			return
		}
	}
	if q.Has("raw") && !missing {
		if etag := fmt.Sprintf(`"%d"`, rev); r.Header.Get("If-None-Match") == etag {
			var hidden bool
			if err := s.r.QueryRow(`select hidden from revisions where id=?`, rev).Scan(&hidden); err != nil {
				fail(w, err)
				return
			}
			if hidden && (u == nil || !u.Admin) {
				http.Error(w, "An admin has hidden this version.", http.StatusForbidden)
				return
			}
			w.Header().Set("ETag", etag)
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	if !missing {
		var hidden bool
		if p.Text, hidden, err = s.text(rev); err != nil {
			fail(w, err)
			return
		}
		if hidden && (u == nil || !u.Admin) {
			http.Error(w, "An admin has hidden this version.", http.StatusForbidden)
			return
		}
	}
	switch {
	case q.Has("raw"):
		if missing {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("ETag", fmt.Sprintf(`"%d"`, rev))
		io.WriteString(w, p.Text)
	case q.Has("edit"):
		if u == nil {
			http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.EscapedPath()+"?edit"), http.StatusSeeOther)
			return
		}
		if missing {
			p.Text = "# " + p.Title + "\n\n"
		}
		s.html(w, r, "edit", p.Title, map[string]any{"P": p})
	case q.Has("history"):
		type row struct {
			ID, Time, Size  int64
			Author, Comment string
			Hidden          bool
		}
		var l []row
		rows, err := s.r.Query(`select id,time,size,author,comment,hidden from revisions where page=? order by id desc limit 500`, p.ID)
		if err != nil {
			fail(w, err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var x row
			rows.Scan(&x.ID, &x.Time, &x.Size, &x.Author, &x.Comment, &x.Hidden)
			if x.Hidden && (u == nil || !u.Admin) {
				x.Author, x.Comment = "", ""
			}
			l = append(l, x)
		}
		s.html(w, r, "history", p.Title, map[string]any{"P": p, "Rows": l})
	default:
		tags := tagsOf(p.Text)
		_, pageBody := split(p.Text)
		if !q.Has("redirect") && rev == p.Rev {
			for _, t := range tags {
				if fold(t) == "redirect" {
					if m := redirectRe.FindStringSubmatch(pageBody); m != nil && fold(m[1]) != fold(p.Title) {
						to := pageURL(cleanTitle(m[1])) + "?redirect"
						if q.Has("brief") {
							to += "&brief"
						}
						if m[2] != "" {
							to += "#" + slug(m[2])
						}
						http.Redirect(w, r, to, http.StatusFound)
						return
					}
				}
			}
		}
		if q.Has("brief") {
			if missing {
				http.NotFound(w, r)
				return
			}
			var at int64
			if err := s.r.QueryRow(`select time from revisions where id=?`, rev).Scan(&at); err != nil {
				fail(w, err)
				return
			}
			first, source := brief(p.Text)
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			fmt.Fprintf(w, "%s\n%s\n%s\n%s\n", p.Title, first, time.Unix(at, 0).UTC().Format("2006-01-02 15:04"), source)
			return
		}
		body, err := s.render(p.Text)
		if err != nil {
			fail(w, err)
			return
		}
		back, _, err := s.linked(p, 0, 1)
		if err != nil {
			fail(w, err)
			return
		}
		if missing {
			w.Header().Set("X-Missing", "1")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
		}
		s.html(w, r, "view", p.Title, map[string]any{"P": p, "Body": body, "Tags": tags, "Back": back, "Missing": missing, "Old": rev != p.Rev,
			"Rev": rev, "Heading": !strings.HasPrefix(strings.TrimLeft(pageBody, " \t\r\n"), "# ")})
	}
}

var redirectRe = regexp.MustCompile(`(?:^|[^!])\[\[([^\[\]|#\n\\]+)(?:#([^\[\]|\n\\]*))?(?:\|[^\]\n]*)?\]\]`)

// linked lists pages that link to p, in order of page number, a screen at a time.
func (s *Server) linked(p *Page, after int64, limit int) ([]string, int64, error) {
	where, arg := `where l.name=(select id from names where name=?)`, any(fold(p.Title))
	if p.Name != 0 {
		where, arg = `where l.name=?`, p.Name
	}
	rows, err := s.r.Query(`select p.id, p.title from links l join pages p on p.id=l.page `+where+` and l.page>? order by l.page limit ?`, arg, after, limit)
	return scanTitles(rows, err)
}

func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	kind, key := r.PathValue("kind"), r.PathValue("key")
	after, _ := strconv.ParseInt(r.FormValue("after"), 10, 64)
	const n = 200
	var l []string
	var last int64
	var err error
	head := ""
	switch kind {
	case "links":
		key = cleanTitle(key)
		head = "Pages that link to " + key
		l, last, err = s.linked(&Page{Title: key}, after, n)
	case "tag":
		head = "Pages tagged " + key
		rows, e := s.r.Query(`select p.id, p.title from tags t join pages p on p.id=t.page where tag=? and t.page>? order by t.page limit ?`, fold(key), after, n)
		l, last, err = scanTitles(rows, e)
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	if len(l) < n {
		last = 0
	}
	s.html(w, r, "list", head, map[string]any{"L": l, "Next": last})
}

func (s *Server) recent(w http.ResponseWriter, r *http.Request) {
	type row struct {
		Title, Author, Comment string
		ID, Time               int64
	}
	rows, err := s.r.Query(`select p.title, r.author, r.comment, r.id, r.time from revisions r join pages p on p.id=r.page where p.deleted=0 and r.hidden=0 and r.author<>'import' order by r.id desc limit 100`)
	if err != nil {
		fail(w, err)
		return
	}
	var l []row
	for rows.Next() {
		var x row
		rows.Scan(&x.Title, &x.Author, &x.Comment, &x.ID, &x.Time)
		l = append(l, x)
	}
	rows.Close()
	s.html(w, r, "recent", "Recent changes", map[string]any{"Rows": l})
}

func (s *Server) find_(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.FormValue("q"))
	if q != "" && !r.Form.Has("all") {
		if p, err := s.find(q); err == nil && !p.Deleted {
			http.Redirect(w, r, pageURL(p.Title), http.StatusFound)
			return
		}
	}
	start := time.Now()
	hits, n, err := s.search(q, 20)
	if err != nil {
		fail(w, err)
		return
	}
	for i := range hits {
		hits[i].Text = snippet(hits[i].Text, q)
	}
	s.html(w, r, "search", "Search: "+q, map[string]any{"Q": q, "Hits": hits, "N": n, "More": n >= rankCap, "Ms": time.Since(start).Milliseconds(), "Valid": validTitle(cleanTitle(q))})
}

// write takes a page from the editor (a form) or from a tool (PUT with the text as body).
func (s *Server) write(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == nil {
		http.Error(w, "Not saved: sign in first, in another tab. Your text is still here.", http.StatusUnauthorized)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, mostBody)
	var text, base, comment string
	if r.Method == "PUT" {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "The page is larger than 8 MB.", http.StatusRequestEntityTooLarge)
			return
		}
		text, base, comment = string(b), strings.Trim(r.Header.Get("If-Match"), `"`), r.URL.Query().Get("comment")
	} else {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "The page is larger than 8 MB.", http.StatusRequestEntityTooLarge)
			return
		}
		text, base, comment = r.PostFormValue("text"), r.PostFormValue("base"), r.PostFormValue("comment")
	}
	b, _ := strconv.ParseInt(base, 10, 64)
	p, _, err := s.save(r.PathValue("title"), text, u.Name, comment, b)
	switch {
	case err == ErrConflict:
		http.Error(w, err.Error(), http.StatusConflict)
	case err == ErrTitle || err == ErrDeleted:
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.As(err, new(Refused)):
		http.Error(w, err.Error(), http.StatusForbidden)
	case err != nil:
		fail(w, err)
	default:
		w.Header().Set("ETag", fmt.Sprintf(`"%d"`, p.Rev))
		w.Header().Set("X-Page", pageURL(p.Title))
		if r.Method == "PUT" || r.Header.Get("X-Editor") != "" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.Redirect(w, r, pageURL(p.Title), http.StatusSeeOther)
	}
}

func (s *Server) admin(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == nil || !u.Admin {
		http.Error(w, "Only admins can do this.", http.StatusForbidden)
		return
	}
	if t := r.URL.Query().Get("delete"); r.Method == "GET" && t != "" {
		p, err := s.find(t)
		if err != nil || p.Deleted {
			http.NotFound(w, r)
			return
		}
		s.html(w, r, "delete", "Delete "+p.Title, map[string]any{"P": p})
		return
	}
	if r.Method == "GET" {
		rows, err := s.r.Query(`select id, title from pages where deleted=1 order by id limit 1000`)
		l, _, err := scanTitles(rows, err)
		if err != nil {
			fail(w, err)
			return
		}
		s.html(w, r, "list", "Deleted pages", map[string]any{"L": l, "Next": 0})
		return
	}
	p, err := s.find(r.PostFormValue("title"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	to := pageURL(p.Title)
	switch do := r.PostFormValue("do"); do {
	case "delete", "restore":
		err = s.setDeleted(p, do == "delete")
	case "hide", "show":
		_, err = s.w.Exec(`update revisions set hidden=? where id=? and page=? and id<>?`, do == "hide", r.PostFormValue("rev"), p.ID, p.Rev)
		to += "?history"
	}
	if err != nil {
		fail(w, err)
		return
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

func (s *Server) handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/w/index", http.StatusFound) })
	m.HandleFunc("GET /w/{title...}", s.view)
	m.HandleFunc("POST /w/{title...}", s.write)
	m.HandleFunc("PUT /w/{title...}", s.write)
	m.HandleFunc("GET /list/{kind}/{key...}", s.list)
	m.HandleFunc("GET /search", s.find_)
	m.HandleFunc("GET /recent", s.recent)
	m.HandleFunc("/admin", s.admin)
	m.HandleFunc("/login", s.login)
	m.HandleFunc("POST /logout", func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("naiad"); err == nil {
			s.w.Exec(`delete from sessions where token=?`, hash(c.Value))
		}
		http.SetCookie(w, &http.Cookie{Name: "naiad", Path: "/", MaxAge: -1})
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})
	m.HandleFunc("GET /suggest", func(w http.ResponseWriter, r *http.Request) {
		l, err := s.suggest(r.FormValue("q"))
		if err != nil {
			fail(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(l)
	})
	// Which of the titles t have no page? The editor marks links to them.
	m.HandleFunc("POST /exists", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Too long.", http.StatusBadRequest)
			return
		}
		var names []string
		for _, t := range r.PostForm["t"] {
			names = append(names, fold(t))
		}
		have, err := s.exist(names)
		if err != nil {
			fail(w, err)
			return
		}
		missing := []string{}
		for i, t := range r.PostForm["t"] {
			if !have[names[i]] {
				missing = append(missing, t)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(missing)
	})
	m.HandleFunc("POST /preview", func(w http.ResponseWriter, r *http.Request) {
		if s.user(r) == nil {
			http.Error(w, "Sign in first.", http.StatusUnauthorized)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, mostBody)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "The page is larger than 8 MB.", http.StatusRequestEntityTooLarge)
			return
		}
		text := tidy(r.PostFormValue("text"))
		if err := tooLarge(text); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		h, err := s.render(text)
		if err != nil {
			fail(w, err)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, string(h))
	})
	m.HandleFunc("GET /f/{file}", func(w http.ResponseWriter, r *http.Request) {
		f := r.PathValue("file")
		if s.files == "" || !imageRe.MatchString(f) || strings.ContainsAny(f, `/\`) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "max-age=86400")
		http.ServeFile(w, r, filepath.Join(s.files, f))
	})
	m.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	fs := http.FileServerFS(static)
	m.HandleFunc("GET /static/{file}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "max-age=3600")
		fs.ServeHTTP(w, r)
	})
	guarded := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" || r.Method == "HEAD" {
			m.ServeHTTP(w, r)
			return
		}
		s.bounded(w, r, func() { m.ServeHTTP(w, r) })
	})
	cross := http.NewCrossOriginProtection()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(context.WithValue(r.Context(), userCtxKey{}, &reqUser{}))
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; font-src 'self' data:; img-src 'self' https: data:; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		pace(w, r)
		cross.Handler(guarded).ServeHTTP(w, r)
	})
}
