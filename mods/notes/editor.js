// Comments in the editor: show open highlights moving live as you type, click for thread preview, and jump to a suggestion.
import {EditorView, Decoration} from "@codemirror/view"
import {StateField, StateEffect} from "@codemirror/state"
import {hooks} from "../../ed/hooks.js"
import {open, close, el} from "../../ed/popup.js"

const holder=document.getElementById("note-marks")
const raw=holder?JSON.parse(holder.dataset.marks||"[]"):[]

if(raw.length){
  const toggleFx=StateEffect.define()
  const clamp=(n,max)=>Math.max(0,Math.min(max,n))
  const buildDecos=(items,on)=>{if(!on)return Decoration.none
    const marks=[]
    for(const it of items) if(it.from<it.to) marks.push(Decoration.mark({class:it.status=="edited"?"note-ed note-ed-edited":"note-ed"}).range(it.from,it.to))
    return Decoration.set(marks,true)}

  const noteField=StateField.define({
    create(state){const max=state.doc.length
      const items=raw.map(m=>({...m,from:clamp(m.from,max),to:clamp(m.to,max)}))
      return {on:true,items,decos:buildDecos(items,true)}},
    update(val,tr){let {on,items}=val, dirty=false
      for(const e of tr.effects) if(e.is(toggleFx)){on=!on;dirty=true}
      if(tr.docChanged){const max=tr.newDoc.length
        // Bias start right (+1) and end left (-1) so typing adjacent to a highlight doesn't bleed into it.
        items=items.map(it=>{if(it.from>=it.to)return it
          const f=clamp(tr.changes.mapPos(it.from,1),max), t=clamp(tr.changes.mapPos(it.to,-1),max)
          return {...it,from:f,to:t<f?f:t}})
        dirty=true}
      return dirty?{on,items,decos:buildDecos(items,on)}:val},
    provide:f=>EditorView.decorations.from(f,v=>v.decos),
  })

  const clickHandler=EditorView.domEventHandlers({
    click(e,view){if(e.target.closest("a,button"))return false
      const sel=view.state.selection.main;if(!sel.empty)return false
      const st=view.state.field(noteField);if(!st.on)return false
      const pos=view.posAtCoords({x:e.clientX,y:e.clientY});if(pos==null)return false
      const hits=st.items.filter(it=>it.from<it.to&&pos>=it.from&&pos<=it.to)
      if(!hits.length)return false
      const coords=view.coordsAtPos(pos)||{left:e.clientX,bottom:e.clientY}
      const box=open(coords,hits.length>1?"Comments":"Comment")
      box.back=()=>view.focus()
      for(const it of hits){
        const row=el("div","note-pop")
        const meta=el("div","dim")
        meta.append(el("b","",it.author),document.createTextNode((it.kind=="suggestion"?" suggests a change":"")+(it.status=="edited"?" · text changed":"")+(it.replies?" · "+it.replies+(it.replies==1?" reply":" replies"):"")))
        row.append(meta)
        if(it.quote) row.append(el("blockquote","",it.quote))
        if(it.text) row.append(el("p","",it.text))
        const link=el("a","","Open thread");link.href=it.url;link.target="_blank";link.rel="noopener"
        row.append(link)
        box.append(row)
      }
      return false}})

  hooks.always.push(()=>[noteField,clickHandler])
  hooks.buttons.push({name:"notes",label:"Comments ("+raw.length+")",title:"Show or hide comment highlights",after:"table",
    run(ed){close();ed.view.dispatch({effects:toggleFx.of(null)})
      const b=document.querySelector('[data-do="notes"]')
      if(b) b.setAttribute("aria-pressed",ed.view.state.field(noteField).on?"true":"false")}})
  hooks.start.push(()=>{const b=document.querySelector('[data-do="notes"]');if(b)b.setAttribute("aria-pressed","true")})
}

hooks.start.push(ed=>{const task=document.getElementById("task"); if(!task) return
  const find=task.dataset.find, i=find?ed.view.state.doc.toString().indexOf(find):-1
  ed.touch()
  if(i>=0) ed.view.dispatch({selection:{anchor:i,head:i+find.length},effects:EditorView.scrollIntoView(i,{y:"center"})})})

