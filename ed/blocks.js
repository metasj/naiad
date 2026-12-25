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
const barePipe=t=>{let o="";for(let i=0;i<t.length;i++){
  if(t[i]=="\\"&&i+1<t.length){o+=t[i]+t[++i];continue}
  if(t.startsWith("[[",i)){const z=t.indexOf("]]",i);if(z>0){o+=t.slice(i,z+2);i=z+1;continue}}
  o+=t[i]=="|"?"\\|":t[i]}return o}

const other=(doc,l)=>{for(const k of hooks.kinds){const b=k.match(doc,l);if(b)return {kind:k.name,last:l.number,by:k,...b}}}
export function find(doc){
  const out=[]; let fence=""
  for(let n=1;n<=doc.lines;n++){
    const l=doc.line(n), t=l.text, f=t.match(FENCE)
    if(f){if(!fence)fence=f[1];else if(f[1]==fence)fence="";continue}
    if(fence) continue
    const h=other(doc,l); if(h){out.push(h);n=h.last;continue}
    const m=t.startsWith("![[")&&t.match(IMAGE)
    const p=!m&&t.startsWith("![")&&t.match(PLAIN)
    if(p){out.push({kind:"image",from:l.from,to:l.to,file:named(p[1]),px:0});continue}
    if(m){out.push({kind:"image",from:l.from,to:l.to,file:m[1],px:+m[2]||0});continue}
    if(!t.includes("|")||n==doc.lines||/^( {4}|\t)/.test(t)) continue
    const d=doc.line(n+1); if(!d.text.includes("|")||!DELIM.test(d.text)) continue
    const head=cells(t), dl=cells(d.text); if(head.length!=dl.length) continue
    const rows=[{at:0,c:head},{at:d.from-l.from,c:dl}]; let to=d.to, k=n+2
    for(;k<=doc.lines;k++){const r=doc.line(k);if(!r.text.trim()||BLOCK.test(r.text))break;rows.push({at:r.from-l.from,c:cells(r.text)});to=r.to}
    out.push({kind:"table",from:l.from,to,rows,align:dl.map(c=>/^:.*:$/.test(c.raw)?"center":/:$/.test(c.raw)?"right":"")})
    n=k-1
  }
  return out
}

