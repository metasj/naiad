# Patrol

For moderators, who curate: they delete, restore and hide, correct works that have curators, and set up published works. `naiad moderator NAME` makes one, and `naiad moderator NAME off` ends it. Only admins also block accounts. Needs the modules `join` and `undo`.

- `/s/accounts/patrol` is the page for it: the accounts that edited in the last day, new ones first, 20 at a time, each with three of its edits, and buttons for everything below. Moderators and admins find it in the top line; nobody else can open it.
- `GET /s/accounts/patrol?json&after=ID` lists the accounts that have edited since that version, one entry each however much they wrote, with their first six edits still standing. JSON. `made` and `waiting` count the accounts of the last ten minutes, and those of them without an edit; `note` is what the module `welcome` knows of an account. Blocked accounts, admins and moderators are left out.
- `POST /s/accounts/patrol` with `do=clean&name=NAME` (one name or more) takes out all edits of an account, keeps what others wrote since, deletes pages that only it wrote, and hides its versions, which moderators can still read. When an admin does it, the account is blocked first. After a moderator its next edits wait for a review, if the module `hold` is there; without it the account can go on editing until an admin blocks it. The answer names the pages that need repair by hand.
- `do=slow&minutes=5&share=6`: all new accounts together can save six times a minute. `do=close&minutes=5`: nobody can make an account. Both end by themselves, after an hour at most.

History pages show only the date and size of a hidden version, not its author or comment, which can be what had to be hidden.

On a 4-core machine, cleaning up 3,000 edits took 1.8 seconds on 3,000 pages and 0.4 seconds on one page. Others waited 0.03 seconds at most to save.
