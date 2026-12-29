# Edits drafted in batches

Builds on the module `notes`.

`GET /s/drafts` gives the open suggestions as a text for a language model, each with its page (up to 16 KB around the words it is about) and the open comments there, and up to four linked pages, the nearest links first. `POST /s/drafts` takes the model's answers, checks each one (it must fit the page exactly, add at most 4,000 bytes, keep links whole, link only to pages that exist, and add no outside address that is not in the suggestion or the linked pages), puts the good ones beside their suggestions for an editor, and replies with a report. Nothing here changes a page. Both need the drafting token, which can do nothing else: `naiad drafter` prints a new one and ends the old one.

`watch-suggestions.sh` checks for suggestions on the server and starts the drafting run only when there are some.
