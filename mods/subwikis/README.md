# Subwikis

A subwiki is a group of pages under one name, with its own rules. `Britannica/Wheat` is the page Wheat of the subwiki Britannica. Everything is in ordinary pages, so a Naiad without this module still opens them all.

**Landing page.** The page `Britannica`, at `/w/Britannica`, makes the subwiki when its top has the line `kind:`. Its first paragraph is shown wherever the subwiki is listed, and its history dates the rules. Only admins change it. Its name has plain letters, digits, spaces and hyphens, because it stands in every address. At the top:

    ---
    kind: published
    title: Encyclopédie méthodique
    language: fr
    curators: ann, bob
    ---

- `kind: open` is for pages written here. `kind: published` is for texts published elsewhere: new pages come only from the commands `import-history` and `subwikis`, and keep the titles of their source. Every edit is a correction of the transcription: it keeps the date and source of the text, one second later than the version it corrects (see the module history).
- `title` is the full name, shown to readers. `language` is the default language of the pages; titles then need no folder such as `fr/`. A single page can name another one with its own `language:` line, so that it does not count as the same word; the lists by language do not read that line yet.
- `curators` lets only these editors and admins correct; without that line every editor can. Comments stay open.

**Views.** `kind: view` with `draws: Britannica, Encyclopedie` and `before: 1800` is a look at other subwikis: only texts from before that year. It has no pages of its own. `/w/Before_1800/Wheat` shows what they say about wheat, and the module map shows them all in one picture.

**Inside a subwiki** its pages go by their bare names, in titles, search, suggestions and lists. `[[Barley]]` means the page of the same subwiki. If it has none, the link leads to a page elsewhere, marked ↗. `[[Encyclopedie/Orge]]` always means that page.

**Topic overviews.** No page lives at an address without a subwiki. `/Wheat` gives an overview, made from the pages with that title and kept until one of them changes:

- no page: related titles and tags, a search box, and links to start an article
- one page: that page, below a line that says where it is from
- one page with four times the salience of the next: that page, and a line for each other one
- otherwise: a line for each, then their lead sections, closed (under 10 pages), or their first paragraphs (10 to 20); above 20 only the lines

Salience is log10(length in bytes) - 2, and at least 0: 1 for a text of 1,000 bytes and 2 for 10,000. The title, the settings and the line that says where a text comes from do not count.

"Same title elsewhere" at the top of a page switches on a line, on every page, that names the other subwikis with the same title.

**Moving a wiki.** Write the charters, then run `naiad subwikis FILE ...`. The files have the lines of `import-history` with one more field, `subwiki`. Versions that the wiki has are moved and keep their id. Others are added. The page itself, with its comments, goes to the first subwiki named for its title. Versions that no line names stay at the old title. Running it again changes nothing. An old address such as `/w/Wheat?rev=ID` still opens that version.

**Plain names.** `naiad rename-subwiki "Encyclopédie méthodique" Methodique fr` gives all pages of a subwiki a new first name and takes `fr/` out of their titles. Addresses and links with the old titles still work.

**Older wikis** had the landing page at `subwiki:Britannica`, with `kind: source`, `draws on:` and `definitions under: 200 words`. The program gives them the new names when it opens the file, and old addresses and links still work.
