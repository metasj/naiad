import {EditorView, keymap, tooltips, placeholder, drawSelection} from "@codemirror/view"
import {Compartment} from "@codemirror/state"
import {history, historyKeymap, defaultKeymap, undo, redo} from "@codemirror/commands"
import {markdown, markdownLanguage, insertNewlineContinueMarkup, deleteMarkupBackward} from "@codemirror/lang-markdown"
import {inlinePreview, atomicEditorTheme, atomicMarkdownSyntax, wikiLinks} from "@atomic-editor/editor"
import "@atomic-editor/editor/styles.css"
import "./editor.css"
import {links as makeLinks} from "./links.js"
import {hooks} from "./hooks.js"
import {blocks, setInner, setOnCell, activeEditor, leave} from "./blocks.js"
import {cut, tagSummary, wrapChange, lineChanges} from "./format.js"

const $=id=>document.getElementById(id)
const form=$("edit"), area=form.elements.text, status=$("status"), meta=$("meta")
let head="", shown=""
const showTags=()=>{$("tags").textContent=tagSummary(meta.value)}
const setHead=h=>{head=h;meta.value=shown=h.replace(/^---\n/,"").replace(/\n?---\n?$/,"");showTags()}
const getHead=()=>meta.value==shown?head:meta.value.trim()?"---\n"+meta.value.trim()+"\n---\n":""
const text=()=>getHead()+view.state.doc.toString()

const links=()=>makeLinks(wikiLinks)
const saveKey={key:"Mod-s",run:()=>{form.requestSubmit();return true}}
const lang=()=>markdown({base:markdownLanguage,addKeymap:false})
const look=[atomicEditorTheme,atomicMarkdownSyntax,EditorView.lineWrapping,EditorView.perLineTextDirection.of(true),EditorView.contentAttributes.of({spellcheck:"true"})]
setInner(()=>[keymap.of([saveKey,...marks(),...defaultKeymap.filter(k=>k.key!="Enter")]),lang(),look,inlinePreview(),links()])
setOnCell(on=>$("tb").classList.toggle("cell",on))
const visual=()=>[look,inlinePreview(),blocks(),hooks.visual.map(f=>f())], source=()=>[look,EditorView.editorAttributes.of({class:"source"})]
const mode=new Compartment()
const secParam=form.elements.section?.value||""
const key="draft:"+location.pathname+(secParam?"#s="+secParam:"")
let plain=false, dirty=false, sending=false
const changed=()=>{dirty=true;clearTimeout(changed.t);changed.t=setTimeout(()=>{if(dirty)try{localStorage.setItem(key,JSON.stringify({base:form.elements.base.value,text:text()}))}catch{}},300);for(const f of hooks.changed)f(ed)}

const ed={form,key,status,text,now:()=>now(),leave,get dirty(){return dirty},
  clean(){dirty=false;clearTimeout(changed.t);localStorage.removeItem(key)},
  touch(){dirty=true}, // there is something to save, though nobody typed
  // Another text, made from the page's version base.
  put(base,t){leave();const [h,b]=cut(t);form.elements.base.value=base;setHead(h);view.dispatch({changes:{from:0,to:view.state.doc.length,insert:b}})}}
