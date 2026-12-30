const q=document.getElementById("q"), l=document.getElementById("titles"); let t, n=0
q.addEventListener("input",()=>{clearTimeout(t); if(q.value.length<2){n++;l.replaceChildren();return}
  t=setTimeout(async()=>{const me=++n, r=await fetch("/s/suggest?q="+encodeURIComponent(q.value)+(q.form.in?"&in="+encodeURIComponent(q.form.in.value):"")), a=await r.json()
    if(me==n) l.replaceChildren(...a.map(x=>{const o=document.createElement("option");o.value=x;return o}))},80)})

// Recent changes: once a minute, while someone is looking.
const live=document.getElementById("live")
if(live) setInterval(async()=>{if(document.hidden) return
  const r=await fetch(location.href).catch(()=>0); if(!r||!r.ok) return
  const d=new DOMParser().parseFromString(await r.text(),"text/html").getElementById("live"); if(d) live.replaceChildren(...d.childNodes)},60000)
