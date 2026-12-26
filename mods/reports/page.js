// "Report an error" takes along what the reader had selected: the words, the heading above them and a link in them.
{const a=document.getElementById("wrong"),page=document.querySelector("article")
if(a&&page){let got=null
  document.addEventListener("selectionchange",()=>{const s=getSelection();if(s.rangeCount&&!s.isCollapsed&&page.contains(s.getRangeAt(0).commonAncestorContainer))got={r:s.getRangeAt(0).cloneRange(),t:s.toString()}})
  a.addEventListener("click",()=>{if(!got)return;const u=new URL(a.href),{r,t}=got
    u.searchParams.set("words",t.replace(/\s+/g," ").trim().slice(0,300))
    let h="";for(const x of page.querySelectorAll("h1,h2,h3,h4"))if(r.comparePoint(x,0)<0)h=x.textContent
    if(h)u.searchParams.set("heading",h.slice(0,200))
    const l=[...page.querySelectorAll('a[href^="http"]')].find(x=>r.intersectsNode(x));if(l)u.searchParams.set("link",l.getAttribute("href"))
    a.href=u})}}
