# Redirects in bulk

An authority file: a list of titles that lead to the title that has the article, for other spellings, plurals, synonyms, old names, and subjects treated in a section of a larger article. A line in the list takes far less room than a redirect page, so there can be many for each article.

**The list** is plain text, one redirect a line, with tabs between:

    Blue bell	Bluebell
    Tillage	Britannica/Agriculture	Of tillage
    Cask staves	Cask		broader

The third part is a heading of the target page. The fourth is the word `broader`, for a target that treats more than the title says; a line with a heading counts as broader too. Without them the two are names of one thing. Readers get to the target either way. The foot of the page lists names under "Also found under" and the broader kind under "Also covers", and other modules can tell them apart by the column `broader`. With the module `subwikis`, a target without the name of a subwiki is the topic: each reader gets the page of the subwiki they are in. A file ending in `.gz` works too.

    naiad redirects load plurals.tsv    # loading it again replaces what it brought
    naiad redirects drop plurals.tsv    # takes that out
    naiad redirects                     # counts by file
    naiad redirects export > all.tsv

The wiki can be read and edited during a load. Lines that can't be used go to `plurals.tsv.refused`, each with the reason: the title has a page, the target has none, the title is in a list already, and so on. Keep one file for each way of finding redirects, so that it can be checked or taken out by itself.

**No double redirects.** Links in a page go straight to the article, and so does the address of a redirect. The load follows a target that is itself in a list to its end. Where the target is a redirect page, for instance after a rename or a merge, the wiki looks through it each time. So an edit never changes a list: an article that someone turns into a redirect, and that is then restored, has all its names again.

**A page always wins** over a line with the same title. A single redirect made by an editor is still an ordinary page tagged `redirect`, with its history. To change a title of the list on the wiki, open it with `?edit` and save a page.

Titles that a list leads straight to a page are named at its foot and offered in the search box and after `[[`. Whether a wiki without this module opens the same file: yes, and the titles in the list are then missing pages.

"Linked from" names pages that link to the title itself, not those that link to a title in the list. The Markdown export holds pages only; `redirects export` writes the list.
