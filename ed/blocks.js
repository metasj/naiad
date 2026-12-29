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
    const rows=[{at:0,c:head,line:t},{at:d.from-l.from,c:dl,line:d.text}]; let to=d.to, k=n+2
    for(;k<=doc.lines;k++){const r=doc.line(k);if(!r.text.trim()||BLOCK.test(r.text))break;rows.push({at:r.from-l.from,c:cells(r.text),line:r.text});to=r.to}
    out.push({kind:"table",from:l.from,to,rows,align:dl.map(c=>/^:.*:$/.test(c.raw)?"center":/:$/.test(c.raw)?"right":"")})
    n=k-1
  }
  return out
}

const el=(tag,cls,text)=>{const e=document.createElement(tag);if(cls)e.className=cls;if(text!=null)e.textContent=text;return e}
export const src=f=>"/f/"+encodeURIComponent(f)
// Capturing groups 1..15 are built-in inline syntaxes; hooks.inline starts at group 16.
const INLINE=/\\([!-/:-@[-`{-~])|!\[\[([^\]|]+\.(?:jpe?g|png|gif|webp))(?:\\?\|(\d+)?[^\]]*)?\]\]|!\[([^\]\n]*)\]\(([^)\s]+)\)|\[\^([^\]\s]+)\]|\[\[([^\]|]+)(?:\|([^\]]+))?\]\]|\*\*(.+?)\*\*|(?<![\w*])\*([^*\s](?:[^*]*[^*\s])?)\*(?!\w)|~~(.+?)~~|`([^`]+)`|(<br\s*\/?>)|\[([^\]]+)\]\(([^)\s]+)\)/.source
const HOOK_START=16
export function inline(raw,into){
  const fm=raw.match(/^`(=[^`]+)`$/); if(fm){into.append(el("code","cm-formula",fm[1]));return}
  const re=new RegExp([INLINE,...hooks.inline.map(h=>h.re)].join("|"),"gi")
  let at=0
  for(const m of raw.matchAll(re)){
    into.append(raw.slice(at,m.index)); at=m.index+m[0].length
    if(m[1]) into.append(m[1])
    else if(m[2]){const g=el("img");g.src=src(m[2]);g.alt=m[2];if(m[3])g.width=m[3];into.append(g)}
    else if(m[5]!=null){const g=el("img");g.src=/^(?:https?:|\/|data:)/i.test(m[5])?m[5]:src(named(m[5]));g.alt=m[4]||m[5];into.append(g)}
    else if(m[6]) into.append(el("sup","cm-fn",m[6]))
    else if(m[7]){const s=el("span","cm-atomic-wiki-link",m[8]??m[7].replace(/\\$/,""));into.append(s);exists(pageOf(m[7])).then(ok=>{if(!ok)s.classList.add("missing")})}
    else if(m[9]) inline(m[9],into.appendChild(el("strong")))
    else if(m[10]) inline(m[10],into.appendChild(el("em")))
    else if(m[11]) inline(m[11],into.appendChild(el("del")))
    else if(m[12]) into.append(el("code","",m[12]))
    else if(m[13]) into.append(el("br"))
    else if(m[14]!=null) inline(m[14],into.appendChild(el("span","cm-atomic-link")))
    else {const i=m.findIndex((x,idx)=>idx>=HOOK_START&&x!=null);if(i>=HOOK_START)into.append(hooks.inline[i-HOOK_START].draw(m[i]))}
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
const isDividerRow=row=>DELIM.test(row.line)
const footerStart=t=>{for(let i=2;i<t.rows.length;i++)if(isDividerRow(t.rows[i]))return i;return t.rows.length}
const hasSpans=t=>t.rows.some((row,i)=>i!=1&&row.c.some(cell=>cell.raw=="^"||cell.raw=="<"))
function show(td,raw){td.dataset.raw=raw;td.replaceChildren();inline(raw,td)}
let sharedBar=null
function getToolsBar(){
  if(sharedBar&&sharedBar.isConnected) return sharedBar
  const bar=el("div","tbl-tools"); bar.hidden=true
  bar.appendChild(el("span","tbl-pos dim"))
  for(const [w,label] of [["row","Add row"],["col","Add col"],["moveup","Row ↑"],["movedown","Row ↓"],["align","Align"],["sortasc","Sort ↑"],["sortdesc","Sort ↓"],["delrow","Del row"],["delcol","Del col"],["deltable","Del table"]]){
    const b=bar.appendChild(el("button","",label));b.type="button";b.dataset.act=w;b.onmousedown=e=>e.preventDefault()
    b.onclick=()=>{if(!active)return;const {view,dom,r,c}=active;leave();change(view,dom,w,r,c)
      if(!dom.isConnected){view.focus();return}
      const nr=w=="row"?Math.max(r,1)+1:w=="delrow"?Math.min(dom.t.rows.length-1,Math.max(0,r==2?0:r-1)):w=="moveup"?Math.max(2,r-1):w=="movedown"?Math.min(dom.t.rows.length-1,r+1):r
      const nc=w=="col"?c+1:w=="delcol"?Math.max(0,c-1):c
      enter(view,dom,nr,nc,true)}}
  const tb=document.getElementById("tb")
  if(tb) tb.after(bar); else document.body.prepend(bar)
  sharedBar=bar
  return bar
}
function setPosBadge(dom,r,c){
  const bar=getToolsBar(), p=bar.querySelector(".tbl-pos")
  const sp=hasSpans(dom.t)
  for(const b of bar.querySelectorAll('[data-act="sortasc"],[data-act="sortdesc"]')) b.hidden=sp
  if(!p) return
  const dataRows=Math.max(0,footerStart(dom.t)-2), rowLabel=r==0?"H":"R"+(r-1)
  p.textContent=`${rowLabel} C${c+1} · ${dataRows}×${wide(dom.t)}`
}
export function leave(){if(!active)return;const {ed,td,dom,r,c}=active;active=null;ed.destroy();if(sharedBar)sharedBar.hidden=true
  show(td,dom.t.rows[r]?.c[c]?.raw??"")}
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
  view.dispatch({changes:{from:base,to:base+t.to-t.from,insert:md},userEvent:"input.paste"})
  if(dom.isConnected) enter(view,dom,r,c,true)
}

function enter(view,dom,r,c,end){
  leave()
  const td=dom.grid?.[r]?.[c]||dom.querySelector(`[data-r="${r}"][data-c="${c}"]`); if(!td) return
  const raw=td.dataset.raw; td.replaceChildren()
  const move=(dr,dc)=>()=>{
    let R=r+dr, C=c+dc, w=wide(dom.t); if(C>=w){C=0;R++} if(C<0){C=w-1;R--} if(R==1)R=dr<0||dc<0?0:2
    if(R<0) return true
    if(R>=dom.t.rows.length){if(dr>0||dc>0){change(view,dom,"row",dom.t.rows.length-1,0);if(dc)C=0}else return true}
    enter(view,dom,R,C,true);return true}
  const arrow=dr=>v=>{
    const sel=v.state.selection.main; if(!sel.empty) return false
    if(dr<0&&sel.head>0) return false
    if(dr>0&&sel.head<v.state.doc.length) return false
    return move(dr,0)()}
  const insBr=v=>{const s=v.state.selection.main;v.dispatch({changes:{from:s.from,to:s.to,insert:"<br>"},selection:{anchor:s.from+4}});return true}
  const out=()=>{const p=view.posAtDOM(dom)+dom.t.to-dom.t.from;leave();view.dispatch({selection:{anchor:Math.min(p+1,view.state.doc.length)}});view.focus();return true}
  const ed=new EditorView({parent:td,state:EditorState.create({doc:raw,selection:{anchor:end?raw.length:0},extensions:[
    EditorState.transactionFilter.of(tr=>tr.docChanged&&tr.newDoc.lines>1?[]:tr),
    EditorView.domEventHandlers({paste(e){const g=parsePasteGrid(e.clipboardData);if(!g)return false;e.preventDefault();pasteIntoTable(view,dom,r,c,g);return true}}),
    EditorView.clipboardInputFilter.of(t=>t.replace(/\s+/g," ")),
    keymap.of([{key:"Mod-z",run:()=>undo(view)},{key:"Mod-y",run:()=>redo(view)},{key:"Mod-Shift-z",run:()=>redo(view)}]),
    inner(),
    keymap.of([{key:"Tab",run:move(0,1),shift:move(0,-1)},{key:"Enter",run:move(1,0)},{key:"Shift-Enter",run:insBr},{key:"ArrowUp",run:arrow(-1)},{key:"ArrowDown",run:arrow(1)},{key:"Escape",run:out}]),
    EditorView.updateListener.of(u=>{
      if(u.docChanged&&!u.transactions.some(t=>t.annotation(sync))) write(view,dom,r,c,u.state.doc.toString())
      if(u.focusChanged&&!u.view.hasFocus) setTimeout(()=>{if(active&&active.ed==ed&&!dom.contains(document.activeElement)&&!document.activeElement?.closest(".tb,.tbl-tools"))leave()},0)})]})})
  active={view,dom,r,c,ed,td}; getToolsBar().hidden=false; setPosBadge(dom,r,c); ed.focus()
}
function write(view,dom,r,c,text){
  const row=dom.t.rows[r], at=view.posAtDOM(dom)+row.at, x=row.c[c], t=barePipe(text.trim())
  if(x){if(x.raw!=t)view.dispatch({changes:{from:at+x.from,to:at+x.to,insert:t},userEvent:"input.type"});return}
  // The row is shorter than the table: add the cells it lacks.
  const last=row.c.at(-1), l=view.state.doc.lineAt(at), closed=/[^\\]\|\s*$/.test(l.text)
  view.dispatch({changes:{from:at+(closed?l.text.trimEnd().length:last.z),insert:(closed?"":" |")+"  |".repeat(c-row.c.length)+" "+t+" |"},userEvent:"input.type"})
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
  if(what=="col") t.rows.forEach((w,k)=>{const x=w.c[c];if(x)ch.push({from:base+w.at+x.z,insert:k==1?"| --- ":"|  "})})
  if(what=="delcol"&&wide(t)>1) t.rows.forEach(w=>{const x=w.c[c];if(!x)return;const l=doc.lineAt(base+w.at).text
    ch.push(l[x.z]=="|"?{from:base+w.at+x.a,to:base+w.at+x.z+1}:{from:base+w.at+x.a-1,to:base+w.at+x.z})})
  if(what=="align"){
    const cur=t.align[c]||"", next=cur==""?"center":cur=="center"?"right":""
    const x=t.rows[1].c[c]; if(x) ch.push({from:base+t.rows[1].at+x.from,to:base+t.rows[1].at+x.to,insert:next=="center"?":---:":next=="right"?"---:":"---"})
  }
  if((what=="moveup"&&r>2)||(what=="movedown"&&r>=2&&r<t.rows.length-1)){
    const a=what=="moveup"?r-1:r, b=a+1, la=line(a), lb=line(b)
    ch.push({from:la.from,to:lb.to,insert:lb.text+"\n"+la.text})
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
function draw(dom,view){
  const t=dom.t, table=el("table"), w=wide(t), grid=[]
  const cg=table.appendChild(el("colgroup")), cols=[]
  for(let c=0;c<w;c++){
    const colEl=cg.appendChild(el("col"))
    if(dom.colWidths?.[c]) colEl.style.width=dom.colWidths[c]+"px"
    cols.push(colEl)
  }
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
      }
      cellsRow.push(td)
    }
    grid[r]=cellsRow})
  const sc=dom.querySelector(".tbl-scroll")
  sc.replaceChildren(table)
  dom.grid=grid
  dom.rowLines=t.rows.map(row=>row.line)
  dom.alignKey=t.align.join(",")
  dom.shape=t.rows.length+"x"+w
}
class Table extends WidgetType{
  constructor(b,text){super();this.b=b;this.text=text}
  eq(o){return o.text==this.text}
  toDOM(view){
    const dom=el("div","tbl")
    dom.appendChild(el("div","tbl-scroll"))
    dom.t=this.b; draw(dom,view)
    dom.addEventListener("mousedown",e=>{if(e.target.closest(".tbl-col-resizer"))return;const td=e.target.closest("td,th");if(!td||(active&&active.td==td))return
      e.preventDefault();enter(view,dom,+td.dataset.r,+td.dataset.c,true)})
    return dom}
  updateDOM(dom,view){
    if(!dom.t) return false
    dom.t=this.b
    const w=wide(this.b), shape=this.b.rows.length+"x"+w
    if(dom.shape!=shape){if(active&&active.dom==dom){active.ed.destroy();active=null;if(sharedBar)sharedBar.hidden=true}draw(dom,view);return true}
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
          if(barePipe(now.trim())!=raw) active.ed.dispatch({changes:{from:0,to:now.length,insert:raw},annotations:sync.of(true)})
          td.dataset.raw=raw}
        else if(td.dataset.raw!=raw){
          show(td,raw)
          if(r==0){const colEl=dom.querySelectorAll("colgroup col")[c];if(colEl)attachResizer(td,colEl,c,dom)}
        }
      }
    }
    dom.rowLines=this.b.rows.map(row=>row.line)
    return true}
  destroy(dom){if(active&&active.dom==dom){active.ed.destroy();active=null;if(sharedBar)sharedBar.hidden=true}}
  ignoreEvent(){return true}
}

// Draw cells and boxes again when what they show depends on another part of the page.
export function redraw(test){for(const x of document.querySelectorAll("#cm .tbl td,#cm .tbl th"))if(test(x.dataset.raw||"")&&!(active&&active.td==x))show(x,x.dataset.raw)
  for(const x of document.querySelectorAll("#cm .box"))x.redraw?.()}

function patchSingleRow(list,tr){
  if(tr.state.doc.lines!=tr.startState.doc.lines) return null
  let from=Infinity, to=-1, delta=0
  tr.changes.iterChangedRanges((fa,ta,fb,tb)=>{from=Math.min(from,fa);to=Math.max(to,ta);delta+=(tb-fb)-(ta-fa)})
  if(to<0) return null
  const idx=list.findIndex(b=>b.kind=="table"&&from>=b.from&&to<=b.to)
  if(idx<0) return null
  const b=list[idx], l0=tr.state.doc.lineAt(b.from), le=tr.state.doc.lineAt(b.from+(from-b.from))
  const r=le.number-l0.number
  if(r<0||r>=b.rows.length||r==1) return null
  const endLine=tr.state.doc.lineAt(Math.min(tr.state.doc.length,to+delta))
  if(endLine.number!=le.number) return null
  if(!le.text.trim()||BLOCK.test(le.text)) return null
  const newCells=cells(le.text)
  if(r==0&&newCells.length!=b.rows[1].c.length) return null
  const rows=b.rows.slice()
  rows[r]={at:b.rows[r].at,c:newCells,line:le.text}
  for(let k=r+1;k<rows.length;k++) rows[k]={at:rows[k].at+delta,c:rows[k].c,line:rows[k].line}
  const nb={...b,to:b.to+delta,rows}
  return list.map((x,i)=>i<idx?x:i==idx?nb:{...x,from:x.from+delta,to:x.to+delta})
}

const build=(state,list)=>{const s=state.selection.main
  return Decoration.set([...list.flatMap(b=>b.by?.lines?.(b)||[]),...list.filter(b=>solid(b)||s.to<b.from||s.from>b.to||s.from<=b.from&&s.to>=b.to&&!s.empty).map(b=>Decoration.replace({block:true,
    widget:b.by?b.by.widget(b,state):b.kind=="table"?new Table(b,state.sliceDoc(b.from,b.to)):new Image(b)}).range(b.from,b.to))],true)}
const solid=b=>b.kind=="table"||b.by?.solid // stays a picture of itself when the cursor comes near
const field=StateField.define({
  create:s=>{const list=find(s.doc);return {list,deco:build(s,list)}},
  update(v,tr){if(!tr.docChanged&&(!tr.selection||v.list.every(solid)))return v
    const list=tr.docChanged?(patchSingleRow(v.list,tr)||find(tr.state.doc)):v.list
    return list.length||v.list.length?{list,deco:build(tr.state,list)}:{list,deco:v.deco}},
  provide:f=>[EditorView.decorations.from(f,v=>v.deco),EditorView.atomicRanges.of(v=>Decoration.set(v.state.field(f).list.filter(solid).map(b=>Decoration.mark({}).range(b.from,b.to))))]})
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
export const blocks=()=>[Prec.high(field),pasteTableOutside]
