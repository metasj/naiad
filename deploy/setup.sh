#!/bin/sh
# Put this wiki online on a fresh Ubuntu server, as root:
#   sh deploy/setup.sh wiki.example.org
# The address must already point to the server. Run it again to update the program; pages stay.
set -eu
ADDRESS=${1:?Give the address, for example: sh deploy/setup.sh wiki.example.org}
cd "$(dirname "$0")/.."
command -v caddy >/dev/null || { apt-get update; apt-get install -y caddy; }
id naiad >/dev/null 2>&1 || useradd --system --home-dir /srv/naiad --shell /usr/sbin/nologin naiad
install -d -o naiad -g naiad -m 750 /srv/naiad /srv/naiad/files /srv/naiad/backup
install -m 755 naiad /usr/local/bin/naiad
cat > /etc/systemd/system/naiad.service <<'U'
[Unit]
After=network.target
[Service]
User=naiad
WorkingDirectory=/srv/naiad
ExecStart=/usr/local/bin/naiad -db /srv/naiad/wiki.db -files /srv/naiad/files serve
Restart=always
MemoryMax=600M
OOMPolicy=continue
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
ReadWritePaths=/srv/naiad
[Install]
WantedBy=multi-user.target
U
grep -q "^$ADDRESS " /etc/caddy/Caddyfile 2>/dev/null || # other routes added there stay
    printf '%s {\n\tencode zstd gzip\n\treverse_proxy 127.0.0.1:3000\n}\n' "$ADDRESS" > /etc/caddy/Caddyfile
systemctl daemon-reload
systemctl enable naiad
systemctl restart naiad
systemctl reload-or-restart caddy
echo "Naiad is starting at https://$ADDRESS"
echo "Add yourself: sudo -u naiad naiad -db /srv/naiad/wiki.db user NAME admin"
