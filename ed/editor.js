import {EditorView, keymap, tooltips, placeholder, drawSelection} from "@codemirror/view"
import {Compartment} from "@codemirror/state"
import {history, historyKeymap, defaultKeymap, undo, redo} from "@codemirror/commands"
import {markdown, markdownLanguage, insertNewlineContinueMarkup, deleteMarkupBackward} from "@codemirror/lang-markdown"
import {inlinePreview, atomicEditorTheme, atomicMarkdownSyntax, wikiLinks} from "@atomic-editor/editor"
import "@atomic-editor/editor/styles.css"
import "./editor.css"
import {links as makeLinks} from "./links.js"
import {blocks, setInner, setOnCell, activeEditor, leave} from "./blocks.js"
import {live} from "./live.js"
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
const visual=()=>[look,inlinePreview(),blocks()], source=()=>[look,EditorView.editorAttributes.of({class:"source"})]
const mode=new Compartment()
const key="draft:"+location.pathname+(form.elements.at?"?"+form.elements.at.value:"")
let plain=false, dirty=false, sending=false
const changed=()=>{dirty=true;clearTimeout(changed.t);changed.t=setTimeout(()=>{if(dirty)try{localStorage.setItem(key,JSON.stringify({base:form.elements.base.value,text:text()}))}catch{}},300)}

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
  mode.of(visual())]})
const name=()=>form.elements.at&&view.state.doc.line(1).text.replace(/^#+ +/,"").trim().replace(/ /g,"_"), was=name() // the heading of a section, to come back to
area.hidden=true; view.focus(); meta.oninput=()=>{showTags();changed()}
globalThis.naiadEditor={view,text}
let seen=""
const button=$("join"), join=button.textContent
const room=live({view,form,cut,setHead,headTouched:()=>meta.value!=shown,dirty:()=>dirty,
  who(names,saved){if(saved)seen=` ${saved} saved the page.`;button.textContent="Leave live"
    $("who").textContent=(names.length?"Writing with "+names.join(", ")+".":"Live. Others can join from the page.")+seen},
  over(why){button.textContent=join;$("who").textContent=why;seen=""}})
button.onclick=()=>{leave();room.on()?room.stop():room.start()}
if(button.dataset.join=="true") room.start()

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
$("tb").addEventListener("mousedown",e=>{if(e.target.closest("button"))e.preventDefault()})
$("tb").addEventListener("click",e=>{const b=e.target.closest("button[data-do]");if(b)does[b.dataset.do]()})
$("style").onchange=e=>{line(e.target.value);e.target.value="?"}

// ---- Draft, saving, preview

try{const d=JSON.parse(localStorage.getItem(key)); if(d&&d.text!=area.value){
  const b=document.createElement("button");b.type="button";b.textContent="Bring back your unsaved text"
  b.onclick=()=>{leave();room.stop();const [h,t]=cut(d.text);form.elements.base.value=d.base;setHead(h);view.dispatch({changes:{from:0,to:view.state.doc.length,insert:t}});changed();b.remove()};status.append(b)}}catch{}
form.addEventListener("submit",async e=>{
  e.preventDefault(); if(sending) return; sending=true; status.textContent="Saving"
  await room.saving()
  area.value=text()
  try{const r=await fetch(form.action,{method:"POST",headers:{"X-Editor":"1"},body:new URLSearchParams(new FormData(form))})
    if(r.ok){const page=r.headers.get("X-Page"), end=page+(name()==was?location.hash:"#"+encodeURIComponent(name()))
      dirty=false;clearTimeout(changed.t);localStorage.removeItem(key)
      if(!room.on()){location=end;return}
      await room.saved(r.headers.get("ETag").replaceAll('"',""),r.headers.get("X-Merged"),()=>fetch(page+"?raw").then(r=>r.text()))
      const a=document.createElement("a");a.href=end;a.textContent="Back to the page"
      status.replaceChildren("Saved at "+new Date().toLocaleTimeString([],{hour:"2-digit",minute:"2-digit"})+". ",a);sending=false;return}
    status.textContent=await r.text()
  }catch{status.textContent="Not saved: no connection. Your text is kept in this browser."}
  sending=false})
$("preview").onclick=async()=>{
  const r=await fetch("/s/preview",{method:"POST",body:new URLSearchParams({text:text()})})
  const o=$("out"); o.innerHTML=await r.text(); o.scrollIntoView()}
addEventListener("beforeunload",e=>{if(dirty)e.preventDefault()})
