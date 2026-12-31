// Comments stand in a sidebar: beside the text on wide screens, each next to its words, and over it on small ones.
// Without this script they stay below the text.
const page=document.querySelector("article"), notes=document.getElementById("notes"), openBox=document.getElementById("open"), say=document.getElementById("say"), main=document.querySelector("main")
if(page&&notes){
  const kindsOf=e=>{const k=[];if(e.dataset.kind=="suggestion")k.push("suggestion");if(e.dataset.bug)k.push("bug");return k.length?k:["comment"]}
  const squeeze=t=>t.replace(/\s+/g," ").trim()
  const HL=typeof CSS!="undefined"&&CSS.highlights
  const room=matchMedia("(min-width:1120px)"), full=document.querySelector("#map,.short") // these pages need the whole width themselves
  const wide={get matches(){return room.matches&&!full},addEventListener:(...a)=>room.addEventListener(...a)}
  const block=n=>n.parentElement?.closest("p,li,td,th,h1,h2,h3,h4,h5,h6,blockquote,pre,div,article")
  const ago=s=>{const d=Math.max(0,Math.floor(Date.now()/1000-s))
    if(d<60) return "now"
    if(d<3600) return Math.floor(d/60)+" min"
    if(d<86400){const h=Math.floor(d/3600);return h+(h==1?" hr":" hrs")}
    if(d<2592000){const n=Math.floor(d/86400);return n+(n==1?" day":" days")}
    if(d<31536000) return Math.floor(d/2592000)+" mo"
    const n=Math.floor(d/31536000);return n+(n==1?" yr":" yrs")}
  for(const t of notes.querySelectorAll("time[data-ts]")){const ts=+t.dataset.ts;if(!ts)continue
    t.textContent=ago(ts);t.title=new Date(ts*1000).toLocaleString(undefined,{dateStyle:"medium",timeStyle:"short"})}

  // The page's words as one line, and where each letter is (skipping footnote refs and accessible note markers).
  function words(){let t="",at=[],last=null;const w=document.createTreeWalker(page,NodeFilter.SHOW_TEXT)
    for(let n;n=w.nextNode();){if(n.parentElement.closest(".footnote-ref,.footnote-backref,.note-mark,.note-mark-btn,.note-times"))continue;const b=block(n);if(last&&b!=last&&t&&!t.endsWith(" ")){t+=" ";at.push([n,0])}last=b
      for(let i=0;i<n.length;i++){const c=n.data[i];if(/\s/.test(c)){if(!t||t.endsWith(" "))continue;t+=" "}else t+=c;at.push([n,i])}}
    return {t,at}}
  function matchScore(t,p,len,pre,suf){let s=0
    if(pre){let k=0;while(k<pre.length&&p-1-k>=0&&t[p-1-k]==pre[pre.length-1-k])k++;s+=k/pre.length}
    if(suf){let k=0;while(k<suf.length&&p+len+k<t.length&&t[p+len+k]==suf[k])k++;s+=k/suf.length}
    return s}
  function range(ws,quote,nth,pre,suf){const hits=[];for(let i=ws.t.indexOf(quote);i>=0;i=ws.t.indexOf(quote,i+1))hits.push(i)
    if(!hits.length) return
    let p=hits[nth<hits.length?nth:0]
    if(hits.length>1&&(pre||suf)){let best=-1,bestDist=1e9
      for(let idx=0;idx<hits.length;idx++){const sc=matchScore(ws.t,hits[idx],quote.length,pre,suf),d=Math.abs(idx-nth)
        if(sc>best||(sc==best&&d<bestDist)){best=sc;bestDist=d;p=hits[idx]}}}
    const r=document.createRange(),a=ws.at[p],z=ws.at[p+quote.length-1];r.setStart(...a);r.setEnd(z[0],z[1]+1);return r}

  const allOpen=openBox?[...openBox.children].filter(e=>e.classList.contains("note")):[]
  allOpen.forEach((e,i)=>{e.dataset.ord=i;e._txt=e.textContent.toLowerCase()})
  const items=[] // anchored notes: {el, id, range, open, kind, status, author, quote, text, mark}
  let quiet=false, filter="all", query="", activeId="", raf=0
  try{quiet=sessionStorage.getItem("notes-quiet")=="1"}catch{}

  const margin=document.createElement("aside");margin.id="margin";margin.setAttribute("aria-label","Comments in the margin")
  const chooser=document.createElement("div");chooser.id="note-pick";chooser.hidden=true;chooser.setAttribute("role","menu")
  const diffTip=document.createElement("div");diffTip.id="note-diff";diffTip.hidden=true;diffTip.setAttribute("role","tooltip")
  const sheet=document.createElement("dialog");sheet.id="note-sheet";sheet.setAttribute("aria-label","Comment")
  sheet.innerHTML='<div class="panel"><button type="button" class="close" aria-label="Close" title="Close">×</button><div class="body"></div></div>'
  const sheetBody=sheet.querySelector(".body")
  document.body.append(chooser,diffTip,sheet)
  if(main) main.append(margin)

  const link=document.getElementById("comments"), closer=document.createElement("button")
  closer.type="button";closer.id="notes-close";closer.textContent="×";closer.title="Close";closer.setAttribute("aria-label","Close the comments")
  let side=false, kind=()=>{}
  function showSide(on,focus){side=on
    main.classList.toggle("with-side",on)
    if(link) link.setAttribute("aria-expanded",on)
    if(on&&focus) (say&&!compose.isConnected?say.elements.text:closer).focus({preventScroll:wide.matches})
    schedule()}
  // The form for selected words stands beside them.
  const compose=document.createElement("div");compose.className="compose";compose.dataset.ord=-1
  const composing={el:compose,id:"compose",range:null}

  const visible=it=>!quiet&&it.open&&(filter=="all"||kindsOf(it.el).includes(filter))&&(!query||it.text.includes(query))
  const restoreOrder=el=>{if(!openBox)return;const ord=+el.dataset.ord
    for(const c of openBox.children) if(+c.dataset.ord>ord){openBox.insertBefore(el,c);return}
    openBox.append(el)}
  const drafts={}
  const mediaName=el=>{const s=el.getAttribute("src")||el.querySelector("source")?.getAttribute("src")||""
    const m=s.match(/\/f\/([^?#]+)/);return m?decodeURIComponent(m[1]):(el.dataset.media||"")}
  const fmtClock=sec=>{const n=Math.max(0,Math.round(sec||0));return n>=3600?Math.floor(n/3600)+":"+String(Math.floor((n%3600)/60)).padStart(2,"0")+":"+String(n%60).padStart(2,"0"):Math.floor(n/60)+":"+String(n%60).padStart(2,"0")}
  // The original's size in pixels, not that of the smaller copy shown; [0,0] where the page doesn't say.
  const fullSize=img=>(img.dataset.size||"0,0").split(",").map(Number)
  const wrapMedia=img=>{const cur=img.closest(".note-media");if(cur)return cur
    const w=document.createElement("span");w.className="note-media"
    const host=img.parentElement?.tagName=="A"?img.parentElement:img
    host.before(w);w.append(host);return w}
  const timeBar=el=>{let b=el.nextElementSibling;if(b?.classList.contains("note-times"))return b
    b=document.createElement("div");b.className="note-times";el.after(b);return b}
  const placeBox=(box,img,frag)=>{const m=frag.match(/^xywh=(?:(pixel|percent):)?([\d.]+),([\d.]+),([\d.]+),([\d.]+)$/);if(!m)return false
    const unit=m[1]||"pixel", x=+m[2], y=+m[3], w=+m[4], h=+m[5]
    const apply=()=>{if(unit=="percent"){box.style.left=x+"%";box.style.top=y+"%";box.style.width=w+"%";box.style.height=h+"%";return}
      let [W,H]=fullSize(img);if(!W){W=img.naturalWidth;H=img.naturalHeight}if(!W||!H)return
      box.style.left=(x/W*100)+"%";box.style.top=(y/H*100)+"%";box.style.width=(w/W*100)+"%";box.style.height=(h/H*100)+"%"}
    apply();if(unit=="pixel"&&!img.complete) img.addEventListener("load",()=>{apply();schedule()},{once:true});return true}
  const clearDraftBox=()=>{for(const b of page.querySelectorAll(".note-box.draft"))b.remove();for(const w of page.querySelectorAll(".note-media.drawing")){w.classList.remove("drawing");const b=w.querySelector(".note-mark-btn");if(b)b.textContent="Mark region"}}
  const itemY=it=>(it.range?it.range.getBoundingClientRect().top:(it.box||it.mediaEl).getBoundingClientRect().top)
  const scrollTarget=it=>it.range?it.range.startContainer.parentElement:(it.box||it.mediaEl)

  let draftKey=""
  const saveDraft=()=>{if(say) drafts[draftKey]=say.elements.text.value}
  const loadDraft=k=>{draftKey=k;if(say) say.elements.text.value=drafts[k]||""}
  function returnSay(clear){if(!say)return
    if(clear){delete drafts[draftKey];say.elements.text.value="";clearDraftBox()}else saveDraft()
    say.classList.remove("replying")
    const cancelBtn=say.querySelector(".cancel");if(cancelBtn)cancelBtn.hidden=true
    if(say.parentElement!=notes){compose.remove();const d=notes.querySelector("details");if(d)notes.insertBefore(say,d);else notes.append(say)}
    say.elements.parent.value="";say.elements.text.rows=1;say.elements.text.placeholder="Leave a comment"
    if(clear){if(say.elements.target)say.elements.target.value="";say.elements.quote.value="";const ab=document.getElementById("about");if(ab)ab.textContent="Select words in the page to comment on them.";kind()}
    loadDraft("")}
  function restoreSheet(){if(say&&sheet.contains(say)) returnSay(false)
    for(const el of [...sheetBody.querySelectorAll(":scope>.note")]){el.classList.remove("active");restoreOrder(el)}}
  function closeSheet(){if(sheet.open) sheet.close(); restoreSheet()}
  sheet.addEventListener("close",restoreSheet)
  function paintHighlights(){
    for(const it of items){const show=visible(it)
      if(it.box) it.box.hidden=!show
      if(it.chip) it.chip.hidden=!show}
    if(!HL)return
    const h=new Highlight(),he=new Highlight()
    for(const it of items) if(it.range&&visible(it)) (it.status=="edited"?he:h).add(it.range)
    HL.set("notes",h)
    if(he.size) HL.set("notes-edited",he); else HL.delete("notes-edited")
    if(quiet) HL.delete("chosen")}

  function layoutMargin(){raf=0;if(!main)return
    const active=items.filter(visible)
    if(compose.isConnected) active.push(composing)
    const useMargin=wide.matches&&side
    main.classList.toggle("with-margin",useMargin)
    notes.classList.toggle("drawer",side&&!wide.matches)
    if(!useMargin){
      if(say&&margin.contains(say)) returnSay(false)
      for(const el of [...margin.querySelectorAll(":scope>.note")]){el.style.top="";restoreOrder(el)}
      margin.style.minHeight="";main.style.minHeight="";return}
    closeSheet()
    const keep=new Set(active.map(it=>it.el))
    for(const el of [...margin.querySelectorAll(":scope>.note")]) if(!keep.has(el)){
      if(say&&el.contains(say)) returnSay(false)
      el.style.top="";el.classList.remove("active");restoreOrder(el)}
    const base=main.getBoundingClientRect().top, start=notes.offsetHeight+16
    const placed=active.map(it=>({it,y:Math.max(start,Math.round(itemY(it)-base))}))
    placed.sort((a,b)=>a.y-b.y||(+a.it.el.dataset.ord)-(+b.it.el.dataset.ord))
    placed.forEach((p,i)=>{const cur=margin.children[i];if(cur!=p.it.el)margin.insertBefore(p.it.el,cur||null)})
    // Position cards without overlap; if one is active, keep it aligned with its highlight.
    const gap=8, fi=placed.findIndex(p=>p.it.id==activeId), tops=new Array(placed.length)
    if(fi>=0){
      tops[fi]=placed[fi].y
      for(let i=fi-1;i>=0;i--) tops[i]=Math.min(placed[i].y,tops[i+1]-placed[i].it.el.offsetHeight-gap)
      if(tops[0]<start){const shift=start-tops[0];for(let i=0;i<=fi;i++)tops[i]+=shift}
      for(let i=fi+1;i<placed.length;i++) tops[i]=Math.max(placed[i].y,tops[i-1]+placed[i-1].it.el.offsetHeight+gap)
    }else{
      let cur=start
      for(let i=0;i<placed.length;i++){tops[i]=Math.max(placed[i].y,cur);cur=tops[i]+placed[i].it.el.offsetHeight+gap}
    }
    let bottom=start
    for(let i=0;i<placed.length;i++){const el=placed[i].it.el;el.style.top=tops[i]+"px";bottom=Math.max(bottom,tops[i]+el.offsetHeight+gap)}
    margin.style.minHeight=bottom+"px"
    main.style.minHeight=bottom+"px"}
  const schedule=()=>{if(!raf)raf=requestAnimationFrame(layoutMargin)}

  function applyFilter(anchorBtn){
    const y0=anchorBtn?anchorBtn.getBoundingClientRect().top:null
    for(const el of allOpen){
      el.hidden=(filter!="all"&&!kindsOf(el).includes(filter))||(query&&!el._txt.includes(query))}
    for(const it of items) if(it.mark) it.mark.hidden=!visible(it)
    paintHighlights()
    if(anchorBtn){layoutMargin();const dy=anchorBtn.getBoundingClientRect().top-y0;if(dy)scrollBy(0,dy)}
    else schedule()}

  function focusItem(it,scroll){chooser.hidden=true
    for(const x of items){x.el.classList.toggle("active",x==it);if(x.box)x.box.classList.toggle("active",x==it);if(x.chip)x.chip.classList.toggle("active",x==it)}
    activeId=it.id
    if(HL){if(it.range&&!quiet) HL.set("chosen",new Highlight(it.range)); else HL.delete("chosen")}
    if(it.mediaEl&&typeof it.startSec=="number"){try{it.mediaEl.currentTime=it.startSec}catch{}}
    if(scroll) scrollTarget(it).scrollIntoView({block:"center"})
    if(wide.matches||!it.open) showSide(true)
    if(wide.matches&&!quiet&&it.open){layoutMargin();it.el.focus({preventScroll:true})}
    else if(it.open&&!wide.matches){closeSheet();sheetBody.append(it.el);it.el.classList.add("active");sheet.showModal();sheet.querySelector(".close").focus()}
    else{it.el.scrollIntoView({block:"center"})}}

  function openHash(hash){if(hash=="#notes") showSide(true)
    if(!hash||!hash.startsWith("#note-"))return
    for(const el of document.querySelectorAll(".note.jump")) el.classList.remove("jump")
    const target=document.getElementById(hash.slice(1));if(!target)return
    const det=target.closest("details");if(det) det.open=true
    const root=target.closest("#open>.note,#margin>.note,#note-sheet .body>.note")||target
    const hit=items.find(x=>x.el==root)
    if(hit){focusItem(hit,true);if(target!=hit.el){target.classList.add("jump");target.scrollIntoView({block:"nearest"})}}
    else{showSide(true);target.classList.add("jump");target.scrollIntoView({block:"center"})}}

  notes.prepend(closer)
  closer.onclick=()=>{returnSay(false);showSide(false);link?.focus()}
  if(link) link.onclick=e=>{e.preventDefault();showSide(!side,true)}
  document.addEventListener("keydown",e=>{if(e.key=="Escape"&&side&&!wide.matches&&!sheet.open) closer.click()})
  document.body.classList.add("sided")
  if(say){say.classList.add("brief");say.addEventListener("focusin",()=>{if(say.classList.replace("brief","begun")) schedule()})}
  if(wide.matches&&allOpen.length&&!quiet) showSide(true)

  // Filter and Hide/Show .
  const hlBtns=[]
  const syncHL=()=>{for(const b of hlBtns){b.textContent=quiet?"Show highlights":"Hide highlights";b.setAttribute("aria-pressed",quiet?"true":"false")}}
  const toggleHL=btn=>{quiet=!quiet;try{sessionStorage.setItem("notes-quiet",quiet?"1":"0")}catch{}
    syncHL();applyFilter(btn)}
  if(allOpen.length){
    const bar=document.createElement("div");bar.id="note-bar"
    const addBtn=(label,pressed,fn)=>{const b=document.createElement("button");b.type="button";b.textContent=label;b.setAttribute("aria-pressed",pressed?"true":"false")
      b.onclick=()=>fn(b);bar.append(b);return b}
    const kinds=new Set(allOpen.flatMap(kindsOf))
    if(kinds.size>1&&allOpen.length>4){const btns=[]
      for(const [k,lbl] of [["all","All ("+allOpen.length+")"],["comment","Comments"],["suggestion","Corrections"],["bug","Bug reports"]].filter(([k])=>k=="all"||kinds.has(k))){
        btns.push(addBtn(lbl,k=="all",b=>{filter=k;for(const x of btns)x.setAttribute("aria-pressed",x==b?"true":"false");applyFilter(b)}))}}
    if(allOpen.length>10){const inp=document.createElement("input");inp.type="search";inp.placeholder="Filter comments";inp.setAttribute("aria-label","Filter comments")
      inp.oninput=()=>{query=inp.value.trim().toLowerCase();applyFilter()};bar.append(inp)}
    const qb=addBtn("",quiet,b=>toggleHL(b));qb.title="Hide highlights and margin comments while reading";hlBtns.push(qb)
    notes.querySelector("h2").after(bar)
    syncHL()
  }

  // Hover/focus word-level diff tooltip on "(quoted text has changed)".
  function showDiff(el){const was=el.dataset.was||"", now=el.dataset.now||"";if(!was||!now||was==now)return
    const a=was.split(/(\s+)/), b=now.split(/(\s+)/);let i=0,j=0
    while(i<a.length&&i<b.length&&a[i]==b[i])i++
    while(j<a.length-i&&j<b.length-i&&a[a.length-1-j]==b[b.length-1-j])j++
    const frag=document.createDocumentFragment()
    if(i) frag.append(a.slice(0,i).join(""))
    const oldMid=a.slice(i,a.length-j).join(""), newMid=b.slice(i,b.length-j).join("")
    if(oldMid){const d=document.createElement("del");d.textContent=oldMid;frag.append(d)}
    if(oldMid&&newMid) frag.append(" ")
    if(newMid){const ins=document.createElement("ins");ins.textContent=newMid;frag.append(ins)}
    if(j) frag.append(a.slice(a.length-j).join(""))
    diffTip.replaceChildren(frag);diffTip.hidden=false
    const r=el.getBoundingClientRect()
    diffTip.style.left=Math.max(scrollX+6,Math.min(scrollX+innerWidth-diffTip.offsetWidth-8,r.left+scrollX))+"px"
    diffTip.style.top=(r.bottom+scrollY+4)+"px"}
  document.addEventListener("pointerover",e=>{const c=e.target.closest?.(".changed[data-was]");if(c)showDiff(c)})
  document.addEventListener("pointerout",e=>{if(e.target.closest?.(".changed[data-was]"))diffTip.hidden=true})
  document.addEventListener("focusin",e=>{const c=e.target.closest?.(".changed[data-was]");if(c)showDiff(c)})
  document.addEventListener("focusout",e=>{if(e.target.closest?.(".changed[data-was]"))diffTip.hidden=true})

  const noted=[...document.querySelectorAll(".note[data-quote]")]
  const mediaNoted=[...document.querySelectorAll(".note[data-media][data-frag]")]
  if(noted.length||mediaNoted.length) (window.requestIdleCallback||setTimeout)(()=>{
    if(noted.length){const ws=words()
      for(const el of noted){const r=range(ws,el.dataset.quote,+el.dataset.nth,el.dataset.prefix||"",el.dataset.suffix||"");if(!r) continue
        const isOpen=!el.closest("details")
        if(isOpen) el.tabIndex=-1
        const it={el,id:el.id,range:r,open:isOpen,kind:el.dataset.kind||"comment",status:el.dataset.status||"ok",author:el.dataset.author||"",quote:el.dataset.quote,text:el._txt||el.textContent.toLowerCase(),mark:null}
        items.push(it)
        const q=el.querySelector("blockquote.q");if(q){q.style.cursor="pointer";q.title="Show in the page";q.onclick=()=>focusItem(it,true)}
        el.addEventListener("click",e=>{if(e.target.closest("a,button,textarea,input,label"))return;if(it.open&&wide.matches&&!quiet)focusItem(it,false)})
        // Screen-reader and keyboard marker appended at the end of the containing block (leaves text nodes untouched).
        if(isOpen){const blk=block(r.endContainer);if(blk){const m=document.createElement("button");m.type="button";m.className="note-mark"
          m.textContent="Comment by "+it.author+": “"+(it.quote.length>60?it.quote.slice(0,59)+"…":it.quote)+"”"
          m.onclick=()=>focusItem(it,true);blk.append(m);it.mark=m}}}}
    if(mediaNoted.length){
      const imgs=[...page.querySelectorAll("img")], avs=[...page.querySelectorAll("video,audio")]
      for(const el of mediaNoted){const media=el.dataset.media.toLowerCase(), frag=el.dataset.frag, isOpen=!el.closest("details")
        if(frag.startsWith("xywh=")){
          const img=imgs.find(i=>mediaName(i).toLowerCase()==media);if(!img)continue
          const wrap=wrapMedia(img), box=document.createElement("button");box.type="button";box.className="note-box"
          box.setAttribute("aria-label","Comment by "+(el.dataset.author||"")+" on "+el.dataset.media)
          if(!placeBox(box,img,frag)) continue
          wrap.append(box);if(isOpen) el.tabIndex=-1
          const it={el,id:el.id,box,img,open:isOpen,kind:el.dataset.kind||"comment",status:"ok",author:el.dataset.author||"",quote:"",text:el._txt||el.textContent.toLowerCase(),mark:null}
          items.push(it)
          box.onclick=e=>{e.preventDefault();e.stopPropagation();focusItem(it,false)}
          const mt=el.querySelector("a.mtarget");if(mt) mt.onclick=e=>{e.preventDefault();focusItem(it,true)}
          el.addEventListener("click",e=>{if(e.target.closest("a,button,textarea,input,label"))return;if(it.open&&wide.matches&&!quiet)focusItem(it,false)})
        }else if(frag.startsWith("t=")){
          const av=avs.find(v=>mediaName(v).toLowerCase()==media);if(!av)continue
          const m=frag.match(/^t=([\d.]+)(?:,([\d.]+))?$/);if(!m)continue
          const startSec=+m[1], endSec=m[2]!=null?+m[2]:null
          const chip=document.createElement("button");chip.type="button"
          chip.textContent=fmtClock(startSec)+(endSec!=null?"–"+fmtClock(endSec):"")+" · "+(el.dataset.author||"")
          timeBar(av).append(chip);if(isOpen) el.tabIndex=-1
          const it={el,id:el.id,chip,mediaEl:av,startSec,open:isOpen,kind:el.dataset.kind||"comment",status:"ok",author:el.dataset.author||"",quote:"",text:el._txt||el.textContent.toLowerCase(),mark:null}
          items.push(it)
          chip.onclick=()=>focusItem(it,false)
          const mt=el.querySelector("a.mtarget");if(mt) mt.onclick=e=>{e.preventDefault();focusItem(it,true)}
          el.addEventListener("click",e=>{if(e.target.closest("a,button,textarea,input,label"))return;if(it.open&&wide.matches&&!quiet)focusItem(it,false)})}}}
    applyFilter()
    openHash(location.hash)
    if(typeof ResizeObserver!="undefined") new ResizeObserver(schedule).observe(page)
    page.addEventListener("load",schedule,true)
    wide.addEventListener("change",schedule)
    addEventListener("resize",schedule)})
  else openHash(location.hash)
  addEventListener("hashchange",()=>openHash(location.hash))

  // Hit-test clicks on highlighted words; offer a chooser when highlights overlap.
  page.addEventListener("click",e=>{if(quiet||e.target.closest("a,button,input,summary"))return
    const sel=getSelection();if(sel&&!sel.isCollapsed)return
    const x=e.clientX,y=e.clientY,hits=[]
    for(const it of items){if(!it.range||!visible(it))continue
      for(const rc of it.range.getClientRects()){if(x>=rc.left-2&&x<=rc.right+2&&y>=rc.top-2&&y<=rc.bottom+2){hits.push(it);break}}}
    if(!hits.length){chooser.hidden=true;return}
    if(hits.length==1){focusItem(hits[0],false);return}
    chooser.replaceChildren(...hits.map(it=>{const b=document.createElement("button");b.type="button"
      b.textContent=it.author+": “"+(it.quote.length>50?it.quote.slice(0,49)+"…":it.quote)+"”"
      b.onclick=()=>focusItem(it,false);return b}))
    chooser.hidden=false;const cw=chooser.offsetWidth||220
    chooser.style.left=Math.max(scrollX+4,Math.min(scrollX+innerWidth-cw-6,e.pageX))+"px";chooser.style.top=(e.pageY+8)+"px";chooser.firstChild?.focus()})
  document.addEventListener("click",e=>{if(!chooser.hidden&&!chooser.contains(e.target)&&!page.contains(e.target))chooser.hidden=true})
  sheet.addEventListener("click",e=>{if(e.target==sheet||e.target.closest(".close"))closeSheet()})
  document.addEventListener("keydown",e=>{if(e.key=="Escape"){chooser.hidden=true;diffTip.hidden=true;clearDraftBox()}})

  if(say){
    const f=say.elements, about=document.getElementById("about"), reword=document.getElementById("reword"), cancelBtn=say.querySelector(".cancel"), pick=document.createElement("button");pick.id="pick";pick.type="button";pick.textContent="Comment";pick.hidden=true;document.body.append(pick)
    kind=()=>{const rep=!!f.parent.value, s=!rep&&f.correction.checked;reword.hidden=!s||!f.quote.value;if(!rep) f.text.placeholder=s?"What should change, and why?":"Leave a comment"}
    f.correction.onchange=()=>{kind();if(!reword.hidden&&!f.words.value)f.words.value=f.quote.value;if(compose.isConnected){layoutMargin();compose.scrollIntoView({block:"nearest"})}}
    if(cancelBtn) cancelBtn.onclick=()=>{returnSay(true);schedule()}
    f.text.addEventListener("keydown",e=>{if(e.key=="Enter"&&!e.shiftKey&&!e.isComposing&&e.keyCode!=229&&say.classList.contains("replying")){e.preventDefault();if(f.text.value.trim())say.requestSubmit()}})
    let got=null
    document.addEventListener("selectionchange",()=>{const s=getSelection();if(!s.rangeCount||s.isCollapsed||!page.contains(s.getRangeAt(0).commonAncestorContainer)){pick.hidden=true;return}
      const r=s.getRangeAt(0),b=r.getBoundingClientRect(),q=squeeze(s.toString());if(!q||q.length>1500){pick.hidden=true;return}
      got=r.cloneRange();pick.hidden=false
      const pw=pick.offsetWidth||96, rtl=getComputedStyle(page).direction=="rtl"
      const x=rtl?b.right-pw+scrollX:b.left+scrollX
      pick.style.left=Math.max(scrollX+4,Math.min(scrollX+innerWidth-pw-6,x))+"px";pick.style.top=b.bottom+scrollY+6+"px"})
    pick.onmousedown=e=>e.preventDefault()
    const beside=at=>{composing.range=null;composing.box=at.box;composing.mediaEl=at.mediaEl;showSide(true)
      if(wide.matches){compose.append(say);margin.append(compose);activeId="compose";if(cancelBtn)cancelBtn.hidden=false;layoutMargin();say.classList.replace("brief","begun")}
      say.scrollIntoView({block:"nearest"});f.text.focus({preventScroll:wide.matches})}
    pick.onclick=()=>{const ws=words();let a=ws.at.findIndex(([n,i])=>got.comparePoint(n,i)>=0),z=a;while(z<ws.at.length&&got.comparePoint(ws.at[z][0],ws.at[z][1]+1)<=0)z++
      while(ws.t[a]==" ")a++;while(ws.t[z-1]==" ")z--
      const q=ws.t.slice(a,z);if(!q)return;let n=0;for(let i=ws.t.indexOf(q);i>=0&&i<a;i=ws.t.indexOf(q,i+1))n++
      returnSay(false);clearDraftBox();f.target.value="";f.quote.value=q;f.nth.value=n;f.prefix.value=ws.t.slice(Math.max(0,a-32),a);f.suffix.value=ws.t.slice(z,z+32);f.parent.value="";f.words.value="";about.textContent="About: “"+(q.length>160?q.slice(0,159)+"…":q)+"”"
      if(HL) HL.set("chosen",new Highlight(got));pick.hidden=true;getSelection().removeAllRanges();kind();if(!reword.hidden)f.words.value=q
      showSide(true)
      if(wide.matches){composing.box=composing.mediaEl=null;composing.range=got.cloneRange();compose.append(say);margin.append(compose);activeId="compose";if(cancelBtn)cancelBtn.hidden=false;layoutMargin();say.classList.replace("brief","begun");compose.scrollIntoView({block:"nearest"})}
      else say.scrollIntoView({block:"nearest"})
      f.text.focus({preventScroll:wide.matches})}
    document.addEventListener("click",e=>{const b=e.target.closest(".reply");if(!b)return
      const n=document.getElementById("note-"+b.dataset.id);saveDraft();clearDraftBox()
      f.parent.value=b.dataset.id;f.quote.value="";f.prefix.value="";f.suffix.value="";f.target.value="";f.correction.checked=f.bug.checked=false;compose.remove()
      say.classList.add("replying");if(cancelBtn)cancelBtn.hidden=false
      f.text.rows=1;f.text.placeholder="Reply to "+n.querySelector("b").textContent+"…"
      loadDraft("r-"+b.dataset.id);kind()
      if(n.parentElement==margin||n.parentElement==sheetBody){n.append(say);activeId=n.id;schedule()}else n.append(say)
      f.text.focus()})
    // Region drawing on images & moment tagging on video/audio when signed in.
    for(const img of page.querySelectorAll("img")){const name=mediaName(img);if(!name)continue
      const wrap=wrapMedia(img), btn=document.createElement("button");btn.type="button";btn.className="note-mark-btn";btn.textContent="Mark region"
      wrap.append(btn)
      btn.onclick=e=>{e.preventDefault();e.stopPropagation();const on=!wrap.classList.contains("drawing");clearDraftBox();wrap.classList.toggle("drawing",on);btn.textContent=on?"Drag on image…":"Mark region"}
      let st=null, box=null
      wrap.addEventListener("pointerdown",e=>{if(!wrap.classList.contains("drawing")||e.target.closest(".note-mark-btn,.note-box"))return
        e.preventDefault();const r=img.getBoundingClientRect();st={x:e.clientX-r.left,y:e.clientY-r.top,r};box=document.createElement("div");box.className="note-box draft";wrap.append(box);wrap.setPointerCapture(e.pointerId)})
      wrap.addEventListener("pointermove",e=>{if(!st||!box)return
        const x=Math.max(0,Math.min(st.r.width,e.clientX-st.r.left)), y=Math.max(0,Math.min(st.r.height,e.clientY-st.r.top))
        const lx=Math.min(st.x,x), ly=Math.min(st.y,y), lw=Math.abs(x-st.x), lh=Math.abs(y-st.y)
        box.style.left=(lx/st.r.width*100)+"%";box.style.top=(ly/st.r.height*100)+"%";box.style.width=(lw/st.r.width*100)+"%";box.style.height=(lh/st.r.height*100)+"%"})
      wrap.addEventListener("pointerup",e=>{if(!st||!box)return
        const x=Math.max(0,Math.min(st.r.width,e.clientX-st.r.left)), y=Math.max(0,Math.min(st.r.height,e.clientY-st.r.top))
        const lx=Math.min(st.x,x), ly=Math.min(st.y,y), lw=Math.abs(x-st.x), lh=Math.abs(y-st.y), r=st.r;st=null
        wrap.classList.remove("drawing");btn.textContent="Mark region"
        if(lw<6||lh<6){box.remove();box=null;return}
        const [W,H]=fullSize(img)
        const frag=W&&H?`xywh=pixel:${Math.round(lx/r.width*W)},${Math.round(ly/r.height*H)},${Math.max(1,Math.round(lw/r.width*W))},${Math.max(1,Math.round(lh/r.height*H))}`:`xywh=percent:${(lx/r.width*100).toFixed(1)},${(ly/r.height*100).toFixed(1)},${(lw/r.width*100).toFixed(1)},${(lh/r.height*100).toFixed(1)}`
        returnSay(false);f.quote.value="";f.prefix.value="";f.suffix.value="";f.parent.value="";f.words.value="";if(f.target)f.target.value=name+"#"+frag
        about.textContent="About: "+name+" (region)";kind();beside({box})})}
    for(const av of page.querySelectorAll("video,audio")){const name=mediaName(av);if(!name)continue
      const b=document.createElement("button");b.type="button";const sync=()=>b.textContent="Comment at "+fmtClock(av.currentTime)
      sync();av.addEventListener("timeupdate",sync);av.addEventListener("seeked",sync)
      b.onclick=()=>{const sec=Math.max(0,Math.round(av.currentTime));returnSay(false);clearDraftBox();f.quote.value="";f.prefix.value="";f.suffix.value="";f.parent.value="";f.words.value="";if(f.target)f.target.value=name+"#t="+sec
        about.textContent="About: "+name+" ("+fmtClock(sec)+")";kind();beside({mediaEl:av})}
      timeBar(av).prepend(b)}
    kind()
  }
}
