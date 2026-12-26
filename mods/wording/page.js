// Another level for all comments, without losing one's place or a half-written reply.
const pick=document.getElementById("wording")
if(pick){
  pick.querySelector("button").hidden=true
  let last=0
  pick.onchange=async()=>{
    const mine=++last, r=await fetch(pick.action,{method:"POST",body:new URLSearchParams(new FormData(pick))}).catch(()=>0)
    if(!r||!r.ok) return pick.submit()
    const d=new DOMParser().parseFromString(await r.text(),"text/html")
    if(mine!=last) return                       // another level was chosen meanwhile
    const see=[...document.querySelectorAll("#notes .note")].find(n=>n.getBoundingClientRect().top>=pick.getBoundingClientRect().bottom-4), was=see&&see.getBoundingClientRect().top
    for(const n of d.querySelectorAll(".ways")){const old=document.getElementById(n.id);if(old) old.replaceWith(n)}
    document.getElementById("worded").replaceWith(d.getElementById("worded"))
    if(see) scrollBy({top:see.getBoundingClientRect().top-was,behavior:"instant"})
  }
}
