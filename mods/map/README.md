# Map

The landing page of a subwiki, its charter, shows the whole subwiki as one picture below its first paragraph. It needs the module `subwikis`.

Every article is a run of cells as long as its text, read down narrow columns. Its first cell is dark. An article that fits into one cell has a shade between. Treatises are red: articles over 10,000 words, on one page or divided into several, which then stand together. Each starts in blue, and those over 50,000 words are a lighter red. The key below the picture counts both. The picture of what is new in each edition keeps the colors of the editions instead. Each cell leads to its article. A letter, subject or edition leads to a closer view.

**Pictures.** A work with several editions has one of all editions side by side, one that shows in color which edition has each article first, and one for each edition. An article opens with the text of the edition shown.

An overlay (`draws on:` in its charter, see the module subwikis) has a picture of all works it draws on, one of its own combined pages, and one for each edition that is old enough. They lead to the articles in their own subwikis.

**Order.** The edition, volume, page and treatise come from the source of a version and from the line below the title, such as `[[Agriculture]]. [[Work]], vol. 1, pp. [270](...)`. Texts of a published edition without such a line are left out. The letters are divided where most titles agree, because persons stand under another name in print. Where fewer than two thirds agree, and in works whose titles name a subject, as in `Garni (Méthodique, Commerce)`, articles are in the order of their titles. The first lines, which are the wiki's own, don't count for the length.

**Cost.** The pictures are made 15 seconds after the start, and then at most once an hour if the wiki has changed; readers get the old ones meanwhile. They are kept compressed in memory. `GET /subwikis/NAME/map?view=N` sends one: a line of JSON, which is enough to draw it, then a line for each title.
