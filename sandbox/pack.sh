#!/bin/sh
# Pack the sandbox: sh sandbox/pack.sh OUT.tgz PAGES_FOLDER, from the source folder.
# PAGES_FOLDER holds the encyclopedias as .md files, or is a pages.txz packed before. A server that has
# loaded the same pages.txz does not load it again.
set -eu
OUT=$1; PAGES=$2; T=$(mktemp -d); P=$T/naiad-sandbox-basic-5; mkdir $P
(cd ed && npm run build >/dev/null)
CGO_ENABLED=1 go build -tags sqlite_fts5 -ldflags "-s -w" -o $P/naiad-basic-5 .
CGO_ENABLED=0 go build -ldflags "-s -w" -o $P/naiad-sandbox ./sandbox
if [ -f "$PAGES" ]; then cp "$PAGES" $P/pages.txz
else tar c -C "$PAGES" --sort=name --mtime=2026-12-25 --owner=0 --group=0 . | xz -T0 -7 > $P/pages.txz; fi
mkdir $P/pages-all; cp sandbox/pages/samples/*.md sandbox/pages/benchmark/*.md $P/pages-all/
cp -r sandbox/pages/files $P/files; cp -r sandbox/pages/v1 $P/pages-v1
cp README.md "$P/pages-v1/Naiad v1 readme.md"
cp sandbox/add.sh sandbox/README.txt $P/
tar czf "$OUT" -C $T naiad-sandbox-basic-5; rm -rf $T
