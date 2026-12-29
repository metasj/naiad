//go:build !no_tags

package main

import (
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// ---- Choosing among the pages of a tag
//
// A tag is shared by all subwikis. Its page /t/grain can show only some of its pages, and the choice is
// in the address: ?in=Britannica&in=Brockhaus (either), ?lang=fr, and ?with=plants (pages with both tags).

type choice struct {
	in, lang, with []string
	q              url.Values
}

func choiceOf(q url.Values) (c choice) {
	c.q = url.Values{}
	for _, k := range []struct {
		name string
		to   *[]string
	}{{"in", &c.in}, {"lang", &c.lang}, {"with", &c.with}} {
		for _, v := range q[k.name] {
			if v = cleanTitle(v); v != "" && !slices.Contains(*k.to, v) && len(*k.to) < 10 {
				*k.to = append(*k.to, v)
				c.q.Add(k.name, v)
			}
		}
	}
	return
}

type choiceRow struct {
	Label string
	List  []choiceLink
}

type choiceLink struct {
	Name, URL string
	N         int
	On        bool
}

// placeOf gives the group and the language of a title: Britannica, d:wikidata, or noGroup.
func placeOf(title string) (group, lang string) {
	if rest, ok := strings.CutPrefix(title, "d:"); ok {
		if c, _, ok := strings.Cut(rest, "/"); ok {
			return "d:" + c, ""
		}
		return noGroup, ""
	}
	first, rest, ok := strings.Cut(title, "/")
	if !ok {
		return noGroup, "en"
	}
	if code, _, ok := strings.Cut(rest, "/"); ok && languageNamed(code) != "" {
		return first, code
	}
	if languageNamed(first) != "" { // the page of a language outside the subwikis
		return noGroup, first
	}
	return first, "en"
}

func (s *Store) choose(v *TagView, name string, after int64, c choice) error {
	const n = 200
	v.Some = len(c.q) > 0
	path := pageURL("t:" + name)
	where, args := `t.tag=?`, []any{name}
	for _, w := range c.with {
		where, args = where+` and exists(select 1 from tags o where o.tag=? and o.page=t.page)`, append(args, fold(w))
	}
	rows, err := s.r.Query(`select p.id, p.title from tags t join pages p on p.id=t.page where `+where+` order by t.page`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	place, shown := placeOf, func(group string) string { return strings.TrimPrefix(group, "d:") }
	if placesIn != nil {
		if place, shown, err = placesIn(s); err != nil {
			return err
		}
	}
	in, lang := map[string]int{}, map[string]int{}
	var ids []string
	last, more := after, false
	for rows.Next() {
		var id int64
		var title string
		if err = rows.Scan(&id, &title); err != nil {
			return err
		}
		g, l := place(title)
		if g == "" {
			v.Tag.N--
			continue
		}
		inOK, langOK := len(c.in) == 0 || slices.Contains(c.in, g), len(c.lang) == 0 || slices.Contains(c.lang, l)
		if langOK {
			in[g]++
		}
		if inOK && l != "" {
			lang[l]++
		}
		if !inOK || !langOK {
			continue
		}
		v.N++
		ids = append(ids, strconv.FormatInt(id, 10))
		if id > after && len(v.Pages) < n {
			x := tagPage(title, g, shown)
			if len(c.in) == 1 {
				x.Place = "" // the same for all
			}
			v.Pages = append(v.Pages, x)
			last = id
		} else if id > last {
			more = true
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	rows.Close()
	if more {
		q := url.Values{}
		for k, l := range c.q {
			q[k] = l
		}
		q.Set("after", strconv.FormatInt(last, 10))
		v.More = path + "?" + q.Encode()
	}
	row := func(label, key string, have map[string]int, on []string, show func(string) string) {
		for _, x := range on {
			have[x] += 0 // what is chosen can be taken out again
		}
		if len(have) < 2 && len(on) == 0 {
			return
		}
		r := choiceRow{Label: label}
		for x, n := range have {
			r.List = append(r.List, choiceLink{show(x), with(path, c.q, key, x), n, slices.Contains(on, x)})
		}
		slices.SortFunc(r.List, func(a, b choiceLink) int {
			if a.N != b.N {
				return b.N - a.N
			}
			return strings.Compare(a.Name, b.Name)
		})
		v.Rows = append(v.Rows, r)
	}
	row("In", "in", in, c.in, func(x string) string {
		if x == noGroup {
			return "other pages"
		}
		return shown(x)
	})
	if languageNamed("en") != "" {
		row("Language", "lang", lang, c.lang, func(x string) string {
			if t := languageNamed(x); t != "" {
				return t
			}
			return x
		})
	}
	return s.chooseTags(v, path, name, ids, c)
}

// chooseTags offers the tags that the chosen pages have most often beside this one.
func (s *Store) chooseTags(v *TagView, path, name string, ids []string, c choice) error {
	l, err := s.tagRows(`select tag, count(*) as n from tags where page in (select value from json_each(?)) and tag<>? and tag not in `+structuralTags+`
		group by tag having n<? order by n desc, tag limit 12`, "["+strings.Join(ids, ",")+"]", name, len(ids))
	if err != nil || len(l)+len(c.with) == 0 {
		return err
	}
	r := choiceRow{Label: "Also about"}
	for _, x := range c.with {
		r.List = append(r.List, choiceLink{Name: x, URL: with(path, c.q, "with", x), On: true})
	}
	for _, t := range l {
		r.List = append(r.List, choiceLink{Name: t.Name, URL: with(path, c.q, "with", t.Name), N: t.N})
	}
	v.Rows = append(v.Rows, r)
	return nil
}

// PageLink is a page in a list: its subject first, and then where it is.
type PageLink struct{ Title, Name, Place string }

func tagPage(title, group string, shown func(string) string) PageLink {
	if group == noGroup {
		return PageLink{title, title, ""}
	}
	return PageLink{title, title[min(len(group)+1, len(title)):], shown(group)}
}
