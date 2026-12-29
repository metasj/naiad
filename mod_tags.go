//go:build !no_tags

package main

import (
	"database/sql"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

func init() {
	register(Module{Name: "tags", Schema: tagSchema, Start: (*Store).startTags, Index: indexParents, Data: tagData,
		Exist: func(s *Store, names []string, have map[string]bool) error { // a tag in use has something to show even before its page is written
			for _, n := range names {
				if t, ok := tagName(n); ok && !have[n] {
					if x, err := s.tag(t); err != nil {
						return err
					} else if x.N > 0 {
						have[n] = true
					}
				}
			}
			return nil
		},
		Routes: func(s *Server, m *http.ServeMux) {
			m.HandleFunc("GET /t/{$}", s.allTags)
			m.HandleFunc("GET /s/orphans", s.orphans)
			m.HandleFunc("GET /s/list/tag/{key...}", func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, pageURL("t/"+r.PathValue("key")), http.StatusMovedPermanently)
			})
		}})
}

// tagData turns the page t/NAME into a category, and shows the way up from the tags of any other page.
func tagData(s *Server, r *http.Request, u *User, page string, d map[string]any) (err error) {
	p, _ := d["P"].(*Page)
	if p == nil {
		return
	}
	name, isTag := tagName(p.Title)
	switch {
	case page == "edit" && isTag && p.ID == 0:
		p.Text = "---\ntags: \n---\n" + p.Text
	case page == "view":
		tags := d["Tags"]
		d["Tags"] = nil // shown by this module
		if isTag && d["Old"] == false {
			q := r.URL.Query()
			after, _ := strconv.ParseInt(q.Get("after"), 10, 64)
			v, err := s.tagView(name, after, choiceOf(q))
			if err != nil {
				return err
			}
			if d["Missing"] == false || v.Tag.N > 0 || len(v.Tag.Children) > 0 {
				d["TagView"], d["Undescribed"], d["Missing"], d["Heading"], d["TagName"] = v, d["Missing"], false, false, d["Heading"]
				return nil // its tags are the parents in the tree
			}
		}
		l, _ := tags.([]string)
		shown, hidden, err := s.sortTags(l)
		if err != nil {
			return err
		}
		if u != nil {
			if d["Charter"] != nil { // its title says so already
				hidden = slices.DeleteFunc(hidden, func(t string) bool { return t == "charter" })
			}
			d["HiddenTags"] = hidden
		}
		d["TagPaths"], err = s.pageTags(shown)
		return err
	}
	return
}

// Tags work as categories. The page t/NAME, at the address /t/NAME, describes a tag, and the tags
// on that page are its parents, so the tree is written in the same plain
// Markdown as everything else.
const tagSchema = `
create table if not exists tagtree(parent text not null, child text not null, page integer not null, primary key(parent, child)) without rowid;
create index if not exists tagtree_child on tagtree(child, parent);
create index if not exists tagtree_page on tagtree(page);
create table if not exists tagcounts(tag text primary key, n integer not null) without rowid;
create trigger if not exists tags_in after insert on tags begin
  insert into tagcounts values(new.tag,1) on conflict(tag) do update set n=n+1; end;
create trigger if not exists tags_out after delete on tags begin
  update tagcounts set n=n-1 where tag=old.tag; delete from tagcounts where tag=old.tag and n<=0; end;
create trigger if not exists tagtree_out after update of rev, deleted on pages begin delete from tagtree where page=new.id; end;
`

