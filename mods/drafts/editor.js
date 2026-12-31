// What is typed is kept as a draft on the server, and a clash with someone else's change is settled side by side.
import {hooks} from "../../ed/hooks.js"
import "./editor.css"

const $=id=>document.getElementById(id)
let timer, keeping=Promise.resolve()
const section=ed=>ed.form.elements.section // a part of the page: the draft on the server is one of the whole page
function keep(ed){clearTimeout(timer);if(!ed.dirty||ed.sending||!ed.form.dataset.title||section(ed)||ed.live)return;const t=ed.text()
  keeping=keeping.then(()=>fetch("/s/draft/"+encodeURIComponent(ed.form.dataset.title),{method:"PUT",headers:{"If-Match":ed.form.elements.base.value},body:t}))
    .then(r=>{if(r.ok&&!ed.sending&&ed.text()==t){ed.clean();ed.status.textContent="Draft saved. Others can read it, marked as unfinished."}}).catch(()=>{})}
hooks.words={save:"Publish",saving:"Publishing"}
hooks.changed.push(ed=>{clearTimeout(timer);timer=setTimeout(()=>keep(ed),2000)}) // after a pause
hooks.before.push(async()=>{clearTimeout(timer);await keeping})
hooks.refused.push(async(ed,r)=>{if(r.status!=409||!/json/.test(r.headers.get("Content-Type")))return false;clash(ed,await r.json());return true})
hooks.start.push(ed=>{addEventListener("visibilitychange",()=>{if(document.hidden)keep(ed)});addEventListener("dropdraft",()=>{clearTimeout(timer);ed.clean()})})

// Someone else changed the same passages: show both texts side by side, and let the editor choose.
function clash(ed,{rev,parts}){const box=$("clash"),both=parts.filter(p=>p.both),e=(t,c,x)=>{const n=document.createElement(t);n.className=c;if(x!=null)n.textContent=x;return n}
  ed.status.textContent="Not published yet: choose above what to keep."
  box.replaceChildren(e("p","",`Someone else changed ${both.length==1?"a passage":both.length+" passages"} that you changed too. Everything else fits together. Choose what to keep.`))
  for(const p of both){const now=p.now||[],mine=p.mine||[],d=box.appendChild(e("div","clash")),bar=e("div","bar")
    for(const [name,t,l] of [["On the page now","Keep the page\u2019s",now],["Yours","Keep yours",mine]]){const c=d.appendChild(e("div","side"));c.append(e("b","",name),e("div","words",l.join("\n").trim()||"(removed)"))}
    for(const [t,l] of [["Keep the page\u2019s",now],["Keep yours",mine],["Keep both",[...now,...(now.at(-1)?[""]:[]),...mine]]]){const b=bar.appendChild(e("button","",t));b.type="button"
      b.onclick=()=>{p.pick=l;for(const x of bar.children)x.setAttribute("aria-pressed",x==b);if(both.every(x=>x.pick))done()}}
    d.append(bar)}
  const done=()=>{if(section(ed)){section(ed).remove();document.querySelector(".sec-bar")?.remove();$("details").hidden=false} // the text is now the whole page
    ed.put(rev,parts.flatMap(p=>p.both?p.pick:p.same||[]).join("\n"));box.replaceChildren();$("mine")?.remove()
    ed.status.textContent="Both texts are together now. Check the page, then publish."}
  box.scrollIntoView({block:"nearest"})}
