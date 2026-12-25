// Who wrote this: all words of one change light up together, and a click opens it.
const wrote=document.querySelector("article.who")
if(wrote){const of=e=>e.target.closest(".by[data-rev]");let lit=""
  wrote.addEventListener("mouseover",e=>{const r=of(e)?.dataset.rev||"";if(r==lit)return;for(const x of wrote.querySelectorAll(".by.on"))x.classList.remove("on");lit=r;if(r)for(const x of wrote.querySelectorAll(`.by[data-rev="${r}"]`))x.classList.add("on")})
  wrote.addEventListener("click",e=>{const b=of(e);if(b&&!e.target.closest("a")&&getSelection().isCollapsed)location="?rev="+b.dataset.rev})}
