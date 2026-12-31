# Tables that sort

Ordinary Markdown tables, easier to read:

- A click on a heading sorts by that column, and Shift with a click adds a second one. It knows numbers with units, years, dates and blanks, keeps rows such as Total at their place, and leaves tables alone that can't be sorted.
- Headings stay in sight in a long table, a wide one can be scrolled, and long ones have a field that filters their rows.
- A second divider row `| --- | --- |` starts a footer, which is not sorted.
- A cell `^` is joined to the one above it, and `<` to the one on its left. Write `\^` or `\<` for the signs themselves.

Nothing of this changes the page. Without the module, and without JavaScript, it is a plain table, where `^` and `<` stand as they are written. Formulas are the module [sheets](../sheets/README.md).
