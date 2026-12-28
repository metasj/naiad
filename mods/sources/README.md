# Where a text comes from

Needs `languages`, and with it `subwikis`. A text taken over from a book begins with its title, a note in italics and a line with the work, volume and page. A view shows them as one short line above the title:

    Britannica, 3rd Ed. (1797), vol. 17, p. 791. [source]

`[source]` leads to one page about the whole import: who edited the work, who transcribed it and when, whose page images they are, what was done and what is missing. The other subwikis and languages that have the subject stand on the same line. What only this article says about itself, such as its author, stands small below the text.

**Stored texts stay as they are.** Only the view changes, so the map, the search and an export are not touched.

**One page for each work switches this on.** Its title begins with `source:`, and its top looks like this:

    ---
    of: Encyclopædia Britannica, third edition
    in: Britannica
    short: 3rd Ed.
    says:
      - Transcribed by Jim Clifford
      - "Page images: National Library of Scotland"
    ---

- `of` is the page of the work that the articles link to, or the start of such titles: `Encyclopédie méthodique` covers `Encyclopédie méthodique, Agriculture`, whose line then says "Agriculture".
- `in` is the subwiki, and `short` the name of the work beside it.
- `says` lists the sentences of the articles that the page makes needless. All others are kept, below the text.

An article from a work without such a page looks as before. So does a list of subjects that share a name. Only admins can change these pages, because their top reaches thousands of articles.
