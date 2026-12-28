#!/bin/sh
# Shows short entries together, as root on the server:  sh turn-on.sh Britannica 200
# Adds the line "definitions under: 200 words" to the charter of a subwiki. "sh turn-on.sh Britannica 0" takes
# it out again, and every entry stands alone as before. The new view starts within an hour, or at once after
# "systemctl restart naiad" (then about a minute later). No entry is changed.
set -eu
NAME=${1:?Name the subwiki} WORDS=${2:-200}
WIKI=${WIKI:-http://127.0.0.1:3000} DB=${DB:-/srv/naiad/wiki.db} RUN=${RUN:-runuser -u naiad -- /usr/local/bin/naiad}
case $WORDS in *[!0-9]* | "") echo "Give the number of words, such as 200."; exit 1 ;; esac
TMP=$(mktemp -d); trap 'rm -rf "$TMP"' EXIT
a=$(printf %s "subwiki:$NAME" | tr ' ' _ | od -An -tx1 | tr -d ' \n' | sed 's/../%&/g')
curl -fs "$WIKI/w/$a?raw" > "$TMP/old" || { echo "There is no charter of $NAME."; exit 1; }
[ "$(head -n 1 "$TMP/old")" = "---" ] && grep -q '^kind: source' "$TMP/old" || { echo "$NAME doesn't hold published texts (kind: source)."; exit 1; }
awk -v n="$WORDS" '
    /^---/ { bar++ }
    bar == 1 && /^definitions under:/ { next }
    { print }
    bar == 1 && /^kind: source/ && n > 0 { print "definitions under: " n " words" }' "$TMP/old" > "$TMP/subwiki:$NAME.md"
if cmp -s "$TMP/old" "$TMP/subwiki:$NAME.md"; then echo "The charter says so already."; exit 0; fi
mkdir "$TMP/in"; mv "$TMP/subwiki:$NAME.md" "$TMP/in/"; chmod -R a+rX "$TMP"
$RUN -db "$DB" import "$TMP/in"
echo "Done. The charter as it was is in its history."
