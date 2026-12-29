// Tables and images shown in place. An edit in a cell changes only that cell's text in the page.
import {EditorView, Decoration, WidgetType, keymap} from "@codemirror/view"
import {StateField, EditorState, Prec, Annotation} from "@codemirror/state"
import {undo, redo} from "@codemirror/commands"
import {exists, pageOf} from "./links.js"
import {hooks} from "./hooks.js"

const DELIM=/^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$/, FENCE=/^ {0,3}(```|~~~)/, BLOCK=/^ {0,3}(#{1,6}\s|>|```|~~~|[-*+]\s)/
export const IMAGE=/^!\[\[([^\]|\n]+\.(?:jpe?g|png|gif|webp))(?:\|(\d+)?[^\]\n]*)?\]\]\s*$/i
// The ordinary Markdown form of a picture of this wiki: ![words](name.jpg)
const PLAIN=/^!\[[^\]\n]*\]\((?!\w+:|\/)(?:[^()\s]*\/)?([^()\s\/]+\.(?:jpe?g|png|gif|webp))\)\s*$/i
const named=f=>{try{return decodeURIComponent(f)}catch{return f}}

// Cells of one row. A | inside [[Page|words]] or after \ does not end a cell, as on the server.
export function cells(line){
  const out=[]; let i=line.search(/\S/), end=line.trimEnd().length
  if(line[i]=="|") i++
  for(let a=i;i<=end;i++){
    if(line[i]=="\\"&&i<end){i++;continue}
    if(line.startsWith("[[",i)){const z=line.indexOf("]]",i);if(z>0&&z<end){i=z+1;continue}}
    if(i==end||line[i]=="|"){
      if(i==end&&a==end&&out.length) break
      const s=line.slice(a,i), t=s.trim(), from=t?a+s.indexOf(t):Math.min(a+1,i)
      out.push({a,z:i,from,to:from+t.length,raw:t}); a=i+1}
  }
  return out
}
export const barePipe=t=>{let o="";for(let i=0;i<t.length;i++){
  if(t[i]=="\\"&&i+1<t.length){o+=t[i]+t[++i];continue}
  if(t.startsWith("[[",i)){const z=t.indexOf("]]",i);if(z>0){o+=t.slice(i,z+2);i=z+1;continue}}
  o+=t[i]=="|"?"\\|":t[i]}return o}
const oddSlash=s=>/(?:^|[^\\])(?:\\\\)*\\$/.test(s)
const endsPipe=s=>/(?:^|[^\\])(?:\\\\)*\|\s*$/.test(s)

const other=(doc,l)=>{for(const k of hooks.kinds){const b=k.match(doc,l);if(b)return {kind:k.name,last:l.number,by:k,...b}}}
function scanRange(doc,fromLine,toLine,startFence=""){
  const out=[], fences=[]; let fence=startFence, n=fromLine
  for(;n<=toLine;n++){
    const l=doc.line(n), t=l.text, f=t.match(FENCE)
    if(f){fences.push({from:l.from,mark:f[1]});if(!fence)fence=f[1];else if(f[1]==fence)fence="";continue}
    if(fence) continue
    const h=other(doc,l); if(h){out.push(h);n=h.last;continue}
    const m=t.startsWith("![[")?t.match(IMAGE):null, p=!m&&t.startsWith("![")?t.match(PLAIN):null
    if(m||p){out.push({kind:"image",from:l.from,to:l.to,file:m?m[1]:named(p[1]),px:m?+m[2]||0:0});continue}
    if(!t.includes("|")||n==doc.lines||/^( {4}|\t)/.test(t)) continue
    const d=doc.line(n+1); if(!d.text.includes("|")||!DELIM.test(d.text)) continue
    const head=cells(t), dl=cells(d.text); if(head.length!=dl.length) continue
    const rows=[{at:0,c:head},{at:d.from-l.from,c:dl}]; let to=d.to, k=n+2
    for(;k<=doc.lines;k++){const r=doc.line(k);if(!r.text.trim()||BLOCK.test(r.text))break;rows.push({at:r.from-l.from,c:cells(r.text)});to=r.to}
    out.push({kind:"table",from:l.from,to,rows,align:dl.map(c=>/^:.*:$/.test(c.raw)?"center":/:$/.test(c.raw)?"right":""),text:doc.sliceString(l.from,to)})
    n=k-1
  }
  return {list:out,fences,endLine:n-1}
}
export function find(doc){return scanRange(doc,1,doc.lines).list}

