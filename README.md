The Naiad v0.1 release is out!  see the [release notes](https://github.com/metasj/naiad/blob/main/RELEASE-01.md).

# Naiad, with every module

This is the branch `all`: Naiad Light and all its modules, from which Spring and Stream are built. Light alone is the branch `main`.

Naiad is a minimal editor for reading and editing Markdown pages, with one program and one SQLite file. Optimized for wikis with millions of pages (so: no client-side indexing). Search, links and tags are indexed on the server; the browser loads only the page being read or edited.

**Usage**

    ./naiad -db wiki.db import FOLDER      # every .md file becomes a page; the path is the title
    ./naiad -db wiki.db user NAME admin    # prints a password
    ./naiad -db wiki.db -files FOLDER serve

`-files` is a folder that holds the pictures. 
Run `./naiad` alone for all commands and settings.
Open http://127.0.0.1:3000 in a browser to browse.

**Features:** 

_In Naiad-Light_:

Reading:  
* history
* redlinks to missing pages
* linked pages, tags
* redirects 
* 'info' boxes

Editing
* visual editing: tables, pictures
* previews 
* section editing
* auto-merging
* tables

Exploration
* search
* recent changes 

Basic moderation and admin
* Protection from password spam
* Rate limiting of weird actors
* soft deletion that admins can undo, hidden revisions 
* backups, import and export of a folder of .md files

_With Naiad-Spring_
* photo editing
* annotation
* realtime editing of a page or section, multi-cursor with manual saves
* inboxes
* A choice of 30 modules

Social media
* flair (planned)

**Limitations:** 
Page size is capped at 2MB, 20,000 links, and 500 tags. 
Pages with more than 50,000 lines, or with tables or markup that take much work, show a link to their plain text instead of a layout. The module `guard`, part of Spring, lays most of them out all the same, by a second process with its own limits on time and memory.

Raw HTML in a page is dropped on purpose.

**Left to heavier flavors of Naiad:** 
* tags as categories, 
* comments, 
* infoboxes, navigation boxes, 
* picture uploads, 
* drafts 
This version will aim to be able to read the output of more complex md editors; see `FORMAT.md`. 

**For agents:** 
`./naiad token NAME` prints a token. 
`GET /w/TITLE?raw` returns the text and its version in `ETag`. 
`PUT /w/TITLE` with `Authorization: Bearer TOKEN`, `If-Match: VERSION` and the new text saves it. This requires a version, else an existing page is refused, so nothing is overwritten by accident. 
`GET /w/TITLE?brief` returns four lines of plain text, for slow lines and small screens: title, first line, last change (UTC) and source.

**Editor:** 
`ed/` uses the Atomic Editor component on CodeMirror 6. 
`ed/blocks.js` shows tables and pictures; an edit in a table cell changes only that cell. 
The lines between `---` at the top of a page are edited under "Tags and details". No text is rewritten unless someone edits it.

**Search:** 
Finds pages that have an instance of all words in the search.  To search for a phrase, put it in quotes. 
`plou*` matches beginnings. Pages with the words in the title come first. For very common words only the first 20,000 matches are ranked.

**Hosting naiad online:** `sh deploy/setup.sh wiki.example.org` on a fresh Linux server.

**Modules:** features beyond reading and editing are modules in `mods/`, and each can be left out. See [mods/README.md](mods/README.md).

**Future flavors:** 
A few flavor variations are maintained for environments of different capacities.  Light should be tiny, fast, and have the smallest surface area to monitor and secure. All flavors are designed to work with the same files and vaults.  Lighter flavors should be able to read but not necessarily understand all parts of vaults edited with heavier flavors.

| Flavor | Adds |
| --- | --- |
| **Light**  | reading, editing, links, search, history |
| **Spring** | sources (references), images that can be cropped, turned and flipped, films with captions, tables that sort and calculate, comments, undo, rename, a list of all edits, live writing by several editors in one page |
| **Stream** | bulk work: dated texts loaded and exported by file, subwikis, a tag tree, suggestions with drafts made in batches, error reports for scripts |
| **Rapids** | ''planned'': parallel work and networks of automated systems working in tandem. editable shared prompts, jobs, and pipelines |

Naiad Light is the branch `main`. Spring and Stream are built from `all`, with `sh build.sh spring` or `sh build.sh stream`.
Each branch has its own readme.

| Branch | Holds |
| --- | --- |
| `main` | Naiad Light, kept as small and fast as it can be |
| `all` | every module together |
| `sandbox` | `main` plus a small program that hosts a version for everyone to try, with a fresh start every day |

To add a feature, start a short-lived branch from `all`, not from `main`, and open a pull request to `all`. A feature is a module: its own `mod_NAME.go` and folder `mods/NAME/`. Read [FORMAT.md](FORMAT.md) for notes on what should be left alone to ensure interoperability.  Read `mods/README.md` on `all`, and see the module `refs` for a short example. 
Any fixes or features for Light go to `main` and are accessible from there by all users. After each merge into `main`, merge `main` into `all` and `sandbox` right away. These three branches are never rewritten; other branches are closed once merged.

**Versions:**
Light and Spring have one number, now 0.1, because they share the wiki file, the folder of files and the addresses. `./naiad version` prints it. You can stop one, start the other on the same wiki, and go back, but let only one of them have the wiki at a time. Light shows what it has no form for as text or as links, and leaves it as it is when you save.

Four things are the same on `main` and `all`: `addresses.go`, `version.go`, `FORMAT.md`, and `shared_test.go` with its wiki in `testdata/`. Change them on `main`, and merge `main` into `all`. Both branches have to pass the shared test.

**Build requirements:** 
You will need Go 1.27, Node, and a C compiler. 
Run `(cd ed && npm ci)`, then `sh build.sh`, or `sh build.sh NAME...` with only some modules. 
Test with `go test -tags sqlite_fts5 ./...`, and the editor with `node --test ed/*.test.*`.
