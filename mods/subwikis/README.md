# Subwikis

A subwiki is a group of pages under one name, with its own rules. `Britannica/Wheat` is the page Wheat of the subwiki Britannica. Everything is in ordinary pages, so a Naiad without this module still opens them all.

**Charter.** The page `subwiki:Britannica` makes the subwiki. Its first paragraph is shown wherever the subwiki is listed, and its history dates the rules. With `kind: source` at the top, its pages hold texts published elsewhere. New pages come only from the commands `import-history` and `subwikis`, and keep the titles of their source. Every edit is a correction of the transcription: it keeps the date and source of the text, one second later than the version it corrects (see the module history). `curators: ann, bob` lets only these editors and admins correct; without that line every editor can. Comments stay open. Only admins change a charter.

**Overlays.** A charter with `draws on: Britannica, Encyclopédie` names the subwikis that this one puts together, and `before: 1800` takes only their texts from before that year. No text is copied. The module map shows them all in one picture, with links to the articles where they are.

**Topics.** Pages with the same title in different subwikis are about one topic. `/w/Wheat` shows them side by side, or opens the page when there is only one. If the wiki has a page Wheat outside the subwikis, that page is shown and names the others.

**Links.** `[[Barley]]` leads to the page of the same subwiki, then to one outside the subwikis, then to the topic. `[[Britannica/Barley]]` always means that page.

**Moving a wiki.** Write the charters, then run `naiad subwikis FILE ...`. The files have the lines of `import-history` with one more field, `subwiki`. Versions that the wiki has are moved and keep their id. Others are added. The page itself, with its comments, goes to the first subwiki named for its title. Versions that no line names stay at the old title. Running it again changes nothing. An old address such as `/w/Wheat?rev=ID` still opens that version.
