# What every Naiad keeps to

Naiad Light is the smallest program for a Naiad wiki. Fuller ones add tags as categories, infoboxes, drafts, comments, rich media, spreadsheets and more. These rules let any of them open what another wrote. Any module that introduces a new first part of an address, embed option or block kind enters it here first.

Four marks say how far a rule is: **in use**, which holds for Light and Spring since 0.1; **next**, which is agreed and built on the branch `all`, but in neither of them yet; **planned**, which nobody has built; and **proposed**, a rule that may still change, even where a module follows it already. Where only some versions do something with a rule, the others show the text and keep it.

**What 0.1 promises.** Light and the fuller versions with the same number open the same wiki file, folder of files and addresses, in any order. A page written in one can be read and edited in the other, and nothing in it is lost. An address that works in 0.1 goes on working. `shared_test.go` and the small wiki in `testdata/` check this for every version.

**Pages** are Markdown. Lines between `---` at the top hold tags and other details. Links are `[[Page|words]]`, references `[^name]`, and embeds `![[target|...]]` (or `![words](name.jpg)` for plain Markdown images) with an italic caption on the line below.

**Embeds and options.** In an embed `![[target|...]]`, everything after `|` is an option, separated by `|`:

- Positional options come first (**in use**): width in pixels (`440`) and placement (`left` or `right`), as in `![[name.jpg|440|right]]`.
- Named options follow as `key=value`, in any order (`turn`, `flip` and `crop` **in use** in Spring, `page` **planned**):
  - `turn=90` (`90`, `180`, `270` clockwise) and `flip=h` (`h` or `v`) — after applying EXIF orientation, apply `turn=` first, then `flip=`.
  - `crop=x,y,w,h` — changes what is shown: integer pixels on the oriented, turned, and flipped image (top-left origin), as in `![[plough.jpg|440|right|crop=120,80,900,600]]`.
  - `page=N` — 1-based page number for multi-page documents, as in `![[book.pdf|400|page=12]]`.
- Any editor that changes one option (such as width or placement) keeps all other options untouched.

**A page inside another** (**proposed**). `![[Title]]`, alone on its line, shows the current text of that page there, under a heading that leads to it. Its links mean what they mean on the page itself. A page shown this way shows no further pages, only links to them. A program that can't do this shows a link.

**Fragments for time and regions** (`#t=` **in use** in Spring, `#xywh=` **planned**). Links, embeds and annotations point at a moment in audio or video or a region of an image using W3C Media Fragments:

- `#t=95` or `#t=95,120` — seconds (start, or start and end), as in `[[talk.webm#t=95|at 1:35]]` or `![[talk.webm#t=95|440]]`.
- `#xywh=pixel:x,y,w,h` (or `#xywh=percent:x,y,w,h`) — points at a place on an image without cropping what is displayed (`crop=` changes what is shown; `#xywh=` points at a region), using the same oriented pixel coordinates.

**Addresses.** One letter says what kind of thing an address leads to. A title has no prefix and begins with its subject.

- `/w/Title` (**in use**) — a page, in a link `[[Title]]`.
- `/t/NAME` (**in use**) — a tag, shared by the whole wiki. In a link `[[t:NAME]]`. Light and Spring show the page about it, and list its pages at `/s/list/tag/NAME`. With the module `tags` (**next**) the page also shows its parent tags and its pages, and `/t/` lists the tags.
- `/d/COLLECTION/ITEM` (**in use**) — an item of a collection, such as `/d/wikidata/Q42`; in a link `[[d:wikidata/Q42]]`. A single table is `/d/prices` (**in use**).
- `/f/NAME` — a file as it was uploaded: a picture (**in use**) or a source text, `.txt` in UTF-8 (**in use** in Spring). The page `NAME` describes it.
- `/r/` — reserved for discussion forums.
- `/s/NAME` (**in use**) — special pages, such as `/s/recent`, and everything else a program answers itself. Keep these few. From Spring on, `/s/` lists the ones for people.
- `/v/KEY` (**in use**) — one version of a page, whatever the page is called now.
- `/Title` (**next**) — not a page, but an overview of that title wherever it stands.

In a link, `t:` and `d:` mean a tag and an item. The letter is a small one, with a colon. Every other link is a page: `[[t/grain]]` is the page at `/w/t/grain`. A page named with a single letter is best not used as the `X` of pages under pages, described below: nothing prevents it, but a longer name is clearer.