function hasFence(doc,from,to){
  for(let n=doc.lineAt(from).number, end=doc.lineAt(to).number;n<=end;n++) if(FENCE.test(doc.line(n).text)) return true
  return false
}
const sameBlock=(a,b)=>a.kind==b.kind&&a.from==b.from&&a.to==b.to&&!a.by&&!b.by&&(a.kind=="table"?a.text==b.text:a.file==b.file&&a.px==b.px)
export function updateScan(v,tr){
  let oldA=Infinity, oldB=-1, newA=Infinity, newB=-1
  tr.changes.iterChangedRanges((fa,ta,fb,tb)=>{if(fa<oldA)oldA=fa;if(ta>oldB)oldB=ta;if(fb<newA)newA=fb;if(tb>newB)newB=tb})
  if(oldB<0) return {...v,dirty:false}
  const doc=tr.state.doc
  if(hasFence(tr.startState.doc,oldA,oldB)||hasFence(doc,newA,newB)||hooks.kinds.length) return {...scanRange(doc,1,doc.lines),dirty:true}
  const fences=v.fences.map(f=>({from:tr.changes.mapPos(f.from),mark:f.mark}))
  let l1=Math.max(1,doc.lineAt(newA).number-1), l2=Math.min(doc.lines,doc.lineAt(newB).number+1)
  const mapped=v.list.map(b=>({b,from:tr.changes.mapPos(b.from,-1),to:tr.changes.mapPos(b.to,1)}))
  for(let grew=true;grew;){
    grew=false
    const p1=doc.line(l1).from-1, p2=doc.line(l2).to+1
    for(const m of mapped) if(m.to>=p1&&m.from<=p2){
      const a=doc.lineAt(Math.max(0,m.from)).number, b=doc.lineAt(Math.min(doc.length,m.to)).number
      if(a<l1){l1=a;grew=true} if(b>l2){l2=b;grew=true}
    }
  }
  const startPos=doc.line(l1).from
  let startFence=""
  for(const f of fences){if(f.from>=startPos)break;if(!startFence)startFence=f.mark;else if(f.mark==startFence)startFence=""}
  const res=scanRange(doc,l1,l2,startFence), endPos=doc.line(Math.max(l2,res.endLine)).to
  const shift=m=>({...m.b,from:tr.changes.mapPos(m.b.from),to:tr.changes.mapPos(m.b.to)})
  const before=[], replaced=[], after=[]
  for(const m of mapped){
    if(m.to<startPos) before.push(shift(m))
    else if(m.from>endPos) after.push(shift(m))
    else replaced.push(shift(m))
  }
  const dirty=replaced.length!=res.list.length||replaced.some((b,i)=>!sameBlock(b,res.list[i])||(newA<=b.to&&newB>=b.from))
  return {list:[...before,...res.list,...after],fences,dirty}
}

