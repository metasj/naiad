package main

import (
	"net/http"
	"strings"
)

// ---- Addresses
//
// This file is the same in every version of Naiad, on the branches main and all, so that a link or a script made
// for one works in the others. Change it on main.
//
// One letter says what kind of thing an address leads to:
//
//	/w/Crops           a page
//	/t/grain           a tag, and /t/ lists them
//	/d/wikidata/Q42    an item of a collection
//	/f/plough.jpg      a file: a picture or a source text
//	/r/                reserved for discussion forums
//	/s/recent          a special page, or what the pages of the wiki ask it for; /s/ lists those for people
//	/v/KEY             a version of a page, whatever its title is now
//
// Everything else, such as /Crops, is a topic, in versions that have them.
//
// In a link, a tag is [[t:grain]] and an item [[d:wikidata/Q42]], and these are also their titles. Every other
// title is a page, whatever it begins with: [[t/grain]] is a page at /w/t/grain. The letter is a small one:
// D:Ream is a page.

const shortKinds = "td"

// newPrefix gives the title that an address names, and takes the spaces after the letter of a tag or an item out.
func newPrefix(t string) string {
	if len(t) > 3 && t[0] == '/' && t[2] == '/' { // an address
		if strings.Contains(shortKinds, t[1:2]) {
			return t[1:2] + ":" + t[3:]
		} else if t[1] == 'w' {
			return t[3:]
		}
	}
	if hasShort(t) {
		return t[:2] + strings.TrimSpace(t[2:])
	}
	return t
}

func hasShort(t string) bool {
	return len(t) > 2 && t[1] == ':' && strings.Contains(shortKinds, t[:1])
}

// fileOf gives the name of a page's file in an export, without .md. Tags and items stand in the folders t and d,
// because many systems don't allow a colon in a name. A page that would get in their way goes into the folder w.
func fileOf(title string) string {
	if hasShort(title) {
		return title[:1] + "/" + title[2:]
	}
	if len(title) > 2 && title[1] == '/' && strings.Contains(shortKinds+"w", strings.ToLower(title[:1])) {
		return "w/" + title
	}
	return title
}

func titleOfFile(file string) string {
	if t, ok := strings.CutPrefix(file, "w/"); ok {
		return t
	}
	if t := newPrefix("/" + file); hasShort(t) {
		return t
	}
	return file
}

// titleIn gives the title that an address of this wiki names.
func titleIn(path string) (string, bool) {
	if t, ok := strings.CutPrefix(path, "/w/"); ok {
		return t, true
	}
	if t := newPrefix(path); hasShort(t) {
		return t, true
	}
	return "", false
}

// shortRoutes answers /t/NAME and /d/COLLECTION/ITEM as /w/ answers other titles.
func shortRoutes(m *http.ServeMux, view, write http.HandlerFunc) {
	for _, k := range shortKinds {
		p, kind := "/"+string(k)+"/", string(k)+":"
		as := func(h http.HandlerFunc) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				r.SetPathValue("title", kind+r.PathValue("title"))
				h(w, r)
			}
		}
		m.HandleFunc("GET "+p+"{title...}", as(view))
		m.HandleFunc("POST "+p+"{title...}", as(write))
		m.HandleFunc("PUT "+p+"{title...}", as(write))
	}
}
