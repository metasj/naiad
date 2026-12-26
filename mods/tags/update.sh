#!/bin/sh
# Called by deploy/update.sh once the new program answers: adds the pages in mods/tags/pages that the wiki
# doesn't have. A page that is there stays as it is, and one that was added before and deleted stays away.
set -eu
FROM=$(cd "$(dirname "$0")" && pwd)/pages; DONE=/srv/naiad/pages-added.txt
[ -d "$FROM" ] || exit 0
NEW=$(mktemp -d); trap 'rm -rf "$NEW"' EXIT
touch "$DONE"
(cd "$FROM" && find . -name '*.md' | sed 's|^\./||') | while IFS= read -r f; do
    grep -qxF "$f" "$DONE" && continue
    at=$(printf %s "${f%.md}" | sed 's/ /_/g')
    code=$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:3000/w/$at?raw")
    [ "$code" = 404 ] || continue
    mkdir -p "$NEW/$(dirname "$f")"; cp "$FROM/$f" "$NEW/$f"
done
LIST=$(cd "$NEW" && find . -name '*.md' | sed 's|^\./||')
[ -n "$LIST" ] || { echo "The pages about tags and imports are there already."; exit 0; }
chmod -R a+rX "$NEW"
echo "Adding the pages about tags and imports"
runuser -u naiad -- /usr/local/bin/naiad -db /srv/naiad/wiki.db import "$NEW" || { echo "They could not be added. The program works without them; run this update again to retry."; exit 0; }
printf '%s\n' "$LIST" >> "$DONE"
