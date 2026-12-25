#!/bin/sh
# Host a version of Naiad beside the live wiki, as root on its server:
#   sh add.sh v1 PROGRAM "Basic Naiad: reads and edits Markdown pages"
# It gets its own copy of the live wiki as it is now. Run it again with the same name to change
# only the program and keep the copy; add "fresh" at the end for a new copy.
set -eu
NAME=${1:?Give a name, the program and a line about it}; PROGRAM=${2:?Give the program}; ABOUT=${3:?Give a line about it}
case $NAME in *[!a-z0-9.-]*|.*|-*) echo "Use small letters and digits for the name."; exit 1 ;; esac
HERE=$(cd "$(dirname "$0")" && pwd)
LIVE=${LIVE:-/srv/naiad}; DIR=/srv/naiad-sandbox; V=$DIR/$NAME
id naiad-sandbox >/dev/null 2>&1 || useradd --system --home-dir $DIR --shell /usr/sbin/nologin naiad-sandbox
install -d -o naiad-sandbox -g naiad-sandbox -m 750 $DIR $V $V/files
if [ ! -f $V/wiki.db ] || [ "${4:-}" = fresh ]; then
    NEED=$(($(du -k "$LIVE/wiki.db" | cut -f1) * 2 + 500000)); FREE=$(df -Pk $DIR | awk 'NR==2 {print $4}')
    [ "$FREE" -gt "$NEED" ] || { echo "Only $((FREE / 1024)) MB free; $((NEED / 1024)) MB is needed. Nothing was changed."; exit 1; }
    COPY=$LIVE/backup/sandbox-copy.db; rm -f "$COPY"
    runuser -u naiad -- /usr/local/bin/naiad -db "$LIVE/wiki.db" backup "$COPY"
    systemctl stop naiad-sandbox 2>/dev/null || true
    rm -f $V/wiki.db $V/wiki.db-wal $V/wiki.db-shm
    install -o naiad-sandbox -g naiad-sandbox -m 640 "$COPY" $V/wiki.db; rm -f "$COPY"
    # Pictures: links to the same files, so they take no space. The group naiad lets it read them, not write.
    cp -lf "$LIVE"/files/* $V/files/ 2>/dev/null || true
fi
systemctl stop naiad-sandbox 2>/dev/null || true
install -m 755 "$PROGRAM" $V/naiad
printf '%s\n' "$ABOUT" > $V/about.txt
install -m 755 "$HERE/naiad-sandbox" /usr/local/bin/naiad-sandbox
cat > /etc/systemd/system/naiad-sandbox.service <<'U'
[Unit]
After=network.target
[Service]
User=naiad-sandbox
SupplementaryGroups=naiad
ExecStart=/usr/local/bin/naiad-sandbox
Restart=always
MemoryMax=300M
CPUWeight=20
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
ReadWritePaths=/srv/naiad-sandbox
InaccessiblePaths=/srv/naiad
[Install]
WantedBy=multi-user.target
U
systemctl daemon-reload; systemctl enable -q naiad-sandbox; systemctl start naiad-sandbox
C=/etc/caddy/Caddyfile
if ! grep -q 127.0.0.1:3100 $C; then
    cp $C $C.before-sandbox
    sed -i 's|^\([[:space:]]*\)reverse_proxy 127.0.0.1:3000|\1redir /sandbox /sandbox/\n\1reverse_proxy /sandbox/* 127.0.0.1:3100\n&|' $C
    if caddy validate --config $C --adapter caddyfile >/dev/null 2>&1; then systemctl reload caddy; else cp $C.before-sandbox $C; echo "Caddy did not accept the new route; it is as before."; exit 1; fi
fi
for i in $(seq 30); do curl -fs -o /dev/null "http://127.0.0.1:3100/sandbox/$NAME/-/recent" && { echo "$NAME is at /sandbox/$NAME/"; exit; }; sleep 1; done
echo "$NAME is not answering; see: journalctl -u naiad-sandbox"; exit 1