const el=(tag,cls,text)=>{const e=document.createElement(tag);if(cls)e.className=cls;if(text!=null)e.textContent=text;return e}
export const src=f=>"/f/"+encodeURIComponent(f)
const plainImgSrc=d=>/^(?:https?:|\/)/i.test(d)?d:/^\w+:/.test(d)?"":src(named(d.split("/").pop()))
export const INLINE_RE=/\\([!-/:-@[-`{-~])|!\[\[([^\]|]+\.(?:jpe?g|png|gif|webp))(?:\\?\|(\d+)?[^\]]*)?\]\]|!\[([^\]\n]*)\]\(([^)\s]+)\)|\[\[([^\]|]+)(?:\|([^\]]+))?\]\]|\[\^([^\]\s]+)\]|~~(.+?)~~|\*\*(.+?)\*\*|(?<![\w*])\*([^*\s](?:[^*]*[^*\s])?)\*(?!\w)|`([^`]+)`|\[([^\]]+)\]\(([^)\s]+)\)/gi
export const INLINE_GROUPS=new RegExp(INLINE_RE.source+"|").exec("").length-1
export function inline(raw,into,check=exists){
  const re=hooks.inline.length?new RegExp([INLINE_RE.source,...hooks.inline.map(h=>h.re)].join("|"),"gi"):INLINE_RE
  let at=0
  for(const m of raw.matchAll(re)){
    into.append(raw.slice(at,m.index)); at=m.index+m[0].length
    if(m[1]) into.append(m[1])
    else if(m[2]){const g=el("img");g.src=src(m[2]);g.alt=m[2];if(m[3])g.width=m[3];into.append(g)}
    else if(m[5]){const g=el("img");g.alt=m[4];g.src=plainImgSrc(m[5]);into.append(g)}
    else if(m[6]){const s=el("span","cm-atomic-wiki-link",m[7]??m[6].replace(/\\$/,""));into.append(s);check(pageOf(m[6])).then(ok=>{if(!ok)s.classList.add("missing")})}
    else if(m[8]) into.append(el("sup","cm-atomic-link",m[8]))
    else if(m[9]) inline(m[9],into.appendChild(el("del")),check)
    else if(m[10]) inline(m[10],into.appendChild(el("strong")),check)
    else if(m[11]) inline(m[11],into.appendChild(el("em")),check)
    else if(m[12]) into.append(el("code","",m[12]))
    else if(m[13]==null){const i=m.findIndex((x,i)=>i>INLINE_GROUPS&&x!=null);if(i>INLINE_GROUPS)into.append(hooks.inline[i-INLINE_GROUPS-1].draw(m[i]))}
    else inline(m[13],into.appendChild(el("span","cm-atomic-link")),check)
  }
  into.append(raw.slice(at))
}

class Image extends WidgetType{
  constructor(b){super();this.b=b}
  eq(o){return o.b.file==this.b.file&&o.b.px==this.b.px}
  toDOM(view){const d=el("div","pic"),i=el("img");i.src=src(this.b.file);i.alt=this.b.file;if(this.b.px)i.width=this.b.px
    i.onload=()=>view.requestMeasure()
    i.onerror=()=>d.replaceChildren(el("span","dim","Image not found: "+this.b.file))
    d.append(i);d.title="Click to change this image"
    d.onmousedown=e=>{e.preventDefault();view.dispatch({selection:{anchor:view.posAtDOM(d)+3}});view.focus()};return d}
  ignoreEvent(){return true}
}

const sync=Annotation.define()
let active=null // the cell being edited: {view: main editor, dom, r, c, ed: small editor in the cell, td}
export const activeEditor=()=>active&&active.ed
let onCell=()=>{}
export const setOnCell=f=>{onCell=f}
const wide=t=>t.rows[0].c.length
function show(td,raw){td.dataset.raw=raw;td.replaceChildren();inline(raw,td)}
function closeActive(dom){
  if(!active||(dom&&active.dom!=dom)) return null
  const prev=active; active=null; prev.ed.destroy(); prev.dom.querySelector(".tools").hidden=true; onCell(false)
  return prev
}
export function leave(){const a=closeActive(); if(a) show(a.td,a.dom.t.rows[a.r].c[a.c]?.raw??"")}
let inner=()=>[]
export const setInner=f=>{inner=f}

function enter(view,dom,r,c,end){
  leave()
  const td=dom.querySelector(`[data-r="${r}"][data-c="${c}"]`); if(!td) return
  const raw=td.dataset.raw; td.replaceChildren()
  const move=(dr,dc)=>()=>{
    let R=r+dr, C=c+dc, w=wide(dom.t); if(C>=w){C=0;R++} if(C<0){C=w-1;R--} if(R==1)R=dr<0||dc<0?0:2
    if(R<0) return true
    if(R>=dom.t.rows.length){change(view,dom,"row",dom.t.rows.length-1,0);if(dc)C=0}
    enter(view,dom,R,C,true);return true}
  const out=()=>{const p=view.posAtDOM(dom)+dom.t.to-dom.t.from;leave();view.dispatch({selection:{anchor:Math.min(p+1,view.state.doc.length)}});view.focus();return true}
  const ed=new EditorView({parent:td,state:EditorState.create({doc:raw,selection:{anchor:end?raw.length:0},extensions:[
    EditorState.transactionFilter.of(tr=>tr.docChanged&&tr.newDoc.lines>1?[]:tr),
    EditorView.clipboardInputFilter.of(t=>t.replace(/\s+/g," ")),
    keymap.of([{key:"Mod-z",run:()=>undo(view)},{key:"Mod-y",run:()=>redo(view)},{key:"Mod-Shift-z",run:()=>redo(view)}]),
    inner(),
    keymap.of([{key:"Tab",run:move(0,1),shift:move(0,-1)},{key:"Enter",run:move(1,0)},{key:"Escape",run:out}]),
    EditorView.updateListener.of(u=>{
      if(u.docChanged&&!u.transactions.some(t=>t.annotation(sync))) write(view,dom,r,c,u.state.doc.toString())
      if(u.focusChanged&&!u.view.hasFocus) setTimeout(()=>{if(active&&active.ed==ed&&!dom.contains(document.activeElement)&&!document.activeElement?.closest(".tb"))leave()},0)})]})})
  active={view,dom,r,c,ed,td}; dom.querySelector(".tools").hidden=false; onCell(true); ed.focus()
}
export function cellWriteChange(doc,t,base,r,c,text){
  const row=t.rows[r], at=base+row.at, x=row.c[c], val=barePipe(text.trim()), l=doc.lineAt(at).text
  if(x){
    const pad=oddSlash(val)&&l[x.to]=="|"?" ":""
    return x.raw!=val||pad?{from:at+x.from,to:at+x.to,insert:val+pad}:null
  }
  const last=row.c.at(-1), closed=endsPipe(l)
  return {from:at+(closed?l.trimEnd().length:last.z),insert:(closed?"":" |")+"  |".repeat(c-row.c.length)+" "+val+" |"}
}
function write(view,dom,r,c,text){
  const ch=cellWriteChange(view.state.doc,dom.t,view.posAtDOM(dom),r,c,text)
  if(ch) view.dispatch({changes:ch,userEvent:"input.type"})
}
export function delcolChanges(doc,t,base,c){
  if(wide(t)<=1) return []
  const ch=[]
  t.rows.forEach(w=>{
    const x=w.c[c]; if(!x) return
    const line=doc.lineAt(base+w.at), l=line.text
    if(wide(t)==2&&!l.trimStart().startsWith("|")&&!endsPipe(l)){
      ch.push({from:line.from,to:line.to,insert:"| "+(w.c[c==0?1:0]?.raw??"")+" |"})
    }else{
      const a=base+w.at+x.a, z=base+w.at+x.z
      ch.push(l[x.z]=="|"?{from:a,to:z+1}:{from:x.a>0&&l[x.a-1]=="|"?a-1:a,to:z})
    }
  })
  return ch
}
function change(view,dom,what,r,c){
  const t=dom.t, base=view.posAtDOM(dom), doc=view.state.doc, ch=[]
  const line=k=>doc.lineAt(base+t.rows[k].at)
  if(what=="row"){const k=Math.max(r,1);ch.push({from:line(k).to,insert:"\n|"+"  |".repeat(wide(t))})}
  if(what=="delrow"&&r>1){const l=line(r);ch.push({from:l.from-1,to:l.to})}
  if(what=="col") t.rows.forEach((w,k)=>{const x=w.c[c];if(!x)return
    const l=doc.lineAt(base+w.at).text, pad=k!=1&&oddSlash(l.slice(x.a,x.z))?" ":""
    ch.push({from:base+w.at+x.z,insert:pad+(k==1?"| --- ":"|  ")})})
  if(what=="delcol") ch.push(...delcolChanges(doc,t,base,c))
  if(what=="deltable") ch.push({from:base,to:Math.min(base+t.to-t.from+1,doc.length)})
  if(ch.length) view.dispatch({changes:ch,userEvent:"input"})
}
function draw(dom,view){
  const t=dom.t, table=el("table"), w=wide(t)
  t.rows.forEach((row,r)=>{if(r==1)return
    const tr=table.appendChild(el("tr"))
    for(let c=0;c<w;c++){const td=tr.appendChild(el(r?"td":"th"));td.dataset.r=r;td.dataset.c=c;if(t.align[c])td.style.textAlign=t.align[c];show(td,row.c[c]?.raw??"")}})
  dom.querySelector("table")?.remove(); dom.append(table)
  dom.shape=t.rows.length+"x"+w+t.align
}
class Table extends WidgetType{
  constructor(b,text){super();this.b=b;this.text=text}
  eq(o){return o.text==this.text}
  toDOM(view){
    const dom=el("div","tbl"), bar=dom.appendChild(el("div","tools")); bar.hidden=true
    for(const [w,label] of [["row","Add row"],["col","Add column"],["delrow","Delete row"],["delcol","Delete column"],["deltable","Delete table"]]){
      const b=bar.appendChild(el("button","",label));b.type="button";b.onmousedown=e=>e.preventDefault()
      b.onclick=()=>{if(!active)return;const {r,c}=active;leave();change(view,dom,w,r,c)
        if(dom.isConnected)enter(view,dom,w=="row"?Math.max(r,1)+1:w=="delrow"?Math.max(0,r==2?0:r-1):r,w=="col"?c+1:w=="delcol"?Math.max(0,c-1):c,true);else view.focus()}}
    dom.t=this.b; draw(dom,view)
    dom.addEventListener("mousedown",e=>{const td=e.target.closest("td,th");if(!td||(active&&active.td==td))return
      e.preventDefault();enter(view,dom,+td.dataset.r,+td.dataset.c,true)})
    return dom}
  updateDOM(dom,view){
    if(!dom.t) return false
    dom.t=this.b
    if(dom.shape!=this.b.rows.length+"x"+wide(this.b)+this.b.align){closeActive(dom);draw(dom,view);return true}
    for(const td of dom.querySelectorAll("td,th")){
      const raw=this.b.rows[td.dataset.r].c[td.dataset.c]?.raw??""
      if(active&&active.td==td){const now=active.ed.state.doc.toString()
        if(barePipe(now.trim())!=raw) active.ed.dispatch({changes:{from:0,to:now.length,insert:raw},annotations:sync.of(true)})
        td.dataset.raw=raw}
      else if(td.dataset.raw!=raw) show(td,raw)}
    return true}
  destroy(dom){closeActive(dom)}
  ignoreEvent(){return true}
}

// Draw cells and boxes again when what they show depends on another part of the page.
export function redraw(test){for(const x of document.querySelectorAll("#cm .tbl td,#cm .tbl th"))if(test(x.dataset.raw||"")&&!(active&&active.td==x))show(x,x.dataset.raw)
  for(const x of document.querySelectorAll("#cm .box"))x.redraw?.()}

const solid=b=>b.kind=="table"||b.by?.solid // stays a picture of itself when the cursor comes near
const showImg=(b,s)=>s.to<b.from||s.from>b.to||s.from<=b.from&&s.to>=b.to&&!s.empty
const build=(state,list)=>{const s=state.selection.main
  return Decoration.set([...list.flatMap(b=>b.by?.lines?.(b)||[]),...list.filter(b=>solid(b)||showImg(b,s)).map(b=>Decoration.replace({block:true,
    widget:b.by?b.by.widget(b,state):b.kind=="table"?new Table(b,b.text??state.sliceDoc(b.from,b.to)):new Image(b)}).range(b.from,b.to))],true)}
const atomicOf=list=>Decoration.set(list.filter(solid).map(b=>Decoration.mark({}).range(b.from,b.to)))
export const blocksField=StateField.define({
  create:s=>{const {list,fences}=scanRange(s.doc,1,s.doc.lines);return {list,fences,deco:build(s,list),atomic:atomicOf(list)}},
  update(v,tr){
    if(!tr.docChanged){
      if(!tr.selection) return v
      const a=tr.startState.selection.main, b=tr.state.selection.main
      return v.list.some(x=>!solid(x)&&showImg(x,a)!=showImg(x,b))?{...v,deco:build(tr.state,v.list)}:v
    }
    const {list,fences,dirty}=updateScan(v,tr)
    if(!list.length&&!v.list.length) return {...v,list,fences}
    if(!dirty&&!list.some(x=>x.by)&&!v.list.some(x=>!solid(x)&&!showImg(x,tr.startState.selection.main))&&!list.some(x=>!solid(x)&&!showImg(x,tr.state.selection.main)))
      return {list,fences,deco:v.deco.map(tr.changes),atomic:v.atomic.map(tr.changes)}
    return {list,fences,deco:build(tr.state,list),atomic:atomicOf(list)}},
  provide:f=>[EditorView.decorations.from(f,v=>v.deco),EditorView.atomicRanges.of(v=>v.state.field(f).atomic)]})
export const blocks=()=>Prec.high(blocksField)
