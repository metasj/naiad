// What the editor asks the server: title completion, and which linked pages exist.
import {ViewPlugin, Decoration} from "@codemirror/view"
import {StateEffect, RangeSetBuilder} from "@codemirror/state"

const inside=()=>typeof document!="undefined"&&document.getElementById("edit")?.dataset.in||""
export const suggest=async q=>(await (await fetch("/s/suggest?q="+encodeURIComponent(q)+"&in="+encodeURIComponent(inside()))).json())
const known=new Map() // title -> Promise<boolean>
let batch=null
const answer=StateEffect.define(), missing=new Set(), views=new Set()

export const pageOf=t=>t.replace(/\\$/,"").split("#")[0].trim()
export function exists(title){
  if(!title) return Promise.resolve(true)
  if(!known.has(title)){
    if(!batch){
      const names=new Set(), done=new Promise(r=>setTimeout(r,30)).then(async()=>{
        batch=null
        try{
          const r=await fetch("/s/exists",{method:"POST",body:new URLSearchParams([["in",inside()],...[...names].map(n=>["t",n])])})
          if(!r.ok) throw 0
          const m=new Set(await r.json()) // the missing ones
          if(m.size){for(const t of m)missing.add(t);for(const w of views)try{w.dispatch({effects:answer.of(0)})}catch{}}
          return m
        }catch{
          for(const n of names) known.delete(n)
          return null
        }
      })
      batch={names,done}
    }
    batch.names.add(title); known.set(title,batch.done.then(m=>m?!m.has(title):true))
  }
  return known.get(title)
}
export const openPage=t=>window.open("/s/to?"+new URLSearchParams({in:inside(),t:pageOf(t)}),"_blank","noopener")

export function _resetLinkCache(){known.clear();missing.clear();batch=null}

// The component colours [[Page]] by whether the page exists. This does the same for [[Page|words]].
const mark=Decoration.mark({class:"missing"})
export function findLabelled(doc,from,to){
  const out=[]
  for(const m of doc.sliceString(from,to).matchAll(/\[\[([^\]|\n]+)\|([^\]\n]+)\]\]/g)){
    const start=from+m.index
    if(start>0&&doc.sliceString(start-1,start)=="!") continue // embeds like ![[up.jpg|440]]
    const end=start+m[0].length-2
    out.push({title:pageOf(m[1]),from:end-m[2].length,to:end})
  }
  return out
}
export const labelled=ViewPlugin.fromClass(class{
  constructor(v){views.add(v);this.view=v;this.build(v)}
  destroy(){views.delete(this.view)}
  update(u){if(u.docChanged||u.viewportChanged||u.transactions.some(t=>t.effects.some(e=>e.is(answer))))this.build(u.view)}
  build(v){
    const b=new RangeSetBuilder()
    for(const {from,to} of v.visibleRanges) for(const x of findLabelled(v.state.doc,from,to)){
      if(missing.has(x.title)) b.add(x.from,x.to,mark)
      else if(!known.has(x.title)) exists(x.title)}
    this.decorations=b.finish()
  }},{decorations:p=>p.decorations})

export const links=wikiLinks=>[wikiLinks({
  suggest:async q=>q.trim().length<2?[]:(await suggest(q.trim())).map(t=>({target:t,label:t})),
  serializeSuggestion:s=>s.target+"]]", debounceMs:80,
  resolve:async t=>({target:t,label:t,status:await exists(pageOf(t))?"resolved":"missing"}),
  onOpen:openPage, openOnClick:false}),labelled]
