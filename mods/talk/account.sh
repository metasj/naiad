#!/bin/sh
# On the wiki's server, as root: makes the account "Translator" a helper that translates comments, and prints a token for it.
# translator.sh calls this over ssh.
set -eu
n() { cd /srv/naiad; runuser -u naiad -- /usr/local/bin/naiad -db /srv/naiad/wiki.db "$@" </dev/null; }
n -h 2>&1 | grep -q "translator NAME" || { echo "The wiki's program has no translated comments yet. Install the update first." >&2; exit 1; }
if ! n token Translator >/dev/null 2>&1; then n user Translator >/dev/null; fi
n translator Translator >/dev/null 2>&1 || true # it may be one already; the next line would show a real fault
n token Translator
