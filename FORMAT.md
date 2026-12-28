# What every Naiad keeps to

Naiad Light is the smallest program for a Naiad wiki. Fuller ones add tags as categories, infoboxes, drafts, comments, rich media, spreadsheets and more. These rules let any of them open what another wrote. Any module that introduces a new first part of an address, embed option or block kind enters it here first.

**Pages** are Markdown. Lines between `---` at the top hold tags and other details. Links are `[[Page|words]]`, references `[^name]`, and embeds `![[target|...]]` (or `![words](name.jpg)` for plain Markdown images) with an italic caption on the line below.

**Embeds and options.** In an embed `![[target|...]]`, everything after `|` is an option, separated by `|`:

- Positional options come first (**in use**): width in pixels (`440`) and placement (`left` or `right`), as in `![[name.jpg|440|right]]`.
- Named options follow as `key=value`, in any order (**planned**):
  - `turn=90` (`90`, `180`, `270` clockwise) and `flip=h` (`h` or `v`) — after applying EXIF orientation, apply `turn=` first, then `flip=`.
  - `crop=x,y,w,h` — changes what is shown: integer pixels on the oriented, turned, and flipped image (top-left origin), as in `![[plough.jpg|440|right|crop=120,80,900,600]]`.
  - `page=N` — 1-based page number for multi-page documents, as in `![[book.pdf|400|page=12]]`.
- Any editor that changes one option (such as width or placement) keeps all other options untouched.

**Fragments for time and regions** (**planned**). Links, embeds and annotations point at a moment in audio or video or a region of an image using W3C Media Fragments:

- `#t=95` or `#t=95,120` — seconds (start, or start and end), as in `[[talk.webm#t=95|at 1:35]]` or `![[talk.webm#t=95|440]]`.
- `#xywh=pixel:x,y,w,h` (or `#xywh=percent:x,y,w,h`) — points at a place on an image without cropping what is displayed (`crop=` changes what is shown; `#xywh=` points at a region), using the same oriented pixel coordinates.

**Titles have no prefixes.** The first part of an address says what kind of page it is, and a title begins with its subject:

- `/w/Title` (**in use**) — an article, in a link `[[Title]]`.
- `/w/SUBWIKI` and `/w/SUBWIKI/Title` (**in use**) — a subwiki's landing page and its articles. The landing page has `kind: open`, `published` or `view` at its top. Inside a subwiki its own articles are meant: `[[Title]]`; another one is named: `[[SUBWIKI/Title]]`. A subwiki's name has more than one character, only letters a to z, digits, spaces and hyphens; `title:` gives its full name and `language:` the default language of its pages.
- `/t/NAME` (**in use**) — a tag, shared by all subwikis: its description, its parent tags and its pages. In a link `[[t/NAME]]`.
- `/d/COLLECTION/ITEM` (**in use**) — an item of a collection, such as `/d/wikidata/Q42`; in a link `[[d/wikidata/Q42]]`. A single table can be `/d/prices` (typed columns and formulas **planned**).
- `/Title` (**in use**) — that title in all subwikis.
- A navigation box stands on any page and is shown elsewhere with `![[Title]]` (**in use**). The page of a work has `label:` and `hide:` at its top (**in use**, see the module sources).
- Captions are files beside the film: `talk.webm.fr.vtt` (**planned**).
- **Read, but no longer written:** `tag:NAME` is `t/NAME`, `subwiki:NAME` is `NAME`.
- **Fixed titles** (cannot be renamed): image files (`*.jpg`, `*.png`, `*.gif`, `*.webp`), tags and landing pages.

**Frontmatter and blocks.** Common frontmatter keys include `tags`, `source`, `license`, `author`, `kind`, `title`, `language`, `label`, `hide` (**in use**), and `qid`, `derived_from` (**planned**). Boxes are written like Obsidian's callouts: `> [!infobox] Title` with a `> Label: value` on each line below, and `> [!navbox] Title` (**in use**), and `> [!gallery]` (**planned**). **Read, but no longer written:** `:::infobox` and `:::navbox`, up to a line `:::`.

**Notes and sources.** `[^name]` is a Markdown footnote. `[@eb3, 4:308]` cites a source that is described once, on the page `d/source/eb3`, and adds only the volume and page; `;` stands between sources and `,` between places. It is the notation of Pandoc. As the first line of an article it says where the article comes from. The top of a source's page can name the page about the work, `work: "Britannica/Encyclopædia Britannica, third edition"`, and a table there says where the page images are (**in use**, see the module cites). Without the module the citation shows as it is written.

**Annotations** (**in use** in `notes` for prose; media fragments **planned**). Highlights and discussion threads interchange in the W3C Web Annotation JSON-LD format:

- Text anchors export `TextQuoteSelector` (`exact`, `prefix`, `suffix`) and `TextPositionSelector` (`start`, `end`) counted in **Unicode code points (letters, not UTF-8 bytes) of the shown text** (modules may store Markdown byte offsets internally).
- Image regions and video moments export `FragmentSelector` using `#xywh=` or `#t=`.
- Comments use motivation `commenting`, replies use `replying` targeting the parent annotation ID, and suggested edits use motivation `editing`.
- Words of our own begin with `naiad:`, short for `https://github.com/metasj/naiad/blob/main/FORMAT.md#`: `naiad:state` (`open`, or how the thread was closed), `naiad:status` (`ok`, `edited` or `removed`: what later edits did to the quoted text), `naiad:wasRev` (the last version that still had it) and `naiad:edits` (the exact changes a suggestion makes, as old and new words).

**Leave alone what you don't know.** A program shows unknown syntax as readable text: a `> [!kind]` block as a quotation or as its lines, an unknown embed `![[target|...]]` as a link named after its target (not its options), and unknown options after an image's width not at all. A save changes only what the editor changed, leaving unknown frontmatter keys, blocks and options intact. Two things are always tidied: line ends become `\n`, and a page ends with one.

**The wiki file** is SQLite. A program adds its own tables or columns, never changes the meaning of the ones in `store.go`, and ignores the rest. Data it derives from the text (links, tags, who wrote what) it can work out again, because another program may have saved in between.

**For tools**, the address of a page with `?raw` gives the text, and its version in `ETag`. `PUT` with `If-Match` saves it. Edits of the same version are merged, or refused with 409; nothing is overwritten unseen. With `?brief` it gives four lines: title, first line of the text, last change, source; the last may be empty, and fuller versions may add lines after them.
