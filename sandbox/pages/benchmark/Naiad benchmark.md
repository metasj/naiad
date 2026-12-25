# Naiad benchmark

How well do wiki tools do the everyday work of a wiki, and what do they need for it? This is set 1, run on 2026-12-25. The tests that need only a screen are on [[Benchmark]], and you can score any device or program with them yourself.

A high score on one table does not make a tool the best one. The tools differ in purpose, and set 1 leaves out most of what people use the larger ones for.

## What a reader sees

26 things to check on nine short pages: headings, tables, pictures, links, five writing systems, unknown markup, and a trail of links to follow. Each is judged in a real browser. The [[Benchmark score sheet]] lists them.

| Tool | Score | Missed |
| :--- | ---: | ---: |
| Naiad basic 1 | 23 of 26 | 17, 21, 23 |
| Naiad basic 2 | 24 of 26 | 17, 21 |
| Naiad live | 23 of 26 | 17, 21, 23 |
| Naiad stage 1 | 24 of 26 | 17, 21 |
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
| Naiad live | yes | yes | both kept | second told | 100 | 0.1 s |
| Naiad stage 1 | yes | yes | both kept | second told | 100 | 0.1 s |
| SilverBullet | yes | yes | second told | second told | 100 | 0.7 s |
| An Otter Wiki | yes | yes | second told | second told | 100 | 21.5 s |
| Gollum | yes | yes | second told | second told | 100 | 16.9 s |
| MediaWiki | yes | yes | both kept | second told | 100 | 3.9 s |
| Folder of files + Pandoc | yes | no | second told | second told | 100 | under 0.1 s |

## How long a reader waits

From asking for the page to seeing its text, in the same browser. "Poor line" imitates a slow phone: 50 KB a second, 0.3 s delay, a processor six times slower. "Sent" is what the first visit downloads.

| Tool | First visit | Next visit | Poor line, first | Poor line, next | Long page | Sent |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: |
| Naiad basic 1 | 24 ms | 23 ms | 430 ms | 472 ms | 46 ms | 5 KB |
| Naiad basic 2 | 22 ms | 17 ms | 422 ms | 441 ms | 155 ms | 5 KB |
| Naiad live | 23 ms | 15 ms | 416 ms | 431 ms | 32 ms | 10 KB |
| Naiad stage 1 | 17 ms | 15 ms | 412 ms | 424 ms | 155 ms | 14 KB |
| SilverBullet | 669 ms | 636 ms | 25.0 s | 3.8 s | 721 ms | 1,349 KB |
| An Otter Wiki | 88 ms | 89 ms | 3.3 s | 1.9 s | 384 ms | 1,172 KB |
| Gollum | 154 ms | 157 ms | over 60 s | 3.8 s | 2.4 s | 3,608 KB |
| MediaWiki | 70 ms | 40 ms | 510 ms | 560 ms | 1.7 s | 186 KB |
| Folder of files + Pandoc | 20 ms | 12 ms | 71 ms | 66 ms | 51 ms | 4.1 KB |

## With 10,000 pages

Two processors and 2 GB of memory. The middle value of the answers; the server's time only. "Eight readers" is the pages sent a second when eight readers keep asking.

| Tool | Start | New page | Same page again | Search | Save | Eight readers | Memory |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Naiad basic 1 | 106 ms | 0.5 ms | 0.5 ms | 0.5 ms | 1.2 ms | 4,560 | 108 MB |
| Naiad basic 2 | 106 ms | 0.5 ms | 0.5 ms | 0.6 ms | 1.3 ms | 4,523 | 106 MB |
| Naiad live | 126 ms | 0.6 ms | 0.6 ms | 0.7 ms | 1.2 ms | 3,716 | 116 MB |
| Naiad stage 1 | 97 ms | 0.7 ms | 0.6 ms | 0.6 ms | 1.5 ms | 3,408 | 117 MB |
| SilverBullet | 214 ms | 0.6 ms | 0.3 ms | 2.1 ms | 6.4 ms | 5,779 | 16 MB |
| An Otter Wiki | 43.8 s | 561 ms | 561 ms | 437 ms | 312 ms | 4 | 298 MB |
| Gollum | 1.6 s | 1.4 s | 1.4 s | 438 ms | 134 ms | 1 | 291 MB |
| MediaWiki | 2.9 s | 46 ms | 34 ms | 10 ms | 29 ms | 46 | 215 MB |
| Folder of files + Pandoc | – | – | – | 42 ms | 0 ms | – | – |

