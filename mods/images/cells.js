// Pictures inside the cells of a table in the editor. Naiad Light shows their Markdown there.
import {hooks} from "../../ed/hooks.js"
import {imgWidth, named, src} from "../../ed/blocks.js"

// A picture inside a table cell: ![[plough.png|60]] or ![A plough](plough.png)
export const CELL="(!\\[\\[[^\\]|]+\\.(?:jpe?g|png|gif|webp)(?:\\\\?\\|[^\\]]*)?\\]\\]|!\\[[^\\]\\n]*\\]\\([^)\\s]+\\))"
export function inCell(t){
  const i=document.createElement("img"), m=t.match(/^!\[\[([^\]|]+?)\\?(?:\|([^\]]*))?\]\]$/)
  if(m){i.src=src(m[1]);i.alt=m[1];const px=imgWidth(m[2]);if(px)i.width=px;return i}
  const [,alt,d]=t.match(/^!\[([^\]]*)\]\((.*)\)$/)
  i.alt=alt;i.src=/^(?:https?:|\/)/i.test(d)?d:/^\w+:/.test(d)?"":src(named(d.split("/").pop()));return i}
hooks.inline.push({re:CELL,draw:inCell})
