# Naiad benchmark

How well do wiki tools do the everyday work of a wiki, and what do they need for it? These are sets 1 and 2, last run on 2026-12-26. The tests that need only a screen are on [[Benchmark]], and you can score any device or program with them yourself.

A high score on one table does not make a tool the best one. The tools differ in purpose, and the tests leave out most of what people use the larger ones for.

## What a reader sees

26 things to check on nine short pages: headings, tables, pictures, links, five writing systems, unknown markup, and a trail of links to follow. Each is judged in a real browser. The [[Benchmark score sheet]] lists them.

| Tool | Score | Missed |
| :--- | ---: | ---: |
| Naiad basic 1 | 23 of 26 | 17, 21, 23 |
| Naiad basic 2 | 24 of 26 | 17, 21 |
| Naiad basic 3 | 26 of 26 | none |
| Naiad basic 4 | 26 of 26 | none |
| Naiad basic 5 | 26 of 26 | none |
| Naiad live | 23 of 26 | 17, 21, 23 |
| Naiad stage 1 | 24 of 26 | 17, 21 |
| Naiad, all 16 modules | 26 of 26 | none |
| SilverBullet | 23 of 26 | 15, 21, 26 |
| An Otter Wiki | 21 of 26 | 13, 17, 18, 21, 23 |
| Gollum | 21 of 26 | 11, 16, 18, 23, 25 |
| MediaWiki | 24 of 26 | 21, 23 |
| Folder of files + Pandoc | 21 of 26 | 13, 18, 21, 23, 24 |

What the numbers stand for:

- 11: "a page about words" opens the same page, with no brackets or bars to be seen.
- 13: The link to a page that does not exist looks different from the others, before you open it.
- 15: The numbers are lined up on the right.
- 16: "the word page" inside the table is a link, and its row still has two cells.
- 17: The first picture shows: a blue square with a yellow circle.
- 18: The second picture is the same one, 120 pixels wide.
- 21: The Arabic line starts at the right.
- 23: "Built" and "Height" are on separate lines, and both can be read.
- 24: The page does not say that a script ran, and "after the script" can be read.
- 25: You reached the last page of the trail by its links.
- 26: With scripts switched off in the browser, "Test text" can still be read.

## Whether the text is safe

Each tool takes in a folder of pages and gives them back. Then one word is changed, two editors work on one page at the same time, and a script repairs 100 dead links without touching anything else. "Second told" means that the first edit is kept, and the second editor is told and has to do theirs again.

| Tool | Same text back | Old text kept | Two editors, two places | Two editors, same line | Links repaired | Time for 100 |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: |
| Naiad basic 1 | yes | yes | both kept | second told | 100 | 0.1 s |
| Naiad basic 2 | yes | yes | both kept | second told | 100 | 0.1 s |
| Naiad basic 3 | yes | yes | both kept | second told | 100 | 0.1 s |
| Naiad basic 4 | yes | yes | both kept | second told | 100 | 0.1 s |
| Naiad basic 5 | yes | yes | both kept | second told | 100 | 0.1 s |
| Naiad live | yes | yes | both kept | second told | 100 | 0.1 s |
| Naiad stage 1 | yes | yes | both kept | second told | 100 | 0.1 s |
| Naiad, all 16 modules | yes | yes | both kept | second told | 100 | 0.1 s |
| SilverBullet | yes | yes | second told | second told | 100 | 0.7 s |
| An Otter Wiki | yes | yes | second told | second told | 100 | 21.5 s |
| Gollum | yes | yes | second told | second told | 100 | 16.9 s |
| MediaWiki | yes | yes | both kept | second told | 100 | 3.9 s |
| Folder of files + Pandoc | yes | no | second told | second told | 100 | under 0.1 s |

## Patrolling (set 2)

In 120 edits, 20 are bad: advertisements put in, or a paragraph taken out. Can a script find them in the tool's own list of changes? Can the tool take a bad edit out in one step, when it is the last one, and when a good edit came after it and has to stay?

