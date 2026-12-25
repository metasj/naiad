// References: [^name] in the text shows as a number, and its line [^name]: words is an entry in the source list.
import {EditorView, Decoration, WidgetType} from "@codemirror/view"
import {StateField, Prec} from "@codemirror/state"
import {hooks} from "../../ed/hooks.js"
import {redraw} from "../../ed/blocks.js"
import {el, open, close, oneLine, field, button} from "../../ed/popup.js"
import "./editor.css"

const RE=/^ {0,3}(```|~~~)[^]*?(?:\n {0,3}\1|$(?![^]))|(`+)[^`\n]+\2|\[\^([^\]\s]+)\](:[ \t]*)?/gm

// All marks and entries, numbered by first use as on the page.
function scan(text){
  const uses=[], defs=new Map(), num=new Map()
  if(text.includes("[^")) for(const m of text.matchAll(RE)){
    if(!m[3]) continue
    const from=m.index, z=from+m[0].length, line=text.lastIndexOf("\n",from-1)+1
    if(m[4]!=null&&/^ {0,3}$/.test(text.slice(line,from))){if(!defs.has(m[3])){const e=text.indexOf("\n",z);defs.set(m[3],{name:m[3],from:line,at:z,to:e<0?text.length:e})}}
    else uses.push({name:m[3],from,to:z-(m[4]||"").length})
  }
  for(const u of uses) if(defs.has(u.name)&&!num.has(u.name)) num.set(u.name,num.size+1)
  return {uses,defs,num}
}

class Mark extends WidgetType{
  constructor(name,n,tip){super();Object.assign(this,{name,n,tip})}
  eq(o){return o.name==this.name&&o.n==this.n&&o.tip==this.tip}
  toDOM(view){const s=el("sup","ref opens"+(this.n?"":" missing"),this.n||"?");s.title=this.tip||"This reference has no entry in the list"
    s.onmousedown=e=>{e.preventDefault();const p=view.posAtDOM(s);view.dispatch({selection:{anchor:p}});edit(view,this.name,s.getBoundingClientRect(),p)};return s}
  ignoreEvent(){return true}
}
class Label extends WidgetType{
  constructor(n){super();this.n=n}
  eq(o){return o.n==this.n}
  toDOM(){return el("span","reflabel"+(this.n?"":" missing"),this.n?this.n+". ":"Not used: ")}
}
const entry=Decoration.line({class:"refline"})
let nums=new Map(), was="" // the numbers, for references in table cells and boxes
function build(state){
  const text=state.doc.toString(), v=scan(text), d=[], a=[], now=[...v.num].join()
  nums=v.num;if(now!=was){was=now;setTimeout(()=>redraw(t=>t.includes("[^")),0)}
  for(const u of v.uses){const f=v.defs.get(u.name);a.push(Decoration.replace({widget:new Mark(u.name,v.num.get(u.name),f&&text.slice(f.at,f.to))}).range(u.from,u.to))}
  for(const f of v.defs.values()){d.push(entry.range(state.doc.lineAt(f.from).from));a.push(Decoration.replace({widget:new Label(v.num.get(f.name))}).range(f.from,f.at))}
  return {...v,deco:Decoration.set([...a,...d],true),atoms:Decoration.set(a,true)}
}
const list=StateField.define({
  create:build,
  update(v,tr){return !tr.docChanged||(!v.uses.length&&!v.defs.size&&!touches(tr))?v:build(tr.state)},
  provide:f=>[EditorView.decorations.from(f,v=>v.deco),EditorView.atomicRanges.of(v=>v.state.field(f).atoms)]})
// Without any reference yet, look only at the changed lines.
function touches(tr){let hit=false;tr.changes.iterChangedRanges((_a,_b,from,to)=>{const d=tr.state.doc
  if(!hit)hit=d.sliceString(d.lineAt(from).from,d.lineAt(to).to).includes("[^")});return hit}
const refs=()=>Prec.highest(list)

// ---- The box for adding, reusing and changing a reference

function nameFor(text,defs){
  const w=text.replace(/\[\[(?:[^\]|]*\/)?|\]\]|https?:\/\/(www\.)?/g,"").normalize("NFD").toLowerCase().match(/[a-z][a-z0-9]{2,}/)?.[0]?.slice(0,20)||"source", y=text.match(/\b1[4-9]\d\d\b|\b20\d\d\b/)?.[0]||""
  let n=w+y;for(let i=2;defs.has(n);i++)n=w+y+"-"+i;return n}

// Add at the cursor of the page or of the table cell being edited (at).
function cite(view,at){
  const c=at.coordsAtPos(at.state.selection.main.to)||at.dom.getBoundingClientRect(), b=open(c,"Add a reference"), v=scan(view.state.doc.toString())
  b.back=()=>at.focus()
  const put=(name,text)=>{close()
    if(text!=null){const d=view.state.doc,last=[...v.defs.values()].sort((x,y)=>y.to-x.to)[0]
      const end=last?last.to:d.toString().trimEnd().length
      view.dispatch({changes:{from:end,to:last?end:d.length,insert:(last?"\n":"\n\n")+`[^${name}]: ${text}`+(last?"":"\n")}})}
    const p=at.state.selection.main.to;at.dispatch({changes:{from:p,insert:`[^${name}]`},selection:{anchor:p+name.length+3},userEvent:"input"});at.focus()}
  const add=()=>{const t=oneLine(f.t.value);if(t)put(nameFor(t,v.defs),t);else f.t.focus()}, f=field("",add)
  const bar=el("div","bar");bar.append(button("Add reference",add),button("Cancel",()=>{close();at.focus()}))
  b.append(f.wrap,bar)
  if(v.defs.size){b.append(el("div","dim","Or use one again:"));const l=b.appendChild(el("div","again"))
    for(const d of [...v.defs.values()].sort((x,y)=>(v.num.get(x.name)||1e9)-(v.num.get(y.name)||1e9)))
      l.append(button((v.num.get(d.name)?v.num.get(d.name)+". ":"")+view.state.sliceDoc(d.at,d.to),()=>put(d.name)))}
  f.t.focus({preventScroll:true})}

function edit(view,name,rect,pos){
  const b=open(rect,"Reference"), v=view.state.field(list), d=v.defs.get(name);b.back=()=>view.focus()
  const save=()=>{const t=oneLine(f.t.value),x=view.state.field(list).defs.get(name);if(!t){f.t.focus();return}
    close()
    if(x)view.dispatch({changes:{from:x.at,to:x.to,insert:t}});else{const e=view.state.doc.toString().trimEnd().length;view.dispatch({changes:{from:e,to:view.state.doc.length,insert:`\n\n[^${name}]: ${t}\n`}})}
    view.focus()}
  const f=field(d?view.state.sliceDoc(d.at,d.to):"",save), n=v.uses.filter(u=>u.name==name).length
  const drop=()=>{close();const v=view.state.field(list),u=v.uses.find(u=>u.from==pos),x=v.defs.get(name);if(!u)return
    const ch=[{from:u.from,to:u.to}];if(x&&v.uses.filter(o=>o.name==name).length==1)ch.push({from:x.from?x.from-1:0,to:x.to})
    view.dispatch({changes:ch});view.focus()}
  const bar=el("div","bar");bar.append(button("Save",save),button("Remove here",drop),button("Cancel",()=>{close();view.focus()}))
  b.append(f.wrap);if(n>1)b.append(el("div","dim",`Used ${n} times on this page. A change here changes them all.`));b.append(bar);f.t.focus({preventScroll:true})}

hooks.visual.push(refs)
hooks.inline.push({re:"\\[\\^([^\\]\\s]+)\\]",draw:n=>el("sup","ref",nums.get(n)||"?")})
hooks.buttons.push({name:"cite",label:"Cite",title:"Add a reference to a source",after:"link",run:ed=>cite(ed.view,ed.now())})
