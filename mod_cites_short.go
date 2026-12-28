//go:build !no_cites && !no_sources

package main

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

func init() {
	register(Module{Name: "cites for sources",
		Usage: `  short-notes [SUBWIKI]  write the notes on sources above articles as [@KEY, VOLUME:PAGE]
`,
		Commands: map[string]func(*Server, []string) error{"short-notes": shortenNotes}})
}

// ---- Shorter notes in older texts

var (
	volumeLink = regexp.MustCompile(`\[\[[^\]|\n]*\|(vol\. [^\]]+)\]\]`)
	placeStart = regexp.MustCompile(`^(?:(?:vol\. )?([IVXLC]+|\d+|\pL[\pL\d ]*), )?(?:pp?\.|pages?) `)
	romanDigit = map[byte]int{'I': 1, 'V': 5, 'X': 10, 'L': 50, 'C': 100}
)

func arabic(t string) string {
	n := 0
	for i := range len(t) {
		v := romanDigit[t[i]]
		if v == 0 {
			return t
		}
		if i+1 < len(t) && romanDigit[t[i+1]] > v {
			v = -v
		}
		n += v
	}
	return strconv.Itoa(n)
}

// shortPlace writes "vol. IV, pp. [308](URL)-[310](URL)" as "4:308-310".
func shortPlace(t string) (string, bool) {
	t = leafRe.ReplaceAllStringFunc(volumeLink.ReplaceAllString(t, "$1"), func(l string) string {
		m := leafRe.FindStringSubmatch(l)
		return m[2] + m[3]
	})
	var l []string
	for _, p := range strings.Split(t, "; ") {
		m := placeStart.FindStringSubmatch(p)
		if m == nil || strings.HasPrefix(p, "p. ") && m[1] != "" {
			return "", false
		}
		if p = p[len(m[0]):]; m[1] != "" {
			p = arabic(m[1]) + ":" + p
		}
		l = append(l, p)
	}
	t = strings.Join(l, ", ")
	for _, p := range strings.Split(t, ", ") {
		if !placeRe.MatchString(p) {
			return "", false
		}
	}
	return t, true
}

// shorter gives a text with its note as a citation, or why that would lose something. shared is what the
// page about the source says itself.
func (s *Store) shorter(t, key, shared string, x *Source) (string, string) {
	h, body, ok := parseHead(t)
	if !ok {
		return "", "has no note"
	}
	place, ok := shortPlace(h.Place)
	if !ok {
		return "", "has another kind of place"
	}
	line := ""
	for _, p := range h.Parents {
		line += p + ". "
	}
	line += "[@" + key + ", " + place + "]"
	said := func(t string) bool {
		t = strings.TrimSuffix(spanRe.ReplaceAllString(strings.TrimSuffix(t, "."), ""), ".")
		return strings.Contains(shared, t) || (Head{Ref: Ref{Rest: []string{t}}}).remarks(x) == ""
	}
	var rest []string
	for _, r := range h.Rest {
		if !strings.HasPrefix(r, "Published ") && !said(r) {
			rest = append(rest, strings.TrimSuffix(r, ".")+".")
		}
	}
	if len(rest) > 0 {
		line += " " + strings.Join(rest, " ")
	}
	head, _ := split(t)
	out := ""
	if head != "" {
		out = "---\n" + strings.TrimSpace(head) + "\n---\n"
	}
	if h.Title != "" {
		out += "# " + h.Title + "\n"
	}
	for _, n := range h.Notes {
		if n = strings.TrimSpace(copiedRe.ReplaceAllString(n, "")); n != "" {
			out += "*" + n + "*\n\n"
		}
	}
	out = tidy(out + line + "\n\n" + body)
	// It has to say the same as before.
	y, body2, ok := parseHead(expandNotes(s, out))
	switch a, b := h.Leaves(), y.Leaves(); {
	case !ok || y.Work != h.Work:
		return "", "names another work"
	case strings.TrimSpace(body2) != strings.TrimSpace(body):
		return "", "has another text"
	case y.Year() != h.Year() && y.Year() != h.Ref.Year(): // of the edition, or of the volume
		return "", "has another year than its volume"
	case !slices.Equal(a, b):
		return "", "links to another image"
	}
	return out, ""
}

func shortenNotes(s *Server, args []string) error {
	keys, shared := map[string]string{}, map[string]string{}
	rows, err := s.r.Query(`select p.title from names n join pages p on p.name=n.id where n.name>? and n.name<? and p.deleted=0`, sourcePages, sourcePages[:len(sourcePages)-1]+"0")
	if err != nil {
		return err
	}
	l, err := oneColumn(rows, err)
	if err != nil {
		return err
	}
	for _, t := range l {
		p, err := s.load(t)
		if err != nil {
			return err
		}
		if x := readRecord(t, p.Text); x.Work != "" {
			keys[x.Work], shared[x.Work] = t[len(sourcePages):], p.Text
		}
	}
	all, err := s.sources()
	if err != nil {
		return err
	}
	from, end := "", "\U0010ffff"
	if len(args) > 0 {
		from = fold(args[0]) + "/"
		end = from[:len(from)-1] + "0"
	}
	why, done, was, is := map[string]int{}, 0, 0, 0
	example := map[string]string{}
	for {
		rows, err := s.r.Query(`select p.id, p.title, p.rev, n.name, r.text from names n join pages p on p.name=n.id join revisions r on r.id=p.rev
			where n.name>? and n.name<? and p.deleted=0 and r.hidden=0 order by n.name limit 2000`, from, end)
		if err != nil {
			return err
		}
		var pages []*Page
		for rows.Next() {
			p := &Page{}
			var b []byte
			if err = rows.Scan(&p.ID, &p.Title, &p.Rev, &from, &b); err != nil {
				return err
			}
			if p.Text, err = unpack(b); err != nil {
				return err
			}
			pages = append(pages, p)
		}
		if err = rows.Err(); err != nil {
			return err
		}
		if len(pages) == 0 {
			break
		}
		tx, err := s.w.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		for _, p := range pages {
			h, _, ok := parseHead(p.Text)
			if !ok || keys[h.Work] == "" {
				continue
			}
			x, _ := sourceOf(all, h.Work)
			if x == nil {
				continue
			}
			t, no := s.shorter(p.Text, keys[h.Work], shared[h.Work], x)
			if no != "" {
				why[no]++
				if example[no] == "" {
					example[no] = p.Title
				}
				continue
			}
			done, was, is = done+1, was+len(p.Text), is+len(t)
			if err = rewrite(tx, p, t, "A shorter note on the source"); err != nil {
				return err
			}
		}
		if err = tx.Commit(); err != nil {
			return err
		}
	}
	fmt.Printf("%s pages have shorter notes: %s bytes less, %.1f%% of their text\n", number(done), number(was-is), 100*float64(was-is)/float64(max(was, 1)))
	for k, n := range why {
		fmt.Printf("%s pages keep their note, because it %s, such as %s\n", number(n), k, example[k])
	}
	return nil
}
