# Accounts for visitors

Anyone can make an account at `/s/join` with a name and a password, and edit right away. There is no email address and no waiting for an admin.

**Against spam.** An account is new for its first day and its first ten edits. Until then it can save and comment 30 times an hour, start five pages and upload five pictures an hour, and add three links to other sites in one edit. One address can make three accounts a day, and the wiki takes 300 a day. The form has a field that only programs fill in and does not take an answer within two seconds. Addresses are counted in memory and never written down. The numbers are at the top of `mod_join.go`.

**Moderators** see the accounts at `/s/accounts`, and at `/s/edits/NAME` (open to everyone) what an account wrote. There they lift its limits, and admins can also block it, so that it can only read. Blocking a moderator ends that role too. Accounts made with `naiad user NAME` have no limits. The same command gives someone a new password. The module `undo` adds a link that takes an edit back.
