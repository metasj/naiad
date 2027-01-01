# Live scratchpad

Several editors type in one page, or in one section of it, at the same time and see each other's cursors. It is part of Spring. `testdata/live_browsers.py` tries it with two editors in Chromium, Firefox and WebKit.

- **Live** in the toolbar of the editor starts a session. Others see a line at the top of the page: "Join live" opens the editor and takes them in. Whoever presses Edit instead is asked first. `/s/live` lists the open sessions.
- **Save this version** writes an ordinary version into the history of the page, with everyone who took part named in the summary. **End & save** saves and closes it. What others saved in the page meanwhile is merged in; if both changed the same words, the save is refused and the session stays open.
- A session's text is stored every two seconds and when the server stops, and comes back with the next start. A discarded session can be brought back for seven days.
- Only signed-in editors see sessions. The limits of the modules `join` and `hold` count here too.
- A session holds up to 512 KB of text. There can be 200 at once, and five begun by one account.

It uses the change sets of CodeMirror over plain HTTP (events from the server, and `POST`), with no further library. `live.js` is loaded only when a session starts or someone joins one.
