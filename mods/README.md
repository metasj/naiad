# Modules

Naiad Light reads and edits Markdown pages. Everything else is a module: the file `mod_NAME.go` and this folder's `NAME/`. A module can be left out. If it can't work without another, its file `needs` names that one, and `build.sh` adds it: `images` and `video` need `uploads`, `batch` needs `notes`, `sheets` needs `guard`, and so on.

    sh build.sh                 # with every module that is here
    sh build.sh refs images     # only these
    sh build.sh light           # Naiad Light, no modules
    sh build.sh spring          # a flavor by name; build.sh lists its modules
    sh build.sh stream join     # a flavor and one more

**In Go**, `mod_NAME.go` starts with `//go:build !no_NAME` and calls `register(Module{Name: "NAME", ...})` in `init`. The hooks are listed in `modules.go` (including `CSP` for permitted `Content-Security-Policy` additions such as `media-src`, `worker-src`, and `'wasm-unsafe-eval'`). A module keeps its data in tables of its own, so leaving it out leaves the pages alone. It can also take the place of a part of the core, such as `embedImage`, `merge` or `laidOut`: the full list stands below "Things a module can do in place of the basic version" in `modules.go`.

**What a module says about itself.** The core and the other modules don't know its name or its addresses. It fills in:

- `Sends`: what each address takes that isn't a GET. `Shown`: readers see it at once. `Checked`: a page's text, or something only reviewers see. `Quiet`: nobody else sees it. `File` and `Piece`: a file, and a further piece of it. `Sign`: signing in and out. The modules that limit new, held or blocked accounts ask `sentTo` and need no change for a new address. An address that isn't described counts as `Shown`, the strictest kind, and `TestSends` fails.
- `Pages`: its special pages at `/s/NAME`, with the group and the place where `/s/`, `/s/tasks` and `/s/home` list them.
- `Flags`: its settings for the command line, and `Commands` with `Usage`: its commands.
- `Heavy`: whether a text takes much work, so that the module `guard` has a second process lay it out.
- `Index`: what it reads from the current text of a page. It has to give the same result when a page is read twice. Pages that Light saved in between are read when the wiki is opened.

A module that takes text by another way than a save must ask the limits itself, as `Guard` sees only the address. If others see the text before it is saved, ask the hook `Typing` of every module, as `live` does.

**One owner.** Each of the variables in `modules.go` that replace a part of the core, such as `embedImage`, `merge` or `pick`, belongs to one module. If a second one needs the same, make it a hook that all modules can fill in.

**Clean merges.** The core here is Light's core with hooks. Keep its functions as they are in Light, and put what Spring needs beside them, in a hook and a module. Then a fix made in Light arrives by a merge and isn't written twice.

**Light, Spring and the rest.** What Spring adds to a page must stay readable in Light: write it down in `FORMAT.md` first, and add a case to the wiki in `testdata/` if every version has to cope with it. Something moves from a module into Light only if Light would otherwise lose or misread what others wrote.

**In `mods/NAME/`**, all optional:

- `editor.js` is bundled into the editor and fills in `ed/hooks.js`. `ed/popup.js` has the small dialog.
- `editor.css` is imported by `editor.js`.
- `style.css` and `page.js` are added to every page.
- `*.html` holds whole pages (`{{define "NAME.html"}}`) and pieces for the slots `sections` and `nav` (top line), `top`, `after`, `footer` and `end` (a page), `edit` and `save` (the editor), `login` (the sign-in page), `history`, `recent`, and `foot` (every page), as in `{{define "NAME/nav"}}`. A page defined under a basic name, such as `history.html`, takes its place.
