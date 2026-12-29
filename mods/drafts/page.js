addEventListener("click",async e=>{const b=e.target.closest(".dropdraft");if(!b)return
  if(!b.dataset.sure){b.dataset.sure=1;b.textContent="Discard for good?";return}
  dispatchEvent(new Event("dropdraft"))
  const r=await fetch("/s/draft/"+encodeURIComponent(b.dataset.title),{method:"DELETE"}).catch(()=>0);if(r&&r.ok)location.reload()})
