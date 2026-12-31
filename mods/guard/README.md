# guard

Stronger guards for a wiki where strangers can open accounts. Without it, Naiad refuses to lay out a page that would take much work, and takes requests of up to 8 MB.

- Pages above 100 KB, and tables, formulas or markup that take much work, are laid out by a second process with its own limits on time and memory, one at a time. Finished layouts are kept until the wiki changes. If the process fails, readers get a link to the plain text. On Linux the system keeps those limits; on a Mac and on Windows the process watches itself, which is less strict.
- Texts above 1 MB wait on disk until all of them is here, a few for each account, so that slow connections hold up nobody else.

`sheets` needs it, because working out formulas can take long. A module says with `Heavy` which texts go to the second process.
