#!/bin/sh
# Update a running wiki to the program in this folder, as root:
#   sh deploy/update.sh wiki.example.org
# Backs up first. If the new program doesn't answer, puts the old program and the backup back.
set -eu
ADDRESS=${1:?Give the address}
HERE=$(cd "$(dirname "$0")/.." && pwd)
cd /srv/naiad
STAMP=$(date +%Y%m%d-%H%M%S)
KEEP=/srv/naiad/backup/before-update-$STAMP.db
OLD=/usr/local/bin/naiad.old
answers() {
    for i in $(seq 60); do
        curl -fs -o /dev/null http://127.0.0.1:3000/w/index && return 0
        sleep 1
    done
    return 1
}
systemctl stop naiad
runuser -u naiad -- /usr/local/bin/naiad -db wiki.db backup "$KEEP" || { systemctl start naiad; echo "No backup could be made, so nothing was changed."; exit 1; }
cp /usr/local/bin/naiad "$OLD"
systemctl reset-failed naiad 2>/dev/null || true
if sh "$HERE/deploy/setup.sh" "$ADDRESS" >/dev/null && answers; then
    for f in "$HERE"/mods/*/update.sh; do [ ! -f "$f" ] || sh "$f"; done
    echo "Updated. The wiki as it was is in $KEEP"
else
    systemctl stop naiad
    install -m 755 "$OLD" /usr/local/bin/naiad
    rm -f wiki.db-wal wiki.db-shm
    install -o naiad -g naiad -m 644 "$KEEP" wiki.db
    systemctl reset-failed naiad 2>/dev/null || true
    systemctl start naiad || true
    answers && echo "The new program did not start. The old one is back, with all pages." || echo "The wiki is not answering. Backup: $KEEP"
    exit 1
fi
