// What the editor asks the server: title completion, and which linked pages exist.
import {ViewPlugin, Decoration} from "@codemirror/view"
import {StateEffect, RangeSetBuilder} from "@codemirror/state"
import {wikiLinks} from "@atomic-editor/editor"

const inside=()=>document.getElementById("edit")?.dataset.in||""
export const suggest=async q=>(await (await fetch("/s/suggest?q="+encodeURIComponent(q)+"&in="+encodeURIComponent(inside()))).json())
const known=new Map() // title -> exists
let batch=null
export const pageOf=t=>t.replace(/\\$/,"").split("#")[0].trim()
export function exists(title){
  if(!title) return Promise.resolve(true)
  if(!known.has(title)){
    if(!batch){
      const names=new Set(), done=new Promise(r=>setTimeout(r,30)).then(async()=>{
        batch=null
        const r=await fetch("/s/exists",{method:"POST",body:new URLSearchParams([["in",inside()],...[...names].map(n=>["t",n])])})
        return new Set(r.ok?await r.json():[]) // the missing ones
      }).catch(()=>new Set())
      batch={names,done}
    }
    batch.names.add(title); known.set(title,batch.done.then(missing=>!missing.has(title)))
  }
  return known.get(title)
}
export const openPage=t=>window.open("/s/to?"+new URLSearchParams({in:inside(),t:pageOf(t)}),"_blank","noopener")

// The component colours [[Page]] by whether the page exists. This does the same for [[Page|words]].
const answer=StateEffect.define(), missing=new Set(), asked=new Set()
const mark=Decoration.mark({class:"missing"})
const labelled=ViewPlugin.fromClass(class{
  constructor(v){this.build(v)}
  update(u){if(u.docChanged||u.viewportChanged||u.transactions.some(t=>t.effects.some(e=>e.is(answer))))this.build(u.view)}
  build(v){
    const b=new RangeSetBuilder()
    for(const {from,to} of v.visibleRanges) for(const m of v.state.sliceDoc(from,to).matchAll(/\[\[([^\]|\n]+)\|([^\]\n]+)\]\]/g)){
      const t=pageOf(m[1]); if(missing.has(t)){const e=from+m.index+m[0].length-2;b.add(e-m[2].length,e,mark)}
      else if(!asked.has(t)){asked.add(t);exists(t).then(ok=>{if(!ok){missing.add(t);try{v.dispatch({effects:answer.of(0)})}catch{}}})}}
    this.decorations=b.finish()
  }},{decorations:p=>p.decorations})

export const links=()=>[wikiLinks({
  suggest:async q=>q.trim().length<2?[]:(await suggest(q.trim())).map(t=>({target:t,label:t})),
  serializeSuggestion:s=>s.target+"]]", debounceMs:80,
  resolve:async t=>({target:t,label:t,status:await exists(pageOf(t))?"resolved":"missing"}),
  onOpen:openPage, openOnClick:false}),labelled]
