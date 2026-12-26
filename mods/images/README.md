# Images

`![[plough.jpg|440|right]]` shows an image 440 pixels wide at the right. A paragraph in `*italics*` below it is its caption. Images can be uploaded from the editor, pasted or dropped (JPEG, PNG, GIF, WebP, up to 30 MB). Each upload gets a page with the file's name for its description and source. A picture has at most 40 million pixels, 20 million with 16-bit colors or 13 million in a progressive JPEG, because reading one takes memory. Smaller copies are made once, when first asked for, in `files/thumb/`, which can be deleted at any time. `naiad backup` leaves out the originals in `files/`; `deploy/backup.sh` backs up both.

Without this module, images show at their width, captions are paragraphs in italics, and nothing can be uploaded.
