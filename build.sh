#!/bin/sh
# Build Naiad: sh build.sh            with every module in mods/
#              sh build.sh spring     a flavor by name: light, spring or stream (from the branch "all")
#              sh build.sh refs who   only with these; "none" is the same as light
#              sh build.sh stream join   a flavor and more modules
set -eu
cd "$(dirname "$0")"
all=$(cd mods && ls -d */ 2>/dev/null | tr -d / || true)
spring="refs images undo rename changes tables sheets video notes guard live"
stream="$spring history subwikis tags batch reports"
want=
flavor=
for m in ${*:-$all}; do
    case $m in
    light | none) [ "$flavor" ] || flavor=Light ;;
    spring) want="$want $spring" flavor=Spring ;;
    stream) want="$want $stream" flavor=Stream ;;
    *) want="$want $m" ;;
    esac
done
for m in $want; do [ -d "mods/$m" ] || { echo "There is no module $m."; exit 1; }; done
want=$(echo $want | tr " " "\n" | sort -u)
while :; do
    more=$want
    for m in $want; do [ ! -f "mods/$m/needs" ] || more="$more $(cat "mods/$m/needs")"; done
    next=$(echo $more | tr " " "\n" | sort -u)
    [ "$next" = "$want" ] && break
    want=$next
done
for m in $want; do [ -d "mods/$m" ] || { echo "There is no module $m."; exit 1; }; done
tags=sqlite_fts5
: > ed/entry.js
for m in $all; do
    case " $(echo $want) " in
    *" $m "*) [ ! -f "mods/$m/editor.js" ] || echo "import \"../mods/$m/editor.js\"" >> ed/entry.js ;;
    *) tags="$tags,no_$m" ;;
    esac
done
echo 'import "./editor.js"' >> ed/entry.js
(cd ed && NODE_PATH=node_modules npx esbuild entry.js --bundle --minify --format=iife --loader:.woff2=dataurl --alias:@codemirror/lang-html=./no-html.js --log-level=warning --outfile=../static/editor.js)
CGO_ENABLED=1 go build -tags "$tags" -ldflags "-s -w -X main.flavor=$flavor" -o naiad .
./naiad version
