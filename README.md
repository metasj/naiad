# Naiad, light version

One program and one SQLite file. Search, links and tags are indexed on the server; the browser loads only the page being read or edited.

    ./naiad -db wiki.db import FOLDER      # every .md file becomes a page; the path is the title
    ./naiad -db wiki.db user NAME admin    # prints a password
    ./naiad -db wiki.db -files FOLDER serve

Then open http://127.0.0.1:3000. `-files` is the folder that holds the images. Run `./naiad` alone for all commands and settings.

**In it:** reading, visual editing (text, links, tables and images shown in place, with a button to see the Markdown), title completion after `[[`, preview, history, merging of edits made at the same time, linked pages, tags, redirect pages (`tags: redirect`), marked links to missing pages, search, recent changes, accounts, soft deletion that admins can undo, hidden versions, backup, import and export of a folder of Markdown files.

**Not in it yet:** infoboxes, navigation boxes, image captions as such, math, citations from a `.bib` file, `![[page]]` inside a page, comparing two versions, image upload, joining lakes. Raw HTML in a page is dropped on purpose.

**For agents:** `./naiad token NAME` prints a token. `GET /w/TITLE?raw` returns the text and its version in `ETag`. `PUT /w/TITLE` with `Authorization: Bearer TOKEN`, `If-Match: VERSION` and the new text saves it. Without the version, an existing page is refused, so nothing is overwritten by accident.

**Editor:** `ed/` uses the Atomic Editor component on CodeMirror 6. `ed/blocks.js` shows tables and images; an edit in a table cell changes only that cell. The lines between `---` at the top of a page are edited under "Tags and details". No text is rewritten unless someone edits it.

**Search:** all words must occur. Quotes make a phrase, and `plou*` matches beginnings. Pages with the words in the title come first. For very common words only the first 20,000 matches are ranked.

**Put it online:** `sh deploy/setup.sh wiki.example.org` on a fresh Ubuntu server.

**Modules:** features beyond reading and editing are modules in `mods/`, and each can be left out. See [mods/README.md](mods/README.md).

**Build:** `(cd ed && npm ci)`, then `sh build.sh`, or `sh build.sh NAME...` with only some modules. Test with `go test -tags sqlite_fts5 .`
