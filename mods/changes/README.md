# Edits for programs

A program that follows the wiki asks for `/s/changes?json&after=ID`: up to 1,000 edits made after edit ID, the oldest first, each with `id`, `title`, `author`, `comment`, `time` and `size`. It asks again with the last `id` it got. Texts loaded in bulk, hidden versions and deleted pages are left out.

People find the same at `/s/recent`, which goes back to the first edit, a hundred at a time.
