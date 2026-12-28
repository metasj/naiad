# Map

The landing page of a subwiki, its charter, shows the whole subwiki as one picture below its first paragraph. It needs the module `subwikis`.

Every article is a run of cells, read down narrow columns, in a color for its length:

| Length | Cells | Color |
|---|---|---|
| Definition, under 200 words | one | light gray |
| Short article, under 1,000 words | one | gray |
| Article | as long as its text, at least two | beige |
| Treatise, over 10,000 words | as long as its text | orange |
| Long treatise, over 50,000 words | as long as its text | brick red |

The words of a definition are counted as in the module `short`; the other lengths are measured in bytes, six to a word. A cell is about 2,000 words. It is as large as the page has room for, and the picture grows taller where the cells would get too small. The first cell of an article is brighter. A treatise may stand on one page or be divided into several, which then stand together; each treatise starts in blue, and its name is blue in the label under the pointer. The key below the picture counts definitions and treatises. The picture of what is new in each edition keeps the colors of the editions instead. Each cell leads to its article. A letter, subject or edition leads to a closer view.

**Pictures.** A work with several editions has one of all editions side by side, one that shows in color which edition has each article first, and one for each edition. An article opens with the text of the edition shown.

An overlay (`draws on:` in its charter, see the module subwikis) has a picture of all works it draws on, one of its own combined pages, and one for each edition that is old enough. They lead to the articles in their own subwikis.

**Order.** The edition, volume, page and treatise come from the source of a version and from the line below the title, such as `[[Agriculture]]. [[Work]], vol. 1, pp. [270](...)`. Texts of a published edition without such a line are left out. The letters are divided where most titles agree, because persons stand under another name in print. Where fewer than two thirds agree, and in works whose titles name a subject, as in `Garni (Méthodique, Commerce)`, articles are in the order of their titles. The first lines, which are the wiki's own, don't count for the length.

**Cost.** The pictures are made 15 seconds after the start, and then at most once an hour if the wiki has changed; readers get the old ones meanwhile. They are kept compressed in memory. `GET /subwikis/NAME/map?view=N` sends one: a line of JSON, which is enough to draw it, then a line for each title.
