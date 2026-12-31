// Images in the page with their captions, and the dialogs for adding an image and for changing its size and place.
import {EditorView, Decoration, WidgetType} from "@codemirror/view"
import {hooks} from "../../ed/hooks.js"
import {open, close, field, button, oneLine, el} from "../../ed/popup.js"
import "./cells.js"
import "./editor.css"

const src=(f,w)=>"/f/"+encodeURIComponent(f)+(w?"?w="+w:"")
async function send(file,more={}){
  const d=new FormData();for(const [k,v] of Object.entries(more))d.append(k,v);d.append("file",file)
  const r=await fetch("/s/upload",{method:"POST",body:d}).catch(()=>null)
  if(!r) throw Error("Not uploaded: no connection.")
  const t=await r.text();if(!r.ok) throw Error(t);return t}

// Put the image on lines of its own below the cursor, with its caption.
function insert(view,name,opts,caption){
  const s=view.state,l=s.doc.lineAt(s.selection.main.head),empty=!l.text.trim(),before=empty?(l.number>1&&s.doc.line(l.number-1).text.trim()?"\n":""):"\n\n"
  const t=`![[${name}${opts}]]`+(caption?`\n\n*${caption.replace(/\*/g,"_")}*`:"")+(l.number<s.doc.lines&&!s.doc.line(l.number+1).text.trim()?"":"\n")
  view.dispatch({changes:{from:empty?l.from:l.to,to:l.to,insert:before+t},selection:{anchor:(empty?l.from:l.to)+before.length+t.length},scrollIntoView:true,userEvent:"input"});view.focus()}

const SIZES=[["","Full width"],["|440","Medium"],["|260","Small"]], PLACES=[["","In the middle"],["|right","At the right, with text beside it"],["|left","At the left, with text beside it"]]
function choice(label,list,value){const l=el("label","",label+" "),s=l.appendChild(el("select"));for(const [v,t] of list){const o=el("option","",t);o.value=v;s.append(o)}
  if(!list.some(x=>x[0]==value)){const o=el("option","",value.slice(1)+" pixels");o.value=value;s.append(o)}
  s.value=value;return {l,s}}

function add(view,rect,file){
  const b=open(rect,"Add an image");b.back=()=>view.focus()
  const pick=el("input");pick.type="file";pick.accept="image/jpeg,image/png,image/gif,image/webp";pick.setAttribute("aria-label","Image file")
  const find=el("input");find.placeholder="Or find an image that is already here";find.setAttribute("aria-label",find.placeholder)
  const hits=el("div","imgs"),show=el("img","shown"),say=el("div","dim"),size=choice("Size",SIZES,""),place=choice("Place",PLACES,"")
  say.setAttribute("role","status");show.hidden=true
  const cap=field("",()=>go(),"Caption"),from=el("input");from.placeholder="Where it comes from: author, link, or your own work";from.setAttribute("aria-label","Source")
  let have="",chosen=null,n=0,busy=false
  const take=f=>{chosen=f;have="";show.src=URL.createObjectURL(f);show.hidden=false;from.hidden=false;say.textContent=f.name}
  pick.onchange=()=>{if(pick.files[0])take(pick.files[0])}
  find.oninput=async()=>{const k=++n,q=find.value.trim();const l=q.length<2?[]:await fetch("/s/images?q="+encodeURIComponent(q)).then(r=>r.json()).catch(()=>[]);if(k!=n)return
    hits.replaceChildren(...l.map(t=>{const x=button("",()=>{have=t;chosen=null;show.src=src(t,480);show.hidden=false;from.hidden=true;hits.replaceChildren();say.textContent=t}),i=el("img");i.src=src(t,240);i.alt=t;x.title=t;x.append(i);return x}))}
  place.s.onchange=()=>{if(place.s.value&&!size.s.value)size.s.value="|260"}
  async function go(){
    if(busy)return
    if(!chosen&&!have){say.textContent="Choose an image first.";return}
    const c=oneLine(cap.t.value);busy=true
    try{if(chosen){say.textContent="Uploading";have=await send(chosen,{caption:c,source:oneLine(from.value)});chosen=null}
      if(!b.isConnected)return
      close();insert(view,have,size.s.value+place.s.value,c)
    }catch(e){say.textContent=e.message;if(!b.isConnected)throw e}
    busy=false}
  const row=el("div","bar");row.append(size.l,place.l)
  const bar=el("div","bar");bar.append(button("Add image",go),button("Cancel",()=>{close();view.focus()}))
  b.append(pick,find,hits,show,say,cap.wrap,from,row,bar)
  if(file)take(file);else pick.focus({preventScroll:true})}

