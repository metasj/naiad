//go:build !no_images

package main

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

// ---- Source texts
//
// A file can also be a text as a source gives it, such as the transcription of a volume. It is kept as it
// came, at /f/NAME.txt, and shown as plain text only. Its page says where it is from.

var textRe = regexp.MustCompile(`(?i)\.txt$`)

var errText = errors.New("A .txt file has to be plain text in UTF-8.")

func isText(b []byte) bool { return len(b) > 0 && utf8.Valid(b) && !bytes.ContainsRune(b, 0) }

// textPage is what the page of a source text begins with.
func textPage(title string, b []byte, fields string) string {
	words := len(bytes.Fields(b))
	return "---\ntype: file\nfile: \"" + strings.ReplaceAll(title, `"`, "'") + "\"\ntags: [source text]\n---\n\n# " + title +
		"\n\n[Read the file](/f/" + inPath(title) + ")\n\n" + fields + fmt.Sprintf("- **Size:** %s words, %s\n", number(words), bytesOf(len(b)))
}

func (s *Server) textFile(w http.ResponseWriter, r *http.Request, name string) {
	if s.files == "" || strings.ContainsAny(name, `/\`) || strings.HasPrefix(name, ".") {
		http.NotFound(w, r)
		return
	}
	cache := "max-age=86400"
	if p, err := s.find(name); err == nil && p.Deleted {
		if u := s.user(r); u == nil || !u.Moderator {
			http.NotFound(w, r)
			return
		}
		cache = "no-store"
	}
	for _, n := range []string{name, cleanTitle(name)} {
		f, err := os.Open(filepath.Join(s.files, n))
		if err != nil {
			continue
		}
		defer f.Close()
		i, err := f.Stat()
		if err != nil || !i.Mode().IsRegular() {
			break
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", cache)
		http.ServeContent(w, r, "", i.ModTime(), f)
		return
	}
	http.NotFound(w, r)
}

// filesPage is /f/: where to find files, and a form to add one.
func (s *Server) filesPage(w http.ResponseWriter, r *http.Request) {
	s.html(w, r, "files", "Files", map[string]any{"Can": s.files != "" && s.user(r) != nil, "Tags": hasModule("tags")})
}