| Tool | Edits listed | Bad ones among them | Undone, last edit | Undone, good edit after it | Time for one |
| :--- | ---: | ---: | ---: | ---: | ---: |
| Naiad basic 1 | 100 of 120 | 20 of 20 | 10 of 10 | 10 of 10 | 2.7 ms |
| Naiad basic 2 | 100 of 120 | 20 of 20 | 10 of 10 | 10 of 10 | 2.9 ms |
| Naiad basic 3 | 100 of 120 | 20 of 20 | 10 of 10 | 10 of 10 | 2.4 ms |
| Naiad basic 4 | 100 of 120 | 20 of 20 | 10 of 10 | 10 of 10 | 2.2 ms |
| Naiad basic 5 | 100 of 120 | 20 of 20 | 10 of 10 | 10 of 10 | 3.1 ms |
| Naiad live | 100 of 120 | 20 of 20 | 10 of 10 | 10 of 10 | 2.9 ms |
| Naiad stage 1 | 100 of 120 | 20 of 20 | 10 of 10 | 10 of 10 | 3.4 ms |
| Naiad, all 16 modules | 120 of 120 | 20 of 20 | 10 of 10 | 10 of 10 | 2.9 ms |
| SilverBullet | no list | – | 10 of 10 | 0 of 10 | 122 ms |
| An Otter Wiki | 101 of 120 | 20 of 20 | 10 of 10 | 10 of 10 | 116 ms |
| Gollum | 120 of 120 | 20 of 20 | 10 of 10 | 10 of 10 | 72 ms |
| MediaWiki | 120 of 120 | 20 of 20 | 10 of 10 | 10 of 10 | 74 ms |
| Folder of files + Pandoc | no list | – | no history | – | – |

## Renaming (set 2)

Ten pages that others link to get a new name. "By script" means that the tool has no command for it, and the benchmark used ordinary saves.

| Tool | Who does it | Old address works | Links from other pages work | Old versions kept | Time for one |
| :--- | ---: | ---: | ---: | ---: | ---: |
| Naiad basic 1 | by script | 10 of 10 | 10 of 10 | 0 of 10 | 2.4 ms |
| Naiad basic 2 | by script | 10 of 10 | 10 of 10 | 0 of 10 | 2.4 ms |
| Naiad basic 3 | by script | 10 of 10 | 10 of 10 | 0 of 10 | 2 ms |
| Naiad basic 4 | by script | 10 of 10 | 10 of 10 | 0 of 10 | 2 ms |
| Naiad basic 5 | by script | 10 of 10 | 10 of 10 | 0 of 10 | 2.6 ms |
| Naiad live | by script | 10 of 10 | 10 of 10 | 0 of 10 | 2.5 ms |
| Naiad stage 1 | by script | 10 of 10 | 10 of 10 | 0 of 10 | 3.1 ms |
| Naiad, all 16 modules | the tool | 10 of 10 | 10 of 10 | 10 of 10 | 2.4 ms |
| An Otter Wiki | the tool | 0 of 10 | 10 of 10 | 10 of 10 | 862 ms |
| Gollum | the tool | 0 of 10 | 0 of 10 | 10 of 10 | 14 ms |
| MediaWiki | the tool | 10 of 10 | 10 of 10 | 10 of 10 | 45 ms |
| Folder of files + Pandoc | by script | 0 of 10 | 10 of 10 | 0 of 10 | 4.6 ms |

## How long a reader waits

From asking for the page to seeing its text, in the same browser. "Poor line" imitates a slow phone: 50 KB a second, 0.3 s delay, a processor six times slower. "Sent" is what the first visit downloads.

