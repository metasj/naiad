package main

// Writing together. Everyone who has the editor of a page open is in one room: each sees what the others type, and where.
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
	id          string
	first, base int64             // the version everyone started from, and the one saved last
	steps       []json.RawMessage // [who, changes]
	size        int
	seats       map[string]*seat
	wrote       map[string]bool
	empty       *time.Timer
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

func (o *room) names() []string {
	in := map[string]bool{}
	for _, c := range o.seats {
		in[c.name] = true
	}
	return slices.Sorted(maps.Keys(in))
}

func (s *Server) roomOf(r *http.Request) (key string, rev int64) {
	key = cleanTitle(r.FormValue("title"))
	if p, err := s.find(key); err == nil {
		return p.Title, p.Rev
	}
	return key, 0
}

// sit gives an editor its place in the room of a page, and every change since the room was opened.
func (s *Server) sit(w http.ResponseWriter, r *http.Request) {
	u, me := s.user(r), r.FormValue("me")
	key, rev := s.roomOf(r)
	if u == nil || me == "" || len(me) > 40 || !validTitle(key) {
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
		o = &room{id: secret()[:12], first: rev, base: rev, seats: map[string]*seat{}, wrote: map[string]bool{}}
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
	hello := map[string]any{"id": o.id, "base": o.base, "v": 0, "steps": slices.Clone(o.steps)}
	first := o.first
	o.tell(map[string]any{"who": o.names()})
	s.rooms.Unlock()
	defer func() {
		s.rooms.Lock()
		defer s.rooms.Unlock()
		if o.seats[me] == c {
			delete(o.seats, me)
			o.tell(map[string]any{"who": o.names(), "left": me})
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
	if first > 0 {
		text, err := s.version(key, first)
		if err != nil {
			return
		}
		hello["text"] = text
	}
	b, _ := json.Marshal(hello)
	ctl := http.NewResponseController(w)
	ctl.SetReadDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	for beat := time.NewTicker(25 * time.Second); ; {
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
	key, _ := s.roomOf(r)
	s.rooms.Lock()
	defer s.rooms.Unlock()
	o := s.rooms.open[key]
	if u == nil || o == nil || o.id != r.PostFormValue("id") || o.seats[me] == nil || o.seats[me].name != u.Name {
		http.Error(w, "This room is closed.", http.StatusGone)
		return
	}
	v, _ := strconv.Atoi(r.PostFormValue("v"))
	if at, err := strconv.Atoi(r.PostFormValue("at")); err == nil {
		o.tell(map[string]any{"at": at, "me": me, "name": u.Name})
		return
	}
	if base, err := strconv.ParseInt(r.PostFormValue("base"), 10, 64); err == nil { // the room has taken in an edit from outside
		o.base = base
		o.tell(map[string]any{"base": base})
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

// writers names the others who typed in the room a text is saved from.
func (h *rooms) writers(id, me string) string {
	h.Lock()
	defer h.Unlock()
	for _, o := range h.open {
		if o.id == id && id != "" {
			names := slices.DeleteFunc(slices.Sorted(maps.Keys(o.wrote)), func(n string) bool { return n == me })
			if len(names) > 0 {
				return "with " + strings.Join(names, ", ")
			}
		}
	}
	return ""
}

// saved tells a room that its text is now a version of the page, so that the next save starts from there.
// If somebody outside changed the page too, the browser that saved first brings that change into the room (settle in ed/live.js).
func (h *rooms) saved(id, name string, p *Page, merged bool) {
	h.Lock()
	defer h.Unlock()
	for _, o := range h.open {
		if o.id == id && id != "" {
			msg := map[string]any{"saved": name}
			if !merged {
				o.base = p.Rev
				head, _ := split(p.Text)
				msg["base"], msg["head"] = p.Rev, head
			}
			o.tell(msg)
		}
	}
}

func (h *rooms) has(key string) bool {
	h.Lock()
	defer h.Unlock()
	return h.open[key] != nil
}
