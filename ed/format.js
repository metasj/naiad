// Pure frontmatter and toolbar formatting helpers shared by editor.js and tests.
import {EditorSelection} from "@codemirror/state"

// The lines between --- at the top (id, tags) are edited apart from the text. They are joined again unchanged.
export const cut=t=>{const m=t.match(/^---\n([\s\S]*?\n)?---(\n|$)/);return m?[m[0],t.slice(m[0].length)]:["",t]}

export function tagSummary(yaml){
  const m=yaml.match(/^tags:[ \t]*(.*(?:\n[ \t]*- .*)*)/m)
  if(!m) return ""
  const out=[], lines=m[1].split("\n")
  const unq=s=>s.length>=2&&(s[0]=='"'||s[0]=="'")&&s.at(-1)==s[0]?s.slice(1,-1):s
  const head=lines[0].trim().replace(/^\[/,"").replace(/\]$/,"")
  if(head){
    let s=head
    while(s){
      s=s.trim(); if(!s) break
      if(s[0]=='"'||s[0]=="'"){
        const end=s.indexOf(s[0],1)
        if(end>0){out.push(s.slice(1,end)); const c=s.indexOf(",",end+1); s=c<0?"":s.slice(c+1); continue}
      }
      const c=s.indexOf(",")
      const item=c<0?s:s.slice(0,c)
      out.push(unq(item.trim())); s=c<0?"":s.slice(c+1)
    }
  }
  for(let i=1;i<lines.length;i++){
    const t=lines[i].replace(/^\s*-\s*/,"").trim()
    if(t) out.push(unq(t))
  }
  return out.filter(Boolean).join(", ")
}

export function wrapChange(s,r,a,b=a){
  if(r.empty&&!a.startsWith("[")){const w=s.wordAt(r.head);if(w)r=w}
  const t=s.sliceDoc(r.from,r.to), docLen=s.doc.length
  const inside=t.length>=a.length+b.length&&t.startsWith(a)&&t.endsWith(b)&&(a!="*"||!t.startsWith("**")||t.startsWith("***"))
  if(inside) return {changes:{from:r.from,to:r.to,insert:t.slice(a.length,t.length-b.length)},range:EditorSelection.range(r.from,r.to-a.length-b.length)}
  const before=s.sliceDoc(Math.max(0,r.from-a.length),r.from)
  const after=s.sliceDoc(r.to,Math.min(docLen,r.to+b.length))
  const pre2=s.sliceDoc(Math.max(0,r.from-2),r.from)
  const pre3=s.sliceDoc(Math.max(0,r.from-3),r.from)
  const on=r.from>=a.length&&r.to+b.length<=docLen&&before==a&&after==b&&(a!="*"||pre2!="**"||pre3=="***")
  return on?{changes:[{from:r.from-a.length,to:r.from},{from:r.to,to:r.to+b.length}],range:EditorSelection.range(r.from-a.length,r.to-a.length)}
    :{changes:{from:r.from,to:r.to,insert:a+t+b},range:EditorSelection.range(r.from+a.length,r.from+a.length+t.length)}
}

const START=/^(#{1,6} |> |[-*+] |\d+[.)] )?/
const matchesPrefix=(old,prefix)=>prefix=="1. "?/^\d+[.)] /.test(old):old==prefix

export function lineChanges(s,prefix){
  const lines=[], seen=new Set()
  for(const r of s.selection.ranges) for(let p=r.from;p<=r.to;){
    const l=s.doc.lineAt(p); p=l.to+1
    if(seen.has(l.number)||(!l.text.trim()&&r.from!=r.to)) continue
    seen.add(l.number); lines.push(l)
  }
  const toggleOff=!/^#/.test(prefix)&&prefix!=""&&lines.length>0&&lines.every(l=>matchesPrefix(l.text.match(START)[0],prefix))
  return lines.map((l,i)=>{
    const old=l.text.match(START)[0], to=toggleOff?"":prefix
    return {from:l.from,to:l.from+old.length,insert:to=="1. "?(i+1)+". ":to}
  })
}