const [h,body]=cut(area.value); setHead(h)
if(/^\s*# /.test(body)) document.querySelector("main>h1")?.remove() // the text brings its own title
// Start on the first empty line, so that no heading or link opens up as Markdown.
const blank=body.search(/^$/m)
const view=new EditorView({doc:body,selection:{anchor:blank<0?body.length:blank},parent:$("cm"),extensions:[
  keymap.of([saveKey,...marks(),
    {key:"Enter",run:insertNewlineContinueMarkup},{key:"Backspace",run:deleteMarkupBackward}]),
  history(),drawSelection(),lang(),links(),placeholder("Write here"),
  keymap.of([...defaultKeymap,...historyKeymap]),
  tooltips({parent:document.body}),
  EditorView.contentAttributes.of({"aria-label":"Page text"}),
  EditorView.updateListener.of(u=>{if(u.docChanged)changed()}),
  hooks.always.map(f=>f()),mode.of(visual())]})
ed.view=view
area.hidden=true; view.focus(); meta.oninput=()=>{showTags();changed()}
globalThis.naiadEditor={view,text}

// ---- Toolbar

const now=()=>activeEditor()||view
function wrap(a,b=a){return v=>{v=v.state?v:now();const s=v.state
  v.dispatch(s.changeByRange(r=>wrapChange(s,r,a,b)))
  v.focus();return true}}
// A function and not a const: the editor above is made before this line runs.
function marks(){return [{key:"Mod-b",run:wrap("**")},{key:"Mod-i",run:wrap("*")},{key:"Mod-k",run:link}]}
function link(v){v=v.state?v:now();const r=v.state.selection.main,t=v.state.sliceDoc(r.from,r.to)
  // With words selected they become the shown words, and the page title comes next.
  v.dispatch({changes:{from:r.from,to:r.to,insert:t?`[[|${t}]]`:"[[]]"},selection:{anchor:r.from+2}});v.focus();return true}
function line(prefix){
  if(activeEditor()){activeEditor().focus();return}
  const ch=lineChanges(view.state,prefix)
  if(ch.length) view.dispatch({changes:ch})
  view.focus()
}
function table(){
  if(activeEditor()){activeEditor().focus();return}
  const s=view.state,l=s.doc.lineAt(s.selection.main.head),empty=!l.text.trim()
  const gap=empty?(l.number>1&&s.doc.line(l.number-1).text.trim()?"\n":""):"\n\n"
  const at=l.to+gap.length
  view.dispatch({changes:{from:l.to,insert:gap+"|  |  |\n| --- | --- |\n|  |  |\n"+(l.number<s.doc.lines&&s.doc.line(l.number+1).text.trim()?"\n":"")}})
  requestAnimationFrame(()=>{for(const d of view.dom.querySelectorAll(".tbl"))if(view.posAtDOM(d)==at)d.querySelector("th").dispatchEvent(new MouseEvent("mousedown",{bubbles:true,cancelable:true}))})}
const does={bold:()=>wrap("**")(now()),italic:()=>wrap("*")(now()),link:()=>link(now()),bullets:()=>line("- "),numbers:()=>line("1. "),quote:()=>line("> "),table,
  undo:()=>{undo(view);now().focus()},redo:()=>{redo(view);now().focus()},
  source:()=>{leave();plain=!plain;view.dispatch({effects:mode.reconfigure(plain?source():visual())});$("mode").textContent=plain?"Visual":"Markdown";$("tb").classList.toggle("plain",plain);view.focus()}}
for(const h of hooks.buttons){const b=document.createElement("button");Object.assign(b,{type:"button",textContent:h.label,title:h.title});b.dataset.do=h.name
  $("tb").querySelector(`[data-do=${h.after}]`).after(b);does[h.name]=()=>h.run(ed)}
$("tb").addEventListener("mousedown",e=>{if(e.target.closest("button"))e.preventDefault()})
$("tb").addEventListener("click",e=>{const b=e.target.closest("button[data-do]");if(b)does[b.dataset.do]()})
$("style").onchange=e=>{line(e.target.value);e.target.value="?"}

// ---- Draft, saving, preview

try{const d=JSON.parse(localStorage.getItem(key)); if(d&&d.text!=area.value){
  const b=document.createElement("button");b.type="button";b.textContent="Bring back your unsaved text"
  b.onclick=()=>{ed.put(d.base,d.text);changed();b.remove()};status.append(b)}}catch{}
form.addEventListener("submit",async e=>{
  e.preventDefault(); if(sending) return; sending=ed.sending=true; status.textContent=hooks.words.saving
  for(const f of hooks.before) await f(ed)
  area.value=text()
  try{const r=await fetch(form.action,{method:"POST",headers:{"X-Editor":"1"},body:new URLSearchParams(new FormData(form))})
    if(r.ok){ed.clean();location=r.headers.get("X-Page");return}
    let told=false;for(const f of hooks.refused) told||=await f(ed,r)
    if(!told) status.textContent=await r.text()
  }catch{status.textContent="Not saved: no connection. Your text is kept in this browser."}
  sending=ed.sending=false})
$("preview").onclick=async()=>{
  const r=await fetch("/s/preview",{method:"POST",body:new URLSearchParams({text:text(),in:$("edit").dataset.in||""})})
  const o=$("out"); o.innerHTML=await r.text(); o.scrollIntoView()}
form.querySelector("button:not([type])").textContent=hooks.words.save
for(const f of hooks.start) f(ed)
addEventListener("beforeunload",e=>{if(dirty)e.preventDefault()})
