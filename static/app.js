const q=document.getElementById("q"), l=document.getElementById("titles"); let t, n=0
q.addEventListener("input",()=>{clearTimeout(t); if(q.value.length<2){n++;l.replaceChildren();return}
  t=setTimeout(async()=>{const me=++n, r=await fetch("/s/suggest?q="+encodeURIComponent(q.value)), a=await r.json()
    if(me==n) l.replaceChildren(...a.map(x=>{const o=document.createElement("option");o.value=x;return o}))},80)})
