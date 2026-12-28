# Map

The block `[!map]` shows all pages under a page as one picture. It needs the module `subwikis`. On a published work and on a view it is the standard block, below the first paragraph. Written in the text, it stands where you put it:

    > [!map]
    > of: Britannica
    > edition: third
    > follow: Anatomy; Scotland

`of` names the page, `edition` the picture to begin with, and `follow` is explained below. Without them, it is about the page it stands on. "Make the map again" does that at once.

Every article is a run of cells, read down narrow columns, in a color for its length:

| Length | Cells, looking closer | Color |
|---|---|---|
| Definition, under 200 words | one | medium gray |
| Short article, under 1,000 words | one | a deeper gray |
| Article, 1,000 to 250,000 words and more | as long as its text, at least two | from the gray of short articles, which fades out up to 16,000 words, through beige to light umber (100,000) and burnt umber (250,000) |

The color follows the logarithm of the length, so each tenfold step moves it by the same amount. Looking closer, the first cell of an article is a little brighter. A cell is about 1,500 words, and the texts run on from cell to cell: a cell belongs to the article of 1,000 words or more that is running where the cell begins, or else to the first article that begins in it. Its color is for the mean length of all articles that have text in it (the mean of the logarithms, so that many definitions weigh more than the end of one long article). The label under the pointer says how many more are there. Looking closer, each article has cells of its own. A cell is as large as the page has room for, and the picture grows taller where the cells would get too small. The words of a definition are counted as in the module `short`; the other lengths are measured in bytes, six to a word.

A treatise is an article of any length with parts that are pages of their own. They stand together in the color of the whole length. It starts in blue, and its name is blue in the label under the pointer. Pointing at one of its parts highlights that part, and the whole treatise in half the blue. The key below the picture counts treatises and definitions. Each cell leads to its article. A letter, subject or edition leads to a closer view.

**Pictures.** A work with several editions has one of all editions side by side, and one for each edition. An article opens with the text of the edition shown.

A view (`kind: view`, see the module subwikis) has a picture of all works it draws on, and one for each edition that is old enough. They lead to the articles where they are.

**Following a subject.** A line at the top of the page about the work, or in its map block, names articles that readers can follow from edition to edition:

    follow: Anatomy; America + United States; Scotland

Each name, up to 12, is a button above the picture. It shows the article and its parts in orange in every edition, fades the rest, and says how many words each edition has. `+` puts several titles under one button. Names that no edition has are left out. `sh follow.sh Britannica "Anatomy; Scotland"` in this folder writes the line on a server, and an empty list takes it out.

**Order.** The edition, volume, page and treatise come from the source of a version and from the line below the title, such as `[[Agriculture]]. [[Work]], vol. 1, pp. [270](...)`. Texts of a published edition without such a line are left out. The letters are divided where most titles agree, because persons stand under another name in print. Where fewer than two thirds agree, and in works whose titles name a subject, as in `Garni (Méthodique, Commerce)`, articles are in the order of their titles. The first lines, which are the wiki's own, don't count for the length.

**Cost.** The pictures are made 15 seconds after the start, and then at most once an hour if the wiki has changed; readers get the old ones meanwhile. They are kept compressed in memory. `GET /subwikis/NAME/map?view=N` sends one: a line of JSON, which is enough to draw it, then a line for each title.
