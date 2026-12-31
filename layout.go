package main

import "strings"

const (
	mostText  = 2 << 20 // bytes in a text that someone saves; the longest real one, Scotland, has 1.3 MB
	mostLinks = 20000   // different links in it; the longest index has 4,500
	mostTags  = 500
	mostBody  = 8 << 20 // bytes in a request

	mostMerged = 10000 // lines in a text that is merged with another edit

	mostWork   = 8000 * 8000 // the squares of the marks in each paragraph; the most in 164,000 real pages is 32,000
	mostCells  = 75000       // lower than in Light, as is mostOutput: everyone can sign in here, and all versions share 300 MB
	mostLines  = 50000       // the most in those pages is 3,300
	mostOutput = 2 << 20
)

// Refused is an error that tells an editor why they may not do something.
type Refused string

func (e Refused) Error() string { return string(e) }

// tooLarge says why a text can't be saved.
func tooLarge(text string) error {
	switch {
	case len(text) > mostText:
		return Refused("Not saved: a page can hold 2 MB of text. Your text is still here: please divide it over more pages.")
	case strings.Count(text, "[[") > mostLinks && len(linksOf(text)) > mostLinks:
		return Refused("Not saved: a page can link to 20,000 others. Your text is still here: please divide it over more pages.")
	case len(tagsOf(text)) > mostTags:
		return Refused("Not saved: a page can have 500 tags.")
	}
	return nil
}

// heavy says whether laying out a text would take long or much memory. Markdown can be written so that a short text
// costs minutes: a table with a thousand columns and rows, or a hundred thousand open brackets in one paragraph.
// The work grows with the square of the marks in a paragraph, of the footnotes, and of how deep lists are nested.
func heavy(text string) bool {
	if strings.Count(text, "\n") > mostLines {
		return true
	}
	notes := strings.Count(text, "[^")
	all, marks, work, nest, cells, width, target := 0, 0, notes*notes/4, 0, 0, 0, 0
	for line := range strings.Lines(text) {
		for i := 0; i < len(line); i++ {
			switch line[i] {
			case '[', ']', '*', '_', '~', '`', '<', '>', '\\', '&':
				marks++
				all++
			}
		}
		if strings.Contains(line, "]:") { // each use of a reference repeats its address
			target = max(target, len(line))
		}
		in := strings.TrimLeft(line, " \t>*+-0123456789.)")
		switch {
		case strings.TrimSpace(line) == "":
			work += nest * 8 // the lists around it stay open
			work += marks * marks
			width, marks = 0, 0
		case strings.ContainsRune(line, '-') && strings.Trim(in, "|-: \t\r\n") == "":
			width = max(width, strings.Count(line, "|")+1)
		}
		if strings.TrimSpace(in) != "" {
			nest = len(line) - len(in)
			work += nest * nest
		}
		cells += width
	}
	return work+marks*marks > mostWork || cells > mostCells || target*all/2 > mostOutput
}
