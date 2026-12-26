# The same subject in other languages

Needs `subwikis`. Every page shows at its top where its subject has a page in another language, and one click leads there.

Two things make this work, both in the page itself:

- **The title** has the code of its language first: `Encyclopédie/fr/Musique` is the page *Musique*, in French, of the subwiki Encyclopédie. A page without a code is in English.
- **One line** names the English subject: `English: [[Music]]`. A page about two subjects has two such lines. A link to a section, `English: [[Mortar#Slaking]]`, takes the reader there, but the page then does not count as the counterpart of Mortar.

The English page then lists all pages that name it, whatever their language, and they list it and each other. Nothing has to be written on the English page. If a redirect has the named title, its target lists the page too. If there is no English page of that name yet, the address `/w/Fish_trap` still lists the pages in other languages that name it.

The list is kept in the table `named`. At every start the wiki looks at the pages that were added since the last one, so it does not matter which program loaded them.
