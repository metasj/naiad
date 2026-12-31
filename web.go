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

//go:embed static mods
var static embed.FS

type Server struct {
	*Store
	name, files   string
	page          string // the page whose text is shown, for links that depend on it
	inside        string // what the titles of the pages beside it begin with, or nothing
	from          string // where its list of contents begins
	asStandard    bool   // the text is a standard one, and not the page's own
	embedded      bool   // the text is shown on another page
	previewing    bool   // true during authenticated POST /s/preview
	uploadMax     int64  // max single chunked upload in bytes (0 = default, <0 = disabled)
	uploadDaily   int64  // daily upload quota per regular account in bytes (0 = default, <0 = unlimited)
	uploadMinFree int    // minimum free disk percent to keep on uploads (0 = default, <0 = disabled)
}

// on gives a server that shows the text of one page.
func (s *Server) on(title string) *Server {
	c := *s
	c.page, c.inside, c.from, c.asStandard, c.embedded, c.previewing = title, "", "", false, false, false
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

func imageWidth(opts string) int {
	for opt := range strings.SplitSeq(opts, "|") {
		opt = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(opt), `\`))
		switch strings.ToLower(opt) {
		case "left", "right", "thumb":
			continue
		}
		if px, err := strconv.Atoi(strings.TrimSuffix(strings.ToLower(opt), "px")); err == nil && px > 0 {
			return px
		}
		return 0
	}
	return 0
}

func (l linkRenderer) render(w util.BufWriter, src []byte, node ast.Node, enter bool) (ast.WalkStatus, error) {
	n := node.(*wikilink.Node)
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
		if _, miss := n.AttributeString("missing"); miss || (l.exist != nil && !l.exist[fold(target)]) {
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

// basicImage writes an image. The label may carry width and placement options.
func basicImage(_ *Server, w util.BufWriter, target, label string, _ bool) {
	size := ""
	if px := imageWidth(label); px > 0 {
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

// basicBoxes shows a block that another version of Naiad gives a form as its plain lines: "> [!infobox]" with the
// lines below it that begin with ">". mod_boxes replaces plainBoxes when enabled so there is a single reader.
func basicBoxes(s string) string { return boxes(s, true) }

// boxes handles Obsidian-style callout blocks (> [!infobox], > [!navbox], etc.) outside code fences:
// either showing their plain lines (keepLines=true, for rendering) or omitting them (keepLines=false, for brief summaries).
func boxes(s string, keepLines bool) string {
	return transformCallouts(s, func(kind string) bool {
		if keepLines {
			return kind == "infobox" || kind == "navbox"
		}
		return kind == "infobox" || kind == "navbox" || kind == "map" || kind == "contents"
	}, func(c Callout) string {
		if !keepLines {
			return ""
		}
		var out []string
		if c.Title != "" {
			out = append(out, c.Title+"  ")
		}
		for _, l := range c.Lines {
			out = append(out, strings.TrimRight(l, " ")+"  ") // two spaces keep the line
		}
		return "\n" + strings.Join(out, "\n") + "\n"
	})
}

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

func (s *Server) layOut(srcText string, more ...func(body, src string) goldmark.Option) (template.HTML, error) {
	head, body := split(srcText)
	srcStr := body
	if len(more) == 0 { // who else reads src needs it close to body
		srcStr = plainBoxes(srcStr)
	}
	srcStr = tables(srcStr)
	src := []byte(srcStr)

	hasModMD := len(more) > 0
	for _, m := range modules {
		if m.Markdown != nil {
			hasModMD = true
			break
		}
	}

	var exist map[string]bool
	var to map[string]string
	var err error
	if hasModMD {
		exist, to, err = leadOn(s, linksIn(body))
		if err != nil {
			return "", err
		}
	}
	var notes goldmark.Extender = extension.Footnote
	if s.embedded { // the page around it has notes of its own, which begin with 1 too
		notes = extension.NewFootnote(extension.WithFootnoteIDPrefix(strings.ReplaceAll(slug(s.page), "%", ".") + "-"))
	}
	lr := linkRenderer{s: s, exist: exist, to: to}
	opts := []goldmark.Option{
		goldmark.WithExtensions(extension.Table, extension.Strikethrough, notes, extension.TaskList),
		goldmark.WithParserOptions(parser.WithAutoHeadingID(), parser.WithInlineParsers(util.Prioritized(&wikilink.Parser{}, 199), util.Prioritized(lineBreak{}, 250))),
		goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(lr, 199))),
	}
	for _, m := range modules {
		if m.Markdown != nil {
			opts = append(opts, m.Markdown(s, exist)...)
		}
	}
	for _, f := range more {
		opts = append(opts, f(body, srcStr))
	}
	gm := goldmark.New(opts...)
	pc := parser.NewContext(parser.WithIDs(&headingIDs{map[string]int{}}))
	pc.Set(headKey, head)
	doc := gm.Parser().Parse(text.NewReader(src), parser.WithContext(pc))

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
			if !hasModMD && target != "" {
				f := fold(target)
				if !(n.Embed && imageRe.MatchString(target)) {
					refs = append(refs, linkRef{n, f})
				}
				if !seen[f] {
					seen[f] = true
					names = append(names, f)
				}
			}
		}
		return ast.WalkContinue, nil
	})
	if !hasModMD && len(names) > 0 {
		exist, to, err = leadOn(s, names)
		if err != nil {
			return "", err
		}
		for _, ref := range refs {
			if !exist[ref.name] {
				ref.node.SetAttributeString("missing", true)
			}
		}
		// Re-bind linkRenderer with resolved exist/to for redirect targets and image embeds.
		opts[2] = goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(linkRenderer{s, exist, to}, 199)))
		gm = goldmark.New(opts...)
	}
	var b bytes.Buffer
	err = gm.Renderer().Render(&b, src, doc)
	return template.HTML(b.String()), err // raw HTML in a page is dropped by goldmark
}

// ---- Accounts

type User struct {
	Name             string
	Admin, Moderator bool // moderators curate; admins also block accounts. Every admin is a moderator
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
		if s.r.QueryRow(`select name, admin, admin or name in moderators from sessions join users on name=user where token=? and expires>?`, hash(t), time.Now().Unix()).Scan(&x.Name, &x.Admin, &x.Moderator) == nil {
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
	_, body := split(text)
	words := strings.Fields(strings.ToLower(strings.NewReplacer(`"`, "", "*", "").Replace(q)))
	if len(body) > 4096 {
		body = excerptAt(body, words)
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

// excerptAt cuts a long text down to the part near the first searched word it holds, or to its beginning.
func excerptAt(body string, words []string) string {
	body = unseen.ReplaceAllString(body, " ")
	low, at := strings.ToLower(body), 0
	if len(low) == len(body) {
		for _, w := range words {
			if i := strings.Index(low, w); i >= 0 {
				at = max(0, i-512)
				break
			}
		}
	}
	return strings.ToValidUTF8(body[at:min(len(body), at+4096)], "")
}

var citeLine = regexp.MustCompile(`^\[@[^\]\n]+\](?: |$)`) // such as "[@eb3, 4:308]" above a text

// brief gives the first line of a page's own text, passing over notes in italics, pictures, tables and boxes, and its source:
// the line "source:" at its top, or a line about a publication that comes before the text.
func brief(text string) (first, source string) {
	head, body := split(text)
	source = parseFrontmatter(head).Get("source")
	for _, p := range strings.Split(unseen.ReplaceAllString(boxes(body, false), ""), "\n\n") {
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
	if err == nil && p.Deleted && u != nil && u.Moderator {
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
	if q.Has("raw") && !missing {
		if etag := fmt.Sprintf(`"%d"`, rev); r.Header.Get("If-None-Match") == etag {
			var hidden bool
			if err := s.r.QueryRow(`select hidden from revisions where id=?`, rev).Scan(&hidden); err != nil {
				fail(w, err)
				return
			}
			if hidden && (u == nil || !u.Moderator) {
				http.Error(w, "A moderator has hidden this version.", http.StatusForbidden)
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
			next := r.URL.EscapedPath() + "?edit"
			if sec := q.Get("section"); sec != "" {
				next += "&section=" + url.QueryEscape(sec)
			}
			http.Redirect(w, r, "/s/login?next="+url.QueryEscape(next), http.StatusSeeOther)
			return
		}
		if missing {
			p.Text = startText(s.Store, p.Title)
		}
		data := map[string]any{"P": p, "Base": p.Rev}
		if secSpec := q.Get("section"); secSpec != "" && !missing {
			if sec, ok := findSection(p.Text, secSpec); ok {
				part := *p
				part.Text = p.Text[sec.Start:sec.End]
				data["P"] = &part
				data["EditSection"] = strconv.Itoa(sec.Index)
				data["EditSectionTitle"] = sec.Title
				if sec.Index > 0 && sec.Title != "" {
					data["Summary"] = "/* " + sec.Title + " */ "
				}
			}
		}
		s.html(w, r, "edit", p.Title, data)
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
			if x.Hidden && (u == nil || !u.Moderator) {
				x.Author, x.Comment = "", ""
			}
			l = append(l, x)
		}
		s.html(w, r, "history", p.Title, map[string]any{"P": p, "Rows": l})
	default:
		tags := tagsOf(p.Text)
		_, pageBody := split(p.Text)
		if !q.Has("redirect") && rev == p.Rev {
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
		if u != nil && !missing && !p.Deleted && rev == p.Rev {
			body = addSectionEditLinks(body, pageURL(p.Title), listSections(p.Text))
		}
		back, _, err := s.linked(p, 0, 1)
		if err != nil {
			fail(w, err)
			return
		}
		s.html(w, r, "view", p.Title, map[string]any{"P": p, "Body": body, "Tags": tags, "Back": back, "Missing": missing, "Old": rev != p.Rev,
			"Rev": rev, "Heading": !strings.HasPrefix(strings.TrimLeft(pageBody, " \t\r\n"), "# ")})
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

var redirectRe = regexp.MustCompile(`(?:^|[^!])\[\[([^\[\]|#\n\\]+)(?:#([^\[\]|\n\\]*))?(?:\|[^\]\n]*)?\]\]`)

// redirectOf gives the title, and the section if any, that a page tagged "redirect" leads to.
func redirectOf(text string) (title, section string) {
	for _, t := range tagsOf(text) {
		if fold(t) == "redirect" {
			_, b := split(text)
			if m := redirectRe.FindStringSubmatch(b); m != nil {
				return cleanTitle(m[1]), cleanTitle(m[2])
			}
		}
	}
	return
}

// linked lists pages that link to p, in order of page number, a screen at a time.
func (s *Server) linked(p *Page, after int64, limit int) ([]string, int64, error) {
	where, arg := `where l.name=(select id from names where name=?)`, any(fold(p.Title))
	if p.Name != 0 {
		where, arg = `where l.name=?`, p.Name
	}
	rows, err := s.r.Query(`select p.id, p.title from links l join pages p on p.id=l.page `+where+` and l.page<>? and l.page>? order by l.page limit ?`, arg, p.ID, after, limit)
	return scanTitles(rows, err)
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
	r.Body = http.MaxBytesReader(w, r.Body, mostBody)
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
	var anchor string
	if secSpec := form.Get("section"); secSpec != "" && r.Method == "POST" {
		cur, err := s.find(r.PathValue("title"))
		if err != nil || cur.Deleted {
			http.Error(w, "This page no longer exists.", http.StatusNotFound)
			return
		}
		baseText, err := s.baseText(cur.ID, cur.Rev, b)
		if err != nil {
			http.Error(w, "Someone changed this page before you saved. Reload and try again.", http.StatusConflict)
			return
		}
		sec, ok := findSection(baseText, secSpec)
		if !ok {
			http.Error(w, "That section was not found in the version you edited.", http.StatusConflict)
			return
		}
		text = spliceSection(baseText, sec, text)
		if editedID := headingIDAt(text, sec.Start, sec.ID); editedID != "" {
			anchor = "#" + editedID
		}
	}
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
		dest := pageURL(p.Title) + anchor
		w.Header().Set("ETag", fmt.Sprintf(`"%d"`, p.Rev))
		w.Header().Set("X-Page", dest)
		if r.Method == "PUT" || r.Header.Get("X-Editor") != "" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.Redirect(w, r, dest, http.StatusSeeOther)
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

func basicFile(s *Server, w http.ResponseWriter, r *http.Request) {
	f := r.PathValue("file")
	if sendStored(s, w, r, f) {
		return
	}
	p, err := s.find(f)
	gone := err == nil && p.Deleted // its picture is gone too, except for moderators
	if u := s.user(r); s.files == "" || !imageRe.MatchString(f) || strings.ContainsAny(f, `/\`) || gone && (u == nil || !u.Moderator) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "max-age=86400")
	if gone {
		w.Header().Set("Cache-Control", "no-store")
	}
	if b, kind := s.stored(f); b != "" {
		w.Header().Set("Content-Type", kind)
		f = b
	}
	http.ServeFile(w, r, filepath.Join(s.files, f))
}

// basicStored leaves the file to basicFile.
func basicStored(*Server, http.ResponseWriter, *http.Request, string) bool { return false }

// stored finds a picture that a fuller version keeps under the hash of its content, in the folder blobs. This version
// never makes such files, and most wikis don't have their table.
func (s *Server) stored(name string) (file, kind string) {
	var h string
	if s.r.QueryRow(`select sha256, mime from blob_files where fold=?`, fold(name)).Scan(&h, &kind) != nil || !hashRe.MatchString(h) || !strings.HasPrefix(kind, "image/") {
		return "", ""
	}
	return filepath.Join("blobs", h[:2], h[2:4], h), kind
}

var hashRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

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
		pv := s.on(cleanTitle(r.PostFormValue("in")))
		pv.previewing = true
		h, err := pv.render(text)
		if err != nil {
			fail(w, err)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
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
		r = r.WithContext(context.WithValue(r.Context(), userCtxKey{}, &reqUser{}))
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		pace(w, r)
		cross.Handler(guarded).ServeHTTP(w, r)
	})
}
