#!/bin/sh
# Update the program, then move the wiki's texts into subwikis, as root:
#   sh mods/subwikis/install.sh wiki.example.org FOLDER
# FOLDER holds charters/ and the sorted versions, *.jsonl.gz. Charters that the wiki has stay as they are.
# Safe to repeat: what is already there is skipped. If moving fails, the wiki goes back to how it was.
set -eu
ADDRESS=${1:?Give the address and the folder with the charters}
FROM=$(cd "${2:?Give the address and the folder with the charters}" && pwd)
HERE=$(cd "$(dirname "$0")/../.." && pwd)
DB=/srv/naiad/wiki.db
SIZE=$(du -k "$DB" | cut -f1)
FREE=$(df -Pk /srv/naiad | awk 'NR==2 {print $4}')
[ "$FREE" -gt $((SIZE * 4 + 200000)) ] || { echo "Only $((FREE / 1024)) MB free; $((SIZE / 256 + 200)) MB is needed. Nothing was changed."; exit 1; }
gzip -t "$FROM"/*.jsonl.gz
sh "$HERE/deploy/update.sh" "$ADDRESS"
cd /srv/naiad
WORK=$(mktemp -d /srv/naiad/moving-XXXXXX)
trap 'rm -rf "$WORK"' EXIT
mkdir "$WORK/charters"
for f in "$FROM"/charters/*.md; do
    n=$(basename "$f" .md)
    curl -fs -o /dev/null "http://127.0.0.1:3000/w/$(printf %s "$n" | tr ' ' _)?raw" || cp "$f" "$WORK/charters/"
done
cp "$FROM"/*.jsonl.gz "$WORK/"
chown -R naiad: "$WORK"
KEEP=/srv/naiad/backup/before-subwikis-$(date +%Y%m%d-%H%M%S).db
wiki() { runuser -u naiad -- /usr/local/bin/naiad -db "$DB" "$@"; }
systemctl stop naiad
wiki backup "$KEEP" || { systemctl start naiad; echo "No backup could be made, so nothing was moved."; exit 1; }
echo "Moving the texts. This takes a few minutes, and the wiki is off meanwhile."
if wiki import "$WORK/charters" && wiki subwikis "$WORK"/*.jsonl.gz; then
    systemctl start naiad
    echo "Done. The wiki as it was before the move is in $KEEP"
else
    rm -f "$DB-wal" "$DB-shm"
    install -o naiad -g naiad -m 644 "$KEEP" "$DB"
    systemctl start naiad
    echo "Moving failed. The wiki is back as it was before the move."
    exit 1
fi
