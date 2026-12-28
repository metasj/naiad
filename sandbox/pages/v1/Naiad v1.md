---
tags: [naiad]
---
# Naiad v1

Naiad Light, called basic until 26 December 2026: the smallest program that reads and writes a Naiad wiki. It is kept up to date, and fuller versions build on it. This page describes the release of 28 December 2026. The tables were measured with basic-5, two days older; the server has 1,866 lines of code now, and in a small test it was as fast as before.

## What it does

- Shows a page's text, links, tables and pictures in place while you edit, with a button for the Markdown itself
- Completes titles after `[[` and marks links to pages that don't exist yet
- Keeps every version of a page, and joins edits that two people make at the same time
- Searches all pages, lists recent changes, and shows what links to a page
- Shows references, tables, task lists and pictures with captions, and text that runs from right to left
- Has accounts, and tokens for tools and agents. After ten wrong passwords an address has to wait
- Deletes softly: an admin can bring a page back
- Imports and exports a folder of Markdown files
- Gives a page in four short lines for slow lines and small screens: add `?brief` to its address

## What it leaves to fuller versions

Tags as categories, comments and suggestions, dated history, infoboxes and navigation boxes, picture upload, drafts, colors that show who wrote what, undoing one edit, renaming a page with its history, a list of every edit. No version has math, comparing two versions side by side, or links between wikis yet.

Version 1 keeps what those versions write. It shows an infobox as plain lines and changes nothing you didn't edit. In a test on 25 December 2026, 200 encyclopedia pages opened in the editor gave back exactly the same text.

## What it needs

On this wiki's 161,184 pages. One machine, two processors for the server, middle values, without the network.

| | basic-4 | **basic-5** |
| --- | ---: | ---: |
| Lines of code, server | 1,380 | **1,438** |
| Program, one file | 13.4 MB | **13.4 MB** |
| Memory, just started | 16 MB | **14 MB** |
| Memory, one reader | 38 MB | **37 MB** |
| Memory, eight readers at once | up to 57 MB | **up to 55 MB** |
| Open a page | 0.5 ms | **0.5 ms** |
| Open [[Scotland]], 1.3 MB | 22 ms | **23 ms** |
| Search | 4.6 ms | **4.9 ms** |
| Save a page | 0.8 ms | **0.8 ms** |
| First page on a slow line, until it shows | 1.5 s | **1.2 s** |
| Next page on a slow line | 0.4 s | **0.4 s** |

*Measured twice on 26 December 2026. The slow line takes 0.3 seconds for each question and carries 50 KB a second; it was tried with a small wiki.*

The releases before it, measured a day earlier in a slightly different way, so compare them only with each other:

| | basic-1 | basic-2 | basic-3 | basic-4 |
| --- | ---: | ---: | ---: | ---: |
| Lines of code, server | 1,280 | 1,309 | 1,373 | 1,380 |
| Program, one file | 13.6 MB | 13.4 MB | 13.4 MB | 13.4 MB |
| Editor to download, compressed | 204 KB | 139 KB | 140 KB | 140 KB |
| Memory, just started | 18 MB | 18 MB | 18 MB | 18 MB |
| Memory, one reader | 50 MB | 50 MB | 50 MB | 37 MB |
| Memory, eight readers at once | up to 169 MB | up to 150 MB | up to 135 MB | up to 54 MB |
| Open a page | 0.9 ms | 0.8 ms | 0.9 ms | 1.0 ms |
| Open [[Scotland]], 1.3 MB | 26 ms | 25 ms | 24 ms | 25 ms |
| Search | 6.7 ms | 6.9 ms | 6.6 ms | 8.0 ms |
| Save a page | 0.8 ms | 0.8 ms | 0.8 ms | 0.8 ms |
| Pages a second, eight readers | 1,480 | 1,550 | 1,480 | 1,470 |

*Measured twice on 25 December 2026. Differences of a few tenths of a millisecond mean nothing.*

## Compared with other Naiads

All four ran on this wiki's 161,181 pages, on one machine, one request at a time. Times are what the server needs, without the network.

