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

// The one change that makes b out of a.
function between(a,b){let i=0,j=0
  while(i<a.length&&a[i]==b[i]) i++
  while(j<a.length-i&&j<b.length-i&&a[a.length-1-j]==b[b.length-1-j]) j++
  return ChangeSet.of({from:i,to:a.length-j,insert:b.slice(i,b.length-j)},a.length)}
const kept=" Your text is still here."

// o: view, form, cut, setHead, headTouched(), dirty(), who(names, saved), over(why)
export function live(o){
  const {view,form,cut}=o, el=form.elements, slot=new Compartment(), pause=n=>new Promise(r=>setTimeout(r,n))
  let me="", id="", from=null, busy=false, others=[], sent=-1, since=null, was=""
  view.dispatch({effects:StateEffect.appendConfig.of(slot.of([]))})
  const doc=()=>view.state.doc.toString(), waiting=()=>id?sendableUpdates(view.state):[]
  const post=f=>fetch("/s/live",{method:"POST",body:new URLSearchParams({me,id,...f})})
  const setPlace=p=>{el.base.value=p.base;el.tail.value=p.Tail;if(el.at)el.at.value=p.At}
  function stop(why=""){from?.close();from=null;id="";others=[];el.live.value="";view.dispatch({effects:slot.reconfigure([])});o.over(why)}
  async function push(){
    if(busy||!waiting().length) return
    busy=true; let wait=120
    try{const r=await post({v:getSyncedVersion(view.state),steps:JSON.stringify(waiting().map(u=>u.changes))})
      if(r.status>=400&&r.status<500) stop("You are writing alone again."+kept)
    }catch{wait=1000} // no connection: it is sent when the server is back
    busy=false; if(waiting().length) setTimeout(push,wait)
  }
  function place(){if(!others.length||waiting().length)return
    const at=view.state.selection.main.head;if(at!=sent)post({at:sent=at}).catch(()=>{})}
  const typing=EditorView.updateListener.of(u=>{
    if(since)since=since.compose(u.changes)
    if(u.docChanged)setTimeout(push,30)
    if(u.docChanged||u.selectionSet){clearTimeout(place.t);place.t=setTimeout(place,200)}})
  function take(v,steps){
    const have=getSyncedVersion(view.state); if(v>have) throw 0
    const news=steps.slice(have-v).map(([clientID,c])=>({clientID,changes:ChangeSet.fromJSON(c)}))
    if(news.length) view.dispatch(receiveUpdates(view.state,news))
  }
  function enter(m){
    if(o.dirty()&&m.first!=el.base.value) return stop("The others started from another version. Save your text first, then join.")
    const start=cut(m.text)[1], mine=doc(), quiet=Transaction.addToHistory.of(false)
    try{
      if(start!=mine) view.dispatch({changes:between(mine,start),annotations:quiet})
      id=el.live.value=m.id
      view.dispatch({effects:slot.reconfigure([collab({startVersion:0,clientID:me}),cursors,typing])})
      since=ChangeSet.empty(start.length); take(0,m.steps)
      if(o.dirty()) view.dispatch({changes:between(start,mine).map(since)}) // what was typed before joining
    }catch(x){id="";view.dispatch({effects:slot.reconfigure([]),changes:between(doc(),mine)});throw x}
    since=null; o.who([])
  }
  function hear(m){
    if(m.id&&!id) enter(m)
    else if(m.id&&m.id!=id) return stop("The connection was lost for a while, and you are writing alone."+kept)
    else if(m.steps) take(m.v,m.steps)
    if(!id) return
    if(m.who){others=Object.keys(m.who).filter(k=>k!=me).map(k=>m.who[k]);sent=-1;place();o.who(others)}
    if(m.left) view.dispatch({effects:move.of({me:m.left,at:-1})})
    if(m.at!==undefined&&m.me!=me) view.dispatch({effects:move.of(m)})
    if(m.place) setPlace(m.place)
    if(m.head!==undefined&&!o.headTouched()) o.setHead(m.head?`---\n${m.head}\n---\n`:"")
    if(m.saved) o.who(others,m.saved)
    if(m.shut) return stop("You are writing alone again."+kept)
    push()
  }
  const settle=async()=>{for(let i=0;i<40&&waiting().length;i++){push();await pause(50)}}
  return {on:()=>!!id, stop,
    start(){me=Math.random().toString(36).slice(2)
      from=new EventSource("/s/live?"+new URLSearchParams({me,title:form.dataset.title,base:el.base.value,at:el.at?.value||0,tail:el.tail.value}))
      from.onmessage=e=>{try{hear(JSON.parse(e.data))}catch(x){console.error(x);stop("You are writing alone again."+kept)}}
      from.onerror=()=>{if(!id&&from)stop("This page can't be opened for live writing just now.")}},
    async saving(){await settle();since=ChangeSet.empty(view.state.doc.length);was=doc()},
    async saved(rev,merged,raw){ // everyone goes on from the version that was saved
      if(id&&merged&&!el.at){ // the page had an edit from outside: bring it to those who write here
        view.dispatch({changes:between(was,cut(await raw())[1]).map(since)})
        await settle();await post({base:rev})}
      since=null
      for(let i=0;i<40&&id&&el.base.value!=rev;i++) await pause(50)}}
}
