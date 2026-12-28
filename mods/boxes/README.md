# Infoboxes and navigation boxes

Boxes are data, edited as a form:

    > [!infobox] Plough
    > image: ![[plough.jpg]]
    > caption: A swing plough
    > ## Use
    > Used for: [[Tillage]]

This is how Obsidian writes callouts, so a box stays readable there: a kind that it does not know looks like its `note`, with the title. An `[!infobox]` with headings and tables inside, as some themes for Obsidian have it, is left as a quotation. The box ends with the first line that has no `>`. The title, `image` and `caption` go to the top, `## Words` is a heading inside the box, and a line without a value is not shown. All infoboxes share one layout. A navigation box is written the same way with `> [!navbox] Crops of Europe`, on any ordinary page, such as Crops of Europe. `![[Crops of Europe]]`, alone on its line, shows it on other pages, also after that page was renamed. A page without a box gives a link.

The older form, from a line `:::infobox` to a line `:::` with `title:` inside, is still read, and becomes the new one when the box is saved in the editor.

Without this module, the lines of a box show as plain text.
