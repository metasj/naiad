#!/bin/sh
# Called by deploy/update.sh: where the watch is set up, bring it up to date.
[ ! -x /usr/local/sbin/naiad-watch ] || install -m 755 "$(dirname "$0")/watch-suggestions.sh" /usr/local/sbin/naiad-watch
