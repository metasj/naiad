# Citations

`[@eb3, 4:308]` cites volume 4, page 308 of the source `eb3`. The source is described once, on the page `d/source/eb3`, and a text adds only what differs: volume and page. The notation is [Pandoc's](https://pandoc.org/MANUAL.html#citation-syntax), so Pandoc and Quarto read it too.

- `[@darwin1859, 12-14]` without volumes, `[@eb3, 4:308, 5:2]` two volumes, `[@eb3, 4:308; @eb1, 2:45]` two sources, `[@eb3]` the whole source.
- `vol. 4, p. 308` is read as `4:308`. Words such as `chap. 3` are shown as they are.
- A key without a page stays as it is written.

**In a text** it becomes a number, in one list with the footnotes `[^name]`. If a text cites several places in one source, the list has the source once and the places below it as 1.1, 1.2. The idea is from Wikimedia's [sub-referencing](https://meta.wikimedia.org/wiki/WMDE_Technical_Wishes/Sub-referencing).

**On the first line of an article** it says where the article comes from. With the module `sources` it is shown as the line above the title.

**The page of a source**, `d/source/eb3`:

    ---
    work: "Britannica/Encyclopædia Britannica, third edition"
    ---
    # Encyclopædia Britannica, third edition

    Encyclopædia Britannica, third edition. Edinburgh, 1788-1797. 18 volumes.

    | Volume | Published | Page images |
    | --- | --- | --- |
    | 4 | 1797 | https://digital.nls.uk/{1=189156734+12 97=189157910} |

- The first paragraph is what the list of references shows. For most sources it is all that is needed.
- `work:` names the article about the work, for the line above titles.
- `Page images` is an address, or the title of a page in this wiki, with `{}` for the number of the page. `{1=100 97=300}` says that page 1 is image 100 and page 97 is image 300, with the pages between counted on. `+12` counts in steps of 12.
- `What links here` on this page lists the texts that cite the source.

**Older notes.** `naiad short-notes [SUBWIKI]` writes the long notes above articles as citations, for all works that have a page `d/source/KEY` with `work:`. It changes a page only if the short note leads to the same images and keeps all other words. Run it on a copy first.