## With 10,000 pages on a very small server

A quarter of one processor and 128 MB of memory, about what a very cheap or old machine has.

| Tool | Start | New page | Same page again | Search | Save | Eight readers | Memory |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Naiad basic 1 | 266 ms | 0.5 ms | 0.5 ms | 0.6 ms | 1.3 ms | 434 | 51 MB |
| Naiad basic 2 | 258 ms | 0.6 ms | 0.6 ms | 0.6 ms | 1.2 ms | 478 | 52 MB |
| Naiad live | 255 ms | 0.7 ms | 0.6 ms | 0.6 ms | 1.3 ms | 388 | 52 MB |
| Naiad stage 1 | 267 ms | 0.7 ms | 0.7 ms | 0.7 ms | 1.7 ms | 354 | 49 MB |
| SilverBullet | 580 ms | 0.5 ms | 0.3 ms | 1.3 ms | 39 ms | 1,101 | 14 MB |
| An Otter Wiki | 53.6 s | 2.5 s | 2.6 s | 1.9 s | 2.3 s | 1 | 117 MB |
| Gollum | 6.6 s | 3.7 s | 3.6 s | stopped | stopped | stopped | stopped |
| MediaWiki | 8.7 s | 198 ms | 152 ms | 12 ms | 102 ms | 5 | 175 MB |

## Finding and installing

Twenty pages of the 10,000 each hold two rare words, a few words apart. "One word" searches for one of them, "two words" for both.

| Tool | One word | Two words | Taking in the pages | Size to install |
| :--- | ---: | ---: | ---: | ---: |
| Naiad basic 1 | 20/20 | 20/20 | 5.7 s | 14 MB |
| Naiad basic 2 | 20/20 | 20/20 | 6.5 s | 13 MB |
| Naiad live | 20/20 | 20/20 | 8.2 s | 14 MB |
| Naiad stage 1 | 20/20 | 20/20 | 7.5 s | 15 MB |
| SilverBullet | 20/20 | 20/20 | 0.8 s | 61 MB |
| An Otter Wiki | 20/20 | 0/20 | 1.4 s | 131 MB |
| Gollum | 20/20 | 20/20 | 1.4 s | 157 MB |
| MediaWiki | 20/20 | 20/20 | 226 s | 2,116 MB |
| Folder of files + Pandoc | 20/20 | 20/20 | 1.5 s | – |

## The tools

- **Naiad basic 1** (13153e90): The first program, reading and editing only.
- **Naiad basic 2** (c3fdd890): The same, but it keeps and shows what fuller versions write, with a smaller editor. Meant for the first sandbox.
- **Naiad live** (99c70db5): What naiad.newpedia.net runs: also tags as categories, comments, suggestions, dated versions.
- **Naiad stage 1** (f3e807c2): Live plus references, captions, infoboxes, authorship and drafts. Not installed.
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

## What comes next

Set 1 tests the tools' side of repairs, reviewing, finding and reading. Wiki First Exam tests how well models do such work. Candidates for set 2:

- a stream of edits with some vandalism in it, to be found and undone
- a page renamed, with every link to it still working
- adding and captioning a picture, and editing a table, by hand in the editor
- the same tests at 1 million pages, and on a real small computer such as a Raspberry Pi
- a small model doing the repairs through each tool, with the cost for each accepted repair
