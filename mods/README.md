# Modules

Naiad Light reads and edits Markdown pages. Everything else is a module: the file `mod_NAME.go` and this folder's `NAME/`. A module can be left out, and none may need another. The one exception is `batch`, which drafts edits from the suggestions in `notes`; its file `needs` tells `build.sh` so.

    sh build.sh                 # with every module that is here
    sh build.sh refs images     # only these
    sh build.sh light           # Naiad Light, no modules
    sh build.sh spring          # a flavor by name; build.sh lists its modules
    sh build.sh stream join     # a flavor and one more

**In Go**, `mod_NAME.go` starts with `//go:build !no_NAME` and calls `register(Module{Name: "NAME", ...})` in `init`. The hooks are listed in `modules.go` (including `CSP` for permitted `Content-Security-Policy` additions such as `media-src`, `worker-src`, and `'wasm-unsafe-eval'`). A module keeps its data in tables of its own, so leaving it out leaves the pages alone. It can also replace `embedImage`, `sendImage`, `merge`, `pick`, `newest`, `signed` or `laidOut`.

**In `mods/NAME/`**, all optional:

- `editor.js` is bundled into the editor and fills in `ed/hooks.js`. `ed/popup.js` has the small dialog.
- `editor.css` is imported by `editor.js`.
- `style.css` and `page.js` are added to every page.
- `*.html` holds whole pages (`{{define "NAME.html"}}`) and pieces for the slots `sections` and `nav` (top line), `top`, `after`, `footer` and `end` (a page), `edit` and `save` (the editor), `login` (the sign-in page), `history`, `recent`, and `foot` (every page), as in `{{define "NAME/nav"}}`. A page defined under a basic name, such as `history.html`, takes its place.