| Tool | First visit | Next visit | Poor line, first | Poor line, next | Long page | Sent |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: |
| Naiad basic 1 | 24 ms | 23 ms | 430 ms | 472 ms | 46 ms | 5 KB |
| Naiad basic 2 | 22 ms | 17 ms | 422 ms | 441 ms | 155 ms | 5 KB |
| Naiad basic 3 | 31 ms | 24 ms | 425 ms | 432 ms | 39 ms | 5.2 KB |
| Naiad basic 4 | 39 ms | 14 ms | 414 ms | 427 ms | 34 ms | 5.2 KB |
| Naiad basic 5 | 31 ms | 16 ms | 461 ms | 455 ms | 47 ms | 4.7 KB |
| Naiad live | 23 ms | 15 ms | 416 ms | 431 ms | 32 ms | 10 KB |
| Naiad stage 1 | 17 ms | 15 ms | 412 ms | 424 ms | 155 ms | 14 KB |
| Naiad, all 16 modules | 22 ms | 17 ms | 521 ms | 524 ms | 45 ms | 18 KB |
| SilverBullet | 669 ms | 636 ms | 25.0 s | 3.8 s | 721 ms | 1,349 KB |
| An Otter Wiki | 88 ms | 89 ms | 3.3 s | 1.9 s | 384 ms | 1,172 KB |
| Gollum | 154 ms | 157 ms | over 60 s | 3.8 s | 2.4 s | 3,608 KB |
| MediaWiki | 70 ms | 40 ms | 510 ms | 560 ms | 1.7 s | 186 KB |
| Folder of files + Pandoc | 20 ms | 12 ms | 71 ms | 66 ms | 51 ms | 4.1 KB |

## With 10,000 pages

Two processors and 2 GB of memory. The middle value of the answers; the server's time only. "Eight readers" is the pages sent a second when eight readers keep asking.

| Tool | Start | New page | Same page again | Search | Save | Eight readers | Memory |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Naiad basic 1 | 96 ms | 0.5 ms | 0.5 ms | 0.6 ms | 1.2 ms | 4,498 | 105 MB |
| Naiad basic 2 | 107 ms | 0.6 ms | 0.6 ms | 0.7 ms | 1.3 ms | 4,283 | 117 MB |
| Naiad basic 3 | 97 ms | 0.7 ms | 0.7 ms | 0.7 ms | 1.5 ms | 3,909 | 112 MB |
| Naiad basic 4 | 119 ms | 0.7 ms | 0.6 ms | 0.7 ms | 1.6 ms | 3,841 | 40 MB |
| Naiad basic 5 | 96 ms | 0.6 ms | 0.6 ms | 0.7 ms | 1.4 ms | 4,157 | 36 MB |
| Naiad live | 97 ms | 0.7 ms | 0.6 ms | 0.7 ms | 1.3 ms | 3,669 | 107 MB |
| Naiad stage 1 | 97 ms | 0.7 ms | 0.6 ms | 0.6 ms | 1.6 ms | 3,332 | 107 MB |
| Naiad, all 16 modules | 96 ms | 1 ms | 0.9 ms | 0.9 ms | 2 ms | 2,109 | 40 MB |
| SilverBullet | 214 ms | 0.6 ms | 0.3 ms | 1.1 ms | 6.2 ms | 5,750 | 16 MB |
| An Otter Wiki | 44.4 s | 566 ms | 569 ms | 436 ms | 281 ms | 4 | 305 MB |
| Gollum | 1.7 s | 652 ms | 640 ms | 463 ms | 128 ms | 2 | 316 MB |
| MediaWiki | 2.4 s | 38 ms | 26 ms | 7.8 ms | 27 ms | 56 | 212 MB |
| Folder of files + Pandoc | – | – | – | 45 ms | 0 ms | – | – |

## With 10,000 pages on a very small server

A quarter of one processor and 128 MB of memory, about what a very cheap or old machine has.

| Tool | Start | New page | Same page again | Search | Save | Eight readers | Memory |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Naiad basic 1 | 257 ms | 0.6 ms | 0.5 ms | 0.7 ms | 1.2 ms | 437 | 53 MB |
| Naiad basic 2 | 258 ms | 0.7 ms | 0.6 ms | 0.6 ms | 1.3 ms | 441 | 51 MB |
| Naiad basic 3 | 271 ms | 0.7 ms | 0.7 ms | 0.7 ms | 1.3 ms | 423 | 48 MB |
| Naiad basic 4 | 273 ms | 0.8 ms | 0.8 ms | 0.8 ms | 1.8 ms | 352 | 45 MB |
| Naiad basic 5 | 269 ms | 0.7 ms | 0.7 ms | 0.9 ms | 1.5 ms | 356 | 44 MB |
| Naiad live | 257 ms | 0.7 ms | 0.7 ms | 0.6 ms | 1.3 ms | 350 | 52 MB |
| Naiad stage 1 | 268 ms | 0.7 ms | 0.7 ms | 0.6 ms | 1.8 ms | 338 | 51 MB |
| Naiad, all 16 modules | 305 ms | 1.3 ms | 1.2 ms | 0.9 ms | 2.3 ms | 205 | 45 MB |
| SilverBullet | 799 ms | 0.3 ms | 0.3 ms | 18 ms | 40 ms | 1,190 | 13 MB |
| An Otter Wiki | 52.9 s | 2.6 s | 2.5 s | 1.9 s | 2.1 s | 1 | 115 MB |
| Gollum | 6.1 s | 2.6 s | 2.6 s | stopped | stopped | stopped | stopped |
| MediaWiki | 6.9 s | 189 ms | 106 ms | 9.6 ms | 98 ms | 5 | 184 MB |

