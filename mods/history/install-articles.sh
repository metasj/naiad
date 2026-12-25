#!/bin/sh
# Update the program, then load a history file and its pictures into the running wiki, as root:
#   sh mods/history/install-articles.sh wiki.example.org FOLDER
# FOLDER holds history.jsonl.gz and files/. Pages, edits and suggestions already in the wiki stay.
# Safe to repeat: what is already there is skipped. If loading fails, the wiki goes back to how it was.
set -eu
ADDRESS=${1:?Give the address and the folder with the articles}
FROM=$(cd "${2:?Give the address and the folder with the articles}" && pwd)
HERE=$(cd "$(dirname "$0")/../.." && pwd)
DB=/srv/naiad/wiki.db
FREE=$(df -Pk /srv/naiad | awk 'NR==2 {print $4}')
[ "$FREE" -gt 3000000 ] || { echo "Only $((FREE / 1024)) MB free; 3 GB is needed. Nothing was changed."; exit 1; }
gzip -t "$FROM/history.jsonl.gz"
sh "$HERE/deploy/update.sh" "$ADDRESS"
cd /srv/naiad
KEEP=/srv/naiad/backup/before-articles-$(date +%Y%m%d-%H%M%S).db
wiki() { runuser -u naiad -- /usr/local/bin/naiad -db "$DB" "$@"; }
systemctl stop naiad
wiki backup "$KEEP" || { systemctl start naiad; echo "No backup could be made, so no articles were loaded."; exit 1; }
for f in "$FROM"/files/*; do
    n=/srv/naiad/files/${f##*/}
    [ -e "$n" ] || install -o naiad -g naiad -m 644 "$f" "$n"
done
echo "Loading the articles. This takes a few minutes, and the wiki is off meanwhile."
if gzip -dc "$FROM/history.jsonl.gz" | wiki import-history /dev/stdin; then
    systemctl start naiad
    echo "Done. The wiki as it was before the articles is in $KEEP"
else
    rm -f "$DB-wal" "$DB-shm"
    install -o naiad -g naiad -m 644 "$KEEP" "$DB"
    systemctl start naiad
    echo "Loading failed. The wiki is back as it was before the articles."
    exit 1
fi
