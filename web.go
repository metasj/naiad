package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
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

//go:embed static mods
var static embed.FS

type Server struct {
	*Store
	name, files string
	page        string // the page whose text is shown, for links that depend on it
	inside      string // what the titles of the pages beside it begin with, or nothing
	from        string // where its list of contents begins
	asStandard  bool   // the text is a standard one, and not the page's own
	embedded    bool   // the text is shown on another page
}

// on gives a server that shows the text of one page.
func (s *Server) on(title string) *Server {
	c := *s
	c.page, c.inside, c.from, c.asStandard, c.embedded = title, "", "", false, false
	if title != "" {
		c.inside = insideOf(s.Store, title)
	}
	return &c
}

func copyAll(w io.Writer, r io.Reader) error { _, err := io.Copy(w, r); return err }

func pageURL(title string) string {
	at := "/w/"
	if hasShort(title) {
		at, title = "/"+title[:1]+"/", title[2:]
	}
	return at + strings.ReplaceAll(inPath(title), "%20", "_")
}

// inPath writes a title or a tag so that it can end an address, such as /s/list/links/ and the title.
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

// pictures lets the ordinary form ![words](name.jpg) show a picture of this wiki, as ![[name.jpg]] does.
type pictures struct{}

func (pictures) Transform(doc *ast.Document, _ text.Reader, _ parser.Context) {
	ast.Walk(doc, func(n ast.Node, enter bool) (ast.WalkStatus, error) {
		if i, ok := n.(*ast.Image); ok && enter {
			d := string(i.Destination)
			if u, err := url.Parse(d); err == nil && u.Scheme == "" && u.Host == "" && !strings.HasPrefix(d, "/") && imageRe.MatchString(u.Path) {
				i.Destination = []byte("/f/" + url.PathEscape(path.Base(u.Path)))
			}
		}
		return ast.WalkContinue, nil
	})
}

// lineBreak whitelists exact <br>, <br/>, and <br /> as a safe HardLineBreak without enabling raw HTML.
type lineBreak struct{}

var brRe = regexp.MustCompile(`^(?i)<br\s*/?>`)

func (lineBreak) Trigger() []byte { return []byte{'<'} }
func (lineBreak) Parse(_ ast.Node, block text.Reader, _ parser.Context) ast.Node {
	line, seg := block.PeekLine()
	loc := brRe.FindIndex(line)
	if loc == nil {
		return nil
	}
	block.Advance(loc[1])
	t := ast.NewTextSegment(text.NewSegment(seg.Start, seg.Start))
	t.SetHardLineBreak(true)
	return t
}

type linkRenderer struct {
	s     *Server
	exist map[string]bool
	to    map[string]string
}

func (l linkRenderer) RegisterFuncs(r renderer.NodeRendererFuncRegisterer) {
	r.Register(wikilink.Kind, l.render)
}

var imageRe = regexp.MustCompile(`(?i)\.(jpe?g|png|gif|webp)$`)

