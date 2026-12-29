# Undo one edit

Each version in a page's history has "undo", which shows what would change and then takes that one edit out. Later edits stay. If they changed the same words, it says so and changes nothing. The undoing is an edit of its own, so it can be undone too.

A tool asks the same with `POST /s/undo` and the fields `title` and `rev`.
