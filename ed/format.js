// Pure frontmatter and toolbar formatting helpers shared by editor.js and tests.
import {EditorSelection} from "@codemirror/state"

// The lines between --- at the top (id, tags) are edited apart from the text. They are joined again unchanged.
export const cut=t=>{const m=t.match(/^---\n([\s\S]*?\n)?---(\n|$)/);return m?[m[0],t.slice(m[0].length)]:["",t]}

export function tagSummary(yaml){
  const m=yaml.match(/^tags:[ \t]*(.*(?:\n[ \t]*- .*)*)/m)
  if(!m) return ""
  const unq=s=>s.replace(/^(["'])(.*)\1$/,"$2")
  const [first,...rest]=m[1].split("\n")
  const head=first.trim().replace(/^\[(.*?)\]\s*#.*$/,"$1").replace(/^\[|\]$/g,"")
  const items=head?[...head.matchAll(/(?:^|,)[ \t]*(?:"([^"]*)"(?=[ \t]*(?:,|$))|'([^']*)'(?=[ \t]*(?:,|$))|([^,]+))/g)]
    .map(x=>(x[1]??x[2]??unq(x[3].trim())).trim()):[]
  for(const l of rest) items.push(unq(l.replace(/^\s*-\s*/,"").trim()))
  return items.filter(Boolean).join(", ")
}

export function wrapChange(s,r,a,b=a){
  if(r.empty&&!a.startsWith("[")){const w=s.wordAt(r.head);if(w)r=w}
  const t=s.sliceDoc(r.from,r.to), sl=(x,y)=>s.sliceDoc(Math.max(0,x),Math.min(s.doc.length,y))
  if(t.length>=a.length+b.length&&t.startsWith(a)&&t.endsWith(b)&&(a!="*"||!t.startsWith("**")||t.startsWith("***")))
    return {changes:{from:r.from,to:r.to,insert:t.slice(a.length,t.length-b.length)},range:EditorSelection.range(r.from,r.to-a.length-b.length)}
  const on=r.from>=a.length&&r.to+b.length<=s.doc.length&&sl(r.from-a.length,r.from)==a&&sl(r.to,r.to+b.length)==b&&(a!="*"||sl(r.from-2,r.from)!="**"||sl(r.from-3,r.from)=="***")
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
    seen.add(l.number); lines.push([l,l.text.match(START)[0]])
  }
  const to=!/^#/.test(prefix)&&prefix!=""&&lines.length>0&&lines.every(([,old])=>matchesPrefix(old,prefix))?"":prefix
  return lines.map(([l,old],i)=>({from:l.from,to:l.from+old.length,insert:to=="1. "?(i+1)+". ":to}))
}