func (l linkRenderer) render(w util.BufWriter, src []byte, node ast.Node, enter bool) (ast.WalkStatus, error) {
	n := node.(*wikilink.Node)
	// In a table the bar inside a link is written \|, and the backslash stays with the target.
	n.Target, n.Fragment = bytes.TrimSuffix(n.Target, []byte(`\`)), bytes.TrimSuffix(n.Fragment, []byte(`\`))
	target := string(n.Target)
	if n.Embed && imageRe.MatchString(target) {
		if enter {
			label := strings.ReplaceAll(string(n.Text(src)), `\|`, `|`)
			if label == target {
				label = ""
			}
			embedImage(l.s, w, target, label, l.exist[fold(target)])
		}
		return ast.WalkSkipChildren, nil
	}
	if !enter {
		w.WriteString("</a>")
		return ast.WalkContinue, nil
	}
	href, class, part := "", "", ""
	if target != "" {
		title := cleanTitle(target)
		t, led := l.to[fold(target)]
		if led {
			title, part, _ = strings.Cut(t, "#")
		}
		inside := l.s.inside
		own := inside == "" || hasShort(title) || strings.HasPrefix(fold(title)+"/", fold(inside))
		if !l.exist[fold(target)] {
			class = ` class="new"`
			if !own && !led {
				title = inside + title // it would be a page of the same subwiki
			}
		} else if !own {
			class = ` class="out"`
		}
		href = pageURL(title)
	}
	if len(n.Fragment) > 0 {
		part = string(n.Fragment)
	}
	if part != "" {
		href += "#" + slug(part)
	}
	fmt.Fprintf(w, `<a href="%s"%s>`, template.HTMLEscapeString(href), class)
	if n.Embed && target != "" {
		w.WriteString(template.HTMLEscapeString(target))
		return ast.WalkSkipChildren, nil
	}
	return ast.WalkContinue, nil
}

// basicImage writes an image. The label is its width.
func basicImage(_ *Server, w util.BufWriter, target, label string, _ bool) {
	size := ""
	label, _, _ = strings.Cut(label, "|") // what follows the width is for programs that know more
	if px, err := strconv.Atoi(label); err == nil && px > 0 {
		size = fmt.Sprintf(` width="%d"`, px)
	}
	fmt.Fprintf(w, `<a href="%s"><img loading="lazy" alt="%s" src="/f/%s"%s></a>`, template.HTMLEscapeString(pageURL(target)),
		template.HTMLEscapeString(target), template.HTMLEscapeString(url.PathEscape(target)), size)
}

// fixedPrefixes lists page prefixes whose titles are referenced by other pages and cannot be renamed.
var fixedPrefixes = []string{"t:"}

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

// In a table row any unescaped | inside [[Page|words]] or ![[img.jpg|120|right]] must not end the cell.
var rowLink = regexp.MustCompile(`\[\[[^\[\]\n]+\]\]`)

func tables(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "|") && strings.Contains(l, "[[") {
			lines[i] = rowLink.ReplaceAllStringFunc(l, func(m string) string {
				if !strings.Contains(m, "|") {
					return m
				}
				var b strings.Builder
				b.Grow(len(m) + 4)
				for j := 0; j < len(m); j++ {
					if m[j] == '|' && (j == 0 || m[j-1] != '\\') {
						b.WriteByte('\\')
					}
					b.WriteByte(m[j])
				}
				return b.String()
			})
		}
	}
	return strings.Join(lines, "\n")
}

// basicBoxes shows a block that another version of Naiad gives a form as its plain lines: "> [!infobox]" with the
// lines below it that begin with ">".
func basicBoxes(s string) string {
	if strings.Contains(s, "[!") {
		s = quotedBox.ReplaceAllStringFunc(s, func(b string) string {
			lines := strings.Split(b, "\n")
			for i, l := range lines {
				lines[i] = strings.TrimSpace(quoteMark.ReplaceAllString(l, "")) + "  "
			}
			return strings.TrimLeft(strings.Join(lines, "\n"), " \n") + "\n" // the blank line keeps the text after it apart
		})
	}
	return s
}

var (
	quotedBox = regexp.MustCompile(`(?m)^ {0,3}> ?\[!(?i:infobox|navbox)\].*(?:\n {0,3}>.*)*$`)
	ownBox    = regexp.MustCompile(`(?m)^ {0,3}> ?\[!(?i:infobox|navbox|map|contents)\].*(?:\n {0,3}>.*)*$`)
	quoteMark = regexp.MustCompile(`^ {0,3}> ?(?:\[!\w+\][+-]?)?`)
)

// render turns Markdown into HTML. More options can be given, made from the text and what goldmark gets to read.
func (s *Server) render(text string, more ...func(body, src string) goldmark.Option) (template.HTML, error) {
	if heavy(text) {
		if len(more) > 0 {
			return tooHeavy, nil
		}
		return s.aside(text)
	}
	someAtOnce <- true
	defer func() { <-someAtOnce }()
	return s.layOut(text, more...)
}

// renderInside is render for a text shown inside another one, which is being laid out already.
func (s *Server) renderInside(text string) (template.HTML, error) {
	if heavy(text) {
		return s.aside(text)
	}
	return s.layOut(text)
}

var headKey = parser.NewContextKey()

func (s *Server) layOut(text string, more ...func(body, src string) goldmark.Option) (template.HTML, error) {
	head, body := split(text)
	names := linksOf(body)
	exist, to, err := leadOn(s, names)
	if err != nil {
		return "", err
	}
	var notes goldmark.Extender = extension.Footnote
	if s.embedded { // the page around it has notes of its own, which begin with 1 too
		notes = extension.NewFootnote(extension.WithFootnoteIDPrefix(strings.ReplaceAll(slug(s.page), "%", ".") + "-"))
	}
	opts := []goldmark.Option{goldmark.WithExtensions(extension.Table, extension.Strikethrough, notes, extension.TaskList),
		goldmark.WithParserOptions(parser.WithAutoHeadingID(), parser.WithInlineParsers(util.Prioritized(&wikilink.Parser{}, 199), util.Prioritized(lineBreak{}, 250)), parser.WithASTTransformers(util.Prioritized(pictures{}, 100))),
		goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(linkRenderer{s, exist, to}, 199)))}
	for _, m := range modules {
		if m.Markdown != nil {
			opts = append(opts, m.Markdown(s, exist)...)
		}
	}
	src := body
	if len(more) == 0 { // who else reads src needs it close to body
		src = plainBoxes(src)
	}
	src = tables(src)
	for _, f := range more {
		opts = append(opts, f(body, src))
	}
	pc := parser.NewContext(parser.WithIDs(&headingIDs{map[string]int{}}))
	pc.Set(headKey, head)
	var b bytes.Buffer
	err = goldmark.New(opts...).Convert([]byte(src), &b, parser.WithContext(pc))
	return template.HTML(b.String()), err // raw HTML in a page is dropped by goldmark
}

// ---- Accounts

type User struct {
	Name             string
	Admin, Moderator bool // moderators curate; admins also block accounts. Every admin is a moderator
}

func hash(t string) string { h := sha256.Sum256([]byte(t)); return hex.EncodeToString(h[:]) }
func secret() string       { b := make([]byte, 18); rand.Read(b); return hex.EncodeToString(b) }

func (s *Server) user(r *http.Request) *User {
	t := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if t == "" {
		if c, err := r.Cookie("naiad"); err == nil {
			t = c.Value
		}
	}
	if t == "" {
		return nil
	}
	u := &User{}
	if s.r.QueryRow(`select name, admin, admin or name in moderators from sessions join users on name=user where token=? and expires>?`, hash(t), time.Now().Unix()).Scan(&u.Name, &u.Admin, &u.Moderator) != nil {
		return nil
	}
	return u
}

func (s *Server) newSession(user string, d time.Duration) (string, error) {
	t := secret()
	_, err := s.w.Exec(`insert into sessions values(?,?,?)`, hash(t), user, time.Now().Add(d).Unix())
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

var specialPath = regexp.MustCompile(`^/(s/[a-z]*|[tdf]/)$`)

// nextPage gives the address to go to after signing in: a page of this wiki, or else the front page.
// The address is written anew, because http.Redirect shortens /w/../\x to /\x, which browsers read as another site.
func nextPage(next string) string {
	u, err := url.Parse(next)
	if err != nil || !strings.HasPrefix(next, "/") {
		return "/"
	}
	to := ""
	if title, ok := titleIn(u.Path); ok {
		to = pageURL(title)
	} else if specialPath.MatchString(u.Path) {
		to = u.Path
	} else {
		return "/"
	}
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

var funcs = template.FuncMap{"num": number, "bare": func(inside any, title string) string { p, _ := inside.(string); return strings.TrimPrefix(title, p) },
	"url": pageURL, "inpath": inPath, "topicurl": topicURL, "has": hasModule, "group": pagesIn, "older": olderThan, "esc": url.QueryEscape,
	"date": func(t int64) string { return time.Unix(t, 0).UTC().Format("2006-01-02 15:04") },
}

func (s *Server) html(w http.ResponseWriter, r *http.Request, name, title string, data map[string]any) {
	u := s.user(r)
	data["Section"] = inSection(r)
	data["Wiki"], data["Title"], data["User"], data["Path"] = s.name, title, u, r.URL.EscapedPath()
	if p, _ := data["P"].(*Page); p != nil && data["Inside"] == nil {
		data["Inside"] = insideOf(s.Store, p.Title)
	}
	if t, _ := data["Inside"].(string); t != "" {
		data["In"] = strings.TrimSuffix(t, "/")
	}
	for _, m := range modules {
		if m.Data != nil {
			if err := m.Data(s, r, u, name, data); err != nil {
				fail(w, err)
				return
			}
		}
	}
	var b bytes.Buffer
	if err := tpl.ExecuteTemplate(&b, name+".html", data); err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if data["Missing"] == true {
		w.Header().Set("X-Missing", "1")
		w.WriteHeader(http.StatusNotFound)
	}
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
	t := unspace.Replace(strings.Join(strings.Fields(plain(unseen.ReplaceAllString(text, " "))), " "))
	low := strings.ToLower(t)
	at := 0
	if len(low) == len(t) {
		for _, w := range strings.Fields(strings.ToLower(strings.NewReplacer(`"`, "", "*", "").Replace(q))) {
			if i := strings.Index(low, w); i > 80 {
				at = i - 80 + strings.IndexByte(low[i-80:i+1]+" ", ' ')
				break
			}
		}
	}
	x := []rune(strings.ToValidUTF8(t[at:min(len(t), at+900)], ""))
	return string(x[:min(len(x), 240)])
}

