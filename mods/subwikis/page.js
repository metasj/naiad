// The overview of a topic: open all lead sections, or close them again.
const openAll=document.getElementById("openall")
if(openAll) openAll.onclick=()=>{const l=[...document.querySelectorAll("details.option")], open=l.some(d=>!d.open)
  for(const d of l) d.open=open; openAll.textContent=open?"Collapse all":"Uncollapse all"}
