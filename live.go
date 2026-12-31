package main

// Writing together. Who presses Live in the editor opens a room for the page, or for one section of it, and others can join:
// each sees what the others type, and where.
// The server only puts the changes in order and passes them on; the browsers fit them together (ed/live.js). Nothing here is
// stored: a page changes when somebody saves it, and a room is gone a minute after the last one leaves.

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	mostTyped = 1 << 20  // bytes of changes one room keeps, for those who come later
	mostKept  = 16 << 20 // and all rooms together
	mostRooms = 64
	mostSeats = 8 // editors one account may have open
	roomStays = time.Minute
)

type seat struct {
	name string
	out  chan []byte // closed when the seat is lost
}

type room struct {
	id, title   string
	first, base place             // what everyone started from, and what was saved last
	steps       []json.RawMessage // [who, changes]
	size        int
	seats       map[string]*seat
	wrote       map[string]bool
	empty       *time.Timer
}

// place is a text in the wiki: a version of a page, or the section of it that starts at a line and has so many bytes after it.
type place struct {
	Base     int64 `json:"base"`
	At, Tail int
}

func (s *Server) textAt(title string, p place) (string, error) {
	if p.Base == 0 {
		return "# " + title + "\n\n", nil // as the editor of a new page starts
	}
	whole, err := s.version(title, p.Base)
	if err != nil {
		return "", err
	}
	from, _ := section(whole, p.At)
	return whole[from:max(from, len(whole)-p.Tail)], nil
}

type rooms struct {
	sync.Mutex
	open map[string]*room
}

func (o *room) tell(msg map[string]any) {
	b, _ := json.Marshal(msg)
	for id, c := range o.seats {
		select {
		case c.out <- b:
		default: // too slow: it comes back and asks for everything again
			close(c.out)
			delete(o.seats, id)
		}
	}
}

// who names everyone in the room by seat: one account may have several.
func (o *room) who() map[string]string {
	in := map[string]string{}
	for id, c := range o.seats {
		in[id] = c.name
	}
	return in
}

func (o *room) names() []string {
	in := map[string]bool{}
	for _, c := range o.seats {
		in[c.name] = true
	}
	return slices.Sorted(maps.Keys(in))
}

// roomOf names the room for a page, or for the section with this heading.
func (s *Server) roomOf(title string, p place) (key, text string, err error) {
	if text, err = s.textAt(title, p); err != nil || p.At < 2 {
		return title, text, err
	}
	whole, err := s.version(title, p.Base)
	if err != nil {
		return "", "", err
	}
	head, _, _ := strings.Cut(text, "\n")
	from, _ := section(whole, p.At)
	return fmt.Sprintf("%s\n%s\n%d", title, head, strings.Count("\n"+whole[:from], "\n"+head+"\n")), text, nil
}

func number(s string) int { n, _ := strconv.Atoi(s); return n }