| | basic-2 | First basic (basic-1) | Live wiki (99c70db5) | All ten modules |
| --- | ---: | ---: | ---: | ---: |
| Open a page | 1.0 ms | 1.0 ms | 1.1 ms | 1.2 ms |
| Open [[Scotland]], 1.3 MB | 24 ms | 27 ms | 25 ms | 34 ms |
| Search | 11 ms | 10 ms | 14 ms | 10 ms |
| Save a page | 0.8 ms | 0.9 ms | 0.9 ms | 1.0 ms |
| Memory in use | 45 MB | 42 MB | 43 MB | 46 MB |
| Program | 13.4 MB | 13.6 MB | 13.7 MB | 14.7 MB |
| Lines of code | 1,600 | 1,600 | 3,300 | 5,600 |

*Basic-3 to basic-5 came later and were not timed here. Middle value of 200 pages, 9 searches and 100 saves. Differences of a few tenths of a millisecond, or a few MB, mean nothing.*

So the versions are about equally fast. What a fuller one costs is code to look after.

## Compared with MediaWiki

An earlier build of Naiad and MediaWiki 1.47.1 with MariaDB, each with about 1.08 million pages on the same machine with four processors. MediaWiki had its default settings and no extra caching server.

| | Naiad | MediaWiki |
| --- | ---: | ---: |
| Open a page the first time | 0.9 ms | 39 ms |
| Open it again | 0.5 ms | 26 ms |
| Search | 10 to 17 ms | 79 to 119 ms |
| Search for very common words | 25 to 42 ms | 2,600 to 2,900 ms |
| Save a page | 1.8 ms | 51 ms |

## Which tool for what

| Tool | Best at | Where v1 differs |
| --- | --- | --- |
| MediaWiki | large communities, templates, extensions | v1 has none of these, and is much smaller and faster |
| SilverBullet | personal notes with queries and scripts | v1 has no scripts. SilverBullet copies all notes to each browser, which took 202 seconds with 17,895 pages; v1 sends one page |
| [[Federated Wiki]] | many authors, each with their own copy | v1 is one shared wiki |
| Obsidian | notes on your own computer | v1 runs on a server and is edited in the browser. Both use Markdown files and `[[links]]` |

SilverBullet was measured for this comparison. Federated Wiki and Obsidian were not.

## Small devices

A page like [[Agriculture]] is about 5 KB to download, compressed, with its styles. Reading needs no script. The editor is 136 KB more and loads only when you edit. This server gives all sandboxes together 300 MB of memory; one version starts with about 15 MB. Exported pages open in anything that shows Markdown.

[[Naiad benchmark]] compares Naiad with SilverBullet, An Otter Wiki, Gollum, MediaWiki and a plain folder of files, also on a very small server. [[Benchmark]] lets you score any device or program yourself. There, basic-3 and later releases show all 26 things a reader should see. Basic-2 missed two of them.

## Changes

**28 December 2026**

- Saving finds a page whatever the capitals in its address, so no second page is made beside it
- Links work for titles with `?`, `%` or `#`, such as [[What is a wiki?]]
- A hidden version is never used to join two edits
- Large texts that arrive slowly no longer keep others waiting
- Imported files follow the same rules as saved pages; what is left out is named
- After signing in you only go to pages of this wiki, and wrong passwords are counted by the address that the web server saw

**26 December 2026, evening**

- The name is Naiad Light
- Very long or costly pages are laid out one at a time beside the others, with a limit on time and memory

**basic-5, 26 December 2026**

- The styles come inside the page, so the first page on a slow line shows 0.3 seconds sooner. Later pages are about 1 KB larger
- `?brief` after a page's address gives its title, first line, last change and source, in 200 to 500 bytes. Try [Wheat](/w/Wheat?brief)
- First lines in search results have no gaps before commas

**basic-4, 25 December 2026**

- Eight readers at once need 55 MB of memory instead of 163 MB (161,184 pages), at the same speed

**basic-3, 25 December 2026**

- Pictures written the ordinary Markdown way, `![words](name.jpg)`, are shown
- Arabic, Hebrew and other text that runs from right to left starts at the right
- Ten wrong passwords from one address, and it has to wait up to 15 minutes

**basic-2, 25 December 2026**

- Keeps references, infoboxes and picture settings made by fuller versions
- Editor a third smaller: 136 KB instead of 201 KB
- Links inside tables work when they have their own words
- Tags are found whatever their capitals

**basic-1, 25 December 2026**

- First version: reading, visual editing, history, search, accounts

## More

[[Naiad v1 readme]]: how to run it
