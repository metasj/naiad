Naiad's versions at /sandbox/, with pages to read

As root on the wiki's server, in this folder:

  sh add.sh v1 naiad-basic-2 "Basic Naiad: reads and edits Markdown pages"

The first run loads 161,000 pages (Britannica, first and second editions, the Encyclopédie, and a few samples).
Then /sandbox/ lists the versions and /sandbox/v1/ is the basic Naiad. The live wiki is not changed.
It replaces a v1 made with the earlier file naiad-sandbox-v1.tgz, and removes that copy of the live wiki.

No accounts are copied. To make a sign-in, which prints its password here:

  sh add.sh account v1 YOURNAME

Later:
  the same first command with a newer program keeps the edits made in v1; the pages about the version are
  replaced by those in this folder (older texts stay in their history)
  add "fresh" at the end to start again from the packed pages, without edits or accounts
  another version: sh add.sh v2 PROGRAM "a line about it"; its own pages go in the folder pages-v2

It adds two lines to /etc/caddy/Caddyfile (a copy is kept in Caddyfile.before-sandbox) and one service, naiad-sandbox.
It needs 3 GB of free disk space the first time and 1 GB after that, and stops without changes if there is less.
If a version doesn't answer, everything goes back to how it was.
To take it all away:
  systemctl disable --now naiad-sandbox; rm -r /srv/naiad-sandbox
  then remove the two /sandbox lines from the Caddyfile and run: systemctl reload caddy