// sit gives an editor its place in the room of a page, and every change since the room was opened.
func (s *Server) sit(w http.ResponseWriter, r *http.Request) {
	u, me := s.user(r), r.FormValue("me")
	title := cleanTitle(r.FormValue("title"))
	if p, err := s.find(title); err == nil {
		title = p.Title
	}
	at := place{int64(number(r.FormValue("base"))), number(r.FormValue("at")), number(r.FormValue("tail"))}
	key, _, err := s.roomOf(title, at)
	if u == nil || me == "" || len(me) > 40 || !validTitle(title) || err != nil {
		http.Error(w, "Sign in first.", http.StatusNoContent) // 204 also tells the browser not to try again
		return
	}
	s.rooms.Lock()
	o, mine := s.rooms.open[key], 0
	for _, x := range s.rooms.open {
		for _, c := range x.seats {
			if c.name == u.Name {
				mine++
			}
		}
	}
	if mine >= mostSeats || o == nil && len(s.rooms.open) >= mostRooms || o != nil && o.seats[me] != nil && o.seats[me].name != u.Name {
		s.rooms.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if o == nil {
		o = &room{id: secret()[:12], title: title, first: at, base: at, seats: map[string]*seat{}, wrote: map[string]bool{}}
		if s.rooms.open == nil {
			s.rooms.open = map[string]*room{}
		}
		s.rooms.open[key] = o
	}
	if o.empty != nil {
		o.empty.Stop()
		o.empty = nil
	}
	if old := o.seats[me]; old != nil {
		close(old.out)
	}
	c := &seat{u.Name, make(chan []byte, 256)}
	o.seats[me] = c
	hello := map[string]any{"id": o.id, "place": o.base, "first": strconv.FormatInt(o.first.Base, 10), "v": 0, "steps": append([]json.RawMessage{}, o.steps...)}
	first := o.first
	o.tell(map[string]any{"who": o.who()})
	s.rooms.Unlock()
	defer func() {
		s.rooms.Lock()
		defer s.rooms.Unlock()
		if o.seats[me] == c {
			delete(o.seats, me)
			o.tell(map[string]any{"who": o.who(), "left": me})
		}
		if len(o.seats) == 0 && o.empty == nil {
			o.empty = time.AfterFunc(roomStays, func() {
				s.rooms.Lock()
				defer s.rooms.Unlock()
				if len(o.seats) == 0 && s.rooms.open[key] == o {
					delete(s.rooms.open, key)
				}
			})
		}
	}()
	if hello["text"], err = s.textAt(title, first); err != nil {
		return
	}
	b, _ := json.Marshal(hello)
	ctl := http.NewResponseController(w)
	ctl.SetReadDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	beat := time.NewTicker(25 * time.Second)
	defer beat.Stop()
	for {
		ctl.SetWriteDeadline(time.Now().Add(20 * time.Second))
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil || ctl.Flush() != nil {
			return
		}
		var ok bool
		select {
		case b, ok = <-c.out:
			if !ok {
				return
			}
		case <-beat.C:
			b = []byte("{}")
		case <-r.Context().Done():
			return
		}
	}
}

// typed takes changes made to version v of the room's text, if nobody was faster, or the place of a cursor.
func (s *Server) typed(w http.ResponseWriter, r *http.Request) {
	u, me := s.user(r), r.PostFormValue("me")
	s.rooms.Lock()
	defer s.rooms.Unlock()
	key, o := s.rooms.find(r.PostFormValue("id"))
	if u == nil || o == nil || o.seats[me] == nil || o.seats[me].name != u.Name {
		http.Error(w, "This room is closed.", http.StatusGone)
		return
	}
	v, _ := strconv.Atoi(r.PostFormValue("v"))
	if at, err := strconv.Atoi(r.PostFormValue("at")); err == nil {
		o.tell(map[string]any{"at": at, "me": me, "name": u.Name})
		return
	}
	if base, err := strconv.ParseInt(r.PostFormValue("base"), 10, 64); err == nil { // the room has taken in an edit from outside
		o.base.Base = base
		o.tell(map[string]any{"place": o.base})
		return
	}
	var steps []json.RawMessage
	if json.Unmarshal([]byte(r.PostFormValue("steps")), &steps) != nil || len(steps) == 0 {
		http.Error(w, "Not a change.", http.StatusBadRequest)
		return
	}
	if v != len(o.steps) {
		w.WriteHeader(http.StatusNoContent) // not taken: the changes that came first are on their way
		return
	}
	for i := range steps {
		steps[i], _ = json.Marshal([]any{me, steps[i]})
		o.size += len(steps[i])
	}
	all := 0
	for _, x := range s.rooms.open {
		all += x.size
	}
	if o.size > mostTyped || all > mostKept {
		s.rooms.shut(key)
		http.Error(w, "This room is full.", http.StatusGone)
		return
	}
	o.steps, o.wrote[u.Name] = append(o.steps, steps...), true
	o.tell(map[string]any{"v": v, "steps": steps})
}

// shut ends a room. Everyone keeps the text on their screen and saves it as if they had been alone.
func (h *rooms) shut(key string) {
	o := h.open[key]
	delete(h.open, key)
	o.tell(map[string]any{"shut": true})
	for id, c := range o.seats {
		close(c.out)
		delete(o.seats, id)
	}
}

func (h *rooms) shutAll() {
	h.Lock()
	defer h.Unlock()
	for key := range h.open {
		h.shut(key)
	}
}

func (h *rooms) find(id string) (string, *room) {
	for key, o := range h.open {
		if o.id == id {
			return key, o
		}
	}
	return "", nil
}

// writers names the others who typed in the room a text is saved from.
func (h *rooms) writers(id, me string) string {
	h.Lock()
	defer h.Unlock()
	if _, o := h.find(id); o != nil {
		names := slices.DeleteFunc(slices.Sorted(maps.Keys(o.wrote)), func(n string) bool { return n == me })
		if len(names) > 0 {
			return "with " + strings.Join(names, ", ")
		}
	}
	return ""
}

// saved tells a room that its text (part) is now in a version of the page, so that the next save starts from there.
// If somebody outside changed the page too, a room for a section looks for its text again, and in a room for the page
// the browser that saved brings the change in (merged in ed/live.js).
func (h *rooms) saved(id, name, part string, p *Page, merged bool) {
	h.Lock()
	defer h.Unlock()
	key, o := h.find(id)
	if o == nil {
		return
	}
	msg := map[string]any{"saved": name, "rev": p.Rev}
	if merged && o.base.At > 1 {
		if part = strings.TrimSpace(part); strings.Count(p.Text, part) != 1 {
			h.shut(key)
			return
		}
		from := strings.Index(p.Text, part)
		_, body := split(p.Text)
		before := len(p.Text) - len(body)
		rest := strings.TrimPrefix(strings.TrimPrefix(p.Text[from+len(part):], "\n"), "\n")
		o.base.At, o.base.Tail, merged = 1+strings.Count(p.Text[before:from], "\n"), len(rest), false
	}
	if !merged {
		o.base.Base = p.Rev
		msg["place"] = o.base
		if o.base.At < 2 {
			msg["head"], _ = split(p.Text)
		}
	}
	o.tell(msg)
}

// at tells who is writing in the rooms of a page, and which part has a room. The page itself comes first.
func (h *rooms) at(title string) (names []string, at int) {
	h.Lock()
	defer h.Unlock()
	for key, o := range h.open {
		if n := o.names(); o.title == title && len(n) > 0 && (names == nil || key == title) {
			names, at = n, o.base.At
		}
	}
	return
}

func (h *rooms) in(key string) []string {
	h.Lock()
	defer h.Unlock()
	if o := h.open[key]; o != nil {
		return o.names()
	}
	return nil
}
