#!/bin/sh
# Small backups: one full copy, then only the parts of the wiki that changed since. As root:
#   sh deploy/backup.sh setup     once: installs this as naiad-backup, with a run every night
#   naiad-backup make [LABEL]     makes one now
#   naiad-backup list             shows them, newest last
#   naiad-backup restore NAME     puts the wiki and its pictures back as they were then
#   naiad-backup get NAME FILE    writes the wiki file of that backup to FILE, and changes nothing else
# Every backup is kept for 14 days and is complete by itself. They are in backup/store, made by the
# program Borg. Copies made in other ways are never touched.
set -eu
DIR=${NAIAD_DIR:-/srv/naiad}
export BORG_REPO=$DIR/backup/store BORG_BASE_DIR=$DIR/backup/.borg BORG_UNKNOWN_UNENCRYPTED_REPO_ACCESS_IS_OK=yes
WORK=$DIR/backup/work
as() { if [ "$(id -u)" = 0 ]; then runuser -u naiad -- "$@"; else "$@"; fi; }
root() { [ "$(id -u)" = 0 ] || { echo "Run this as root."; exit 1; }; }
clean() { rm -f "$WORK/wiki.db" "$WORK/wiki.db-wal" "$WORK/wiki.db-shm" "$WORK/wiki.db-journal"; }
free() { # megabytes needed for a passing copy
    NEED=$(($(du -m "$DIR/wiki.db" | cut -f1) + 200))
    FREE=$(df -Pm "$DIR" | awk 'NR==2 {print $4}')
    [ "$FREE" -gt "$NEED" ] || { echo "Only $FREE MB free; $NEED MB is needed. Nothing was changed."; exit 1; }
}
known() { as borg info "::$1" >/dev/null 2>&1 || { echo "There is no backup $1. See: naiad-backup list"; exit 1; }; }
case ${1:-} in
setup)
    root
    command -v borg >/dev/null && command -v sqlite3 >/dev/null || { apt-get update; apt-get install -y borgbackup sqlite3; }
    [ "$0" -ef /usr/local/sbin/naiad-backup ] || install -m 755 "$0" /usr/local/sbin/naiad-backup
    install -d -o naiad -g naiad -m 750 "$DIR/backup"
    [ -e "$BORG_REPO" ] || as borg init -e none
    /usr/local/sbin/naiad-backup make first
    cat > /etc/systemd/system/naiad-backup.service <<'U'
[Unit]
Description=Back up the parts of the wiki that changed
[Service]
Type=oneshot
User=naiad
MemoryMax=400M
Nice=10
# The pictures are in it too. An older script adds "cp -t files /srv/naiad/files" unless it finds that here.
ExecStart=/usr/local/sbin/naiad-backup make night
U
    cat > /etc/systemd/system/naiad-backup.timer <<'U'
[Timer]
OnCalendar=*-*-* 08:00:00 UTC
RandomizedDelaySec=600
Persistent=true
[Install]
WantedBy=timers.target
U
    systemctl daemon-reload
    systemctl enable --now naiad-backup.timer
    echo "The wiki is now backed up this way every night."
    ;;
make)
    NAME=${2:-hand}-$(date -u +%Y%m%d-%H%M%S)
    free
    as mkdir -p "$WORK"
    trap clean EXIT
    clean
    # A copy page by page, also while the wiki is in use. Unchanged pages stay the same, so they cost nothing.
    as sqlite3 "$DIR/wiki.db" ".timeout 60000" ".backup '$WORK/wiki.db'"
    [ "$(as sqlite3 "$WORK/wiki.db" 'pragma quick_check')" = ok ] || { echo "The wiki file has a fault, so no backup was made and none was removed."; exit 1; }
    cd "$WORK"
    # Each piece of the file (16 KB, four of its pages) is kept once, however many backups have it. Borg holds the list of pieces in memory: with one page each it needed 338 MB on 27 December 2026.
    as borg create -C zstd,3 --chunker-params fixed,16384 --exclude '*/files/thumb' --exclude '*/files/crop' --exclude '*/files/.*' "::$NAME" wiki.db ../../files
    as borg prune --keep-within 14d
    as borg compact
    echo "Backup $NAME is made. All backups take $(du -sm "$BORG_REPO" | cut -f1) MB."
    ;;
list) as borg list --format '{archive}{NL}' ;;
get)
    known "${2:?Give the name of the backup}"
    : "${3:?Give the file to write}"
    [ ! -e "$3" ] || { echo "$3 is there already."; exit 1; }
    as borg extract --stdout "::$2" wiki.db > "$3"
    [ "$(sqlite3 "$3" 'pragma quick_check')" = ok ] || { echo "The file has a fault."; exit 1; }
    echo "$3 holds the wiki of $2."
    ;;
restore)
    root
    known "${2:?Give the name of the backup}"
    free
    as mkdir -p "$WORK"
    trap clean EXIT
    clean
    cd "$WORK"
    as borg extract "::$2" wiki.db
    [ "$(as sqlite3 wiki.db 'pragma quick_check')" = ok ] || { echo "That backup has a fault. Nothing was changed."; exit 1; }
    ASIDE=$DIR/backup/replaced-$(date -u +%Y%m%d-%H%M%S)
    as mkdir "$ASIDE"
    systemctl stop naiad
    for f in "$DIR"/wiki.db*; do [ ! -f "$f" ] || mv "$f" "$ASIDE/"; done
    mv wiki.db "$DIR/wiki.db"
    (cd "$DIR" && as borg extract "::$2" files) || echo "The pictures could not all be put back."
    systemctl reset-failed naiad 2>/dev/null || true
    systemctl start naiad
    echo "The wiki is back as it was in $2. The one it replaced is in $ASIDE."
    ;;
*) sed -n '2,9s/^# \{0,1\}//p' "$0"; exit 2 ;;
esac