var (
	sourceLine = regexp.MustCompile(`(?m)^source: *(.+)$`)
	citeLine   = regexp.MustCompile(`^\[@[^\]\n]+\](?: |$)`) // such as "[@eb3, 4:308]" above a text
)

// brief gives the first line of a page's own text, passing over notes in italics, pictures, tables and boxes, and its source:
// the line "source:" at its top, or a line about a publication that comes before the text.
func brief(text string) (first, source string) {
	head, body := split(text)
	if m := sourceLine.FindStringSubmatch(head); m != nil {
		source = m[1]
	}
	for _, p := range strings.Split(unseen.ReplaceAllString(ownBox.ReplaceAllString(body, ""), ""), "\n\n") {
		p = strings.TrimSpace(p)
		for strings.HasPrefix(p, "#") {
			_, p, _ = strings.Cut(p, "\n")
		}
		note := strings.HasPrefix(p, "*") && !strings.HasPrefix(p, "**") && !strings.HasPrefix(p, "* ") && strings.HasSuffix(p, "*")
		switch t := snippet(p, ""); {
		case t == "" || note || strings.HasPrefix(p, "![") || strings.HasPrefix(p, "|"):
		case citeLine.MatchString(p):
			if source == "" {
				source = p
			}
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
	if hasShort(cleanTitle(title)) && strings.HasPrefix(r.URL.Path, "/w/") && !q.Has("raw") { // such as /w/tag:grain or /w/t:grain
		to := pageURL(cleanTitle(title))
		if r.URL.RawQuery != "" {
			to += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, to, http.StatusFound)
		return
	}
	u := s.user(r)
	p, err := s.find(title)
	missing := err != nil || p.Deleted
	if err == nil && p.Deleted && u != nil && u.Moderator && !q.Has("edit") {
		missing = false
	}
	if err != nil && !strings.Contains(err.Error(), "no rows") {
		fail(w, err)
		return
	}
	if missing {
		p = &Page{Title: cleanTitle(title)}
		for _, m := range modules {
			if m.Missing != nil && err != nil && m.Missing(s, w, r, p.Title) {
				return
			}
		}
	} else if clean := pageURL(p.Title); clean != pageURL(title) && !q.Has("raw") {
		if r.URL.RawQuery != "" {
			clean += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, clean, http.StatusFound)
		return
	}
	rev := p.Rev
	if !missing {
		if rev, err = pick(s, p, q); err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
	}
	if !missing {
		var hidden bool
		if p.Text, hidden, err = s.text(rev); err != nil {
			fail(w, err)
			return
		}
		if hidden && (u == nil || !u.Moderator) {
			http.Error(w, "A moderator has hidden this version.", http.StatusForbidden)
			return
		}
	}
	if !missing {
		for _, m := range modules {
			if m.View != nil && m.View(s, w, r, p, rev) {
				return
			}
		}
	}
	if u != nil && rev == p.Rev && !q.Has("rev") && !q.Has("history") && !q.Has("brief") {
		for _, m := range modules {
			if m.Own != nil && m.Own(s, r, u, p) {
				missing, rev = false, p.Rev
				break
			}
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
			http.Redirect(w, r, "/s/login?next="+url.QueryEscape(r.URL.EscapedPath()+"?edit"), http.StatusSeeOther)
			return
		}
		if missing {
			p.Text = startText(s.Store, p.Title)
		}
		s.html(w, r, "edit", p.Title, map[string]any{"P": p, "Base": p.Rev})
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
		for rows.Next() {
			var x row
			rows.Scan(&x.ID, &x.Time, &x.Size, &x.Author, &x.Comment, &x.Hidden)
			if x.Hidden && (u == nil || !u.Moderator) {
				x.Author, x.Comment = "", ""
			}
			l = append(l, x)
		}
		rows.Close()
		s.html(w, r, "history", p.Title, map[string]any{"P": p, "Rows": l})
	default:
		if strings.Contains(p.Text, "redirect") && !q.Has("redirect") && rev == p.Rev {
			if t, part := redirectOf(p.Text); t != "" && fold(t) != fold(p.Title) {
				if _, l, _ := leadOn(s.on(p.Title), []string{fold(t)}); l[fold(t)] != "" {
					var deeper string
					if t, deeper, _ = strings.Cut(l[fold(t)], "#"); part == "" {
						part = deeper
					}
				}
				to := pageURL(t) + "?redirect"
				if q.Has("brief") {
					to += "&brief"
				}
				if part != "" {
					to += "#" + slug(part)
				}
				http.Redirect(w, r, to, http.StatusFound)
				return
			}
		}
		if q.Has("brief") && missing {
			http.NotFound(w, r)
			return
		}
		if q.Has("brief") { // title, first line, last change and source, for lines and screens that can take no more
			var at int64
			if err := s.r.QueryRow(`select time from revisions where id=?`, rev).Scan(&at); err != nil {
				fail(w, err)
				return
			}
			first, source := brief(p.Text)
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			fmt.Fprintf(w, "%s\n%s\n%s\n%s\n", p.Title, first, time.Unix(at, 0).UTC().Format("2006-01-02 15:04"), source)
			if day := dated(s.Store, rev); day != "" {
				fmt.Fprintln(w, day)
			}
			return
		}
		body, err := s.on(p.Title).render(laidOut(s, p))
		if err != nil {
			fail(w, err)
			return
		}
		back, _, err := s.linked(p, title, 0, 1)
		if err != nil {
			fail(w, err)
			return
		}
		s.html(w, r, "view", p.Title, map[string]any{"P": p, "Body": body, "Tags": tagsOf(p.Text), "Back": back, "Missing": missing, "Old": rev != p.Rev,
			"Rev": rev, "Heading": !strings.Contains("\n"+p.Text, "\n# ")})
	}
}

func basicPick(s *Server, p *Page, q url.Values) (rev int64, err error) {
	if q.Get("rev") == "" {
		return p.Rev, nil
	}
	if s.r.QueryRow(`select id from revisions where id=? and page=?`, q.Get("rev"), p.ID).Scan(&rev) != nil {
		err = errors.New("This page has no such version.")
	}
	return
}

var redirectRe = regexp.MustCompile(`\[\[([^\]|#\n]+)#?([^\]|\n]*)`)

// redirectOf gives the title, and the section if any, that a page tagged "redirect" leads to.
func redirectOf(text string) (title, section string) {
	for _, t := range tagsOf(text) {
		if t == "redirect" {
			_, b := split(text)
			if m := redirectRe.FindStringSubmatch(b); m != nil {
				return cleanTitle(m[1]), cleanTitle(m[2])
			}
		}
	}
	return
}

// linked lists pages that link to p, in order of page number, a screen at a time.
func (s *Server) linked(p *Page, title string, after int64, limit int) (out []string, last int64, err error) {
	rows, err := s.r.Query(`select p.id, p.title from links l join pages p on p.id=l.page
		where l.name=(select id from names where name=?) and l.page<>? and l.page>? order by l.page limit ?`, fold(p.Title), p.ID, after, limit)
	return scanTitles(rows, err)
}

type titleRows interface {
	Next() bool
	Scan(...any) error
	Err() error
	Close() error
}

func scanTitles(rows titleRows, err error) (out []string, last int64, e error) {
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var t string
		rows.Scan(&last, &t)
		out = append(out, t)
	}
	return out, last, rows.Err()
}

func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	kind, key := r.PathValue("kind"), r.PathValue("key")
	after, _ := strconv.ParseInt(r.FormValue("after"), 10, 64)
	const n = 200
	var l []string
	var last int64
	var err error
	head, inside := "", ""
	switch kind {
	case "links":
		key = cleanTitle(key)
		inside = insideOf(s.Store, key)
		head = "Pages that link to " + strings.TrimPrefix(key, inside)
		l, last, err = s.linked(&Page{Title: key}, key, after, n)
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
	s.html(w, r, "list", head, map[string]any{"L": l, "Next": last, "Inside": inside})
}

// Change is one line of recent changes. A module can add lines of another kind.
type Change struct {
	Title, Author, Comment string
	Kind, Place            string // "comment", and where it is on the page: "#note-7"
	Time, Rev              int64  // Rev is the version an edit made
}

func (s *Server) recent(w http.ResponseWriter, r *http.Request) {
	d := map[string]any{}
	before, err := strconv.ParseInt(r.FormValue("before"), 10, 64)
	if d["Before"] = err == nil; err != nil {
		before = 1<<63 - 1
	}
	rows, err := s.r.Query(`select p.title, r.author, r.comment, r.time, r.id from revisions r join pages p on p.id=r.page where r.id<? and p.deleted=0 and r.hidden=0 and r.author<>'import' order by r.id desc limit ?`, before, recentRows)
	if err != nil {
		fail(w, err)
		return
	}
	var l []Change
	for rows.Next() {
		var x Change
		rows.Scan(&x.Title, &x.Author, &x.Comment, &x.Time, &x.Rev)
		l = append(l, x)
	}
	rows.Close()
	d["Rows"] = l
	s.html(w, r, "recent", "Recent changes", d)
}

const recentRows = 100

// olderThan gives the last edit of a full page of changes: older ones come before it.
func olderThan(l []Change) int64 {
	for i := len(l) - 1; i >= 0 && len(l) >= recentRows; i-- {
		if l[i].Rev != 0 {
			return l[i].Rev
		}
	}
	return 0
}

func (s *Server) find_(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.FormValue("q"))
	inside := s.insideNamed(r.FormValue("in"))
	if q != "" && inside != "" && !r.Form.Has("all") {
		if p, err := s.find(inside + q); err == nil && !p.Deleted {
			http.Redirect(w, r, pageURL(p.Title), http.StatusFound)
			return
		}
	}
	if q != "" && inside == "" && !r.Form.Has("all") {
		if p, err := s.find(q); err == nil && !p.Deleted {
			http.Redirect(w, r, pageURL(p.Title), http.StatusFound)
			return
		}
		if have, _ := s.exist([]string{fold(q)}); have[fold(q)] {
			http.Redirect(w, r, pageURL(cleanTitle(q)), http.StatusFound)
			return
		}
	}
	start := time.Now()
	hits, n, err := s.search(q, 20, inside)
	if err != nil {
		fail(w, err)
		return
	}
	for i := range hits {
		hits[i].Text = snippet(hits[i].Text, q)
	}
	s.html(w, r, "search", "Search: "+q, map[string]any{"Q": q, "Hits": hits, "N": n, "More": n >= rankCap, "Ms": time.Since(start).Milliseconds(), "Valid": validTitle(cleanTitle(q)), "Inside": inside})
}

