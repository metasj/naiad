package main

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

// A link to a page that exists is never shown as missing, whatever stands around it.
func TestLinksKnownToExist(t *testing.T) {
	s, _ := setup(t)
	for _, n := range []string{"Horse", "Plough"} {
		if _, _, err := s.save(n, "x\n", "ann", "", 0); err != nil {
			t.Fatal(err)
		}
	}
	for name, text := range map[string]string{
		"escaped backticks":           "\\`[[Horse]]\\`\n",
		"a backtick in two items":     "- 5` tall\n- [[Horse]]\n- 6` tall\n",
		"a backtick in two cells":     "| a | b | c |\n| --- | --- | --- |\n| 5` | [[Horse]] | 6` |\n",
		"a backtick in two labels":    "[[Horse|5` horse]] and [[Plough|6` plough]]\n",
		"an open fence in a list":     "- item\n\n  ```\n  code\n\n[[Horse]] after\n",
		"brackets in the words shown": "[[Horse|the [old] horse]]\n",
		"brackets in a section":       "[[Horse#a[1]|x]]\n",
	} {
		h, err := s.layOut(text)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(h), `href="/w/Horse`) || strings.Contains(string(h), `class="new"`) {
			t.Errorf("%s: %s", name, h)
		}
	}
}

// Picture pages name their work and plate in the properties, and those pages list them.
func TestLinksInProperties(t *testing.T) {
	got := strings.Join(linksOf("---\ntags: file\nwork: \"[[Encyclopædia]]\"\ndepicts:\n- \"[[Air-pump]]\"\n---\nA pump, see [[Air|the [thin] air]].\n"), ",")
	if got != "encyclopædia,air-pump,air" {
		t.Error(got)
	}
}

func TestTableInList(t *testing.T) {
	s, _ := setup(t)
	s.save("Horse", "x\n", "ann", "", 0)
	h, _ := s.layOut("- item\n\n    | a | b |\n    | --- | --- |\n    | [[Horse|Steed]] | x |\n")
	if !strings.Contains(string(h), `<td><a href="/w/Horse">Steed</a></td>`) {
		t.Error(h)
	}
}

func TestTagsWithComment(t *testing.T) {
	if got := strings.Join(tagsOf("---\ntags: [farm, tools] # keep\n---\nx\n"), ","); got != "farm,tools" {
		t.Error(got)
	}
}

// Forty people change different paragraphs of one page at once: nobody is told of a conflict.
func TestManySavesAtOnce(t *testing.T) {
	const n = 40
	for range 3 {
		s, _ := setup(t)
		var l []string
		for i := range n {
			l = append(l, fmt.Sprintf("line %d", i))
		}
		p, _, err := s.save("Hot", strings.Join(l, "\n\n")+"\n", "ann", "", 0)
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for i := range n {
			wg.Go(func() {
				m := append([]string{}, l...)
				m[i] = "CHANGED " + m[i]
				if _, _, err := s.save("Hot", strings.Join(m, "\n\n")+"\n", "ann", "", p.Rev); err != nil {
					t.Error(i, err)
				}
			})
		}
		wg.Wait()
		if q, _ := s.load("Hot"); strings.Count(q.Text, "CHANGED") != n {
			t.Error(strings.Count(q.Text, "CHANGED"), "of", n, "changes kept")
		}
	}
}
