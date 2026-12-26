# Read in by the install scripts, in /srv/naiad with the wiki stopped.
# keep LABEL makes a backup and names it in KEEP; putback puts it back. With naiad-backup set up it takes
# only the room of what changed since the last one; without it, it is a full copy.
if [ -x /usr/local/sbin/naiad-backup ]; then
    keep() { naiad-backup make "$1" && KEEP=$(naiad-backup list | tail -1); }
    putback() {
        rm -f wiki.db-wal wiki.db-shm wiki.db.back
        naiad-backup get "$KEEP" wiki.db.back && chown naiad:naiad wiki.db.back && mv wiki.db.back wiki.db
    }
else
    keep() {
        KEEP=/srv/naiad/backup/$1-$(date +%Y%m%d-%H%M%S).db
        runuser -u naiad -- /usr/local/bin/naiad -db wiki.db backup "$KEEP"
    }
    putback() {
        rm -f wiki.db-wal wiki.db-shm
        install -o naiad -g naiad -m 644 "$KEEP" wiki.db
    }
fi
