// Comments in the reader's language: new ones and finished translations come in while the page is open.
const talk=document.getElementById("talk"), open=document.getElementById("open")
if(talk){
  const pick=talk.elements.lang; pick.onchange=()=>talk.requestSubmit(); talk.querySelector("button").hidden=true
  if(pick.value&&open){
    const words=JSON.parse(talk.dataset.words), notes=document.getElementById("notes"), text=document.querySelector("#say textarea")
    const label=()=>{for(const e of notes.querySelectorAll("h2,button,label")) for(const n of e.childNodes) if(n.nodeType==3&&words[n.data.trim()]) n.data=n.data.replace(n.data.trim(),words[n.data.trim()])
      if(text&&words[text.placeholder]) text.placeholder=words[text.placeholder]}
    const part=(e,s)=>[...e.children].find(c=>c.matches(s))
    let was="", quiet=0, tag=""
    const look=async()=>{
      if(!document.hidden){
        const r=await fetch("/s/talk?page="+talk.dataset.page,{headers:tag?{"If-None-Match":tag}:{}}).catch(()=>0), t=r&&r.status==200?await r.text():was
        if(r&&r.ok) tag=r.headers.get("ETag")
        quiet=t==was?quiet+1:0
        if(t!=was){was=t
          for(const n of new DOMParser().parseFromString(t,"text/html").querySelectorAll(".note[id]")){
            const now=document.getElementById(n.id), said=part(n,".said")
            if(now){const old=part(now,".said");if(old&&said&&old.innerHTML!=said.innerHTML&&!old.querySelector("details[open]")) old.replaceWith(said)}
            else{const up=n.parentElement.closest(".note"), to=up&&document.getElementById(up.id);if(to) to.insertBefore(n,part(to,"form.bar")||null);else open.append(n)}}
          label()}}
      setTimeout(look,quiet<100?2000:15000)}   // after a few quiet minutes, less often
    if(pick.value=="ar") notes.dir="rtl"
    label();look()
  }
}