Image files (`*.jpg`, `*.png`, `*.gif`, `*.webp`) and tags can't be renamed (**in use**), nor can `.txt` files and pages that have others under them (**next**).

**Pages under pages** (**next**). Any page can have pages under it, `X/Title`, and the article X is where they start. The lines `kind: published` or `kind: view` at its top hold for all of them, and `language: fr` gives their language, which is not part of a title. Inside, pages call each other by their bare names: `[[Title]]` means the page beside it. `X/Contents` lists them, and is a page like others.

No other word before a colon has a meaning. The captions of a film are the page `talk.webm.fr.vtt` beside it (**in use** in Spring).

**Frontmatter.** Common keys are `tags`, `source`, `license`, `author` (**in use**), `kind`, `title`, `language`, `label`, `hide` (**next**), and `qid`, `derived_from` (**planned**).

**Boxes** are written like Obsidian's callouts (**next**):

```
> [!infobox] Barley
> Family: Grasses
> Used for: bread, beer
```

- `> [!navbox] Title` is a box of related links, and `> [!gallery]` is **planned**.
- `> [!contents]` and `> [!map]` are made from the pages under a page. A program that can't make them shows a link to `X/Contents`, or the quotation.
- The older form, from `:::infobox` to `:::`, is no longer read.
- Leave Obsidian's own kinds, such as `note`, `tip` and `quote`, their meaning, and don't use `div`, `include`, `code` or `video`.

**Tables** (**in use**; formulas, joined cells and described tables work in Spring, and may still change in detail). Don't build on `sheet:` or `:::table`.

A short table stands in the text of a page:

```
| Year | Price | Quarters | Cost | Share |
| --- | --: | --: | --: | --: |
| 1790 | 54 | 10 | `=Price*Quarters` | `=ROUND(Cost/SUM(all(Cost))*100, 1)` |
| 1791 | 48 | 12 | `=Price*Quarters` | `=ROUND(Cost/SUM(all(Cost))*100, 1)` |
| --- | --- | --- | --- | --- |
| Total | | `=SUM(Quarters)` | `=SUM(Cost)` | `=SUM(Share)` |
```

- A formula cell is a code span that begins with `=`, such as `` `=Price*Quarters` ``, so `*`, `_`, `<`, `>` and `[...](...)` stay intact in plain Markdown readers and literal `=` cells need no escaping. A page keeps the formula, never the result.
- Formulas name columns, not cells such as `B2`; a name with spaces stands in brackets, `` `=[Unit price]*Quarters` ``. In a data row, a bare column name is always the value in that row; `all(Cost)` is every data row of `Cost`, `above(Cost)` is the data rows above since the last subtotal, and `prev(Price)` is the previous data row (or `prev(Price, k)`).
- A second divider row `| --- | ... |` starts a summary footer (`<tfoot>`), excluded from sorting and from `all(...)`. Inside a footer, bare column names in aggregates shorthand to `all(...)`, so `` `=SUM(Cost)` `` adds every data row.
- A cell `^` is joined to the one above it, and `<` to the one on its left (escape with `\^` or `\<`). Joined cells are for display: they disable sorting, evaluate as empty in formulas, and invalid non-rectangular joins stay literal.

A table with described columns is a page of its own, such as `/d/prices` (linked as `d:prices`), with the rows below as a Markdown table:

```
---
columns:
  Year: year
  Price: number, shillings
  Quarters: number
  Cost: = Price * Quarters
  Market: page
totals:
  Quarters: = SUM(Quarters)
  Cost: = SUM(Cost)
---
```

- The types are `text`, `number`, `year`, `date`, `page` (the title of a page) and `item` (a Q-id, an item of `d:wikidata`). A unit can follow after a comma; cells store plain numbers (commas allowed) and the unit is shown from the column description. A column that isn't described is `text`.
- Columns appear in the order of `columns:`, followed by any extra columns in the table. A column described by a formula is calculated for every data row and doesn't appear in the stored rows. Optional `totals:` builds a summary footer that recomputes over filtered views.
- `![[d:prices]]` shows the table on another page. Options show a part of it: `![[d:prices|columns=Year, Price, Cost|where=Year > 1790|sort=-Price|rows=10]]`; `-` sorts downwards, and `where=` uses the same column-named formula expressions.
- A `/d/` page may declare `kind:` (such as `kind: sheet` for a future freeform A1 grid) so renderers and security checks can inspect what a `/d/` page or `/f/` file holds before choosing how to handle it. Still open: how short tables, Q-ids, details at the top of pages and long files of data fit together. `columns:` is meant to serve them all.