## With a million pages (set 2)

The same kind of pages, a hundred times as many, on the same two servers. First two processors and 2 GB:

| Tool | Start | New page | Same page again | Search | Save | Eight readers | Memory |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Naiad basic 3 | 90 ms | 1 ms | 0.7 ms | 0.8 ms | 1.4 ms | 2,854 | 132 MB |
| Naiad basic 4 | 99 ms | 0.9 ms | 0.7 ms | 0.8 ms | 1.5 ms | 2,920 | 45 MB |
| Naiad live | 109 ms | 0.9 ms | 0.8 ms | 0.8 ms | 1.3 ms | 2,649 | 139 MB |
| SilverBullet | 6.4 s | 0.8 ms | 0.6 ms | not ready | 6.8 ms | 4,188 | 649 MB |
| MediaWiki | 2.4 s | 52 ms | 33 ms | 11 ms | 41 ms | 42 | 236 MB |
| Folder of files + Pandoc | – | – | – | 4.7 s | 0.1 ms | – | – |

A quarter of a processor and 128 MB:

| Tool | Start | New page | Same page again | Search | Save | Eight readers | Memory |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Naiad basic 3 | 260 ms | 0.8 ms | 0.8 ms | 1 ms | 1.8 ms | stopped | stopped |
| Naiad basic 4 | 263 ms | 0.9 ms | 0.8 ms | 0.9 ms | 1.7 ms | 298 | 51 MB |
| Naiad live | 267 ms | 0.9 ms | 0.9 ms | 0.7 ms | 1.6 ms | stopped | stopped |
| SilverBullet | – | stopped | stopped | stopped | stopped | stopped | stopped |
| MediaWiki | 6.4 s | 196 ms | 109 ms | 13 ms | stopped | stopped | stopped |

| Tool | Taking in a million pages | Search ready after a start | Pages found, one word |
| :--- | ---: | ---: | ---: |
| Naiad basic 3 | 17 min | at once | 20 of 20 |
| Naiad basic 4 | 18 min | at once | 20 of 20 |
| Naiad live | 19 min | at once | 20 of 20 |
| SilverBullet | 1 min | not in 15 min | 10 of 20 |
| MediaWiki | 24 min | at once | 20 of 20 |
| Folder of files + Pandoc | 1 min | – | 4 of 4 |

## Finding and installing

Twenty pages of the 10,000 each hold two rare words, a few words apart. "One word" searches for one of them, "two words" for both.

| Tool | One word | Two words | Taking in the pages | Size to install |
| :--- | ---: | ---: | ---: | ---: |
| Naiad basic 1 | 20/20 | 20/20 | 5.8 s | 14 MB |
| Naiad basic 2 | 20/20 | 20/20 | 5.9 s | 13 MB |
| Naiad basic 3 | 20/20 | 20/20 | 6.1 s | 13 MB |
| Naiad basic 4 | 20/20 | 20/20 | 6.9 s | 13 MB |
| Naiad basic 5 | 20/20 | 20/20 | 6.6 s | 13 MB |
| Naiad live | 20/20 | 20/20 | 8.5 s | 14 MB |
| Naiad stage 1 | 20/20 | 20/20 | 7.6 s | 15 MB |
| Naiad, all 16 modules | 20/20 | 20/20 | 8.7 s | 15 MB |
| SilverBullet | 20/20 | 20/20 | 0.3 s | 61 MB |
| An Otter Wiki | 20/20 | 0/20 | 2 s | 131 MB |
| Gollum | 20/20 | 20/20 | 1.5 s | 157 MB |
| MediaWiki | 20/20 | 20/20 | 234 s | 2,116 MB |
| Folder of files + Pandoc | 20/20 | 20/20 | 1.7 s | – |