const el=(tag,cls,text)=>{const e=document.createElement(tag);if(cls)e.className=cls;if(text!=null)e.textContent=text;return e}
export const src=f=>"/f/"+encodeURIComponent(f)
const INLINE=/\\([!-/:-@[-`{-~])|!\[\[([^\]|]+\.(?:jpe?g|png|gif|webp))(?:\\?\|(\d+)?[^\]]*)?\]\]|\[\[([^\]|]+)(?:\|([^\]]+))?\]\]|\*\*(.+?)\*\*|(?<![\w*])\*([^*\s](?:[^*]*[^*\s])?)\*(?!\w)|`([^`]+)`|\[([^\]]+)\]\(([^)\s]+)\)/.source
export function inline(raw,into){
  const re=new RegExp([INLINE,...hooks.inline.map(h=>h.re)].join("|"),"gi")
  let at=0
  for(const m of raw.matchAll(re)){
    into.append(raw.slice(at,m.index)); at=m.index+m[0].length
    if(m[1]) into.append(m[1])
    else if(m[2]){const g=el("img");g.src=src(m[2]);g.alt=m[2];if(m[3])g.width=m[3];into.append(g)}
    else if(m[4]){const s=el("span","cm-atomic-wiki-link",m[5]??m[4].replace(/\\$/,""));into.append(s);exists(pageOf(m[4])).then(ok=>{if(!ok)s.classList.add("missing")})}
    else if(m[6]) inline(m[6],into.appendChild(el("strong")))
    else if(m[7]) inline(m[7],into.appendChild(el("em")))
    else if(m[8]) into.append(el("code","",m[8]))
    else if(m[9]==null){const i=m.findIndex((x,i)=>i>10&&x!=null);into.append(hooks.inline[i-11].draw(m[i]))}
    else inline(m[9],into.appendChild(el("span","cm-atomic-link")))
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
const wide=t=>t.rows[0].c.length
function show(td,raw){td.dataset.raw=raw;td.replaceChildren();inline(raw,td)}
export function leave(){if(!active)return;const {ed,td,dom,r,c}=active;active=null;ed.destroy();dom.querySelector(".tools").hidden=true
  show(td,dom.t.rows[r].c[c]?.raw??"")}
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
  active={view,dom,r,c,ed,td}; dom.querySelector(".tools").hidden=false; ed.focus()
}
function write(view,dom,r,c,text){
  const row=dom.t.rows[r], at=view.posAtDOM(dom)+row.at, x=row.c[c], t=barePipe(text.trim())
  if(x){if(x.raw!=t)view.dispatch({changes:{from:at+x.from,to:at+x.to,insert:t},userEvent:"input.type"});return}
  // The row is shorter than the table: add the cells it lacks.
  const last=row.c.at(-1), l=view.state.doc.lineAt(at), closed=/[^\\]\|\s*$/.test(l.text)
  view.dispatch({changes:{from:at+(closed?l.text.trimEnd().length:last.z),insert:(closed?"":" |")+"  |".repeat(c-row.c.length)+" "+t+" |"},userEvent:"input.type"})
}
function change(view,dom,what,r,c){
  const t=dom.t, base=view.posAtDOM(dom), doc=view.state.doc, ch=[]
  const line=k=>doc.lineAt(base+t.rows[k].at)
  if(what=="row"){const k=Math.max(r,1);ch.push({from:line(k).to,insert:"\n|"+"  |".repeat(wide(t))})}
  if(what=="delrow"&&r>1){const l=line(r);ch.push({from:l.from-1,to:l.to})}
  if(what=="col") t.rows.forEach((w,k)=>{const x=w.c[c];if(x)ch.push({from:base+w.at+x.z,insert:k==1?"| --- ":"|  "})})
  if(what=="delcol"&&wide(t)>1) t.rows.forEach(w=>{const x=w.c[c];if(!x)return;const l=doc.lineAt(base+w.at).text
    ch.push(l[x.z]=="|"?{from:base+w.at+x.a,to:base+w.at+x.z+1}:{from:base+w.at+x.a-1,to:base+w.at+x.z})})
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
    if(dom.shape!=this.b.rows.length+"x"+wide(this.b)+this.b.align){if(active&&active.dom==dom){active.ed.destroy();active=null;dom.querySelector(".tools").hidden=true}draw(dom,view);return true}
    for(const td of dom.querySelectorAll("td,th")){
      const raw=this.b.rows[td.dataset.r].c[td.dataset.c]?.raw??""
      if(active&&active.td==td){const now=active.ed.state.doc.toString()
        if(barePipe(now.trim())!=raw) active.ed.dispatch({changes:{from:0,to:now.length,insert:raw},annotations:sync.of(true)})
        td.dataset.raw=raw}
      else if(td.dataset.raw!=raw) show(td,raw)}
    return true}
  destroy(dom){if(active&&active.dom==dom){active.ed.destroy();active=null}}
  ignoreEvent(){return true}
}

// Draw cells and boxes again when what they show depends on another part of the page.
export function redraw(test){for(const x of document.querySelectorAll("#cm .tbl td,#cm .tbl th"))if(test(x.dataset.raw||"")&&!(active&&active.td==x))show(x,x.dataset.raw)
  for(const x of document.querySelectorAll("#cm .box"))x.redraw?.()}

const build=(state,list)=>{const s=state.selection.main
  return Decoration.set([...list.flatMap(b=>b.by?.lines?.(b)||[]),...list.filter(b=>solid(b)||s.to<b.from||s.from>b.to||s.from<=b.from&&s.to>=b.to&&!s.empty).map(b=>Decoration.replace({block:true,
    widget:b.by?b.by.widget(b,state):b.kind=="table"?new Table(b,state.sliceDoc(b.from,b.to)):new Image(b)}).range(b.from,b.to))],true)}
const solid=b=>b.kind=="table"||b.by?.solid // stays a picture of itself when the cursor comes near
const field=StateField.define({
  create:s=>{const list=find(s.doc);return {list,deco:build(s,list)}},
  update(v,tr){if(!tr.docChanged&&(!tr.selection||v.list.every(solid)))return v
    const list=tr.docChanged?find(tr.state.doc):v.list
    return list.length||v.list.length?{list,deco:build(tr.state,list)}:{list,deco:v.deco}},
  provide:f=>[EditorView.decorations.from(f,v=>v.deco),EditorView.atomicRanges.of(v=>Decoration.set(v.state.field(f).list.filter(solid).map(b=>Decoration.mark({}).range(b.from,b.to))))]})
export const blocks=()=>Prec.high(field)
