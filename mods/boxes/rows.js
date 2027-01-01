const BOX=/^ {0,3}> ?\[!(infobox|navbox)\][+-]?[ \t]*(.*)$/i, QUOTED=/^ {0,3}> ?/
export const TOP=["title","image","caption"]
const LINK_LABEL=/^\[\[[^\[\]\r\n|]+(?:\|[^\[\]\r\n]+)?\]\]$/
const LINK_FIELD=/^([ \t]*\[\[[^\[\]\r\n|]+(?:\|[^\[\]\r\n]+)?\]\][ \t]*):(?:\s+(.*))?$/
export const linkLabel=t=>LINK_LABEL.test(t)
export const cleanLabel=t=>linkLabel(t.trim())?t.trim():t.replace(/\s+/g," ").trim().replace(/[:[\]]/g,"").trim()

export const kindOf=t=>(t.match(BOX)||[])[1]?.toLowerCase()
// The number of the line after the box that starts at line i. line(k) gives a line, or undefined after the last one.
export function after(line,i){let k=i+1;for(let t;(t=line(k))!==undefined&&QUOTED.test(t);k++);return k}

// Rows as {role, label, value}, as on the server (mod_boxes.go).
export function parse(text){
  const all=text.split("\n"), l=all.slice(0,after(k=>all[k],0)), top=l[0].match(BOX), rows=[]
  if(top[2].trim()) rows.push({role:"title",label:"",value:top[2].trim()})
  for(let t of l.slice(1)){t=t.replace(QUOTED,"")
    if(!t.trim())continue
    const s=t.match(/^\s*## (.*)$/); if(s){rows.push({role:"section",label:"",value:s[1].trim()});continue}
    const m=t.match(LINK_FIELD)||t.match(/^([^:[]+):(?:\s+(.*))?$/), k=m&&m[1].trim()
    if(!k) rows.push({role:"wide",label:"",value:t.trim()})
    else if(TOP.includes(k)) rows.push({role:k,label:"",value:(m[2]||"").trim()})
    else rows.push({role:"field",label:k,value:(m[2]||"").trim()})}
  return {kind:kindOf(l[0]),rows}
}
export const write=(kind,rows)=>[`> [!${kind}] ${rows.find(r=>r.role=="title")?.value||""}`.trimEnd(),...rows.filter(r=>r.role!="title").map(r=>r.role=="section"?"## "+r.value:r.role=="wide"?r.value:`${r.role=="field"?r.label:r.role}: ${r.value}`.trimEnd()).map(t=>"> "+t)].join("\n")
