# Comments in the reader's language

Needs `notes`. A reader picks a language above the comments. Each comment then shows in it, marked as a machine translation or as corrected by an editor, with the original one click away. Without a choice, comments stay as they were written. Twelve languages are in `tongues.json`; a language more is one more line there, and its name in `translator.py`.

- **On first read.** A translation is made when someone first has the comment open in that language, and is then kept in the wiki file. Only the page's script asks for it, so a crawler sets nothing to work.
- **While the page is open,** new comments and finished translations come in every two seconds, and every fifteen after some quiet minutes. Half-written comments are left alone.
- **To correct one,** use the pencil below it. Every version stays, an earlier one can be used again, and corrections are in recent changes. A moderator can hide a version. A machine never writes over an editor.
- **Closed comments** show the translations they have, but no new ones are made.

The wiki does no translating. It keeps a list of what readers wait for, and `translator.py` fetches from it, on any machine that can reach the wiki:

    naiad -db wiki.db user Translator && naiad -db wiki.db translator Translator && naiad -db wiki.db token Translator
    NAIAD_TOKEN=... python3 translator.py https://wiki.example.org translategemma-4b-it.Q4_K_M.gguf

Without a helper, readers see the originals and can translate by hand. `GET /s/talk/wanted` (helpers only, waits up to 25 seconds) gives `{"note","to","from","page","text"}`; the answer goes to `POST /s/talk/NOTE` with `lang`, `from`, `model` and `text`. Any other translation program can do the same. A comment is offered three times, 90 seconds apart, and at most 500 wait at once.

**On a Mac,** `sh translator.sh install WIKI SERVER` fetches Python, the libraries and the models into its own folder, gets a token over ssh with `account.sh`, and starts the program at sign-in; `status`, `pause`, `resume` and `remove` do what they say. The models take memory only while there is work, and are given up after ten quiet minutes, when the program starts itself afresh.
