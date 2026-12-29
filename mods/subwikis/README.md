# Pages under pages

Any page can have others under it. `Britannica/Wheat` is a page under `Britannica`, and the article Britannica is where they start. Nobody has to set this up: write the article, then a page under it. A page under a page can have others too. Everything is in ordinary pages, so a Naiad without this module still opens them all. The code and the commands call a first-level page with others under it a subwiki.

**Inside**, pages go by their bare names, in titles, search, suggestions and lists. In `Britannica/Agriculture/Ploughing`, the link `[[Drill]]` means the page under Agriculture, else the one under Britannica, else one elsewhere, marked ↗. `[[Encyclopedie/Orge]]` always means that page.

**Contents.** `X/Contents` lists the pages under X, and `Contents` those of the whole wiki. They are pages like others: write them, and their history is kept. The list itself is a block in the text, made anew each time:

    > [!contents]
    > of: Britannica
    > show: 60

- `of` is the page whose pages it lists. Without it, that is the page the block stands on, or X on `X/Contents`.
- `show` is how many titles, 300 without it, and 0 for only the number and the letters. `from: m` begins there. `columns: 3` sets the columns.
- `[!map]`, of the module `map`, draws them.

**Standard layout.** A page with others under it that has none of these blocks shows the standard one below its text, and `X/Contents` has the standard text until someone writes it. The standard texts are pages too: `d:template/Contents`, `d:template/Overview`, `d:template/Overview (published)` and `d:template/Overview (view)`. A change there shows on every page that uses them. Signed-in editors find the links at the foot of the page.

**Lines at the top** of the article hold for all pages under it. Everyone can write the article, but only moderators change these lines once it is a published work or a view, or make it one:

    ---
    kind: published
    title: Encyclopédie méthodique
    language: fr
    curators: ann, bob
    ---

- `kind: published` is for texts published elsewhere: new pages come only from the commands `import-history` and `subwikis`, and keep the titles of their source. Every edit is a correction of the transcription: it keeps the date and source of the text, one second later than the version it corrects (see the module history).
- `title` is the full name, shown to readers, for a page with a shorter name. `language` is the default language of the pages; titles then need no folder such as `fr/`. A single page can name another one with its own `language:` line, so that it does not count as the same word; the lists by language do not read that line yet.
- `curators` lets only these editors and the moderators correct; without that line every editor can. Comments stay open.

A page named with a single letter can have others under it too, but editors see a warning: `T/Grain` is easy to confuse with the tag at `/t/grain`, and a longer name is clearer.

**Views.** `kind: view` with `draws: Britannica, Encyclopedie` and `before: 1800` is a look at other works: only texts from before that year. It has no pages of its own. `/w/Before_1800/Wheat` shows what they say about wheat, and the module map shows them all in one picture.

**Topic overviews.** No page lives at an address without `/w/`. `/Wheat` gives an overview, made from the pages with that title and kept until one of them changes:

- no page: related titles and tags, a search box, and links to start an article
- one page: that page, below a line that says where it is from
- one page with four times the salience of the next: that page, and a line for each other one
- otherwise: a line for each, then their lead sections, closed (under 10 pages), or their first paragraphs (10 to 20); above 20 only the lines

Salience is log10(length in bytes) - 2, and at least 0: 1 for a text of 1,000 bytes and 2 for 10,000. The title, the settings and the line that says where a text comes from do not count.

"Same title elsewhere" at the top of a page switches on a line, on every page, that names the other works with the same title.

**Moving a wiki.** Write the articles about the works, then run `naiad subwikis FILE ...`. The files have the lines of `import-history` with one more field, `subwiki`. Versions that the wiki has are moved and keep their id. Others are added. The page itself, with its comments, goes to the first work named for its title. Versions that no line names stay at the old title. Running it again changes nothing. An old address such as `/w/Wheat?rev=ID` still opens that version.

**Plain names.** `naiad rename-subwiki "Encyclopédie méthodique" Methodique fr` gives all pages under a page a new first name and takes `fr/` out of their titles. What repeats the name goes too: `Mort (Méthodique, Physique)` is `Methodique/Mort (Physique)`. Addresses and links with the old titles still work.

**Older wikis** had this page at `subwiki:Britannica`, with `kind: source`, `draws on:` and `definitions under: 200 words`. The program gives them the new names when it opens the file, and old addresses and links still work.
