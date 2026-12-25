#!/bin/sh
# Host a version of Naiad beside the live wiki, as root on its server:
#   sh add.sh v1 naiad-basic-3 "Basic Naiad: reads and edits Markdown pages"
# It gets its own copy of the pages in pages.txz (once loaded, they are kept for the next version),
# with the pages in pages-all and pages-NAME on top. Run it again with the same name to change the program and keep
# the edits made there; add "fresh" at the end to start again from the packed pages.
# If the new version doesn't answer, everything goes back to how it was.
#   sh add.sh account v1 NAME        makes a sign-in for v1 and prints its password
set -eu
DIR=/srv/naiad-sandbox; LIVE=/srv/naiad; C=/etc/caddy/Caddyfile
HERE=$(cd "$(dirname "$0")" && pwd)
as() { runuser -u naiad-sandbox -- "$@"; }
if [ "${1:-}" = account ]; then
    cd "$DIR/${2:?Give the version}"; as ./naiad -db wiki.db user "${3:?Give a name}" admin; exit
fi
NAME=${1:?Give a name, the program and a line about it}; PROGRAM=${2:?Give the program}; ABOUT=${3:?Give a line about it}
case $NAME in *[!a-z0-9.-]*|.*|-*|base) echo "Use small letters and digits for the name."; exit 1 ;; esac
V=$DIR/$NAME; NEW=$DIR/.new; OLD=$DIR/.old; BASE=$DIR/base
[ -f "$PROGRAM" ] && [ -f "$HERE/naiad-sandbox" ] || { echo "The program or naiad-sandbox is missing here. Nothing was changed."; exit 1; }
[ ! -e $OLD ] || { echo "$OLD is left from a run that was cut off. Look at it first; nothing was changed."; exit 1; }
PACK=none; [ ! -f "$HERE/pages.txz" ] || PACK=$(sha256sum "$HERE/pages.txz" | cut -c1-16)
HAVE=$(cat $BASE/id 2>/dev/null || echo none); LOAD=no
[ "$PACK" = none ] || [ "$PACK" = "$HAVE" ] || LOAD=yes
[ "$PACK$HAVE" != nonenone ] || { echo "pages.txz is missing. Nothing was changed."; exit 1; }
mkdir -p $DIR
FREE=$(($(df -Pk $DIR | awk 'NR==2 {print $4}') / 1024)); NEED=1000; [ $LOAD = no ] || NEED=3000
[ $FREE -gt $NEED ] || { echo "Only $FREE MB free; $NEED MB is needed. Nothing was changed."; exit 1; }
id naiad-sandbox >/dev/null 2>&1 || useradd --system --home-dir $DIR --shell /usr/sbin/nologin naiad-sandbox
install -d -o naiad-sandbox -g naiad-sandbox -m 750 $DIR
trap 'rm -rf $NEW $BASE.new' EXIT
rm -rf $NEW $BASE.new

if [ $LOAD = yes ]; then
    echo "Loading the pages. This takes a few minutes; the live wiki goes on meanwhile."
    install -d -o naiad-sandbox -g naiad-sandbox -m 750 $BASE.new $BASE.new/text
    install -m 755 "$PROGRAM" $BASE.new/naiad
    xz -dc "$HERE/pages.txz" | nice -n 19 tar x -C $BASE.new/text --no-same-owner
    chmod -R a+rX $BASE.new/text
    (cd $BASE.new && as nice -n 19 ./naiad -db pages.db -cache 16 import text)
    rm -rf $BASE.new/text $BASE.new/naiad
    echo "$PACK" > $BASE.new/id
    rm -rf $BASE; mv $BASE.new $BASE
fi

