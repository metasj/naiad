## Naiad 0.1 release notes 
_for [Naiad Light 0.1](https://github.com/metasj/naiad/releases/tag/v0.1-light) and 
[Naiad Spring 0.1](https://github.com/metasj/naiad/releases/tag/v0.1-spring)_


Naiad is a small Markdown wiki, with a single executable and one SQLite file, designed to be fast if you’re working with ten pages or a million, with support for modular extensions. In this first release we have two flavors that open the same wiki. **Naiad-light** reads, edits, links and searches. **Naiad-spring** adds references, pictures, films, simple spreadsheets, comments, realtime editing, and undo. Both are designed for desktop, mobile, and agentic editing.
 
v0.1 is an experiment in progress, don’t use it for a wiki you can’t afford to lose. \
[Please test it and tell us](https://github.com/metasj/naiad/issues) what breaks, and what you miss from other toolchains.
 
## How Light and Spring fit together
 
Light is the core, which we will keep as small as can be. Spring adds a range of modules to cover more complex or collaborative tasks.
 
- **One wiki.** Both read and write the same files, folders, and pictures. You could stop one, start the other, and go back whenever you like. Only one may have a wiki open at a time.
- **Nothing is lost in Light.** Extra markdown that Light can’t render, it shows as text or as a link, and leaves alone when you save.
- **Synced versions.** The rules both flavors share are written down in [FORMAT.md](https://github.com/metasj/naiad/blob/main/FORMAT.md).
 
Here is one page of a wiki, opened first in Light and then in Spring, with different layout of images and captions. Orange links lead to pages not yet written.
 
<img src="https://raw.githubusercontent.com/metasj/naiad/a74ff308572166f17515eee962281a68874e7c1b/docs/0.1/same-page-light-and-spring.png" width="800" alt="The page Scots plough in Light, with the picture above the text, and in Spring, with the picture beside it">
 
## What is in Light
 
**A visual editor for plain Markdown.** Text, links, tables and pictures look as they will on the page, and a button shows the Markdown. Type `[[` for title autocomplete. If two people edit the same page, both are kept, and only direct edit conflicts have to be resolved by hand.
 
<img src="https://raw.githubusercontent.com/metasj/naiad/a74ff308572166f17515eee962281a68874e7c1b/docs/0.1/visual-editor.png" width="800" alt="The visual editor in Light, with picture and links in place">
 
**Section editing.** Edit just part of a long page. Saving brings you back to where you were reading.
 
<img src="https://raw.githubusercontent.com/metasj/naiad/a74ff308572166f17515eee962281a68874e7c1b/docs/0.1/section-on-a-phone.png" width="560" alt="A page on a phone with an edit link at each heading, and the editor with one section open">
 
**Finding your way.** Search covers the whole text, with the titles first. There are also recent changes, links to a page, tags, and redirects.
 
<img src="https://raw.githubusercontent.com/metasj/naiad/a74ff308572166f17515eee962281a68874e7c1b/docs/0.1/search-and-recent-changes.png" width="800" alt="Search results for plough, and the list of recent changes">
 
**Keeping it safe.** Every version stays in the history. Admins can delete and restore pages and hide versions. The wiki can be backed up while it runs, and exported as a folder of Markdown files.
 
**For agents and scripts.** `GET /w/TITLE?raw` gives a page’s text and `PUT` saves it, with a token. An edit made on an old version is merged or refused, not overwritten.
 
## What Spring adds
 
**References.** Cite adds a source or uses one again, and the list stands at the end of the page.
 
<img src="https://raw.githubusercontent.com/metasj/naiad/a74ff308572166f17515eee962281a68874e7c1b/docs/0.1/cite.png" width="800" alt="The dialog Cite, which offers a source used before">
 
**Pictures.** Upload, paste or drop them, place them beside the text, and crop, turn or flip them for one page. The original stays as it was.
 
<img src="https://raw.githubusercontent.com/metasj/naiad/a74ff308572166f17515eee962281a68874e7c1b/docs/0.1/crop.png" width="800" alt="Cropping, turning and flipping a picture">
 
**Tables that sort and calculate.** Formulas name columns, as in `=ROUND(Acres/Hours, 2)`. Readers can sort, try other numbers and export sorted tables as a CSV.
 
<img src="https://raw.githubusercontent.com/metasj/naiad/a74ff308572166f17515eee962281a68874e7c1b/docs/0.1/table.png" width="640" alt="A table with calculated columns and a total">
 
**Video transcripts.** Transcripts are ordinary wiki pages, one per language, so everyone can correct them. The transcript can be read without playing the film.
 
<img src="https://raw.githubusercontent.com/metasj/naiad/a74ff308572166f17515eee962281a68874e7c1b/docs/0.1/film.png" width="800" alt="A film with a caption, and its transcript below">
 
**Comments and corrections.** Select a few words and comment on them or make explicit suggestions. Another editor can then approve and apply that edit.
 
<img src="https://raw.githubusercontent.com/metasj/naiad/a74ff308572166f17515eee962281a68874e7c1b/docs/0.1/comments.png" width="800" alt="Comments in the margin, one of them a correction from three to two handles">
 
**Realtime editing.** An experimental option lets you open a section or page for multicursor editing, allowing anyone to update together and save snapshots while working into the edit history.
 
<img src="https://raw.githubusercontent.com/metasj/naiad/a74ff308572166f17515eee962281a68874e7c1b/docs/0.1/live.png" width="800" alt="Two editors in one page, with the cursor of the other">
 
**Undo one edit.** Remove a single edit from the middle of the edit history. Later edits stay.
 
<img src="https://raw.githubusercontent.com/metasj/naiad/a74ff308572166f17515eee962281a68874e7c1b/docs/0.1/undo.png" width="800" alt="What undoing one edit would change, before it is done">
 
**Page renaming.** Rename pages with redirects. Spring also supports better dashboards for tracking and filtering edits.
 
## More modules to try
 
There are 35 modules. Spring includes 12 of them, and 17 are being developed for **Stream**, intended for bulk work. You can build any of them into your own Naiad by name, as in `sh build.sh spring who`.
 
**`who`**: shows who first wrote each word of a page.
 
<img src="https://raw.githubusercontent.com/metasj/naiad/a74ff308572166f17515eee962281a68874e7c1b/docs/0.1/who.png" width="800" alt="A page colored by who wrote each part">
 
**`join` and `patrol`**: visitors make their own accounts, with limits while they are new, and moderators can clean up everything one account did.
 
<img src="https://raw.githubusercontent.com/metasj/naiad/a74ff308572166f17515eee962281a68874e7c1b/docs/0.1/patrol.png" width="800" alt="The page Patrol, with the edits of each account">
 
Others bring infoboxes, tags in a tree, drafts, pages in several languages, maps of large collections, and dated versions of old texts. [Tell us which ones you use](https://github.com/metasj/naiad/issues/50), and they may find a place in a named release.
 
## Comparisons with other wikis
 
Small wikis tackle different uses. Some other great wikis, how they describe themselves, and what stands out in each:
 
| Wiki | In its own words | Pages are kept in | What stands out |
| --- | --- | --- | --- |
| **Naiad** | “A tiny editor for reading and editing Markdown, with one program and one SQLite file” | One SQLite file, with export to a folder | Visual Markdown, fast with large vaults |
| [Otter Wiki](https://github.com/redimp/otterwiki) | “Python-based software for collaborative content management” | A Git repo | Attachments, diagrams, a sidebar you can shape |
| [Gollum](https://github.com/gollum/gollum) | “A simple wiki system built on Git” | A Git repo | Many kinds of markup, mathematical formulas, works with GitHub’s wikis |
| [SilverBullet](https://silverbullet.md/) | “The knowledge base that grows with you” | A folder of Markdown files | Queries and commands that you write yourself in Lua |
| [MediaWiki](http://mediawiki.org/) | “Making Wikipedia work since 2003” | Database of your choice | The grand cathedral of wikis. |
| [DokuWiki](https://dokuwiki.org) | “Simple to use, versatile Open Source wiki with no database” | Files | Rules for who may read and edit, many extensions, over 50 languages |
| [TiddlyWiki](https://github.com/TiddlyWiki/TiddlyWiki5) | “A non-linear personal web notebook you can use and keep forever” | One HTML file | Runs in the browser, can be reshaped from within |
| [Feather Wiki](https://alamantus.itch.io/feather-wiki) | “A lightning-fast extensible tool for non-linear notebooks, databases, and wikis” | One HTML file of 58 KB | The smallest of all. Redefines ‘minimalist’ |
| [Mycorrhiza](https://mycorrhiza.wiki/) | “A free and open-source wiki engine” | Files | Every page can have others under it, with its own markup |
 
Choose one of the others if you want your files in Git, a wiki without a server, formulas, or fine access controls for who may read what. Naiad is designed to stay fast as it grows, lets people edit without markup, and lets agents edit safely beside them.
 
## Speed and size
 
Each wiki got the same 10,000 pages on the same kind of machine, with two processors and 2 GB of memory. Times are medians on the server, without the network.
 
| Wiki | Open a page | Search | Save | Memory |
| --- | --- | --- | --- | --- |
| **Naiad Light 0.1** | 0.6 ms | 0.7 ms | 1.5 ms | 41 MB |
| **Naiad Spring 0.1** | 0.8 ms | 0.7 ms | 1.1 ms | 39 MB |
| SilverBullet 3.0.1 | 0.6 ms | 1.1 ms | 6.2 ms | 16 MB |
| MediaWiki 1.47 | 38 ms | 7.8 ms | 27 ms | 212 MB |
| An Otter Wiki 2.28.2 | 566 ms | 436 ms | 281 ms | 305 MB |
| Gollum 6.1.0 | 652 ms | 463 ms | 128 ms | 316 MB |
 
SilverBullet draws its pages in the reader’s browser, and that time is not counted here.
 
Each wiki had its default settings. A cache in front of MediaWiki, for example, makes reading much faster.
 
**A million pages.** With a million-page test wiki, Naiad opens a page, searches, and saves each in under 2 ms, with 55 MB of memory. MediaWiki takes 52, 11 and 41 ms, with 235 MB of memory. SilverBullet opened a page in 0.8 ms and saved in 6.8 ms, with 650 MB. We did not try the others at this size.
 
**Two people, one page.** Naiad automatically merges changes made to different parts of a page, as MediaWiki does. A direct conflict asks the second person to save to resolve the conflict, and nothing is lost. The other three wikis refuse the second save in both cases.
 
| Size | Light | Spring |
| --- | --- | --- |
| Naiad | 13 MB | 16 MB |
| Loaded on the first page visit | 1.9 KB | 31 KB |
| Each further page | 1.5 KB | 7.0 KB |
| Opening the editor | 141 KB | 159 KB |
 
Naiad-light is 2,200 lines of Go. The branch with every module has about 32,000 LoC, with 238 test functions and 54 tests of the editor.
 
## What is missing, and what comes next
 
**Known limits of 0.1**
 
- An admin makes accounts and new passwords on the command line, unless you add the module `join`. Nobody can change a password in the browser yet.
- Import and export are commands, not pages.
- No mathematical formulas, galleries or folding sections.
- Spring sends scripts and styles of all modules with every page ([#33](https://github.com/metasj/naiad/issues/33)).
- No installer yet ([#51](https://github.com/metasj/naiad/issues/51)).
- Section editing not tested on iPhones ([#43](https://github.com/metasj/naiad/issues/43)).
 
**Planned for [0.2](https://github.com/metasj/naiad/milestone/1): many editors on one wiki**
 
- [Many editors](https://github.com/metasj/naiad/issues/28), with one set of roles in every flavor
- [Moderation](https://github.com/metasj/naiad/issues/29) as part of a flavor: patrol, review of doubtful edits, first tasks for newcomers
- [Account management](https://github.com/metasj/naiad/issues/30) in the browser
- [OAuth and single sign-in](https://github.com/metasj/naiad/issues/31), such as your Wikipedia user name or Google
- [Import and export](https://github.com/metasj/naiad/issues/32) in the browser, with review before anything changes
- Layout upgrades: collapsing sections, [galleries](https://github.com/metasj/naiad/issues/35)
 
**Planned integrations, with no date**
 
- [Wikibutler](https://github.com/metasj/naiad/issues/34), a helper that knows the wiki’s guides and takes on small standing tasks
- [Translation of pages](https://github.com/metasj/naiad/issues/36)
- [Multilingual chat](https://github.com/metasj/naiad/issues/37)
- [Notifications](https://github.com/metasj/naiad/issues/38)
 
[All open issues](https://github.com/metasj/naiad/issues) include smaller faults we found while writing this note.
 
## Try it and send word
 
You need Go 1.27, Node and a C compiler.
 
```
git clone https://github.com/metasj/naiad light
(cd light/ed && npm ci && npm run build)
(cd light && CGO_ENABLED=1 go build -tags sqlite_fts5,nethttpomithttp2 -o naiad .)
 
git clone -b all https://github.com/metasj/naiad spring
(cd spring/ed && npm ci)
(cd spring && sh build.sh spring)
 
light/naiad -db test.db import FOLDER       # a copy of your Markdown notes
light/naiad -db test.db user NAME admin     # prints a password
light/naiad -db test.db -files FOLDER serve   # then open http://127.0.0.1:3000
```
 
We would most like to hear about:
 
1. **Editing a section**, on mobile. Do you land where you were reading?
2. **Importing your own notes.** What was left out or looks wrong from your vaults?
3. **Two people editing one page.** Was anyone’s text lost?
4. **What you reached for and didn’t find.**
 
[Open an issue](https://github.com/metasj/naiad/issues) for bugs or feature requests, with the output of `naiad version`, your browser, and the smallest page that shows it. Security issues can go to us [in private](https://github.com/metasj/naiad/security/advisories/new).
 
Please test on your own copy, to test a range of environments. To see a large instance in use, visit [naiad.newpedia.net](https://naiad.newpedia.net).
 
