# Films and sound, with captions

`![[talk.webm]]`, alone on its line, shows a player. A paragraph in `*italics*` below it is its caption. The browser plays the file itself, and loads nothing of it before someone presses Play.

- **Files:** WebM, MP4, Ogg, Opus, MP3, M4A and WAV, added on the page `/f/` and sent in pieces by the module `uploads`, 40 MB each unless `-upload-max` says otherwise. A film copied into the folder of files by hand is not found, as a picture would be. The server looks at the beginning of a file to see that it is what its name says. It converts nothing.
- **A part of a film:** `![[talk.webm#t=95,120]]` plays seconds 95 to 120, and `crop=x,y,w,h` shows a part of the picture. The editor has a dialog for both. The file stays as it is.
- **Captions** are ordinary pages beside the film: `talk.webm.en.vtt`, `talk.webm.fr.vtt`, in WebVTT or SRT. So they have histories and can be corrected like all pages. Readers change the language while the film plays.
- **Chapters** are the page `talk.webm.chapters.vtt`. `![[talk.webm#Name of a chapter]]` plays only that one.
- **Transcript:** the captions also stand below the player as text, closed at first, which can be read and searched without JavaScript.

Light shows a link to the film in place of the player, and the captions as pages.
