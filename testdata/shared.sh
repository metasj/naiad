#!/bin/sh
# Writes shared.zip, the wiki that every version of Naiad must be able to open, with a build of Naiad Spring:
#   sh testdata/shared.sh PATH-TO-NAIAD-SPRING
# Needs curl, python3 and zip. Run it again only when the format gains something that all versions have to cope with.
set -eu
naiad=$(realpath "$1")
out=$(cd "$(dirname "$0")" && pwd)/shared.zip
dir=$(mktemp -d)
cd "$dir"
mkdir files
python3 - <<'P'
import struct, zlib
def png(name, color):
    part = lambda k, d: struct.pack(">I", len(d)) + k + d + struct.pack(">I", zlib.crc32(k + d))
    rows = b"".join(b"\0" + color * 60 for _ in range(40))
    open(name, "wb").write(b"\x89PNG\r\n\x1a\n" + part(b"IHDR", struct.pack(">IIBBBBB", 60, 40, 8, 2, 0, 0, 0)) + part(b"IDAT", zlib.compress(rows)) + part(b"IEND", b""))
for n, c in ("plough", b"\x20\x80\xc0"), ("sent in pieces", b"\xc0\x80\x20"), ("gone", b"\x80\x20\x20"), ("gone pieces", b"\x20\x20\x80"):
    png(n + ".png", c)
P
"$naiad" -db wiki.db user ann admin >/dev/null
key=$("$naiad" -db wiki.db token ann)
"$naiad" -db wiki.db -files files -addr 127.0.0.1:4173 serve 2>log &
pid=$!
trap 'kill $pid 2>/dev/null; rm -rf "$dir"' EXIT
at=http://127.0.0.1:4173
for i in $(seq 50); do curl -s -o /dev/null $at/s/login && break; sleep .1; done
ask() { curl -fsS -H "Authorization: Bearer $key" "$@"; }
page() { ask -X PUT --data-binary @- "$at$1" >/dev/null; }
page /w/index <<'P'
# Farm wiki

[[Farm]], [[t:grain]], [[d:wikidata/Q42]], [[Missing one]]
P
page /w/Farm <<'P'
# Farm

[[Barley]] and [[Old barley]].

![[plough.png|200|right|crop=0,0,30,20]]

*A plough.*

![[sent in pieces.png|100|turn=90]]
P
page /w/Old_barley <<'P'
---
tags: grain
qid: Q11577
---
# Barley

A grain.[^1]

[^1]: A source.

| A | B |
| --- | --: |
| 2 | `=A*3` |
| --- | --- |
| Total | `=SUM(B)` |

> [!infobox] Barley
> Family: Grasses

> [!unknown] A kind nobody knows
> Its text.

![[talk.webm#t=5|300]]

![[d:prices|columns=Year, Twice|rows=2]]
P
page /t/grain <<'P'
# grain

The grains.
P
page /d/wikidata/Q42 <<'P'
# Douglas Adams

A writer.
P
page /d/prices <<'P'
---
columns:
  Year: year
  Price: number, shillings
  Twice: = Price * 2
---
| Year | Price |
| --- | --: |
| 1790 | 54 |
P
ask -X POST -d "title=Old barley" -d "to=Barley" $at/s/rename >/dev/null
for n in plough gone; do ask -F "file=@$n.png" $at/s/upload >/dev/null; done
for n in "sent in pieces" "gone pieces"; do
    size=$(wc -c <"$n.png" | tr -d ' ')
    to=$(ask -D - -o /dev/null -H "Content-Type: application/json" -d "{\"size\":$size,\"filename\":\"$n.png\",\"mime\":\"image/png\"}" $at/s/uploads | tr -d '\r' | sed -n 's/^Location: //p')
    ask -X PATCH -H "Upload-Offset: 0" -H "Content-Type: application/offset+octet-stream" --data-binary "@$n.png" "$at$to" >/dev/null
    ask -X POST "$at$to/finish" >/dev/null
done
for t in "gone.png" "gone pieces.png"; do ask -d "title=$t" -d do=delete $at/s/deleted >/dev/null; done
kill $pid
wait $pid || true
python3 - <<'P'
import sqlite3
c = sqlite3.connect("wiki.db")
c.execute("delete from sessions")
c.execute("delete from users") # the test makes its own
c.commit()
c.execute("vacuum")
c.execute("pragma wal_checkpoint(truncate)")
c.close()
P
rm -f "$out"
zip -qr "$out" wiki.db files -x 'files/.*' 'files/crop/*'
unzip -l "$out"
