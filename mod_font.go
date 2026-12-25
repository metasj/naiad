//go:build !no_font

package main

import "net/http"

// Titles and headings can be set in IM Fell English. It is each reader's choice, kept in a cookie.
func init() {
	register(Module{Name: "font", Data: func(_ *Server, r *http.Request, _ *User, _ string, d map[string]any) error {
		if c, err := r.Cookie("font"); err == nil && c.Value == "fell" {
			d["Class"] = c.Value
		}
		return nil
	}})
}
