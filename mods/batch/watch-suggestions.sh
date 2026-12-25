#!/bin/sh
# Start the drafting run at Claude only when suggestions are waiting. On the wiki's server, as root:
#   sh watch-suggestions.sh setup    asks for the task's address and token, then checks every 6 hours
#   sh watch-suggestions.sh check    checks now
#   sh watch-suggestions.sh off      stops checking and removes the tokens
# A run starts when a suggestion waits and the last run began over 23 hours ago, or when
# more than 5 wait. The check itself uses only this server.
set -eu
KEEP=${KEEP:-/etc/naiad-watch}
WIKI=${WIKI:-http://127.0.0.1:3000}
case ${1:-} in
setup)
	[ "$(id -u)" = 0 ] || { echo "Run this as root."; exit 1; }
	printf 'Fire URL of the scheduled task: '; read -r URL
	case $URL in https://api.anthropic.com/v1/claude_code/routines/trig_*/fire) ;; *) echo "That is not a fire URL. Nothing changed."; exit 1 ;; esac
	printf 'Its token (not shown): '
	trap 'stty echo 2>/dev/null || true' EXIT
	stty -echo 2>/dev/null || true; read -r TOKEN; stty echo 2>/dev/null || true; echo
	case $TOKEN in ''|*[!A-Za-z0-9_-]*) echo "That does not look like a token. Nothing changed."; exit 1 ;; esac
	# The wiki's drafting token stays as it is when only the task changes.
	OLD=$(sed 's/^Authorization: Bearer //' "$KEEP/drafts" 2>/dev/null || true)
	DRAFTS=$OLD
	[ -n "$DRAFTS" ] || DRAFTS=$(runuser -u naiad -- /usr/local/bin/naiad -db /srv/naiad/wiki.db drafter)
	umask 077
	mkdir -p "$KEEP"
	printf '%s' "$URL" > "$KEEP/url"
	printf 'Authorization: Bearer %s\n' "$TOKEN" > "$KEEP/fire"
	printf 'Authorization: Bearer %s\n' "$DRAFTS" > "$KEEP/drafts"
	umask 022
	[ "$0" -ef /usr/local/sbin/naiad-watch ] || install -m 755 "$0" /usr/local/sbin/naiad-watch
	printf '[Unit]\nAfter=naiad.service\n[Service]\nType=oneshot\nExecStart=/usr/local/sbin/naiad-watch check\n' > /etc/systemd/system/naiad-watch.service
	printf '[Timer]\nOnCalendar=*-*-* 02,08,14,20:20:00 America/Los_Angeles\n[Install]\nWantedBy=timers.target\n' > /etc/systemd/system/naiad-watch.timer
	systemctl daemon-reload
	systemctl enable --now naiad-watch.timer
	echo "The wiki now checks for suggestions every 6 hours."
	[ -z "$OLD" ] || { echo "The drafting token has not changed, so there is nothing else to save."; exit; }
	echo "Save this as a network secret for the wiki's address, header Authorization, value:"
	echo "Bearer $DRAFTS"
	;;
check)
	# Suggestions that plain rules leave to editors are marked here and start nothing.
	curl -fsS -m 60 -o /dev/null -H "@$KEEP/drafts" -X POST --data-binary '' "$WIKI/drafts"
	LIST=$(mktemp); trap 'rm -f "$LIST"' EXIT
	curl -fsS -m 60 -o "$LIST" -H "@$KEEP/drafts" "$WIKI/drafts"
	N=$(grep -c '^ASK: ' "$LIST" || true)
	LAST=$(cat "$KEEP/last" 2>/dev/null || echo 0)
	if [ "$N" -eq 0 ]; then echo "No suggestions are waiting."; exit; fi
	if [ "$N" -le 5 ] && [ $(($(date +%s) - LAST)) -lt 82800 ]; then echo "$N waiting. The last run was under a day ago."; exit; fi
	curl -fsS -m 60 -o /dev/null -H "@$KEEP/fire" -H 'anthropic-version: 2026-10-21' -X POST "$(cat "$KEEP/url")"
	date +%s > "$KEEP/last"
	echo "$N waiting. A run has started."
	;;
off)
	systemctl disable --now naiad-watch.timer 2>/dev/null || true
	rm -f /etc/systemd/system/naiad-watch.service /etc/systemd/system/naiad-watch.timer /usr/local/sbin/naiad-watch
	rm -rf /etc/naiad-watch
	# A new drafting token that nobody sees ends the old one.
	runuser -u naiad -- /usr/local/bin/naiad -db /srv/naiad/wiki.db drafter >/dev/null
	systemctl daemon-reload
	echo "The wiki no longer starts drafting runs."
	;;
*) sed -n '2,7s/^# //p' "$0"; exit 2 ;;
esac
