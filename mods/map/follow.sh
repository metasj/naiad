#!/bin/sh
# Names the articles that readers can follow on the map, as root on the server:
#   sh follow.sh Britannica "Anatomy; America + United States; Scotland"
# Writes the line "follow: ..." in the charter of a subwiki. An empty list takes it out. The map shows it within
# an hour, or at once after "systemctl restart naiad" (then some minutes later). No article is changed.
set -eu
NAME=${1:?Name the subwiki} LIST=${2-}
WIKI=${WIKI:-http://127.0.0.1:3000} DB=${DB:-/srv/naiad/wiki.db} RUN=${RUN:-runuser -u naiad -- /usr/local/bin/naiad}
TMP=$(mktemp -d); trap 'rm -rf "$TMP"' EXIT
a=$(printf %s "subwiki:$NAME" | tr ' ' _ | od -An -tx1 | tr -d ' \n' | sed 's/../%&/g')
curl -fs "$WIKI/w/$a?raw" > "$TMP/old" || { echo "There is no charter of $NAME."; exit 1; }
[ "$(head -n 1 "$TMP/old")" = "---" ] && grep -q '^kind:' "$TMP/old" || { echo "The charter of $NAME doesn't say what kind it is."; exit 1; }
LIST="$LIST" awk '
    /^---/ { bar++ }
    bar == 1 && /^follow:/ { next }
    { print }
    bar == 1 && /^kind:/ && ENVIRON["LIST"] != "" { print "follow: " ENVIRON["LIST"] }' "$TMP/old" > "$TMP/subwiki:$NAME.md"
if cmp -s "$TMP/old" "$TMP/subwiki:$NAME.md"; then echo "The charter says so already."; exit 0; fi
mkdir "$TMP/in"; mv "$TMP/subwiki:$NAME.md" "$TMP/in/"; chmod -R a+rX "$TMP"
$RUN -db "$DB" import "$TMP/in"
echo "Done. The charter as it was is in its history."
