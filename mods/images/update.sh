#!/bin/sh
# Called by deploy/update.sh: where the wiki is backed up every night, copy new pictures too.
# Pictures are only ever added, so one copy of each is enough. The small ones in files/thumb are remade on demand.
set -eu
UNIT=/etc/systemd/system/naiad-backup.service
[ -f "$UNIT" ] || exit 0
grep -q ' -t files ' "$UNIT" && exit 0
grep -q naiad-backup "$UNIT" && exit 0
cat >> "$UNIT" <<'U'
ExecStart=/bin/sh -c 'mkdir -p files && find /srv/naiad/files -maxdepth 1 -type f ! -name ".*" -exec cp -pu -t files -- {} +'
U
systemctl daemon-reload
