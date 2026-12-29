//go:build !no_changes

package main

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"
)

func init() {
	register(Module{Name: "changes", Routes: func(s *Server, m *http.ServeMux) { m.HandleFunc("GET /s/recent/all", s.changes) }})
}

type LoggedEdit struct {
	ID      int64  `json:"id"`
	Title   string `json:"title"`
	Author  string `json:"author"`
	Comment string `json:"comment,omitempty"`
	Time    string `json:"time"`
	Size    int64  `json:"size"`
	Unix    int64  `json:"-"`
}

const editQuery = `select r.id, p.title, r.author, r.comment, r.time, r.size from revisions r join pages p on p.id=r.page where p.deleted=0 and r.hidden=0 and r.author<>'import' and `

func (s *Store) editLog(where string, at int64, limit int) ([]LoggedEdit, error) {
	rows, err := s.r.Query(editQuery+where+` limit ?`, at, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LoggedEdit{}
	for rows.Next() {
		var x LoggedEdit
		if err = rows.Scan(&x.ID, &x.Title, &x.Author, &x.Comment, &x.Unix, &x.Size); err != nil {
			return nil, err
		}
		x.Time = time.Unix(x.Unix, 0).UTC().Format(time.RFC3339)
		out = append(out, x)
	}
	return out, rows.Err()
}

// changes shows every edit, the newest first, a hundred at a time: /s/recent/all?before=ID.
// For programs, /s/recent/all?json&after=ID gives the edits after one, the oldest first.
func (s *Server) changes(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Has("json") {
		after, _ := strconv.ParseInt(q.Get("after"), 10, 64)
		l, err := s.editLog(`r.id>? order by r.id`, after, 1000)
		if err != nil {
			fail(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(l)
		return
	}
	before, err := strconv.ParseInt(q.Get("before"), 10, 64)
	if err != nil {
		before = 1<<63 - 1
	}
	const n = 100
	l, err := s.editLog(`r.id<? order by r.id desc`, before, n+1)
	if err != nil {
		fail(w, err)
		return
	}
	d := map[string]any{"First": q.Get("before") == ""}
	if len(l) > n {
		l = l[:n]
		d["Older"] = l[n-1].ID
	}
	d["Rows"] = l
	s.html(w, r, "changes", "All edits", d)
}