// startTags counts the tags of a wiki that had none of this, and puts right what was
// saved while the module was left out: then the parents of a tag stand among ordinary tags.
func (s *Store) startTags() error {
	tx, err := s.w.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var counted, used bool
	if err = tx.QueryRow(`select exists(select 1 from tagcounts), exists(select 1 from tags)`).Scan(&counted, &used); err != nil {
		return err
	}
	if used && !counted {
		for _, q := range []string{`update or replace tags set tag=lower(replace(tag,'_',' ')) where tag<>lower(replace(tag,'_',' '))`,
			`delete from tagcounts`, `insert into tagcounts select tag, count(*) from tags group by tag`} {
			if _, err = tx.Exec(q); err != nil {
				return err
			}
		}
	}
	rows, err := tx.Query(`select p.id, p.title, r.text from names n join pages p on p.name=n.id join revisions r on r.id=p.rev
		where (n.name>='t/' and n.name<'t0' or n.name>='tag:' and n.name<'tag;') and p.deleted=0 and exists(select 1 from tags where page=p.id)`)
	if err != nil {
		return err
	}
	var l []Page
	for rows.Next() {
		var p Page
		var b []byte
		if err = rows.Scan(&p.ID, &p.Title, &b); err != nil {
			return err
		}
		if p.Text, err = unpack(b); err != nil {
			return err
		}
		l = append(l, p)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, p := range l {
		if err = indexParents(tx, p.ID, p.Title, p.Text); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func tagName(title string) (string, bool) {
	t, ok := strings.CutPrefix(fold(title), "t/")
	return strings.TrimSpace(t), ok && strings.TrimSpace(t) != ""
}

// indexParents moves the tags of a tag's own page to the tree.
func indexParents(tx *sql.Tx, id int64, title, text string) error {
	child, ok := tagName(title)
	if !ok {
		return nil
	}
	if _, err := tx.Exec(`delete from tags where page=?`, id); err != nil {
		return err
	}
	for _, t := range tagsOf(text) {
		if fold(t) != child {
			if _, err := tx.Exec(`insert or ignore into tagtree values(?,?,?)`, fold(t), child, id); err != nil {
				return err
			}
		}
	}
	return nil
}

// Structural tags say how a page came here or what state it is in ("britannica 1801 import"), which
// few readers look for. A tag is structural when its own page carries the tag "structural". Such tags
// leave the foot of a page and the list of tags, but their own pages stay, so others can link to them.
// Pages whose structural tag also has the parent "not an article" need no topic.
const (
	structuralTags = `(select child from tagtree where parent='structural')`
	noArticleTags  = `(select child from tagtree where parent='not an article')`
)

func (s *Store) sortTags(tags []string) (shown, hidden []string, err error) {
	for _, t := range tags {
		var is bool
		if err = s.r.QueryRow(`select exists(select 1 from tagtree where parent='structural' and child=?)`, fold(t)).Scan(&is); err != nil {
			return
		}
		if is {
			hidden = append(hidden, fold(t))
		} else {
			shown = append(shown, t)
		}
	}
	return
}

// orphans lists the articles that no topical tag leads to.
func (s *Server) orphans(w http.ResponseWriter, r *http.Request) {
	after, _ := strconv.ParseInt(r.FormValue("after"), 10, 64)
	const n = 300
	var next int64
	l, err := someRows(r, after, n, func() (m int64) {
		s.r.QueryRow(`select coalesce(max(id),0) from pages`).Scan(&m)
		return
	}, func(after int64, n int) (l []string, err error) {
		rows, err := s.r.Query(`select p.id, p.title from pages p where p.id>? and p.deleted=0
		and p.title not like 't/%' and p.title not like 'd/%' and p.id not in (`+notArticles+`) and p.title not like '%.pdf/%'
		and not exists(select 1 from tags t where t.page=p.id and (t.tag not in `+structuralTags+` or t.tag in `+noArticleTags+`))
		order by p.id limit ?`, after, n)
		l, next, err = scanTitles(rows, err)
		return
	})
	if err != nil {
		fail(w, err)
		return
	}
	if len(l) < n {
		next = 0
	}
	s.html(w, r, "tag-orphans", "Articles without a topic", map[string]any{"L": l, "Next": next})
}

type Tag struct {
	Name     string
	N        int
	Here     bool
	Children []Tag
}

func (t Tag) URL() string { return pageURL("t/" + t.Name) }

func (s *Store) tagRows(q string, args ...any) (out []Tag, err error) {
	rows, err := s.r.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var t Tag
		if err = rows.Scan(&t.Name, &t.N); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

const childTags = `select t.child, coalesce(c.n,0) from tagtree t left join tagcounts c on c.tag=t.child where t.parent=? order by t.child limit 200`
const parentTags = `select t.parent, coalesce(c.n,0) from tagtree t left join tagcounts c on c.tag=t.parent where t.child=? order by t.parent limit 20`

func (s *Store) tag(name string) (t Tag, err error) {
	t.Name = name
	if err = s.r.QueryRow(`select n from tagcounts where tag=?`, name).Scan(&t.N); err == sql.ErrNoRows {
		err = nil
	}
	return
}

// above gives the way up from a tag to the top, by the first parent of each.
func (s *Store) above(name string) (up []Tag, err error) {
	seen := map[string]bool{name: true}
	for len(up) < 20 {
		p, err := s.tagRows(parentTags, name)
		if err != nil || len(p) == 0 || seen[p[0].Name] {
			return up, err
		}
		name = p[0].Name
		seen[name] = true
		up = append([]Tag{p[0]}, up...)
	}
	return
}

type TagView struct {
	Tag   Tag
	Up    []Tag // above the first parent
	Trees []Tag // each parent with its children, this tag among them
	Pages []PageLink
	More  string // the address of the next part
	N     int    // the pages that fit the choice
	Some  bool   // a choice is made
	Rows  []choiceRow
}

func (s *Store) tagView(name string, after int64, c choice) (v *TagView, err error) {
	v = &TagView{}
	if v.Tag, err = s.tag(name); err != nil {
		return
	}
	if v.Tag.Children, err = s.tagRows(childTags, name); err != nil {
		return
	}
	v.Tag.Here = true
	if v.Trees, err = s.tagRows(parentTags, name); err != nil {
		return
	}
	for i := range v.Trees {
		p := &v.Trees[i]
		if p.Children, err = s.tagRows(childTags, p.Name); err != nil {
			return
		}
		for j := range p.Children {
			if p.Children[j].Name == name {
				p.Children[j] = v.Tag
			}
		}
	}
	if len(v.Trees) > 0 {
		if v.Up, err = s.above(v.Trees[0].Name); err != nil {
			return
		}
	} else {
		v.Trees = []Tag{v.Tag}
	}
	err = s.choose(v, name, after, c)
	return
}

// pageTags gives the tags of a page with their counts and the way up from each.
func (s *Store) pageTags(tags []string) (out []struct {
	Up  []Tag
	Tag Tag
}, err error) {
	for i, t := range tags {
		if i == 50 {
			break
		}
		var x struct {
			Up  []Tag
			Tag Tag
		}
		if x.Tag, err = s.tag(fold(t)); err != nil {
			return
		}
		if x.Up, err = s.above(fold(t)); err != nil {
			return
		}
		x.Tag.Name = cleanTitle(t) // as written on the page: France, not france
		out = append(out, x)
	}
	return
}

func (s *Server) allTags(w http.ResponseWriter, r *http.Request) {
	after, _ := strconv.Atoi(r.FormValue("after"))
	const n = 500
	var total int
	s.r.QueryRow(`select count(*) from tagcounts where tag not in ` + structuralTags).Scan(&total)
	l, err := s.tagRows(`select tag, n from tagcounts where tag not in `+structuralTags+` order by n desc, tag limit ? offset ?`, n, after)
	if err != nil {
		fail(w, err)
		return
	}
	next := 0
	if len(l) == n {
		next = after + n
	}
	s.html(w, r, "tags", "Tags", map[string]any{"L": l, "Total": total, "Next": next})
}
