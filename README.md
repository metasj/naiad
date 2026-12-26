# Naiad, basic version

One program and one SQLite file. Search, links and tags are indexed on the server; the browser loads only the page being read or edited.

    ./naiad -db wiki.db import FOLDER      # every .md file becomes a page; the path is the title
    ./naiad -db wiki.db user NAME admin    # prints a password
    ./naiad -db wiki.db -files FOLDER serve

Then open http://127.0.0.1:3000. `-files` is the folder that holds the pictures. Run `./naiad` alone for all commands and settings.

**In it:** reading, visual editing (text, links, tables and pictures shown in place, with a button for the Markdown), title completion after `[[`, preview, history, merging of edits made at the same time, linked pages, tags, redirect pages (`tags: redirect`), marked links to missing pages, search, recent changes, accounts (ten wrong passwords from an address, then a wait), soft deletion that admins can undo, hidden versions, backup, import and export of a folder of Markdown files.

**Left to fuller versions:** tags as categories, comments, infoboxes, navigation boxes, picture upload, drafts. This version keeps what they write; see `FORMAT.md`. Raw HTML in a page is dropped on purpose.

**For agents:** `./naiad token NAME` prints a token. `GET /w/TITLE?raw` returns the text and its version in `ETag`. `PUT /w/TITLE` with `Authorization: Bearer TOKEN`, `If-Match: VERSION` and the new text saves it. Without the version, an existing page is refused, so nothing is overwritten by accident. `GET /w/TITLE?brief` gives four lines of plain text for slow lines and small screens: title, first line, last change (UTC) and source.

**Editor:** `ed/` uses the Atomic Editor component on CodeMirror 6. `ed/blocks.js` shows tables and pictures; an edit in a table cell changes only that cell. The lines between `---` at the top of a page are edited under "Tags and details". No text is rewritten unless someone edits it.

**Search:** all words must occur. Quotes make a phrase, and `plou*` matches beginnings. Pages with the words in the title come first. For very common words only the first 20,000 matches are ranked.

**Put it online:** `sh deploy/setup.sh wiki.example.org` on a fresh Ubuntu server.

**Modules:** features beyond reading and editing are modules in `mods/`, and each can be left out. See [mods/README.md](mods/README.md).

**Branches:** each has its own readme.

| Branch | Holds |
| --- | --- |
| `main` | the basic version, kept as small and fast as it can be |
| `modules` | `main` plus the places where a module can connect |
| `mod/NAME` | `modules` plus one feature, such as `mod/refs` or `mod/tags` |
| `all` | every module together |
| `sandbox` | `main` plus a small program that hosts a version for everyone to try, with a fresh start every day |

**To add a feature,** start a branch `mod/NAME` from `modules`, not from `main`. Read [FORMAT.md](FORMAT.md) for what every Naiad must leave alone, then `mods/README.md` in that branch; `mod/refs` is a short example. A fix for the basic version goes to `main` and is merged from there into the others.

**Build:** you need Go 1.27, Node and a C compiler. `(cd ed && npm ci)`, then `sh build.sh`, or `sh build.sh NAME...` with only some modules. Test with `go test -tags sqlite_fts5 .`
