# Held edits

Everyone can sign up and save at once. What differs is who sees the result. Needs the module `join`; moderators are named with the module `patrol`.

**Sorting accounts.** A new account is clean unless something speaks against it, and then its edits are in the page as before. It is *uncertain* when five or more accounts were made within ten minutes of it, or from the save on in which it writes a fourth time within a minute, takes out most of a page, or adds two links to other sites. A moderator can also mark all accounts of the last day and the next hour in one step. After three refused edits, or ten saves in a minute, it is *messy*: then only moderators see its edits. After three edits added and none refused it is clean for good, unless more than five others still wait: those have to be looked at.

**Held edits** by uncertain and messy accounts stay in the table `held`. They never reach pages, histories, recent changes, lists or search, and the account's own page does not exist for others, so neither text nor name leaves a trace. The author sees their version in the page, with a line that says so, and can go on editing. A page saved ten times waits once.

**Judging** happens at `/s/todo/review`, at most three edits from each account, uncertain ones first and those with few edits first, so that a busy account can't bury the others. A moderator decides alone. Otherwise two clean editors have to agree, each with an edit of their own that has stood for an hour. Accounts from the same rush are uncertain themselves, so they can't let each other in. An edit that is approved is joined with what others changed since. If both changed the same words, its author is asked to put it in again.

**After a refusal** the author reads the reason, can change the edit and try again, and can ask once for a second look. That goes to editors who joined more than a week ago and have not judged it before.

For programs: `GET /s/todo/review?json`, and `POST /s/todo/review` with `do=yes` or `no` and `id`, or for moderators `do=clean` or `refuse` with one `name` or more, `do=watch` and `do=unwatch`.

Not held yet, and closed to uncertain accounts until an edit of theirs is approved: comments and their translations, pictures, error reports, undoing. With the module `drafts`, others can still read an account's unfinished drafts. Held edits are kept 30 days, and 100 MB of them at most: beyond that the oldest ones of messy accounts go first. The numbers are at the top of `mod_hold.go`.
