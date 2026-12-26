# Naiad Light

The smallest Naiad: it reads and edits Markdown pages. Until 26 December 2026 it was called the basic version, and older tags and files (`basic-1` to `basic-5`) keep that name.

One program and one SQLite file. Search, links and tags are indexed on the server; the browser loads only the page being read or edited.

    ./naiad -db wiki.db import FOLDER      # every .md file becomes a page; the path is the title
    ./naiad -db wiki.db user NAME admin    # prints a password
    ./naiad -db wiki.db -files FOLDER serve

Then open http://127.0.0.1:3000. `-files` is the folder that holds the pictures. Run `./naiad` alone for all commands and settings.

**In it:** reading, visual editing (text, links, tables and pictures shown in place, with a button for the Markdown), title completion after `[[`, preview, history, merging of edits made at the same time, linked pages, tags, redirect pages (`tags: redirect`), marked links to missing pages, search, recent changes, accounts (ten wrong passwords from an address, then a wait), soft deletion that admins can undo, hidden versions, backup, import and export of a folder of Markdown files.

**Limits:** a page can hold 2 MB, 20,000 links and 500 tags. Pages above 100 KB, and tables or markup that take much work, are laid out by a second process with its own limits on time and memory, one at a time; if it fails, readers get a link to the plain text. On Linux the system keeps those limits; on a Mac and on Windows the process watches itself, which is less strict.

**Left to fuller versions:** tags as categories, comments, infoboxes, navigation boxes, picture upload, drafts. This version keeps what they write; see `FORMAT.md`. Raw HTML in a page is dropped on purpose.

**For agents:** `./naiad token NAME` prints a token. `GET /w/TITLE?raw` returns the text and its version in `ETag`. `PUT /w/TITLE` with `Authorization: Bearer TOKEN`, `If-Match: VERSION` and the new text saves it. Without the version, an existing page is refused, so nothing is overwritten by accident. `GET /w/TITLE?brief` gives four lines of plain text for slow lines and small screens: title, first line, last change (UTC) and source.

**Editor:** `ed/` uses the Atomic Editor component on CodeMirror 6. `ed/blocks.js` shows tables and pictures; an edit in a table cell changes only that cell. The lines between `---` at the top of a page are edited under "Tags and details". No text is rewritten unless someone edits it.

**Search:** all words must occur. Quotes make a phrase, and `plou*` matches beginnings. Pages with the words in the title come first. For very common words only the first 20,000 matches are ranked.

**Put it online:** `sh deploy/setup.sh wiki.example.org` on a fresh Ubuntu server.

**Modules:** features beyond reading and editing are modules in `mods/`, and each can be left out. See [mods/README.md](mods/README.md).

**Flavors:** each holds everything in the one before it, and all of them open the same wiki file.

| Flavor | Adds |
| --- | --- |
| **Light** | reading, editing, links, search, history |
| **Spring** | sources (references), images, undo, rename, a list of all edits |
| **Stream** | tools for bulk work: dated texts loaded and exported by file, subwikis, a tag tree, suggestions with drafts made in batches, error reports for scripts |
| **Rapids** | planned: parallel work and networks of agents |

Light is the branch `main`. Spring and Stream are built from `all`, with `sh build.sh spring` or `sh build.sh stream`.

**Branches:** each has its own readme.

| Branch | Holds |
| --- | --- |
| `main` | Naiad Light, kept as small and fast as it can be |
| `modules` | `main` plus the places where a module can connect |
| `mod/NAME` | `modules` plus one feature, such as `mod/refs` or `mod/tags` |
| `all` | every module together |
| `sandbox` | `main` plus a small program that hosts a version for everyone to try, with a fresh start every day |

**To add a feature,** start a branch `mod/NAME` from `modules`, not from `main`. Read [FORMAT.md](FORMAT.md) for what every Naiad must leave alone, then `mods/README.md` in that branch; `mod/refs` is a short example. A fix for Light goes to `main` and is merged from there into the others.

**Build:** you need Go 1.27, Node and a C compiler. `(cd ed && npm ci)`, then `sh build.sh`, or `sh build.sh NAME...` with only some modules. Test with `go test -tags sqlite_fts5 .`
