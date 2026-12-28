# Where a text comes from

Needs `languages`, and with it `subwikis`. A text taken over from a book begins with its title, a note in italics and a line with the work, volume and page. A view shows them as one short line above the title:

    Britannica, 3rd Ed. (1797), vol. 17, p. 791. [source]

`[source]` leads to the page of the work: who edited the work, who transcribed it and when, whose page images they are, what was done and what is missing. The other subwikis and languages that have the subject stand on the same line. What only this article says about itself, such as its author, stands small below the text.

**Stored texts stay as they are.** Only the view changes, so the map, the search and an export are not touched.

**The page of the work switches this on**, such as `Britannica/Encyclopædia Britannica, third edition`, with these lines at its top:

    ---
    label: 3rd Ed.
    hide:
      - Transcribed by Jim Clifford
      - "Page images: National Library of Scotland"
    ---

- `label` is the short name of the work beside its subwiki. Without it, the line gives the part of the work: the page `Encyclopédie méthodique` also covers `Encyclopédie méthodique, Agriculture`, whose line then says "Agriculture".
- `hide` lists the sentences of the articles that this page makes needless. It may be empty. All others are kept, below the text.

An article from a work without these lines looks as before. Only moderators can change such a page, because its top reaches thousands of articles.

Older wikis had this on pages of its own, such as `source:Britannica 3rd Ed`, with `of`, `in`, `short` and `says`. The program moves what they say to the pages of the works when it opens the file, and leaves a link at the old title.