# From here the sandbox is off for a moment. "undo" puts back what was there.
undo() {
    trap - EXIT
    echo "$1 Putting things back as they were."
    systemctl stop naiad-sandbox 2>/dev/null || true
    [ $SWAP = no ] || rm -rf $V
    rm -rf $NEW
    [ ! -d $OLD ] || { rm -rf $V; mv $OLD $V; }
    if ls $DIR/*/naiad >/dev/null 2>&1; then systemctl start naiad-sandbox || true
    else
        systemctl disable -q naiad-sandbox 2>/dev/null || true
        rm -f /etc/systemd/system/naiad-sandbox.service; systemctl daemon-reload
        if grep -q 127.0.0.1:3100 $C; then sed -i '\|127.0.0.1:3100|d; \|redir /sandbox /sandbox/|d' $C; systemctl reload caddy || true; fi
    fi
    exit 1
}
SWAP=no
trap 'undo "It stopped before the end."' EXIT
systemctl stop naiad-sandbox 2>/dev/null || true
install -d -o naiad-sandbox -g naiad-sandbox -m 750 $NEW $NEW/files
# A copy without "pages" came with the first sandbox file, which held the live wiki. It is replaced.
if [ -f $V/pages ] && [ "${4:-}" != fresh ]; then
    cp -p $V/wiki.db* $NEW/; cp -p $V/pages $NEW/; cp $V/sent $NEW/ 2>/dev/null || true
else
    cp $BASE/pages.db $NEW/wiki.db; cp $BASE/id $NEW/pages
    chown naiad-sandbox:naiad-sandbox $NEW/wiki.db
fi
# Pictures: links to the live wiki's files, so they take no space. The group naiad lets it read them, not write.
cp -lf $LIVE/files/* $NEW/files/ 2>/dev/null || true
[ ! -d "$HERE/files" ] || install -m 644 "$HERE"/files/* $NEW/files/
install -m 755 "$PROGRAM" $NEW/naiad
printf '%s\n' "$ABOUT" > $NEW/about.txt
install -d -m 755 $NEW/own
[ ! -d "$HERE/pages-all" ] || cp "$HERE"/pages-all/*.md $NEW/own/
if [ -d "$HERE/pages-$NAME" ]; then cp "$HERE/pages-$NAME"/*.md $NEW/own/
else printf '# Welcome to Naiad %s\n\n%s\n\n- [[What a page can hold]]\n- [[Encyclopædia Britannica]]\n- [[Encyclopédie, first edition]]\n' "$NAME" "$ABOUT" > "$NEW/own/Welcome Visitors.md"; fi
# A page that was sent before and has not changed here since is left out, so edits made to it stay on top.
touch $NEW/sent
# The first file with pages kept no such list. These three came with it as they are now.
[ -s $NEW/sent ] || [ ! -d $V ] || for f in "Federated Wiki.md" "Tour Bus Map.md" "What a page can hold.md"; do
    [ ! -f $V/pages ] || [ "${4:-}" = fresh ] || [ ! -f "$NEW/own/$f" ] || echo "$(sha256sum < "$NEW/own/$f")$f" >> $NEW/sent
done
(cd $NEW/own; for f in *.md; do s=$(sha256sum < "$f")$f; if grep -qxF -- "$s" ../sent; then rm "$f"; else echo "$s" >> ../sent; fi; done)
chmod -R a+rX $NEW/own
(cd $NEW && as ./naiad -db wiki.db import own >/dev/null); rm -r $NEW/own
echo Welcome_Visitors > $NEW/home.txt
[ ! -d $V ] || mv $V $OLD
SWAP=yes; mv $NEW $V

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
if ! grep -q 127.0.0.1:3100 $C; then
    cp $C $C.before-sandbox
    sed -i 's|^\([[:space:]]*\)reverse_proxy 127.0.0.1:3000|\1redir /sandbox /sandbox/\n\1reverse_proxy /sandbox/* 127.0.0.1:3100\n&|' $C
    caddy validate --config $C --adapter caddyfile >/dev/null 2>&1 || { cp $C.before-sandbox $C; undo "Caddy did not accept the new route."; }
    systemctl reload caddy
fi
for i in $(seq 30); do
    if curl -fsL -o /dev/null "http://127.0.0.1:3100/sandbox/$NAME/"; then
        trap - EXIT; rm -rf $OLD
        echo "$NAME is at /sandbox/$NAME/"
        echo "To edit there, make yourself a sign-in: sh add.sh account $NAME YOURNAME"
        exit
    fi
    sleep 1
done
undo "$NAME is not answering; see: journalctl -u naiad-sandbox."
