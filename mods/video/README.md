# Video & Timed Text (`mod/video`)

First design for Naiad Spring Task 4: browser-native `<video controls preload="none">` with a thin vanilla JS layer, pure-Go container validation on the shared `/s/uploads` resumable upload seam, multi-language WebVTT/SRT captions stored as ordinary wiki pages (`<file>.<lang>.vtt`), and server-rendered accessible HTML transcripts.

- Declares `CSP: {"media-src": "'self'"}` via `Module.CSP`.
- Zero video bytes are requested before the viewer presses Play (`preload="none"` + `loading="lazy"`).
- Switching caption languages updates `TextTrack.mode` without pausing or seeking playback.
- Transcripts are rendered server-side in `<details class="nv-trans">` so they remain readable and searchable with JavaScript disabled.
