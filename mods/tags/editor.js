// On the page of a tag, its parents are the tags of the page, so show them.
import {hooks} from "../../ed/hooks.js"
hooks.start.push(ed=>{if(/^tag:/i.test(ed.form.dataset.title)) document.getElementById("details").open=true})
