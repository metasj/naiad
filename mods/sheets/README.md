# Tables that calculate

A cell with `` `=Price*Quarters` `` shows the result. Formulas name columns, not cells such as `B2`, and the page keeps the formula, never the result.

- In a row, `Cost` is the value in that row. `all(Cost)` is the whole column, `above(Cost)` the rows above, and `prev(Cost)` the row before. In a footer, `` `=SUM(Cost)` `` adds the whole column.
- **Functions:** SUM, AVERAGE, COUNT, COUNTA, MIN, MAX, MEDIAN, PRODUCT, with COUNTIF(S) and SUMIF(S); IF, IFS, IFERROR, IFNA, AND, OR, NOT; ABS, INT, SQRT, SIGN, ROUND, ROUNDUP, ROUNDDOWN, MOD, POWER; VLOOKUP, XLOOKUP, INDEX, MATCH; LEN, LOWER, UPPER, TRIM, LEFT, RIGHT, MID, CONCAT, TEXTJOIN, SUBSTITUTE; DATE, YEAR, MONTH, DAY. They mean what they mean in Excel.
- **Tables of their own** stand at `/d/NAME`, such as `/d/prices`. Lines at the top of the page name the type, unit or formula of each column. `![[d:prices|where=Year > 1790|sort=-Price|rows=10]]` shows a part of one on another page.
- Readers can try other numbers in a table. The rest is worked out again by the server, and nothing is saved. A button gives the table as CSV.

[FORMAT.md](../../FORMAT.md) has the full rules, under "Tables". They may still change in detail. Working out formulas can take long, so the module `guard` does it in a second process with limits. In a table with too much to work out, formulas show as they are written. Without the module they always do.