**Templates** (**proposed**). A template is a page that says how one kind of box looks. Don't build on `:::template`. The box `> [!crop] Wheat` is shown as the page `d:template/crop` says:

```
> [!infobox] {title}
> Family: {Family}
> Sown: {Sown}
```

- `{Family}` stands for the value on the line `Family:` of the box, and `{title}` for its title. A line whose value is missing is left out.
- There are no conditions or loops, and no templates inside values. What needs a program is a module, such as `> [!contents]`.
- Without its template a box shows its lines as they are.
- `![[d:template/Name]]` shows a text without blanks on many pages. A text to start a new page from is copied once, and later changes to it don't touch that page.

**Notes and sources.** `[^name]` is a Markdown footnote (**in use**). `[@eb3, 4:308]` (**next**) cites a source that is described once, on the page `d:source/eb3`, and adds only the volume and page; `;` stands between sources and `,` between places. It is the notation of Pandoc. As the first line of an article it says where the article comes from. The top of a source's page can name the page about the work, `work: "Britannica/Encyclopædia Britannica, third edition"`, and a table there says where the page images are. A program that doesn't know citations shows them as they are written.

**Texts in other archives** (**next**). The top of a source's page can say where its articles are, with `{}` for the end of the address: `article:` for readers, `text:` for programs, and `search:` for articles whose address isn't known. `copy: no` says that the texts can't be hosted here, so that pages hold only notes on them.

**Annotations** (**in use** in `notes` for prose; media fragments **planned**). Highlights and discussion threads interchange in the W3C Web Annotation JSON-LD format:

- Text anchors export `TextQuoteSelector` (`exact`, `prefix`, `suffix`) and `TextPositionSelector` (`start`, `end`) counted in **Unicode code points (letters, not UTF-8 bytes) of the shown text** (modules may store Markdown byte offsets internally).
- Image regions and video moments export `FragmentSelector` using `#xywh=` or `#t=`.
- Comments use motivation `commenting`, replies use `replying` targeting the parent annotation ID, and suggested edits use motivation `editing`.
- Words of our own begin with `naiad:`, short for `https://github.com/metasj/naiad/blob/main/FORMAT.md#`: `naiad:state` (`open`, or how the thread was closed), `naiad:status` (`ok`, `edited` or `removed`: what later edits did to the quoted text), `naiad:wasRev` (the last version that still had it) and `naiad:edits` (the exact changes a suggestion makes, as old and new words).

**Leave alone what you don't know.** A program shows unknown syntax as readable text: a `> [!kind]` block as a quotation or as its lines, an unknown embed `![[target|...]]` as a link named after its target (not its options), and unknown options after an image's width not at all. A save changes only what the editor changed, leaving unknown frontmatter keys, blocks and options intact. Two things are always tidied: line ends become `\n`, and a page ends with one.

**Files.** The folder of files holds a picture under its name, `plough.jpg`, or under the SHA-256 hash of its content, `blobs/ab/cd/abcd…`. In the second case the table `blob_files` in the wiki file gives the name (`file`, and `fold` in small letters), the hash and the kind (`mime`). Every version finds both. The file of a deleted page is hidden with the page. Names that begin with a dot, and the folder `crop`, hold what a program can make again.

**Exported folders.** The page `Farm/Barley` is the file `Farm/Barley.md`, the tag `t:grain` is `t/grain.md`, and the item `d:wikidata/Q42` is `d/wikidata/Q42.md`. A page whose own title begins with `t/`, `d/` or `w/` goes into the folder `w`.

**The wiki file** is SQLite. A program adds its own tables or columns, never changes the meaning of the ones in `store.go`, and ignores the rest. Data it derives from the text (links, tags, who wrote what) it can work out again, because another program may have saved in between. Two programs of different flavors must not have the file open at the same time.

**For tools**, the address of a page with `?raw` gives the text, and its version in `ETag`. `PUT` with `If-Match` saves it. Edits of the same version are merged, or refused with 409; nothing is overwritten unseen. With `?brief` it gives four lines: title, first line of the text, last change, source; the last may be empty, and fuller versions may add lines after them.
