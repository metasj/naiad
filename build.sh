#!/bin/sh
# Build Naiad: sh build.sh            with every module in mods/
#              sh build.sh refs who   only with these; "none" for the basic version
set -eu
cd "$(dirname "$0")"
all=$(cd mods && ls -d */ 2>/dev/null | tr -d / || true)
want=${*:-$all}
[ "$want" = none ] && want=
for m in $want; do [ -d "mods/$m" ] || { echo "There is no module $m."; exit 1; }; done
for m in $want; do [ ! -f "mods/$m/needs" ] || want="$want $(cat "mods/$m/needs")"; done
want=$(echo $want | tr " " "\n" | sort -u)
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
CGO_ENABLED=1 go build -tags "$tags" -ldflags "-s -w" -o naiad .
echo "Built naiad with: ${want:-no modules}" | tr '\n' ' '
echo
