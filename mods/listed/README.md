# Listed contents

Many works already stand in another archive, article by article. Then a wiki needs only their contents, and links to the texts there. A title takes about 180 bytes, not a page. Needs the modules `subwikis` and `cites`.

A title is in one of four states:

1. **Listed.** It is in `X/Contents`, in links, in the search box and in the overview of its topic, with a dotted line below it.
2. **Opened.** `X/Barley` says where the text is, with volume and page, and links to it. Nothing is stored.
3. **Taken up.** Somebody wants to comment on the text or to clean it up, and presses "Bring the text here". The wiki fetches that one text. Its first version is the text as the archive has it, so the history shows every later change. The page keeps the link.
4. **Annotated.** The source says `copy: no`, because its texts can't be hosted here. The page then holds only what editors write about the text, with comments as on every page, and says at its top where the text is.

**The source** is described on its page `d/source/eb11`, as the module `cites` has it. These lines at its top say where the texts are, and only moderators can change them:

    ---
    work: "X"
    label: 11th Ed.
    article: https://en.wikisource.org/wiki/1911_Encyclopædia_Britannica/{}
    search: https://en.wikisource.org/w/index.php?search=intitle:{}+prefix:1911+Encyclopædia+Britannica/
    text: https://en.wikisource.org/w/api.php?action=parse&prop=text&format=json&formatversion=2&redirects=1&page=1911_Encyclopædia_Britannica/{}
    copy: no
    ---

- `work` names the page X that has the list, and `label` is how the line above its articles calls the work (module `sources`).
- `article` is the address for readers, with `{}` for the end that differs.
- `search` finds a text whose address isn't known. Such lines of the list have `?` and the words to look for instead of an address. The page then offers the search, and editors copy the text by hand.
- `text` is where a program gets the text: plain text, Markdown, a web page, or JSON with one of them in a field `text`, `extract` or `content`. A web page becomes Markdown: headings, lists, tables, emphasis and notes stay, links and pictures go. Without this line, editors copy the text by hand.
- `copy: no` goes in only where it holds.

**The list** is a file with one title in a line: the title, the place in the source (`3:405`), and the end of the address if it isn't the title, with tabs between. Write the page X first.

    naiad listed load X eb11 contents.tsv
    naiad listed drop X
    naiad listed

Loading a new list replaces the old one. Pages stay. A page always wins over its line in the list.

The wiki fetches only from the address on the source's page, over https, never inside its own network, at most two texts at once and 2 MB each, and only when a signed-in editor asks.
