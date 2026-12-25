# Subwikis

A subwiki is a group of pages under one name, with its own rules. `Britannica/Wheat` is the page Wheat of the subwiki Britannica. Everything is in ordinary pages, so a Naiad without this module still opens them all.

**Charter.** The page `subwiki:Britannica` makes the subwiki. Its first paragraph is shown wherever the subwiki is listed, and its history dates the rules. With `kind: source` at the top, the texts stay as they were loaded: only the commands `import-history` and `subwikis` add to them, while comments stay open. Only admins change a charter.

**Topics.** Pages with the same title in different subwikis are about one topic. `/w/Wheat` shows them side by side, or opens the page when there is only one. If the wiki has a page Wheat outside the subwikis, that page is shown and names the others.

**Links.** `[[Barley]]` leads to the page of the same subwiki, then to one outside the subwikis, then to the topic. `[[Britannica/Barley]]` always means that page.

**Moving a wiki.** Write the charters, then run `naiad subwikis FILE ...`. The files have the lines of `import-history` with one more field, `subwiki`. Versions that the wiki has are moved and keep their id. Others are added. The page itself, with its comments, goes to the first subwiki named for its title. Versions that no line names stay at the old title. Running it again changes nothing. An old address such as `/w/Wheat?rev=ID` still opens that version.
