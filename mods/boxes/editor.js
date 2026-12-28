// Infoboxes and navigation boxes: data in the page ("> Label: value" lines below "> [!infobox] Title"), edited as a form.
// The older notation, lines between :::infobox and :::, is still read; saving a box writes the new one.
// A navigation box stands on an ordinary page. ![[TITLE]] shows it, and the form changes that page.
import {WidgetType} from "@codemirror/view"
import {hooks} from "../../ed/hooks.js"
import {inline} from "../../ed/blocks.js"
import {suggest} from "../../ed/links.js"
import {open, close, button, oneLine, el} from "../../ed/popup.js"
import "./editor.css"

const OLD=/^ {0,3}:::[ \t]*(infobox|navbox)[ \t]*$/, NEW=/^ {0,3}> ?\[!(infobox|navbox)\][+-]?[ \t]*(.*)$/i, OTHER=/^ {0,3}> ?(\||# |#{3,6} )/, QUOTED=/^ {0,3}> ?/, END=/^ {0,3}:::[ \t]*$/, NAV=/^!\[\[([^\]|#\n]+)\]\]\s*$/, PIC=/\.(jpe?g|png|gif|webp|svg|tiff?)$/i
const TOP=["title","image","caption"]

const kindOf=t=>(t.match(NEW)||t.match(OLD)||[])[1]?.toLowerCase()
// The number of the line after the box that starts at line i. line(k) gives a line, or undefined after the last one.
function after(line,i){const quoted=NEW.test(line(i));let k=i+1
  for(let t;(t=line(k))!==undefined&&(quoted?QUOTED.test(t):t.trim());k++)if(!quoted&&END.test(t))return k+1
  return k}

// Rows as {role, label, value}, as on the server (boxes.go).
function parse(text){
  const all=text.split("\n"), l=all.slice(0,after(k=>all[k],0)), top=l[0].match(NEW), rows=[]
  if(top?.[2].trim()) rows.push({role:"title",label:"",value:top[2].trim()})
  for(let t of l.slice(1)){if(top)t=t.replace(QUOTED,"");else if(END.test(t))break
    if(!t.trim())continue
    const s=t.match(/^\s*## (.*)$/); if(s){rows.push({role:"section",label:"",value:s[1].trim()});continue}
    const m=t.match(/^([^:[]+):(?:\s+(.*))?$/), k=m&&m[1].trim()
    if(!k) rows.push({role:"wide",label:"",value:t.trim()})
    else if(TOP.includes(k)) rows.push({role:k,label:"",value:(m[2]||"").trim()})
    else rows.push({role:"field",label:k,value:(m[2]||"").trim()})}
  return {kind:kindOf(l[0]),rows}
}
const write=(kind,rows)=>[`> [!${kind}] ${rows.find(r=>r.role=="title")?.value||""}`.trimEnd(),...rows.filter(r=>r.role!="title").map(r=>r.role=="section"?"## "+r.value:r.role=="wide"?r.value:`${r.role=="field"?r.label:r.role}: ${r.value}`.trimEnd()).map(t=>"> "+t)].join("\n")

function draw(d,text,show){
  const {kind,rows}=parse(text), t=el("table"); d.className="box opens "+kind
  const full=rows.filter(r=>r.value)
  for(const [i,r] of full.entries()){if(r.role=="section"&&(!full[i+1]||full[i+1].role=="section"))continue
    const tr=t.appendChild(el("tr")), c=el(r.role=="title"||r.role=="section"?"th":"td",r.role)
    if(r.role=="field")tr.append(el("th","",r.label));else c.colSpan=2
    tr.append(c)
    const img=r.role=="image"&&r.value.match(/^!?\[\[([^\]|]+)/)
    if(img){const i=el("img");i.src="/f/"+encodeURIComponent(img[1])+"?w=480";i.alt=img[1];c.append(i)}else show(r.value,c)}
  if(!t.children.length)t.append(el("tr"));if(!t.textContent&&!t.querySelector("img"))t.append(el("caption","dim","Empty box. Click to fill it in."))
  d.replaceChildren(t)}

class Box extends WidgetType{
  constructor(text,show){super();this.text=text;this.show=show}
  eq(o){return o.text==this.text}
  toDOM(view){const d=el("div");draw(d,this.text,this.show);d.title="Click to edit this box";d.redraw=()=>draw(d,this.text,this.show)
    d.addEventListener("load",()=>view.requestMeasure(),true)
    d.onmousedown=e=>{e.preventDefault();const at=view.posAtDOM(d);edit(view,d.getBoundingClientRect(),at,this.text)}
    return d}
  ignoreEvent(){return true}
}
function edit(view,rect,at,text){
  const {kind,rows}=parse(text)
  form(rect,kind,rows,{back:()=>view.focus(),
    save:t=>{view.dispatch({changes:{from:at,to:at+text.length,insert:t},userEvent:"input"});view.focus()},
    drop:()=>{view.dispatch({changes:{from:at,to:Math.min(at+text.length+1,view.state.doc.length)}});view.focus()}})}

// ---- Navigation boxes, on their own pages

const path=n=>"/w/"+encodeURIComponent(n.trim()).replaceAll("%20","_")
async function page(name){const r=await fetch(path(name)+"?raw",{cache:"no-cache"});if(r.status==404)return {text:"",rev:"0"};if(!r.ok)throw Error(await r.text());return {text:await r.text(),rev:r.headers.get("ETag")}}
function cut(text){const l=text.split("\n");for(let i=0;i<l.length;i++)if(kindOf(l[i])=="navbox"){const k=after(n=>l[n],i);return [l.slice(0,i).map(x=>x+"\n").join(""),l.slice(i,k).join("\n"),l.slice(k).map(x=>"\n"+x).join("")]}return null}
const shown=new Set()
class Nav extends WidgetType{
  constructor(name,show){super();this.name=name;this.show=show}
  eq(o){return o.name==this.name}
  toDOM(view){const d=el("div","box opens navbox",this.name);d.fill=async()=>{
      try{const c=cut((await page(this.name)).text);if(c)draw(d,c[1],this.show);else d.replaceChildren(el("div","dim",this.name+" has no box yet. Click to make one."))}catch{}
      view.requestMeasure()}
    d.name=this.name;d.title="Click to edit this box";shown.add(d);d.fill()
    d.onmousedown=e=>{e.preventDefault();const at=view.posAtDOM(d);nav(this.name,d.getBoundingClientRect(),()=>view.focus(),()=>{
      const l=view.state.doc.lineAt(at);view.dispatch({changes:{from:l.from,to:Math.min(l.to+1,view.state.doc.length)}});view.focus()})}
    return d}
  destroy(d){shown.delete(d)}
  ignoreEvent(){return true}
}
async function nav(name,rect,back,drop){
  let p;try{p=await page(name)}catch(e){return}
  const title=name.trim(), c=cut(p.text)||[p.text||`# ${title}\n\n`,"","\n"]
  const rows=c[1]?parse(c[1]).rows:[{role:"title",label:"",value:title}]
  form(rect,"navbox",rows,{back,drop,note:"Every page with this box will show your change.",save:async t=>{
    const r=await fetch(path(name)+"?comment="+encodeURIComponent(p.rev=="0"?"New navigation box":"Changed the navigation box"),{method:"PUT",headers:{"If-Match":p.rev},body:c[0]+t+c[2]}).catch(()=>null)
    if(!r)throw Error("Not saved: no connection.");if(!r.ok)throw Error(await r.text())
    for(const d of shown)if(d.name.toLowerCase()==name.toLowerCase())d.fill()
    back()}})}

// ---- The form

function grow(t){t.style.height="auto";t.style.height=t.scrollHeight+2+"px"}
function words(value,label){ // a value, with the wiki's own pages offered while typing
  const w=el("div","val"),t=el("textarea"),hits=el("div","hits");t.rows=1;t.value=value;t.placeholder=label;t.setAttribute("aria-label",label);let n=0
  t.oninput=async()=>{grow(t);const q=t.value.slice(0,t.selectionStart).split(/[\n,;·]|\]\]/).pop().trim().replace(/^\[\[/,""),k=++n;if(q.length<2){hits.replaceChildren();return}
    const l=(await suggest(q).catch(()=>[])).slice(0,4);if(k!=n)return
    hits.replaceChildren(...l.map(p=>button("Page: "+p,()=>{const at=t.value.slice(0,t.selectionStart).lastIndexOf(q);t.value=t.value.slice(0,at).replace(/\[\[$/,"")+"[["+p+"]]"+t.value.slice(t.selectionStart).replace(/^\]\]/,"");hits.replaceChildren();grow(t);t.focus()})))}
  t.addEventListener("blur",()=>setTimeout(()=>{if(!w.contains(document.activeElement))hits.replaceChildren()},150))
  w.append(t,hits);return {w,t}}

function form(rect,kind,rows,{save,drop,back,note}){
  const info=kind=="infobox", b=open(rect,info?"Infobox":"Navigation box"), list=el("div","rows"), say=el("div","dim"); b.classList.add("form");b.style.left=Math.max(6,Math.min(rect.left,innerWidth-b.offsetWidth-6))+scrollX+"px";b.back=back;b.keep=true;say.setAttribute("role","status")
  const line=(role,label,value)=>{const r=el("div","row "+role);r.role_=role
    if(role=="field"){r.k=el("input");r.k.value=label;r.k.placeholder=info?"Label":"Group";r.k.setAttribute("aria-label",r.k.placeholder);r.append(r.k)}
    else r.append(el("span","dim",{title:"Title",image:"Image",caption:"Caption",section:"Heading",wide:"Text"}[role]))
    const v=words(role=="image"?value.replace(/^!?\[\[([^\]|]+).*$/,"$1"):value,role=="image"?"File name":role=="field"&&!info?"Pages, with · between them":role=="field"?"Value":"");r.v=v.t;r.append(v.w)
    if(role=="image"&&hooks.upload){const f=el("input");f.type="file";f.accept="image/jpeg,image/png,image/gif,image/webp";f.hidden=true
      f.onchange=async()=>{if(!f.files[0])return;say.textContent="Uploading";try{r.v.value=await hooks.upload(f.files[0]);say.textContent=""}catch(e){say.textContent=e.message}}
      v.w.append(f);r.append(button("Upload",()=>f.click()))}
    if(!TOP.includes(role)){const up=button("↑",()=>{const p=r.previousElementSibling;if(p&&!TOP.includes(p.role_))p.before(r);up.focus()}),x=button("×",()=>r.remove());up.title="Move up";x.title="Remove";up.setAttribute("aria-label","Move up");x.setAttribute("aria-label","Remove");r.append(up,x)}
    return r}
  const add=(role,l="",v="")=>{const r=line(role,l,v);list.append(r);(r.k||r.v).focus();return r}
  const top=info?TOP:["title"]
  for(const k of top)list.append(line(k,"",rows.find(r=>r.role==k)?.value||""))
  for(const r of rows)if(!top.includes(r.role))list.append(line(r.role,r.label,r.value))
  if(!rows.some(r=>r.role=="field"))for(let i=0;i<2;i++)list.append(line("field","",""))
  let busy=false
  const go=async()=>{if(busy)return;const out=[]
    for(const r of list.children){let v=oneLine(r.v.value);const role=r.role_;if(role=="image"&&v)v=`![[${v}]]`
      const k=r.k&&oneLine(r.k.value).replace(/[:[\]]/g,"").trim()
      if(role=="field"){if(!k&&!v)continue;if(!k){out.push({role:"wide",value:v});continue}
        out.push({role,label:TOP.includes(k)?k[0].toUpperCase()+k.slice(1):k,value:v})}
      else if(v)out.push({role,label:"",value:v})}
    busy=true;say.textContent=note?"Saving":""
    try{await save(write(kind,out));if(b.isConnected)close()}catch(e){say.textContent=e.message}busy=false}
  b.onsubmit=null
  b.addEventListener("keydown",e=>{if(e.key!="Enter"||e.shiftKey||e.target.tagName=="BUTTON")return;e.preventDefault()
    const r=e.target.closest(".row");if(e.ctrlKey||e.metaKey){go();return}
    if(r&&r==list.lastElementChild&&r.role_=="field")add("field");else if(r)(r.nextElementSibling?.k||r.nextElementSibling?.v||e.target).focus()})
  const more=el("div","bar");more.append(button(info?"Add a line":"Add a group",()=>add("field")),button("Add a heading",()=>add("section")))
  if(info)more.append(likes(list,add,say))
  const bar=el("div","bar");bar.append(button("Save box",go),button("Cancel",()=>{close();back()}));if(drop)bar.append(button(note?"Remove from this page":"Remove box",()=>{close();drop()}))
  if(note)b.append(el("div","dim",note))
  b.append(list,more,say,bar);for(const t of list.querySelectorAll("textarea"))grow(t);list.children[0].v.focus({preventScroll:true})
  if(b.getBoundingClientRect().bottom>innerHeight)b.scrollIntoView({block:"nearest"})}

// The labels of another page's infobox, so that pages of one kind look alike.
function likes(list,add,say){
  const w=el("span","like"),i=el("input"),hits=el("div","hits");i.placeholder="Same lines as another page";i.setAttribute("aria-label",i.placeholder);let n=0
  i.oninput=async()=>{const k=++n,q=i.value.trim(),l=q.length<2?[]:(await suggest(q).catch(()=>[])).slice(0,4);if(k!=n)return
    hits.replaceChildren(...l.map(p=>button(p,async()=>{hits.replaceChildren();i.value="";const t=(await page(p).catch(()=>({text:""}))).text.split("\n"),a=t.findIndex(x=>kindOf(x)=="infobox")
      if(a<0){say.textContent=p+" has no infobox.";return}
      const have=new Set([...list.children].map(r=>r.k?.value.trim().toLowerCase()))
      for(const r of [...list.children])if(r.role_=="field"&&!r.k.value.trim()&&!r.v.value.trim())r.remove()
      for(const r of parse(t.slice(a).join("\n")).rows)if(r.role=="field"&&!have.has(r.label.toLowerCase()))add("field",r.label);else if(r.role=="section")add("section","",r.value)
      say.textContent="Lines without a value are not shown on the page."})))}
  w.append(i,hits);return w}

// ---- The toolbar button

function choose(view,rect){
  const b=open(rect,"Add a box"), i=el("input"), hits=el("div","hits"), back=()=>view.focus();b.back=back
  const info=()=>{close();const doc=view.state.doc;let n=1;while(n<=doc.lines&&!doc.line(n).text.trim())n++
    const h=n<=doc.lines&&/^# /.test(doc.line(n).text), at=h?doc.line(n).to:0, title=h?doc.line(n).text.slice(2).trim():""
    for(let k=1;k<=doc.lines;k++)if(kindOf(doc.line(k).text)=="infobox"){view.dispatch({selection:{anchor:doc.line(k).from},scrollIntoView:true});
      const d=view.dom.querySelector(".box.infobox");d?.dispatchEvent(new MouseEvent("mousedown",{bubbles:true,cancelable:true}));return}
    form(rect,"infobox",[{role:"title",label:"",value:title}],{back,save:t=>{view.dispatch({changes:{from:at,insert:h?"\n\n"+t+(doc.lines>n&&doc.line(n+1).text.trim()?"\n":""):t+"\n\n"},userEvent:"input"});view.focus()}})}
  const put=name=>{close();const doc=view.state.doc,end=doc.toString().trimEnd().length;view.dispatch({changes:{from:end,to:doc.length,insert:`\n\n![[${name}]]\n`},userEvent:"input"})}
  const made=()=>{const n=i.value.replace(/[[\]|#<>]/g,"").trim();if(!n){i.focus();return}
    put(n);nav(n,rect,back)}
  i.placeholder="Name of a navigation box";i.setAttribute("aria-label",i.placeholder);let n=0
  i.oninput=async()=>{const k=++n,q=i.value.trim(),l=q?(await suggest(q).catch(()=>[])).slice(0,6):[];if(k!=n)return
    hits.replaceChildren(...l.map(p=>button(p,()=>{put(p);back()})))}
  i.onkeydown=e=>{if(e.key=="Enter"){e.preventDefault();made()}}
  const bar=el("div","bar");bar.append(button("New navigation box",made),button("Cancel",()=>{close();back()}))
  b.append(button("Infobox for this page",info),el("div","dim","Or a navigation box, which many pages can show:"),i,hits,bar);i.focus({preventScroll:true})}

hooks.kinds.push({name:"box",solid:true,
  match(doc,l){if(!/:::|\[!/.test(l.text)||!kindOf(l.text))return null
    const last=after(k=>k<=doc.lines?doc.line(k).text:undefined,l.number)-1
    for(let k=l.number+1;k<=last;k++)if(OTHER.test(doc.line(k).text))return null // an Obsidian theme's box with headings and tables
    return {from:l.from,to:doc.line(last).to,last}},
  widget:(b,state)=>new Box(state.sliceDoc(b.from,b.to),inline)})
hooks.kinds.push({name:"nav",solid:true,
  match(doc,l){const m=l.text.startsWith("![[")&&l.text.match(NAV);return m&&!PIC.test(m[1].trim())?{from:l.from,to:l.to,file:m[1].trim()}:null},
  widget:b=>new Nav(b.file,inline)})
hooks.buttons.push({name:"box",label:"Box",title:"Add an infobox or a navigation box",after:"table",
  run:ed=>{ed.leave();choose(ed.view,document.querySelector("#tb [data-do=box]").getBoundingClientRect())}})
