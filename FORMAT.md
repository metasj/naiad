# What every Naiad keeps to

Naiad Light is the smallest program for a Naiad wiki. Fuller ones add tags as categories, infoboxes, drafts, comments, rich media, spreadsheets and more. These rules let any of them open what another wrote. Any module that introduces a new page prefix, embed option or block kind enters it here first.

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

**Page prefixes and subwikis.** Modules use prefixes to keep special pages from colliding with articles or each other:

- `tag:NAME` (**in use**) — description and parent tags for a category.
- `source:NAME` (**in use**) — page describing an imported source or edition (distinct from the frontmatter `source` key on an individual article).
- `nav:NAME` (**in use**) — navigation box embedded with `![[nav:NAME]]`.
- `sheet:NAME` (**planned**) — tabular data page (CSV with optional column types and formulas), embedded with `![[sheet:NAME]]`.
- `captions:FILE/LANG` (**planned**) — WebVTT timed text for media `FILE` in BCP-47 language `LANG` (for example `captions:talk.webm/fr`).
- `data:QID` (**planned**) — structured entity page (for example `data:Q42`).
- **Subwikis** (`SUBWIKI/Title`, **in use**): a subwiki's name must not start with any reserved prefix above. Subwiki-scoped prefix pages (`SUBWIKI/tag:NAME`, `SUBWIKI/nav:NAME`, **planned**; `tags` currently recognises `tag:` only at the start of a title) put the subwiki prefix first, whereas slashes *after* a prefix (such as `captions:talk.webm/fr`) belong to that prefix's own key.
- **Fixed titles** (cannot be renamed, kept in one shared list in code): image files (`*.jpg`, `*.png`, `*.gif`, `*.webp`) and `tag:` (**in use**), plus `source:`, `captions:`, and `data:` (**planned** for `rename` to enforce via `hasFixedPrefix`).

**Frontmatter and blocks.** Common frontmatter keys include `tags`, `source`, `license`, `author` (**in use**), and `qid`, `derived_from` (**planned**). Fenced blocks start with `:::kind` and end with `:::`: `:::infobox` and `:::navbox` (**in use**), and `:::gallery`, `:::table`, `:::template` (**planned**).

**Annotations** (**in use** in `notes` for prose; media fragments **planned**). Highlights and discussion threads interchange in the W3C Web Annotation JSON-LD format:

- Text anchors export `TextQuoteSelector` (`exact`, `prefix`, `suffix`) and `TextPositionSelector` (`start`, `end`) counted in **Unicode code points (letters, not UTF-8 bytes) of the shown text** (modules may store Markdown byte offsets internally).
- Image regions and video moments export `FragmentSelector` using `#xywh=` or `#t=`.
- Comments use motivation `commenting`, replies use `replying` targeting the parent annotation ID, and suggested edits use motivation `editing`.
- Words of our own begin with `naiad:`, short for `https://github.com/metasj/naiad/blob/main/FORMAT.md#`: `naiad:state` (`open`, or how the thread was closed), `naiad:status` (`ok`, `edited` or `removed`: what later edits did to the quoted text), `naiad:wasRev` (the last version that still had it) and `naiad:edits` (the exact changes a suggestion makes, as old and new words).

**Leave alone what you don't know.** A program shows unknown syntax as readable text: a `:::kind` block as its lines, an unknown embed `![[target|...]]` as a link named after its target (not its options), and unknown options after an image's width not at all. A save changes only what the editor changed, leaving unknown frontmatter keys, blocks and options intact. Two things are always tidied: line ends become `\n`, and a page ends with one.

**The wiki file** is SQLite. A program adds its own tables or columns, never changes the meaning of the ones in `store.go`, and ignores the rest. Data it derives from the text (links, tags, who wrote what) it can work out again, because another program may have saved in between.

**For tools**, the address of a page with `?raw` gives the text, and its version in `ETag`. `PUT` with `If-Match` saves it. Edits of the same version are merged, or refused with 409; nothing is overwritten unseen. With `?brief` it gives four lines: title, first line of the text, last change, source; the last may be empty, and fuller versions may add lines after them.
