// Point at a reference to read its source.
for(const a of document.querySelectorAll("article a.footnote-ref")){const n=document.getElementById(decodeURIComponent(a.hash.slice(1)));if(n){const c=n.cloneNode(true);c.querySelectorAll(".footnote-backref").forEach(b=>b.remove());a.title=c.textContent.trim()}}
