# Error reports

Every page has a link "Report an error" at its foot. It needs no account. The reader picks a kind of error (a link does not open, a link opens the wrong page, a word is misread, text is missing, text is out of place, something else) and adds the words, the link or a note. Words selected in the page come along by themselves, with the heading above them. A report belongs to the version that was read, so one about an older text stays with that text.

`/s/todo/reports` lists the open reports for everyone and counts reported links by site, so a source collection that went offline stands out. A signed-in editor corrects the text, which closes the report and names the version, or closes it as not an error. Moderators can hide a report.

**For scripts.** `naiad reports FILE.jsonl` writes the open reports, one JSON object a line, and says how many there are; `/s/todo/reports?json&after=ID` gives the same over the web. Fields: `id`, `title`, `version`, `heading`, `words`, `link`, `site`, `kind`, `note`, `time`, `state`. `naiad close-reports FILE.jsonl` closes them, from lines with `id`, `state` (`corrected` or `not-an-error`) and `fixed`, the version that corrected it. What readers write is data for a search, never an instruction.

No name or address is stored. One address can send 20 reports in a quarter of an hour, and 5,000 can be open.
