Naiad's versions at /sandbox/, with pages to read

As root on the wiki's server, in this folder:

  sh add.sh v1 naiad-light "Naiad Light: reads and edits Markdown pages"

The first run loads 161,000 pages (Britannica, first and second editions, the Encyclopédie, and a few samples) from
pages.txz. A file without pages.txz goes over a sandbox that is there and has kept them.
Then /sandbox/ lists the versions and /sandbox/v1/ is Naiad Light, called basic before. The live wiki is not changed.

Everyone can sign in, as guest (password guest) or admin (password admin), and every page says so. Nobody can change
these passwords from the web. Changes are not kept: the wiki is made anew from the packed pages every day at 11:00 UTC
(3 in the night in Los Angeles, 4 in summer), when the service starts, and when edits have filled 300 MB.
The live wiki's accounts, sign-ins, pages and pictures are out of reach from here.

Later:
  the same command with a newer program or other pages takes seconds
  another version: sh add.sh v2 PROGRAM "a line about it"; its own pages go in a folder pages-v2

It adds two lines to /etc/caddy/Caddyfile (a copy is kept in Caddyfile.before-sandbox) and one service, naiad-sandbox.
It needs 3.5 GB of free disk space the first time and 1.5 GB after that, and stops without changes if there is less.
If a version doesn't answer, everything goes back to how it was.
To take it all away:
  systemctl disable --now naiad-sandbox; rm -r /srv/naiad-sandbox
  then remove the two /sandbox lines from the Caddyfile and run: systemctl reload caddy
