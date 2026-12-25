//go:build !no_refs

package main

import (
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
)

// References are Markdown footnotes, which the basic version already shows. This module adds the Cite
// button, the look of the list and a hint on each number, and makes bare web addresses into links.
func init() {
	register(Module{Name: "refs", Markdown: func(*Server, map[string]bool) []goldmark.Option {
		return []goldmark.Option{goldmark.WithExtensions(extension.NewLinkify(extension.WithLinkifyAllowedProtocols([]string{"http:", "https:"})))}
	}})
}
