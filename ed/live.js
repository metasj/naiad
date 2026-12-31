// Writing together: joins the room of the page, sends what is typed here and takes in what the others type (live.go).
import {collab, receiveUpdates, sendableUpdates, getSyncedVersion} from "@codemirror/collab"
import {ChangeSet, Compartment, StateEffect, StateField, Transaction} from "@codemirror/state"
import {Decoration, EditorView, WidgetType} from "@codemirror/view"

const move=StateEffect.define() // {me,name,at}, or at -1 for one who left
class Cursor extends WidgetType{
  constructor(me,name){super();this.me=me;this.name=name}
  eq(o){return o.me==this.me}
  toDOM(){const d=document.createElement("span");d.className="peer";d.style.setProperty("--peer",hue(this.name));d.dataset.name=this.name;return d}
  ignoreEvent(){return true}}
const hue=n=>`hsl(${[...n].reduce((h,c)=>(h*31+c.charCodeAt(0))%360,7)} 65% 42%)`
const cursors=StateField.define({create:()=>Decoration.none,provide:f=>EditorView.decorations.from(f),
  update(d,tr){d=d.map(tr.changes)
    for(const e of tr.effects) if(e.is(move)) d=d.update({filter:(a,b,x)=>x.spec.widget.me!=e.value.me,
      add:e.value.at<0?[]:[Decoration.widget({widget:new Cursor(e.value.me,e.value.name),side:1}).range(Math.min(e.value.at,tr.newDoc.length))]})
    return d}})

export function live({view,form,cut,setHead,headTouched,untouched,who}){
  const title=decodeURIComponent(form.action.split("/").slice(3).join("/")).replace(/^w\//,"")
  const me=Math.random().toString(36).slice(2), slot=new Compartment(); let id="", busy=false, others=[], sent=-1
  const post=o=>fetch("/s/live",{method:"POST",body:new URLSearchParams({title,me,id,...o})})
  view.dispatch({effects:StateEffect.appendConfig.of(slot.of([]))})
  const from=new EventSource("/s/live?"+new URLSearchParams({title,me}))
  const alone=why=>{from.close();if(id)who(why);id="";form.elements.live.value="";view.dispatch({effects:slot.reconfigure([])})}
  async function push(){
    if(busy||!id) return
    const all=sendableUpdates(view.state); if(!all.length) return
    busy=true
    try{const r=await post({v:getSyncedVersion(view.state),steps:JSON.stringify(all.map(u=>u.changes))})
      if(r.status==410||r.status==413) alone("You are writing alone again. Your text is still here.")
    }catch{} // no connection: it is sent when the server is back
    busy=false; if(id&&sendableUpdates(view.state).length) setTimeout(push,120)
  }
  const place=()=>{if(!id||others.length<1||sendableUpdates(view.state).length)return
    const at=view.state.selection.main.head;if(at!=sent)post({at:sent=at}).catch(()=>{})}
  let since=null // what changed since this editor sent its text to be saved
  const typing=EditorView.updateListener.of(u=>{if(since)since=since.compose(u.changes);if(u.docChanged)setTimeout(push,30)
    if(u.docChanged||u.selectionSet){clearTimeout(place.t);place.t=setTimeout(place,200)}})
  function take(v,steps){
    const have=getSyncedVersion(view.state); if(v>have) throw 0
    const news=steps.slice(have-v).map(([clientID,c])=>({clientID,changes:ChangeSet.fromJSON(c)}))
    if(news.length) view.dispatch(receiveUpdates(view.state,news))
  }
  from.onmessage=e=>{const m=JSON.parse(e.data)
    try{
      if(m.id&&!id){ // the first word from the server
        if(!untouched()) return from.close() // somebody was typing before the room was open
        const [h,t]=cut(m.text||""); if(m.text!==undefined&&t!=view.state.doc.toString()) view.dispatch({changes:{from:0,to:view.state.doc.length,insert:t},annotations:Transaction.addToHistory.of(false)})
        id=form.elements.live.value=m.id; form.elements.base.value=m.base
        view.dispatch({effects:slot.reconfigure([collab({startVersion:0,clientID:me}),cursors,typing])})
      }else if(m.id&&m.id!=id) return alone("The connection was lost for a while, and you are writing alone. Your text is still here.")
      if(m.steps) take(m.v,m.steps)
      if(m.who){others=m.who;sent=-1;place();who(m.who)}
      if(m.left) view.dispatch({effects:move.of({me:m.left,at:-1})})
      if(m.at!==undefined&&m.me!=me) view.dispatch({effects:move.of(m)})
      if(m.base) form.elements.base.value=m.base
      if(m.head!==undefined&&!headTouched()) setHead(m.head?`---\n${m.head}\n---\n`:"")
      if(m.saved) who(others,m.saved)
      if(m.shut) alone("You are writing alone again. Your text is still here.")
      push()
    }catch(x){console.error(x);alone("You are writing alone again. Your text is still here.")}}
  const settle=async()=>{for(let i=0;i<40&&id&&sendableUpdates(view.state).length;i++){push();await new Promise(r=>setTimeout(r,50))}}
  return {alone, async saving(){await settle();since=ChangeSet.empty(view.state.doc.length);this.was=view.state.doc.toString()},
    async merged(rev,raw){ // the page had an edit from outside: bring it to those who write on
      if(!id||others.length<2) return
      const a=this.was, b=cut(await raw())[1]; let i=0, j=0
      while(i<a.length&&a[i]==b[i]) i++
      while(j<a.length-i&&j<b.length-i&&a[a.length-1-j]==b[b.length-1-j]) j++
      view.dispatch({changes:ChangeSet.of({from:i,to:a.length-j,insert:b.slice(i,b.length-j)},a.length).map(since)})
      await settle(); await post({base:rev})}}
}