function change(view,rect,b){
  const box=open(rect,"Image");box.back=()=>view.focus()
  const size=choice("Size",SIZES,b.px?"|"+b.px:""),place=choice("Place",PLACES,b.side?"|"+b.side:""),at=b.at()
  place.s.onchange=()=>{if(place.s.value&&!size.s.value)size.s.value="|260"}
  const extra=b.extra?.length?"|"+b.extra.join("|"):""
  const save=()=>{close();view.dispatch({changes:{from:at,to:at+b.to-b.from,insert:`![[${b.file}${size.s.value}${place.s.value}${extra}]]`}});view.focus()}
  const drop=()=>{close();view.dispatch({changes:{from:at,to:Math.min((b.cap?at+b.cap.to-b.from:at+b.to-b.from)+1,view.state.doc.length)}});view.focus()}
  const cropBtn=button("Crop / turn",async()=>{
    cropBtn.disabled=true
    try{
      const imgeditURL="/s/static/imgedit.js"
      const [mod,meta]=await Promise.all([
        import(imgeditURL),
        fetch("/s/image-meta?file="+encodeURIComponent(b.file)).then(r=>r.ok?r.json():{}).catch(()=>({}))
      ])
      if(meta.animated){alert("Animated GIFs cannot be cropped or turned.");cropBtn.disabled=false;return}
      if(!meta.w||!meta.h){alert("Could not read full image dimensions.");cropBtn.disabled=false;return}
      close()
      const baseFile=meta.derived&&meta.from?meta.from:b.file
      const res=await mod.openImageEditor({
        file:b.file,
        previewURL:src(baseFile,1440),
        naturalW:meta.w,
        naturalH:meta.h,
        extra:meta.derived?(meta.extra||[]):(b.extra||[]),
        derived:!!meta.derived,
        from:baseFile,
      })
      if(res){
        if(res.mode==="new-derived"||res.mode==="update-derived"){
          const hdrs={}
          let body=""
          if(res.mode==="update-derived"){
            const old=await fetch("/w/"+encodeURIComponent(res.targetFile)+"?raw",{cache:"no-store"})
            body=old.ok?mod.updateDerivedPage(await old.text(),res):null
            if(!body){alert("Could not read the file page. Nothing was changed.");view.focus();return}
            hdrs["If-Match"]=old.headers.get("ETag")||`"${meta.rev}"`
          }else body=mod.formatDerivedPage({title:res.targetFile,from:res.from,turn:res.turn,flip:res.flip,crop:res.crop})
          const cmt=res.mode==="update-derived"?"Updated crop/turn":`Derived from ${res.from}`
          const put=await fetch("/w/"+encodeURIComponent(res.targetFile)+"?comment="+encodeURIComponent(cmt),{method:"PUT",headers:hdrs,body})
          if(!put.ok){alert(await put.text()||"Could not save derived file page.");view.focus();return}
          const keepOther=(b.extra||[]).filter(x=>!/^(?:turn|flip|crop)=/i.test(x))
          const tail=keepOther.length?"|"+keepOther.join("|"):""
          view.dispatch({changes:{from:at,to:at+b.to-b.from,insert:`![[${res.targetFile}${size.s.value}${place.s.value}${tail}]]`}})
        }else{
          const nextExtra=res.extra?.length?"|"+res.extra.join("|"):""
          view.dispatch({changes:{from:at,to:at+b.to-b.from,insert:`![[${b.file}${size.s.value}${place.s.value}${nextExtra}]]`}})
        }
      }
      view.focus()
    }catch(e){cropBtn.disabled=false;alert(e.message||"Could not open image editor.")}
  })
  const page=el("a","","Open its page");page.href="/w/"+encodeURIComponent(b.file).replaceAll("%20","_");page.target="_blank";page.rel="noopener"
  const row=el("div","bar"),bar=el("div","bar");row.append(size.l,place.l);bar.append(button("Save",save),cropBtn,button("Remove image",drop),button("Cancel",()=>{close();view.focus()}),page)
  box.append(row,bar);size.s.focus({preventScroll:true})}

