// Comments: select words in the page to comment on them; commented words are marked.
const page=document.querySelector("article"), say=document.getElementById("say")
if(page&&document.getElementById("notes")){
  const squeeze=t=>t.replace(/\s+/g," ").trim()
  // The page's words as one line, and where each letter is.
  function words(){let t="",at=[],last=null;const w=document.createTreeWalker(page,NodeFilter.SHOW_TEXT)
    const block=n=>n.parentElement.closest("p,li,td,th,h1,h2,h3,h4,h5,h6,blockquote,pre,div,article")
    for(let n;n=w.nextNode();){if(n.parentElement.closest(".footnote-ref,.footnote-backref"))continue;const b=block(n);if(last&&b!=last&&t&&!t.endsWith(" ")){t+=" ";at.push([n,0])}last=b
      for(let i=0;i<n.length;i++){const c=n.data[i];if(/\s/.test(c)){if(!t||t.endsWith(" "))continue;t+=" "}else t+=c;at.push([n,i])}}
    return {t,at}}
  function range(ws,quote,nth){let p=-1;for(let k=0;k<=nth;k++){const i=ws.t.indexOf(quote,p+1);if(i<0)break;p=i} if(p<0) return
    const r=document.createRange(),a=ws.at[p],z=ws.at[p+quote.length-1];r.setStart(...a);r.setEnd(z[0],z[1]+1);return r}
  const noted=[...document.querySelectorAll(".note[data-quote]")]
  if(noted.length&&CSS.highlights) requestIdleCallback(()=>{const ws=words(),h=new Highlight()
    for(const n of noted){const r=range(ws,n.dataset.quote,+n.dataset.nth);if(!r) continue
      if(!n.closest("details")) h.add(r)
      const q=n.querySelector("blockquote");q.style.cursor="pointer";q.title="Show in the page";q.onclick=()=>{r.startContainer.parentElement.scrollIntoView({block:"center"});CSS.highlights.set("chosen",new Highlight(r))}}
    CSS.highlights.set("notes",h)})
  if(say){
    const f=say.elements, about=document.getElementById("about"), reword=document.getElementById("reword"), pick=document.createElement("button");pick.id="pick";pick.type="button";pick.textContent="Comment";pick.hidden=true;document.body.append(pick)
    const kind=()=>{const s=f.kind.value=="suggestion";reword.hidden=!s||!f.quote.value;f.text.placeholder=s?"What should change, and why?":"Leave a comment"}
    for(const k of f.kind) k.onchange=()=>{kind();if(!reword.hidden&&!f.words.value)f.words.value=f.quote.value}
    let got=null
    document.addEventListener("selectionchange",()=>{const s=getSelection();if(!s.rangeCount||s.isCollapsed||!page.contains(s.getRangeAt(0).commonAncestorContainer)){pick.hidden=true;return}
      const r=s.getRangeAt(0),b=r.getBoundingClientRect(),q=squeeze(s.toString());if(!q||q.length>1500){pick.hidden=true;return}
      got=r.cloneRange();pick.hidden=false;pick.style.left=Math.max(4,Math.min(innerWidth-110,b.left+scrollX))+"px";pick.style.top=b.bottom+scrollY+6+"px"})
    pick.onmousedown=e=>e.preventDefault()
    pick.onclick=()=>{const ws=words();let a=ws.at.findIndex(([n,i])=>got.comparePoint(n,i)>=0),z=a;while(z<ws.at.length&&got.comparePoint(ws.at[z][0],ws.at[z][1]+1)<=0)z++
      while(ws.t[a]==" ")a++;while(ws.t[z-1]==" ")z--
      const q=ws.t.slice(a,z);if(!q)return;let n=0;for(let i=ws.t.indexOf(q);i>=0&&i<a;i=ws.t.indexOf(q,i+1))n++
      f.quote.value=q;f.nth.value=n;f.parent.value="";f.words.value="";about.textContent="About: “"+(q.length>160?q.slice(0,159)+"…":q)+"”"
      if(CSS.highlights) CSS.highlights.set("chosen",new Highlight(got));pick.hidden=true;getSelection().removeAllRanges();kind();if(!reword.hidden)f.words.value=q;f.text.focus()}
    document.addEventListener("click",e=>{const b=e.target.closest(".reply");if(!b)return
      const n=document.getElementById("note-"+b.dataset.id);f.parent.value=b.dataset.id;f.quote.value="";f.kind.value="comment";kind();about.textContent="Reply to "+n.querySelector("b").textContent;n.after(say);f.text.focus()})
    kind()
  }
}
