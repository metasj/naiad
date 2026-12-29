# All edits

Recent changes shows the last hundred. This adds "All edits", which goes back to the first one, a hundred at a time.

A program that follows the wiki asks for `/s/recent/all?json&after=ID`: up to 1,000 edits made after edit ID, the oldest first, each with `id`, `title`, `author`, `comment`, `time` and `size`. It asks again with the last `id` it got. Texts loaded in bulk, hidden versions and deleted pages are left out.
