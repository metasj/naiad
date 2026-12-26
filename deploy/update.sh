#!/bin/sh
# Update a running wiki to the program in this folder, as root:
#   sh deploy/update.sh wiki.example.org
# Backs up first. If the new program doesn't answer, puts the old program and the backup back.
set -eu
ADDRESS=${1:?Give the address}
HERE=$(cd "$(dirname "$0")/.." && pwd)
cd /srv/naiad
. "$HERE/deploy/keep.sh"
OLD=/usr/local/bin/naiad.old
answers() {
    for i in $(seq 60); do
        curl -fs -o /dev/null http://127.0.0.1:3000/w/index && return 0
        sleep 1
    done
    return 1
}
echo "1 of 3: backing up the wiki. The site is away until step 3, usually under a minute."
systemctl stop naiad
keep before-update || { systemctl start naiad; echo "No backup could be made, so nothing was changed."; exit 1; }
echo "2 of 3: installing the program"
cp /usr/local/bin/naiad "$OLD"
systemctl reset-failed naiad 2>/dev/null || true
echo "3 of 3: starting it"
if sh "$HERE/deploy/setup.sh" "$ADDRESS" >/dev/null && answers; then
    for f in "$HERE"/mods/*/update.sh; do [ ! -f "$f" ] || sh "$f"; done
    echo "Updated. The wiki as it was is in the backup $KEEP"
else
    systemctl stop naiad
    install -m 755 "$OLD" /usr/local/bin/naiad
    putback
    systemctl reset-failed naiad 2>/dev/null || true
    systemctl start naiad || true
    answers && echo "The new program did not start. The old one is back, with all pages." || echo "The wiki is not answering. Backup: $KEEP"
    exit 1
fi