## The tools

- **Naiad basic 1** (13153e90): The first program, reading and editing only.
- **Naiad basic 2** (c3fdd890): The same, but it keeps and shows what fuller versions write, with a smaller editor.
- **Naiad basic 3** (e3367cc9): The first sandbox. Shows ordinary Markdown pictures and right-to-left text, and limits wrong passwords.
- **Naiad basic 4** (2ab843f1): Like basic 3, but its cache is shared by all readers, so it needs less memory.
- **Naiad basic 5** (8549f7d1): Like basic 4, with the style sheet inside each page and a short version of each page (`?brief`) for slow lines. Not installed.
- **Naiad live** (99c70db5): What naiad.newpedia.net runs: also tags as categories, comments, suggestions, dated versions.
- **Naiad stage 1** (f3e807c2): Live plus references, captions, infoboxes, authorship and drafts. Not installed.
- **Naiad, all 16 modules** (fa655ac9): Basic 5 plus every module, among them undo, rename and a full list of changes. Not installed.
- **SilverBullet** (3.0.1): The browser draws the pages, so the server's time for a page is only for its text. Each new browser also copies and indexes the whole wiki, which is not timed here: 80 seconds for 6,900 pages in an earlier test.
- **An Otter Wiki** (2.28.2): No programming interface, so the benchmark fills in the edit form. Set to read `[[Page|words]]` in this order; four worker processes, one on the small server.
- **Gollum** (6.1.0): Default settings, Kramdown as its Markdown reader.
- **MediaWiki** (1.47): Official container with MariaDB 11 beside it; each of the two gets the full limit. Pages are turned into its own wikitext first (by Pandoc for the test pages), because it has no Markdown.
- **Folder of files + Pandoc** (Pandoc 3.1.3): No server. Search is grep; pages for the browser are made once by Pandoc.

## What to keep in mind

- One run on one machine: a cloud computer with four processors, no network between the test and the tools. Small differences mean nothing; a factor of two or more does.
- Each tool ran as it is installed, without a web server or cache in front. MediaWiki sites usually have one, and Naiad sends its pages uncompressed unless Caddy or the like does that for it.
- The test program itself can ask for about 6,000 pages a second, so the fastest tools may be able to do more than the table shows.
- The pages are invented words with links and tags. The middle one is 2.7 KB, the longest 49 KB. Real pages are more varied.
- "Memory" is what the program holds for itself, without the system's file cache, right after the eight readers.
- MediaWiki does not read Markdown. Its pages were converted first, so its score is for the same content, not for the same text.
- Gollum writes a link's words before the page's name, the other way round from the test pages. An Otter Wiki does too, but has a setting for it, which was used.
- "Stopped" means that the program ended or no longer answered, in most cases because it ran out of memory.
- Set 2, patrolling: the bad edits were made by the benchmark itself, so "found" means that the tool shows them, not that it recognizes them. Naiad's list of changes stops at the newest 100. Naiad has no undo button for one edit; a script saves the older text under the number of the bad version, and the server keeps what came later. SilverBullet joins edits into one version about once a minute, so the test waited between the good and the bad ones.
- Set 2, renaming: SilverBullet is missing because it renames in the browser, which this test does not use.
- Set 2, a million pages: MediaWiki's database was filled directly, because its normal import would have taken many hours. An Otter Wiki and Gollum were left out: they already need half a second or more for a page at 10,000 pages, and far more than at 300. SilverBullet answers searches while it is still building its index: after 15 minutes it found half of the pages it should.
- Set 2, a million pages on the very small server: Naiad answers one reader well, but eight at once push it over 128 MB with its usual settings. Started with `-cache 16` instead of 64 it stays at 46 MB and sends 214 pages a second. SilverBullet runs out of memory while it starts, and MediaWiki's database when the first page is saved.

## What comes next

- editing by hand: adding and captioning a picture, changing a table
- a real small computer such as a Raspberry Pi
- recognizing vandalism, with a small model working through each tool, and the cost for each accepted repair
