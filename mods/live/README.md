# Live scratchpad (`mod/live`)

A minimal 10% Spring brainstorming and scratchpad toggle (Task 1):

- Click **Live** in the editor toolbar to turn the whole page or any `## Section` into a shared-cursor Markdown zone, or click the banner on a page where a live session is already open to join.
- Uses CodeMirror 6's built-in `ChangeSet` OT format over plain HTTP (`SSE` + `POST`, zero WebSocket or third-party dependencies), checkpoints plain text to SQLite every 2 seconds, and loads `/s/static/live.js` lazily only when a session starts or is joined.
- Anyone can click **Save this version** during a session (or **End live session**) to write an ordinary revision into the page's normal history with co-authors credited in the edit summary.
- Visit `/s/live` to see open sessions.
