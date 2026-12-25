// A small dialog next to the text, for modules.
import {suggest} from "./links.js"
import "./popup.css"

export const el=(tag,cls,text)=>{const e=document.createElement(tag);if(cls)e.className=cls;if(text!=null)e.textContent=text;return e}
let box=null
export const close=()=>{box?.remove();box=null}
document.addEventListener("mousedown",e=>{if(box&&!box.keep&&!box.contains(e.target)&&!e.target.closest?.(".opens"))close()})
export function open(rect,label){
  close();box=el("div","popup");box.setAttribute("role","dialog");box.setAttribute("aria-label",label)
  box.onkeydown=e=>{if(e.key=="Escape"){e.preventDefault();const b=box.back;close();b?.()}}
  document.body.append(box)
  box.style.left=Math.max(6,Math.min(rect.left,innerWidth-Math.min(430,innerWidth-12)-6))+scrollX+"px";box.style.top=rect.bottom+scrollY+6+"px"
  return box}
export const oneLine=t=>t.replace(/\s+/g," ").trim()
// The text of an entry, with the wiki's own pages offered while typing.
export function field(value,done,label="Source"){
  const wrap=el("div"),t=el("textarea"),hits=el("div","hits");t.rows=3;t.value=value;t.placeholder=label=="Source"?"Author, title, year, link. Or type the name of a page here.":label;t.setAttribute("aria-label",label)
  let n=0
  t.oninput=async()=>{const q=t.value.slice(0,t.selectionStart).split(/[\n,;]|\]\]/).pop().trim().replace(/^\[\[/,""),k=++n;if(q.length<2){hits.replaceChildren();return}
    const l=(await suggest(q).catch(()=>[])).slice(0,5);if(k!=n)return
    hits.replaceChildren(...l.map(p=>{const b=el("button","","Page: "+p);b.type="button";b.onclick=()=>{const at=t.value.slice(0,t.selectionStart).lastIndexOf(q);t.value=t.value.slice(0,at).replace(/\[\[$/,"")+"[["+p+"]]"+t.value.slice(t.selectionStart);hits.replaceChildren();t.focus()};return b}))}
  t.onkeydown=e=>{if(e.key=="Enter"&&!e.shiftKey){e.preventDefault();done()}}
  wrap.append(t,hits);return {wrap,t}}
export const button=(label,f)=>{const b=el("button","",label);b.type="button";b.onclick=f;return b}