// insideNamed is insideOf for a name that came with a request.
func (s *Server) insideNamed(name string) string {
	if name == "" {
		return ""
	}
	return insideOf(s.Store, cleanTitle(name))
}

// write takes a page from the editor (a form) or from a tool (PUT with the text as body).
func (s *Server) write(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == nil {
		http.Error(w, "Not saved: sign in first, in another tab. Your text is still here.", http.StatusUnauthorized)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	var text, base, comment string
	form := r.URL.Query()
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
		form = r.Form
	}
	b, _ := strconv.ParseInt(base, 10, 64)
	text = strings.ToValidUTF8(text, "\uFFFD")
	var p *Page
	var err error
	for _, m := range modules {
		if m.Take == nil {
			continue
		}
		if kept, e := m.Take(s, u, r.PathValue("title"), text, comment, b); kept || e != nil {
			p, err = &Page{Title: cleanTitle(r.PathValue("title")), Rev: b}, e
			break
		}
	}
	if p == nil {
		p, _, err = s.save(r.PathValue("title"), text, u.Name, comment, b, form)
	}
	switch {
	case errors.Is(err, ErrConflict):
		if h, ok := err.(http.Handler); ok && r.Header.Get("X-Editor") != "" {
			h.ServeHTTP(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusConflict)
	case err == ErrTitle || err == ErrDeleted:
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.As(err, new(Refused)):
		http.Error(w, err.Error(), http.StatusForbidden)
	case err != nil:
		fail(w, err)
	default:
		for _, m := range modules {
			if m.Wrote != nil {
				if err := m.Wrote(s, r, u, p); err != nil {
					log.Print(err)
				}
			}
		}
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
	if u == nil || !u.Moderator {
		http.Error(w, "Only moderators can do this.", http.StatusForbidden)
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
	switch do := r.PostFormValue("do"); do {
	case "delete", "restore":
		err = s.setDeleted(p, do == "delete")
	case "hide", "show":
		_, err = s.w.Exec(`update revisions set hidden=? where id=? and page=? and id<>?`, do == "hide", r.PostFormValue("rev"), p.ID, p.Rev)
	}
	if err != nil {
		fail(w, err)
		return
	}
	http.Redirect(w, r, pageURL(p.Title), http.StatusSeeOther)
}

func basicFile(s *Server, w http.ResponseWriter, r *http.Request) {
	f := r.PathValue("file")
	if s.files == "" || !imageRe.MatchString(f) || strings.ContainsAny(f, `/\`) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "max-age=86400")
	http.ServeFile(w, r, filepath.Join(s.files, f))
}

func (s *Server) handler() http.Handler {
	tpl = loadPages()
	m := http.NewServeMux()
	for _, x := range modules {
		if x.Routes != nil {
			x.Routes(s, m)
		}
	}
	m.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/w/index", http.StatusFound) })
	m.HandleFunc("GET /w/{title...}", s.view)
	m.HandleFunc("POST /w/{title...}", s.write)
	m.HandleFunc("PUT /w/{title...}", s.write)
	shortRoutes(m, s.view, s.write)
	s.specialRoutes(m)
	m.HandleFunc("/r/{rest...}", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "This address is kept for discussion forums. There are none yet.", http.StatusNotFound)
	})
	m.HandleFunc("GET /s/list/{kind}/{key...}", s.list)
	m.HandleFunc("GET /s/search", s.find_)
	m.HandleFunc("GET /s/recent", s.recent)
	m.HandleFunc("/s/deleted", s.admin)
	m.HandleFunc("/s/login", s.login)
	m.HandleFunc("POST /s/logout", func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("naiad"); err == nil {
			s.w.Exec(`delete from sessions where token=?`, hash(c.Value))
		}
		http.SetCookie(w, &http.Cookie{Name: "naiad", Path: "/", MaxAge: -1})
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})
	m.HandleFunc("GET /s/suggest", func(w http.ResponseWriter, r *http.Request) {
		l, err := s.suggest(r.FormValue("q"), s.insideNamed(r.FormValue("in")))
		if err != nil {
			fail(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(l)
	})
	// Which of the titles t have no page? The editor marks links to them.
	m.HandleFunc("POST /s/exists", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Too long.", http.StatusBadRequest)
			return
		}
		var names []string
		for _, t := range r.PostForm["t"] {
			names = append(names, fold(t))
		}
		have, _, err := leadOn(s.on(cleanTitle(r.PostForm.Get("in"))), names)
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
	// Where a link to t leads from a page of the subwiki in. The editor opens links with it.
	m.HandleFunc("GET /s/to", func(w http.ResponseWriter, r *http.Request) {
		at := s.on(cleanTitle(r.FormValue("in")))
		t := cleanTitle(r.FormValue("t"))
		have, to, err := leadOn(at, []string{fold(t)})
		if err != nil {
			fail(w, err)
			return
		}
		if x, _, _ := strings.Cut(to[fold(t)], "#"); x != "" {
			t = x
		} else if inside := at.inside; !have[fold(t)] && !hasShort(t) {
			t = inside + strings.TrimPrefix(t, inside)
		}
		http.Redirect(w, r, pageURL(t), http.StatusFound)
	})
	m.HandleFunc("POST /s/preview", func(w http.ResponseWriter, r *http.Request) {
		if s.user(r) == nil {
			http.Error(w, "Sign in first.", http.StatusUnauthorized)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
		h, err := s.on(cleanTitle(r.PostFormValue("in"))).render(r.PostFormValue("text"))
		if err != nil {
			fail(w, err)
			return
		}
		io.WriteString(w, string(h))
	})
	m.HandleFunc("GET /f/{file}", func(w http.ResponseWriter, r *http.Request) { sendImage(s, w, r) })
	m.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	m.HandleFunc("GET /s/static/{file}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("file")
		b, ok := asset(name)
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "max-age=3600")
		if path.Ext(name) == ".woff2" {
			w.Header().Set("Cache-Control", "max-age=31536000")
			w.Header().Set("Content-Type", "font/woff2")
		}
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(b))
	})
	guarded := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" && r.Method != "HEAD" {
			for _, x := range modules {
				if x.Guard == nil {
					continue
				}
				if err := x.Guard(s, r, s.user(r)); err != nil {
					http.Error(w, err.Error(), http.StatusForbidden)
					return
				}
			}
			s.bounded(w, r, func() { m.ServeHTTP(w, r) })
			return
		}
		m.ServeHTTP(w, r)
	})
	cross := http.NewCrossOriginProtection()
	csp := cspPolicy()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		pace(w, r)
		cross.Handler(guarded).ServeHTTP(w, r)
	})
}
