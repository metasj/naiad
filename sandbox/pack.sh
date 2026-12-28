#!/bin/sh
# Pack the sandbox: sh sandbox/pack.sh OUT.tgz [PAGES_FOLDER], from the source folder.
# PAGES_FOLDER holds the encyclopedias as .md files, or is a pages.txz packed before. Without it, the file
# is for a server that has a sandbox and has kept them.
set -eu
OUT=$1; PAGES=${2:-}; NAME=$(basename "$OUT" .tgz); T=$(mktemp -d); P=$T/$NAME; mkdir "$P"
(cd ed && npm run build >/dev/null)
CGO_ENABLED=1 go build -tags sqlite_fts5 -ldflags "-s -w" -o $P/naiad-light .
CGO_ENABLED=0 go build -ldflags "-s -w" -o $P/naiad-sandbox ./sandbox
if [ -z "$PAGES" ]; then :
elif [ -f "$PAGES" ]; then cp "$PAGES" $P/pages.txz
else tar c -C "$PAGES" --sort=name --mtime=2026-12-25 --owner=0 --group=0 . | xz -T0 -7 > $P/pages.txz; fi
mkdir $P/pages-all; cp sandbox/pages/samples/*.md sandbox/pages/benchmark/*.md $P/pages-all/
cp -r sandbox/pages/files $P/files; cp -r sandbox/pages/v1 $P/pages-v1
cp README.md "$P/pages-v1/Naiad v1 readme.md"
cp sandbox/add.sh sandbox/README.txt $P/
tar czf "$OUT" -C $T "$NAME"; rm -rf $T
