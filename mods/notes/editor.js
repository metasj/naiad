// Opened from a suggestion: go to the words it is about.
import {EditorView} from "@codemirror/view"
import {hooks} from "../../ed/hooks.js"
hooks.start.push(ed=>{const task=document.getElementById("task"); if(!task) return
  const find=task.dataset.find, i=find?ed.view.state.doc.toString().indexOf(find):-1
  ed.touch()
  if(i>=0) ed.view.dispatch({selection:{anchor:i,head:i+find.length},effects:EditorView.scrollIntoView(i,{y:"center"})})})
