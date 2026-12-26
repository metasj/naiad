# What every Naiad keeps to

Basic Naiad is the smallest program for a Naiad wiki. Fuller ones add tags as categories, infoboxes, drafts, comments and more. These rules let any of them open what another wrote.

**Pages** are Markdown. Lines between `---` at the top hold tags and other details. Links are `[[Page|words]]`, images `![[name.jpg|440|right]]` (or `![words](name.jpg)`) with an italic caption below, references `[^name]`.

**Leave alone what you don't know.** A program shows unknown syntax as readable text: a `:::infobox` block as its lines, `![[nav:Tools]]` as a link, extra parts after an image's width not at all. A save changes only what the editor changed. Two things are always tidied: line ends become `\n`, and a page ends with one.

**The wiki file** is SQLite. A program adds its own tables or columns, never changes the meaning of the basic ones in `store.go`, and ignores the rest. Data it derives from the text (links, tags, who wrote what) it can work out again, because another program may have saved in between.

**For tools**, the address of a page with `?raw` gives the text, and its version in `ETag`. `PUT` with `If-Match` saves it. Edits of the same version are merged, or refused with 409; nothing is overwritten unseen. With `?brief` it gives four lines: title, first line of the text, last change, source; the last may be empty, and fuller versions may add lines after them.
