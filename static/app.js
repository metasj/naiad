const q=document.getElementById("q"), l=document.getElementById("titles"); let t, n=0
q.addEventListener("input",()=>{clearTimeout(t); if(q.value.length<2){n++;l.replaceChildren();return}
  t=setTimeout(async()=>{const me=++n, r=await fetch("/s/suggest?q="+encodeURIComponent(q.value)), a=await r.json()
    if(me==n) l.replaceChildren(...a.map(x=>{const o=document.createElement("option");o.value=x;return o}))},80)})
// Back from the editor leads to the heading it was opened at.
addEventListener("click",e=>{const a=e.target.closest(".ed"); if(a){history.scrollRestoration="manual"; history.replaceState(null,"",a.hash)}})
if(history.scrollRestoration=="manual"&&location.hash) location.replace(location.hash)
