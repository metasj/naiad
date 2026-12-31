// Tables and images shown in place. An edit in a cell changes only that cell's text in the page.
import {EditorView, Decoration, WidgetType, keymap} from "@codemirror/view"
import {StateField, EditorState, Prec, Annotation} from "@codemirror/state"
import {undo, redo} from "@codemirror/commands"
import {exists, pageOf} from "./links.js"
import {hooks} from "./hooks.js"

const DELIM=/^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$/, FENCE=/^ {0,3}(```|~~~)/, BLOCK=/^ {0,3}(#{1,6}\s|>|```|~~~|[-*+]\s)/
export const IMAGE=/^!\[\[([^\]|\n]+\.(?:jpe?g|png|gif|webp))(?:\|([^\]\n]*))?\]\]\s*$/i
// The ordinary Markdown form of a picture of this wiki: ![words](name.jpg)
const PLAIN=/^!\[[^\]\n]*\]\((?!\w+:|\/)(?:[^()\s]*\/)?([^()\s\/]+\.(?:jpe?g|png|gif|webp))\)\s*$/i
const named=f=>{try{return decodeURIComponent(f)}catch{return f}}
export function imgWidth(opts){
  if(!opts) return 0
  for(let o of opts.split("|")){
    o=o.trim().replace(/\\$/,"").trim().toLowerCase()
    if(o=="left"||o=="right"||o=="thumb") continue
    const m=o.match(/^(\d+)(?:px)?$/)
    return m&&+m[1]>0?+m[1]:0
  }
  return 0
}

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
    if(m||p){out.push({kind:"image",from:l.from,to:l.to,file:m?m[1]:named(p[1]),px:m?imgWidth(m[2]):0});continue}
    if(!t.includes("|")||n==doc.lines||/^( {4}|\t)/.test(t)) continue
    const d=doc.line(n+1); if(!d.text.includes("|")||!DELIM.test(d.text)) continue
    const head=cells(t), dl=cells(d.text); if(head.length!=dl.length) continue
    const rows=[{at:0,c:head,line:t},{at:d.from-l.from,c:dl,line:d.text}]; let to=d.to, k=n+2
    for(;k<=doc.lines;k++){const r=doc.line(k);if(!r.text.trim()||BLOCK.test(r.text))break;rows.push({at:r.from-l.from,c:cells(r.text),line:r.text});to=r.to}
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
export const INLINE_RE=/\\([!-/:-@[-`{-~])|!\[\[([^\]|]+\.(?:jpe?g|png|gif|webp))(?:\\?\|([^\]]*))?\]\]|!\[([^\]\n]*)\]\(([^)\s]+)\)|\[\[([^\]|]+)(?:\|([^\]]+))?\]\]|\[\^([^\]\s]+)\]|~~(.+?)~~|\*\*(.+?)\*\*|(?<![\w*])\*([^*\s](?:[^*]*[^*\s])?)\*(?!\w)|`([^`]+)`|(<br\s*\/?>)|\[([^\]]+)\]\(([^)\s]+)\)/gi
export const INLINE_GROUPS=new RegExp(INLINE_RE.source+"|").exec("").length-1
export function inline(raw,into,check=exists){
  const fm=raw.match(/^`(=[^`]+)`$/); if(fm){into.append(el("code","cm-formula",fm[1]));return}
  const re=hooks.inline.length?new RegExp([INLINE_RE.source,...hooks.inline.map(h=>h.re)].join("|"),"gi"):INLINE_RE
  let at=0
  for(const m of raw.matchAll(re)){
    into.append(raw.slice(at,m.index)); at=m.index+m[0].length
    if(m[1]) into.append(m[1])
    else if(m[2]){const g=el("img");g.src=src(m[2]);g.alt=m[2];const px=imgWidth(m[3]);if(px)g.width=px;into.append(g)}
    else if(m[5]){const g=el("img");g.alt=m[4];g.src=plainImgSrc(m[5]);into.append(g)}
    else if(m[6]){const s=el("span","cm-atomic-wiki-link",m[7]??m[6].replace(/\\$/,""));into.append(s);check(pageOf(m[6])).then(ok=>{if(!ok)s.classList.add("missing")})}
    else if(m[8]) into.append(el("sup","cm-atomic-link",m[8]))
    else if(m[9]) inline(m[9],into.appendChild(el("del")),check)
    else if(m[10]) inline(m[10],into.appendChild(el("strong")),check)
    else if(m[11]) inline(m[11],into.appendChild(el("em")),check)
    else if(m[12]) into.append(el("code","",m[12]))
    else if(m[13]) into.append(el("br"))
    else if(m[14]==null){const i=m.findIndex((x,i)=>i>INLINE_GROUPS&&x!=null);if(i>INLINE_GROUPS)into.append(hooks.inline[i-INLINE_GROUPS-1].draw(m[i]))}
    else inline(m[14],into.appendChild(el("span","cm-atomic-link")),check)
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
const isDividerRow=row=>DELIM.test(row.line)
const footerStart=t=>{for(let i=2;i<t.rows.length;i++)if(isDividerRow(t.rows[i]))return i;return t.rows.length}
const hasSpans=t=>t.rows.some((row,i)=>i!=1&&row.c.some(cell=>cell.raw=="^"||cell.raw=="<"))
function show(td,raw){td.dataset.raw=raw;td.replaceChildren();inline(raw,td)}
export const rawToEdit=raw=>String(raw??"").replace(/<br\s*\/?>/gi,"\n")
export const editToRaw=text=>barePipe(String(text??"").trim().replace(/\r?\n/g,"<br>"))

export function reorderRowLines(t,fromR,toR){
  const end=footerStart(t)
  if(fromR<2||toR<2||fromR>=end||toR>=end||fromR==toR||hasSpans(t)) return null
  const body=t.rows.slice(2,end).map(r=>r.line)
  const [moved]=body.splice(fromR-2,1)
  body.splice(toR-2,0,moved)
  return {first:2,last:end-1,insert:body.join("\n")}
}

export function reorderColumnLines(t,fromC,toC){
  const w=wide(t)
  if(fromC<0||toC<0||fromC>=w||toC>=w||fromC==toC||hasSpans(t)) return null // ^ and < join a cell to its neighbor
  const out=t.rows.map((row,r)=>{
    const arr=[]
    for(let k=0;k<w;k++) arr.push(row.c[k]?.raw??(r==1?"---":""))
    const [moved]=arr.splice(fromC,1)
    arr.splice(toC,0,moved)
    return "| "+arr.map(v=>r==1?(v||"---"):barePipe(v.trim())).join(" | ")+" |"
  })
  return out.join("\n")
}

export function serializeSelection(t,r0,c0,r1,c1){
  const loR=Math.min(r0,r1), hiR=Math.max(r0,r1), loC=Math.min(c0,c1), hiC=Math.max(c0,c1)
  const escH=s=>s.replace(/&/g,"&amp;").replace(/</g,"&lt;").replace(/>/g,"&gt;")
  const tsvRows=[], htmlRows=[]
  for(let r=loR;r<=hiR;r++){
    if(r==1||!t.rows[r]) continue
    const tCells=[], hCells=[]
    for(let c=loC;c<=hiC;c++){
      const raw=t.rows[r].c[c]?.raw??""
      tCells.push(raw.replace(/<br\s*\/?>/gi," ").replace(/\t/g," "))
      const tag=r==0?"th":"td"
      hCells.push(`<${tag}>${escH(raw).replace(/&lt;br\s*\/?&gt;/gi,"<br>")}</${tag}>`)
    }
    tsvRows.push(tCells.join("\t"))
    htmlRows.push("<tr>"+hCells.join("")+"</tr>")
  }
  return {tsv:tsvRows.join("\n"),html:"<table>"+htmlRows.join("")+"</table>"}
}

export function clearRectChanges(doc,t,base,r0,c0,r1,c1){
  const loR=Math.min(r0,r1), hiR=Math.max(r0,r1), loC=Math.min(c0,c1), hiC=Math.max(c0,c1)
  const ch=[]
  for(let r=loR;r<=hiR;r++){
    if(r==1||!t.rows[r]) continue
    const row=t.rows[r], at=base+row.at
    for(let c=loC;c<=hiC;c++){
      const x=row.c[c]
      if(x&&x.raw!=="") ch.push({from:at+x.from,to:at+x.to,insert:""})
    }
  }
  return ch
}

let sharedBar=null
function getToolsBar(){
  if(sharedBar&&sharedBar.isConnected) return sharedBar
  const bar=el("div","tbl-tools"); bar.hidden=true
  bar.appendChild(el("span","tbl-pos dim"))
  for(const [w,label] of [["row","Add row"],["col","Add col"],["moveup","Row ↑"],["movedown","Row ↓"],["moveleft","Col ←"],["moveright","Col →"],["align","Align"],["sortasc","Sort ↑"],["sortdesc","Sort ↓"],["delrow","Del row"],["delcol","Del col"],["deltable","Del table"]]){
    const b=bar.appendChild(el("button","",label));b.type="button";b.dataset.act=w;b.onmousedown=e=>e.preventDefault()
    b.onclick=()=>{if(!active)return;const {view,dom,r,c}=active;leave();change(view,dom,w,r,c)
      if(!dom.isConnected){view.focus();return}
      const nr=w=="row"?Math.max(r,1)+1:w=="delrow"?Math.min(dom.t.rows.length-1,Math.max(0,r==2?0:r-1)):w=="moveup"?Math.max(2,r-1):w=="movedown"?Math.min(dom.t.rows.length-1,r+1):r
      const nc=w=="col"?c+1:w=="delcol"?Math.max(0,c-1):w=="moveleft"?Math.max(0,c-1):w=="moveright"?Math.min(wide(dom.t)-1,c+1):c
      enter(view,dom,nr,nc,true)}}
  const tb=document.getElementById("tb")
  if(tb) tb.after(bar); else document.body.prepend(bar)
  sharedBar=bar
  return bar
}
function setPosBadge(dom,r,c,sel){
  const bar=getToolsBar(), p=bar.querySelector(".tbl-pos")
  const sp=hasSpans(dom.t)
  for(const b of bar.querySelectorAll('[data-act^="sort"],[data-act^="move"]')) b.hidden=sp
  if(!p) return
  const dataRows=Math.max(0,footerStart(dom.t)-2), rowLabel=r==0?"H":"R"+(r-1)
  if(sel){
    const rc=Math.abs(sel.r1-sel.r0)+(sel.r0<=1&&sel.r1>=2||sel.r1<=1&&sel.r0>=2?0:1)
    const cc=Math.abs(sel.c1-sel.c0)+1
    p.textContent=`Selected ${rc}×${cc} · Ctrl+C copy · Del clear`
  }else{
    p.textContent=`${rowLabel} C${c+1} · ${dataRows}×${wide(dom.t)}`
  }
}
function clearSel(dom){
  if(!dom) return
  dom.selRange=null
  for(const td of dom.querySelectorAll(".tbl-sel")) td.classList.remove("tbl-sel")
}
function applySel(dom,r0,c0,r1,c1){
  clearSel(dom)
  const loR=Math.min(r0,r1), hiR=Math.max(r0,r1), loC=Math.min(c0,c1), hiC=Math.max(c0,c1)
  dom.selRange={r0,c0,r1,c1}
  for(let r=loR;r<=hiR;r++){
    if(r==1||!dom.grid?.[r]) continue
    for(let c=loC;c<=hiC;c++) dom.grid[r][c]?.classList.add("tbl-sel")
  }
  getToolsBar().hidden=false
  setPosBadge(dom,loR,loC,dom.selRange)
}
function closeActive(dom){
  if(!active||(dom&&active.dom!=dom)) return null
  const prev=active; active=null; prev.ed.destroy(); if(sharedBar)sharedBar.hidden=true; onCell(false)
  return prev
}
export function leave(){const a=closeActive(); if(a){show(a.td,a.dom.t.rows[a.r]?.c[a.c]?.raw??"");reattachGrips(a.dom,a.td,a.r,a.c)}}
let inner=()=>[]
export const setInner=f=>{inner=f}

// Parse clipboard HTML <table> or plain TSV into a 2D array of cell strings (or null for plain text).
function parsePasteGrid(cd){
  if(!cd) return null
  const html=cd.getData("text/html")
  if(html&&/<table[\s>]/i.test(html)){
    const doc=new DOMParser().parseFromString(html,"text/html")
    const tbl=doc.querySelector("table")
    if(tbl){
      const rows=[]
      for(const tr of tbl.querySelectorAll("tr")){
        const cs=Array.from(tr.children).filter(c=>c.tagName=="TD"||c.tagName=="TH")
          .map(c=>c.innerHTML.replace(/<br\s*\/?>/gi,"\n").replace(/<[^>]+>/g,"")
            .replace(/&nbsp;/g," ").replace(/&amp;/g,"&").replace(/&lt;/g,"<").replace(/&gt;/g,">").replace(/&quot;/g,'"')
            .split(/\r?\n/).map(s=>s.trim()).filter(Boolean).join("<br>"))
        if(cs.length) rows.push(cs)
      }
      if(rows.length>1||(rows.length==1&&rows[0].length>1)) return rows
    }
  }
  const txt=cd.getData("text/plain")
  if(!txt||(!txt.includes("\t")&&!txt.includes("\n"))) return null
  const lines=txt.replace(/\r\n/g,"\n").replace(/\n$/,"").split("\n")
  if(lines.length==1&&!lines[0].includes("\t")) return null
  const rows=lines.map(l=>l.split("\t").map(s=>s.trim()))
  return (rows.length>1||rows[0].length>1)?rows:null
}

function formatTableMD(rows,align){
  const w=Math.max(1,...rows.map(r=>r.length))
  const pad=r=>{const out=[];for(let c=0;c<w;c++)out.push(barePipe((r[c]??"").trim()));return "| "+out.join(" | ")+" |"}
  const delim=[]
  for(let c=0;c<w;c++){const a=align?.[c]||"";delim.push(a=="center"?":---:":a=="right"?"---:":"---")}
  return [pad(rows[0]),"| "+delim.join(" | ")+" |",...rows.slice(1).map(pad)].join("\n")
}

function extendRow(line,extra,cell){
  if(extra<=0) return line
  const trim=line.trimEnd(), closed=/[^\\]\|\s*$/.test(trim)
  return (closed?trim:trim+" |")+(cell+"|").repeat(extra)
}

function pasteIntoTable(view,dom,r,c,grid){
  const t=dom.t, base=view.posAtDOM(dom), oldW=wide(t)
  const gridW=Math.max(...grid.map(row=>row.length))
  const newW=Math.max(oldW,c+gridW), extra=newW-oldW
  const pad=arr=>{const out=[];for(let k=0;k<newW;k++)out.push(barePipe((arr[k]??"").trim()));return "| "+out.join(" | ")+" |"}
  // Build logical rows array (excluding header separator row 1): logical index 0 = header, 1..N = body/footer.
  const srcRows=t.rows.filter((_,i)=>i!=1)
  const logical=srcRows.map(row=>{
    const arr=[]; for(let k=0;k<newW;k++) arr.push(row.c[k]?.raw??""); return arr
  })
  const startLog=r==0?0:r-1
  const touched=new Set()
  for(let dr=0;dr<grid.length;dr++){
    const lr=startLog+dr
    while(logical.length<=lr) logical.push(Array(newW).fill(""))
    for(let dc=0;dc<grid[dr].length;dc++) logical[lr][c+dc]=grid[dr][dc]
    touched.add(lr)
  }
  // Keep the separator line and any untouched rows verbatim (only extending if new columns were added).
  const outLines=[]
  for(let lr=0;lr<logical.length;lr++){
    if(lr==1) outLines.push(extendRow(t.rows[1].line,extra," --- "))
    if(!touched.has(lr)&&lr<srcRows.length){
      outLines.push(extendRow(srcRows[lr].line,extra,isDividerRow(srcRows[lr])?" --- ":"  "))
    } else {
      outLines.push(pad(logical[lr]))
    }
  }
  if(logical.length==1) outLines.push(extendRow(t.rows[1].line,extra," --- "))
  const md=outLines.join("\n")
  leave()
  clearSel(dom)
  view.dispatch({changes:{from:base,to:base+t.to-t.from,insert:md},userEvent:"input.paste"})
  if(dom.isConnected) enter(view,dom,r,c,true)
}

function enter(view,dom,r,c,end){
  leave()
  clearSel(dom)
  const td=dom.grid?.[r]?.[c]||dom.querySelector(`[data-r="${r}"][data-c="${c}"]`); if(!td) return
  const raw=td.dataset.raw, editDoc=rawToEdit(raw); td.replaceChildren()
  const move=(dr,dc)=>()=>{
    let R=r+dr, C=c+dc, w=wide(dom.t); if(C>=w){C=0;R++} if(C<0){C=w-1;R--} if(R==1)R=dr<0||dc<0?0:2
    if(R<0) return true
    if(R>=dom.t.rows.length){if(dr>0||dc>0){change(view,dom,"row",dom.t.rows.length-1,0);if(dc)C=0}else return true}
    enter(view,dom,R,C,true);return true}
  const swap=what=>()=>{
    const nr=what=="moveup"?Math.max(2,r-1):what=="movedown"?Math.min(footerStart(dom.t)-1,r+1):r
    const nc=what=="moveleft"?Math.max(0,c-1):what=="moveright"?Math.min(wide(dom.t)-1,c+1):c
    if(nr==r&&nc==c) return true
    leave(); change(view,dom,what,r,c)
    if(dom.isConnected) enter(view,dom,nr,nc,true)
    return true
  }
  const arrow=dr=>v=>{
    const sel=v.state.selection.main; if(!sel.empty) return false
    const ln=v.state.doc.lineAt(sel.head)
    if(dr<0&&ln.number>1) return false
    if(dr>0&&ln.number<v.state.doc.lines) return false
    return move(dr,0)()}
  const insNl=v=>{const s=v.state.selection.main;v.dispatch({changes:{from:s.from,to:s.to,insert:"\n"},selection:{anchor:s.from+1}});return true}
  const out=()=>{const p=view.posAtDOM(dom)+dom.t.to-dom.t.from;leave();view.dispatch({selection:{anchor:Math.min(p+1,view.state.doc.length)}});view.focus();return true}
  const ed=new EditorView({parent:td,state:EditorState.create({doc:editDoc,selection:{anchor:end?editDoc.length:0},extensions:[
    EditorView.domEventHandlers({paste(e){const g=parsePasteGrid(e.clipboardData);if(!g)return false;e.preventDefault();pasteIntoTable(view,dom,r,c,g);return true}}),
    EditorView.clipboardInputFilter.of(t=>t.replace(/\r\n/g,"\n").replace(/\n+$/,"")),
    keymap.of([{key:"Mod-z",run:()=>undo(view)},{key:"Mod-y",run:()=>redo(view)},{key:"Mod-Shift-z",run:()=>redo(view)}]),
    inner(),
    Prec.high(keymap.of([
      {key:"Tab",run:move(0,1),shift:move(0,-1)},
      {key:"Enter",run:move(1,0)},
      {key:"Shift-Enter",run:insNl},
      {key:"ArrowUp",run:arrow(-1)},
      {key:"ArrowDown",run:arrow(1)},
      {key:"Alt-ArrowUp",run:swap("moveup")},
      {key:"Alt-ArrowDown",run:swap("movedown")},
      {key:"Alt-ArrowLeft",run:swap("moveleft")},
      {key:"Alt-ArrowRight",run:swap("moveright")},
      {key:"Escape",run:out},
    ])),
    EditorView.updateListener.of(u=>{
      if(u.docChanged&&!u.transactions.some(t=>t.annotation(sync))) write(view,dom,r,c,u.state.doc.toString())
      if(u.focusChanged&&!u.view.hasFocus) setTimeout(()=>{if(active&&active.ed==ed&&!dom.contains(document.activeElement)&&!document.activeElement?.closest(".tb,.tbl-tools"))leave()},0)})]})})
  active={view,dom,r,c,ed,td}; getToolsBar().hidden=false; setPosBadge(dom,r,c); onCell(true); ed.focus()
}
export function cellWriteChange(doc,t,base,r,c,text){
  const row=t.rows[r], at=base+row.at, x=row.c[c], val=editToRaw(text), l=doc.lineAt(at).text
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

// Parse cell text for in-editor sorting (strips markdown formatting & footnotes).
const sortPlain=raw=>raw.replace(/!\[\[[^\]]+\]\]|!\[[^\]]*\]\([^)]+\)|\[\^[^\]]+\]/g,"")
  .replace(/\[\[[^\]|]+\|([^\]]+)\]\]|\[\[([^\]]+)\]\]/g,(_,a,b)=>a||b)
  .replace(/[*_`~]/g,"").replace(/\s*\[[a-z0-9 ]+\]/gi,"").trim()
const sortNum=s=>{
  const m=s.match(/^\s*(\()?([+\-\u2212])?\s*(?:[$£€¥₹]|US\$)?\s*([0-9]{1,3}(?:,[0-9]{3})+|[0-9]+)(?:\.([0-9]+))?\s*%?\s*(\))?(?:\s*\(\d{4}\))?\s*$/)
  if(!m||Boolean(m[1])!=Boolean(m[5])) return NaN
  let v=Number(m[3].replace(/,/g,"")+(m[4]?"."+m[4]:""))
  return (m[1]||m[2]=="-"||m[2]=="\u2212")?-v:v
}
const sortBlank=s=>/^(\s*|[-–—]+(?:\s*n\/?a)?|n\/?a|unknown)$/i.test(s)

function change(view,dom,what,r,c){
  const t=dom.t, base=view.posAtDOM(dom), doc=view.state.doc, ch=[]
  const line=k=>doc.lineAt(base+t.rows[k].at)
  if(what=="row"){const k=Math.max(r,1);ch.push({from:line(k).to,insert:"\n|"+"  |".repeat(wide(t))})}
  if(what=="delrow"&&r>1){const l=line(r);ch.push({from:l.from-1,to:l.to})}
  if(what=="col") t.rows.forEach((w,k)=>{const x=w.c[c];if(!x)return
    const l=doc.lineAt(base+w.at).text, pad=k!=1&&oddSlash(l.slice(x.a,x.z))?" ":""
    ch.push({from:base+w.at+x.z,insert:pad+(k==1?"| --- ":"|  ")})})
  if(what=="delcol") ch.push(...delcolChanges(doc,t,base,c))
  if(what=="align"){
    const cur=t.align[c]||"", next=cur==""?"center":cur=="center"?"right":""
    const x=t.rows[1].c[c]; if(x) ch.push({from:base+t.rows[1].at+x.from,to:base+t.rows[1].at+x.to,insert:next=="center"?":---:":next=="right"?"---:":"---"})
  }
  if(hasSpans(t)&&(what=="moveup"||what=="movedown")) return
  if((what=="moveup"&&r>2)||(what=="movedown"&&r>=2&&r<footerStart(t)-1)){
    const a=what=="moveup"?r-1:r, b=a+1, la=line(a), lb=line(b)
    ch.push({from:la.from,to:lb.to,insert:lb.text+"\n"+la.text})
  }
  if((what=="moveleft"&&c>0)||(what=="moveright"&&c<wide(t)-1)){
    const toC=what=="moveleft"?c-1:c+1
    const md=reorderColumnLines(t,c,toC)
    if(md) ch.push({from:base,to:base+t.to-t.from,insert:md})
  }
  if((what=="sortasc"||what=="sortdesc")&&!hasSpans(t)){
    const end=footerStart(t)
    if(end>3){
      const dir=what=="sortasc"?1:-1
      const body=t.rows.slice(2,end).map((row,i)=>({idx:i,line:row.line,txt:sortPlain(row.c[c]?.raw??"")}))
      const pinTop=[], pinBot=[]
      if(body.length>3&&/^(world|global)$/i.test(sortPlain(t.rows[2].c[0]?.raw??""))) pinTop.push(body.shift())
      if(end==t.rows.length&&body.length>2&&/^(total|subtotal|sum|average|mean)\b/i.test(sortPlain(t.rows[end-1].c[0]?.raw??""))) pinBot.push(body.pop())
      let nb=0, numCnt=0
      for(const b of body){if(sortBlank(b.txt))continue;nb++;if(!Number.isNaN(sortNum(b.txt)))numCnt++}
      const isNum=nb>0&&numCnt/nb>=0.75
      const col=typeof Intl!="undefined"&&Intl.Collator?new Intl.Collator(undefined,{numeric:true,sensitivity:"base"}):null
      body.sort((a,b)=>{
        const ab=sortBlank(a.txt), bb=sortBlank(b.txt); if(ab&&bb)return a.idx-b.idx; if(ab)return 1; if(bb)return -1
        let d=0
        if(isNum){const an=sortNum(a.txt),bn=sortNum(b.txt);d=Number.isNaN(an)?1:Number.isNaN(bn)?-1:an-bn}
        else d=col?col.compare(a.txt,b.txt):a.txt.localeCompare(b.txt)
        return d?d*dir:a.idx-b.idx
      })
      const first=line(2), last=line(end-1)
      ch.push({from:first.from,to:last.to,insert:[...pinTop,...body,...pinBot].map(x=>x.line).join("\n")})
    }
  }
  if(what=="deltable") ch.push({from:base,to:Math.min(base+t.to-t.from+1,doc.length)})
  if(ch.length) view.dispatch({changes:ch,userEvent:"input"})
}
function attachResizer(th,colEl,c,dom){
  const h=el("span","tbl-col-resizer")
  h.title="Drag to resize column (double-click to reset)"
  h.addEventListener("mousedown",e=>{e.preventDefault();e.stopPropagation()})
  h.addEventListener("pointerdown",e=>{
    e.preventDefault(); e.stopPropagation()
    const startX=e.clientX, startW=th.getBoundingClientRect().width
    h.classList.add("dragging")
    const onMove=ev=>{
      const px=Math.max(48,Math.round(startW+(ev.clientX-startX)))
      colEl.style.width=px+"px"; th.style.width=px+"px"; th.style.minWidth=px+"px"
      if(!dom.colWidths) dom.colWidths={}
      dom.colWidths[c]=px
    }
    const onUp=()=>{h.classList.remove("dragging");window.removeEventListener("pointermove",onMove);window.removeEventListener("pointerup",onUp)}
    window.addEventListener("pointermove",onMove)
    window.addEventListener("pointerup",onUp)
  })
  h.addEventListener("dblclick",e=>{
    e.preventDefault(); e.stopPropagation()
    colEl.style.width=""; th.style.width=""; th.style.minWidth=""
    if(dom.colWidths) delete dom.colWidths[c]
  })
  th.appendChild(h)
}
function attachColGrip(th,c,dom,view){
  const g=el("span","tbl-col-grip","⋮⋮")
  g.title="Drag to reorder column (or Alt+←/→)"
  g.addEventListener("mousedown",e=>{e.preventDefault();e.stopPropagation()})
  g.addEventListener("pointerdown",e=>{
    e.preventDefault(); e.stopPropagation()
    const ths=dom.grid?.[0]||[]; if(ths.length<2) return
    const rects=ths.map(x=>x.getBoundingClientRect())
    let target=c
    const clear=()=>{for(const x of ths)x.classList.remove("tbl-drop-left","tbl-drop-right")}
    g.classList.add("dragging")
    const onMove=ev=>{
      clear()
      target=c
      for(let k=0;k<rects.length;k++){
        const mid=(rects[k].left+rects[k].right)/2
        if(ev.clientX<mid){target=k;break}
        target=k
      }
      if(target!=c) ths[target]?.classList.add(target<c?"tbl-drop-left":"tbl-drop-right")
    }
    const onUp=()=>{
      clear(); g.classList.remove("dragging")
      window.removeEventListener("pointermove",onMove); window.removeEventListener("pointerup",onUp)
      if(target==c) return
      leave()
      const base=view.posAtDOM(dom), md=reorderColumnLines(dom.t,c,target)
      if(md) view.dispatch({changes:{from:base,to:base+dom.t.to-dom.t.from,insert:md},userEvent:"input"})
    }
    window.addEventListener("pointermove",onMove)
    window.addEventListener("pointerup",onUp)
  })
  th.appendChild(g)
}
function attachRowGrip(td,r,dom,view){
  const g=el("span","tbl-row-grip","⋮⋮")
  g.title="Drag to reorder row (or Alt+↑/↓)"
  g.addEventListener("mousedown",e=>{e.preventDefault();e.stopPropagation()})
  g.addEventListener("pointerdown",e=>{
    e.preventDefault(); e.stopPropagation()
    const end=footerStart(dom.t); if(r<2||r>=end||end<=3) return
    const trs=[]
    for(let k=2;k<end;k++){const tr=dom.grid?.[k]?.[0]?.parentElement;if(tr)trs.push({r:k,tr,rect:tr.getBoundingClientRect()})}
    let target=r
    const clear=()=>{for(const x of trs)x.tr.classList.remove("tbl-drop-before","tbl-drop-after")}
    g.classList.add("dragging")
    const onMove=ev=>{
      clear()
      target=r
      for(const x of trs){
        const mid=(x.rect.top+x.rect.bottom)/2
        if(ev.clientY<mid){target=x.r;break}
        target=x.r
      }
      if(target!=r){
        const hit=trs.find(x=>x.r==target)
        hit?.tr.classList.add(target<r?"tbl-drop-before":"tbl-drop-after")
      }
    }
    const onUp=()=>{
      clear(); g.classList.remove("dragging")
      window.removeEventListener("pointermove",onMove); window.removeEventListener("pointerup",onUp)
      if(target==r) return
      leave()
      const res=reorderRowLines(dom.t,r,target)
      if(!res) return
      const base=view.posAtDOM(dom), doc=view.state.doc
      const first=doc.lineAt(base+dom.t.rows[res.first].at), last=doc.lineAt(base+dom.t.rows[res.last].at)
      view.dispatch({changes:{from:first.from,to:last.to,insert:res.insert},userEvent:"input"})
    }
    window.addEventListener("pointermove",onMove)
    window.addEventListener("pointerup",onUp)
  })
  td.appendChild(g)
}
function reattachGrips(dom,td,r,c){
  if(!dom||!td||!dom.view) return
  if(r==0){
    const colEl=dom.querySelectorAll("colgroup col")[c]
    if(colEl) attachResizer(td,colEl,c,dom)
    attachColGrip(td,c,dom,dom.view)
  }else if(r>=2&&c==0&&r<footerStart(dom.t)){
    attachRowGrip(td,r,dom,dom.view)
  }
}
function draw(dom,view){
  dom.view=view
  const t=dom.t, table=el("table"), w=wide(t), grid=[]
  const cg=table.appendChild(el("colgroup")), cols=[]
  for(let c=0;c<w;c++){
    const colEl=cg.appendChild(el("col"))
    if(dom.colWidths?.[c]) colEl.style.width=dom.colWidths[c]+"px"
    cols.push(colEl)
  }
  const fStart=footerStart(t)
  t.rows.forEach((row,r)=>{if(r==1)return
    const tr=table.appendChild(el("tr")), cellsRow=[]
    for(let c=0;c<w;c++){
      const td=tr.appendChild(el(r?"td":"th"))
      td.dataset.r=r; td.dataset.c=c
      if(t.align[c]) td.style.textAlign=t.align[c]
      show(td,row.c[c]?.raw??"")
      if(r==0){
        if(dom.colWidths?.[c]){td.style.width=dom.colWidths[c]+"px";td.style.minWidth=dom.colWidths[c]+"px"}
        attachResizer(td,cols[c],c,dom)
        attachColGrip(td,c,dom,view)
      }else if(r>=2&&c==0&&r<fStart){
        attachRowGrip(td,r,dom,view)
      }
      cellsRow.push(td)
    }
    grid[r]=cellsRow})
  const frame=el("div","tbl-frame")
  const addCol=el("button","tbl-add-col","+")
  addCol.type="button"; addCol.title="Add column"
  addCol.onmousedown=e=>{e.preventDefault();e.stopPropagation()}
  addCol.onclick=e=>{e.stopPropagation();leave();const nc=wide(dom.t);change(view,dom,"col",0,nc-1);if(dom.isConnected)enter(view,dom,0,nc,true)}
  const addRow=el("button","tbl-add-row","+")
  addRow.type="button"; addRow.title="Add row"
  addRow.onmousedown=e=>{e.preventDefault();e.stopPropagation()}
  addRow.onclick=e=>{e.stopPropagation();leave();const nr=dom.t.rows.length;change(view,dom,"row",nr-1,0);if(dom.isConnected)enter(view,dom,nr,0,true)}
  frame.append(table,addCol,addRow)
  const sc=dom.querySelector(".tbl-scroll")
  sc.replaceChildren(frame)
  dom.grid=grid
  dom.rowLines=t.rows.map(row=>row.line)
  dom.alignKey=t.align.join(",")
  dom.shape=t.rows.length+"x"+w
}
class Table extends WidgetType{
  constructor(b,text){super();this.b=b;this.text=text}
  eq(o){return o.text==this.text}
  toDOM(view){
    const dom=el("div","tbl"); dom.tabIndex=-1
    dom.appendChild(el("div","tbl-scroll"))
    dom.t=this.b; draw(dom,view)
    // Shift+Click or drag across cells -> Obsidian-style rectangular multi-cell selection.
    dom.addEventListener("mousedown",e=>{
      if(e.target.closest(".tbl-col-resizer,.tbl-col-grip,.tbl-row-grip,.tbl-add-col,.tbl-add-row")) return
      const td=e.target.closest("td,th"); if(!td) return
      const r=+td.dataset.r, c=+td.dataset.c
      if(e.shiftKey&&(active?.dom==dom||dom.selRange)){
        e.preventDefault()
        const anchor=dom.selRange?{r:dom.selRange.r0,c:dom.selRange.c0}:{r:active.r,c:active.c}
        leave(); applySel(dom,anchor.r,anchor.c,r,c); dom.focus({preventScroll:true}); return
      }
      if(active&&active.td==td) return
      e.preventDefault()
      let dragged=false
      const onMove=ev=>{
        const over=document.elementFromPoint(ev.clientX,ev.clientY)?.closest("td,th")
        if(!over||!dom.contains(over)) return
        const or=+over.dataset.r, oc=+over.dataset.c
        if(or!=r||oc!=c){
          if(!dragged){dragged=true;leave()}
          applySel(dom,r,c,or,oc)
        }
      }
      const onUp=()=>{
        window.removeEventListener("mousemove",onMove); window.removeEventListener("mouseup",onUp)
        if(dragged){dom.focus({preventScroll:true})}
        else{enter(view,dom,r,c,true)}
      }
      window.addEventListener("mousemove",onMove)
      window.addEventListener("mouseup",onUp)
    })
    dom.addEventListener("keydown",e=>{
      if(!dom.selRange||active) return
      const {r0,c0,r1,c1}=dom.selRange
      if((e.metaKey||e.ctrlKey)&&e.key.toLowerCase()=="z"){
        e.preventDefault(); if(e.shiftKey)redo(view); else undo(view); return
      }
      if(e.key=="Escape"){
        e.preventDefault(); clearSel(dom); if(sharedBar)sharedBar.hidden=true; view.focus(); return
      }
      if(e.key=="Backspace"||e.key=="Delete"){
        e.preventDefault()
        const ch=clearRectChanges(view.state.doc,dom.t,view.posAtDOM(dom),r0,c0,r1,c1)
        if(ch.length) view.dispatch({changes:ch,userEvent:"delete"})
        return
      }
    })
    dom.addEventListener("copy",e=>{
      if(!dom.selRange||active) return
      const {r0,c0,r1,c1}=dom.selRange
      const {tsv,html}=serializeSelection(dom.t,r0,c0,r1,c1)
      e.clipboardData?.setData("text/plain",tsv)
      e.clipboardData?.setData("text/html",html)
      e.preventDefault()
    })
    dom.addEventListener("paste",e=>{
      if(!dom.selRange||active) return
      const g=parsePasteGrid(e.clipboardData); if(!g) return
      e.preventDefault()
      const {r0,c0,r1,c1}=dom.selRange
      pasteIntoTable(view,dom,Math.min(r0,r1),Math.min(c0,c1),g)
    })
    return dom}
  updateDOM(dom,view){
    if(!dom.t) return false
    dom.t=this.b; dom.view=view
    const w=wide(this.b), shape=this.b.rows.length+"x"+w
    if(dom.shape!=shape){closeActive(dom);clearSel(dom);draw(dom,view);return true}
    const alignKey=this.b.align.join(",")
    if(dom.alignKey!=alignKey){
      for(let r=0;r<this.b.rows.length;r++){if(r==1||!dom.grid?.[r])continue;for(let c=0;c<w;c++)dom.grid[r][c].style.textAlign=this.b.align[c]||""}
      dom.alignKey=alignKey
    }
    const prevLines=dom.rowLines||[]
    for(let r=0;r<this.b.rows.length;r++){
      if(r==1) continue
      const row=this.b.rows[r]
      if(prevLines[r]===row.line) continue // O(1) skip for unchanged rows in long tables
      const cellsRow=dom.grid?.[r]; if(!cellsRow) continue
      for(let c=0;c<w;c++){
        const td=cellsRow[c], raw=row.c[c]?.raw??""
        if(active&&active.td==td){const now=active.ed.state.doc.toString()
          if(editToRaw(now)!=raw) active.ed.dispatch({changes:{from:0,to:now.length,insert:rawToEdit(raw)},annotations:sync.of(true)})
          td.dataset.raw=raw}
        else if(td.dataset.raw!=raw){
          show(td,raw)
          reattachGrips(dom,td,r,c)
        }
      }
    }
    dom.rowLines=this.b.rows.map(row=>row.line)
    return true}
  destroy(dom){closeActive(dom);clearSel(dom)}
  ignoreEvent(){return true}
}

// Draw cells and boxes again when what they show depends on another part of the page.
export function redraw(test){for(const x of document.querySelectorAll("#cm .tbl td,#cm .tbl th"))if(test(x.dataset.raw||"")&&!(active&&active.td==x))show(x,x.dataset.raw)
  for(const x of document.querySelectorAll("#cm .box"))x.redraw?.()}

function patchSingleRow(v,tr){
  if(hooks.kinds.length||tr.state.doc.lines!=tr.startState.doc.lines) return null
  let from=Infinity, to=-1, delta=0
  tr.changes.iterChangedRanges((fa,ta,fb,tb)=>{from=Math.min(from,fa);to=Math.max(to,ta);delta+=(tb-fb)-(ta-fa)})
  if(to<0) return null
  const idx=v.list.findIndex(b=>b.kind=="table"&&from>=b.from&&to<=b.to)
  if(idx<0) return null
  const b=v.list[idx], l0=tr.state.doc.lineAt(b.from), le=tr.state.doc.lineAt(b.from+(from-b.from))
  const r=le.number-l0.number
  if(r<0||r>=b.rows.length||r==1) return null
  const endLine=tr.state.doc.lineAt(Math.min(tr.state.doc.length,to+delta))
  if(endLine.number!=le.number) return null
  if(!le.text.trim()||BLOCK.test(le.text)||FENCE.test(le.text)) return null
  const newCells=cells(le.text)
  if(r==0&&newCells.length!=b.rows[1].c.length) return null
  const rows=b.rows.slice()
  rows[r]={at:b.rows[r].at,c:newCells,line:le.text}
  for(let k=r+1;k<rows.length;k++) rows[k]={at:rows[k].at+delta,c:rows[k].c,line:rows[k].line}
  const nb={...b,to:b.to+delta,rows,text:tr.state.doc.sliceString(b.from,b.to+delta)}
  const list=v.list.map((x,i)=>i<idx?x:i==idx?nb:{...x,from:x.from+delta,to:x.to+delta})
  const fences=v.fences.map(f=>({from:tr.changes.mapPos(f.from),mark:f.mark}))
  return {list,fences,dirty:true}
}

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
    const {list,fences,dirty}=patchSingleRow(v,tr)||updateScan(v,tr)
    if(!list.length&&!v.list.length) return {...v,list,fences}
    if(!dirty&&!list.some(x=>x.by)&&!v.list.some(x=>!solid(x)&&!showImg(x,tr.startState.selection.main))&&!list.some(x=>!solid(x)&&!showImg(x,tr.state.selection.main)))
      return {list,fences,deco:v.deco.map(tr.changes),atomic:v.atomic.map(tr.changes)}
    return {list,fences,deco:build(tr.state,list),atomic:atomicOf(list)}},
  provide:f=>[EditorView.decorations.from(f,v=>v.deco),EditorView.atomicRanges.of(v=>v.state.field(f).atomic)]})
const pasteTableOutside=EditorView.domEventHandlers({
  paste(e,view){
    if(active) return false
    const g=parsePasteGrid(e.clipboardData); if(!g||g.length<2) return false
    e.preventDefault()
    const sel=view.state.selection.main, l=view.state.doc.lineAt(sel.from)
    const pre=l.text.trim()?"\n\n":"", md=pre+formatTableMD(g)+"\n"
    view.dispatch({changes:{from:sel.from,to:sel.to,insert:md},userEvent:"input.paste"})
    return true
  }
})
export const blocks=()=>[Prec.high(blocksField),pasteTableOutside]
