# Patrol

For moderators: `naiad moderator NAME` lets an account do the three things below and nothing else that an admin can do. Needs the modules `join` and `undo`.

- `GET /patrol?after=ID` lists the accounts that have edited since that version, one entry each however much they wrote, with their first three edits still standing. JSON. Blocked accounts, admins and moderators are left out.
- `POST /patrol` with `do=clean&name=NAME` (one name or more) blocks the account, takes out all its edits, keeps what others wrote since, deletes pages that only it wrote, and hides its versions. Admins can still read them. The answer names the pages that need repair by hand.
- `do=slow&minutes=5&share=6`: all new accounts together can save six times a minute. `do=close&minutes=5`: nobody can make an account. Both end by themselves, after an hour at most.

History pages show only the date and size of a hidden version, not its author or comment, which can be what had to be hidden.