// ---- Images shown in the page: ![[name.jpg|440|right]], with a paragraph in italics below as the caption

const IMAGE=/^!\[\[([^\]|\n]+\.(?:jpe?g|png|gif|webp))((?:\|[^\]|\n]*)*)\]\]\s*$/i, CAPTION=/^\*(?![*\s]).*[^*\s]\*\s*$/
class Image extends WidgetType{
  constructor(b){super();this.b=b}
  eq(o){const a=this.b,b=o.b;return a.file==b.file&&a.px==b.px&&a.side==b.side&&(a.extra||[]).join("|")==(b.extra||[]).join("|")&&!a.cap==!b.cap&&a.to-a.from==b.to-b.from&&(!a.cap||a.cap.to-a.from==b.cap.to-b.from)}
  toDOM(view){const {b}=this,d=el("div","pic opens"),i=el("img");i.src=src(b.file,b.px&&b.px<=480?960:1440);i.alt=b.file
    if(b.px||b.side)i.style.width=(b.px||260)+"px";if(b.side)d.classList.add(b.side)
    i.onload=()=>view.requestMeasure()
    i.onerror=()=>{i.replaceWith(el("span","dim","Image not found: "+b.file));view.requestMeasure()}
    d.append(i);i.title="Click to change, crop, or turn this image"
    const xf=(b.extra||[]).filter(x=>/^(?:turn|flip|crop)=/i.test(x))
    if(xf.length){const tag=d.appendChild(el("div","dim",xf.join(" · ")));tag.style.fontSize="12px"}
    d.onmousedown=e=>{e.preventDefault();const at=view.posAtDOM(d)
      if(e.target.closest(".addcap")){const t="\n\n**";view.dispatch({changes:{from:at+b.to-b.from,insert:t},selection:{anchor:at+b.to-b.from+3}});view.focus();return}
      change(view,(i.isConnected?i:d).getBoundingClientRect(),{...b,at:()=>at})}
    if(!b.cap){const c=d.appendChild(el("button","addcap","Add a caption"));c.type="button"};return d}
  ignoreEvent(){return true}
}
hooks.kinds.push({name:"image",solid:true,
  match(doc,l){const m=l.text.startsWith("![[")&&l.text.match(IMAGE);if(!m)return null
    const o=m[2].split("|").map(x=>x.trim()).filter(Boolean);let k=l.number+1;while(k<=doc.lines&&!doc.line(k).text.trim())k++
    const c=k>l.number+1&&k<=doc.lines&&CAPTION.test(doc.line(k).text)&&(k==doc.lines||!doc.line(k+1).text.trim())?doc.line(k):null
    let px=0,side="",sawPos=false;const extra=[]
    for(const x of o){
      if(x.includes("=")){extra.push(x);continue}
      const low=x.toLowerCase()
      if(low=="left"||low=="right"){side=low;continue}
      if(low=="thumb"){extra.push(x);continue}
      if(!sawPos){sawPos=true;const n=low.match(/^(\d+)(?:px)?$/);if(n&&+n[1]>0){px=+n[1];continue}}
      extra.push(x)
    }
    return {from:l.from,to:l.to,file:m[1],px,side,extra,cap:c&&{from:c.from,to:c.to}}},
  widget:b=>new Image(b),
  lines:b=>b.cap?[Decoration.line({class:"caption",attributes:b.side?{style:`width:${b.px||260}px;${b.side=="right"?"margin-left:auto":""}`}:{}}).range(b.cap.from)]:[]})

const where=v=>v.coordsAtPos(v.state.selection.main.head)||document.getElementById("tb").getBoundingClientRect()
function take(d,v,at){const f=[...d?.files||[]].find(f=>/^image\//.test(f.type));if(!f)return false
  if(at!=null)v.dispatch({selection:{anchor:at}});setTimeout(()=>add(v,where(v),f),0);return true}
hooks.always.push(()=>EditorView.domEventHandlers({paste:(e,v)=>take(e.clipboardData,v),drop:(e,v)=>take(e.dataTransfer,v,v.posAtCoords({x:e.clientX,y:e.clientY}))}))
hooks.buttons.push({name:"image",label:"Image",title:"Add an image (or paste or drop one)",after:"quote",run:ed=>{ed.leave();add(ed.view,where(ed.view))}})
hooks.upload=send
