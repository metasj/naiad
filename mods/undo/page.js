// A link at every version in the history. Without scripts, the page of a version has it.
const hint=document.getElementById("undoable")
if(hint){hint.remove()
  for(const a of document.querySelectorAll('table.list td:first-child a[href*="?rev="]')){
    const u=document.createElement("a");u.href=a.getAttribute("href").replace("?rev=","?undo&rev=");u.textContent="undo";a.after(" · ",u)}}
