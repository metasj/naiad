// Stands in for @codemirror/lang-html, which brings along the HTML, CSS and JavaScript parsers.
// Naiad drops raw HTML from pages, so the editor shows it as plain text. A quarter of the download is saved.
import {Parser, Tree, NodeType} from "@lezer/common"
import {Language, LanguageSupport, defineLanguageFacet} from "@codemirror/language"
const top=NodeType.define({id:0,name:"HTML",top:true})
class Plain extends Parser{
  createParse(input,fragments,ranges){const from=ranges[0].from, to=ranges[ranges.length-1].to
    return {parsedPos:to,stoppedAt:null,stopAt(){},advance:()=>new Tree(top,[],[],to-from)}}}
const facet=defineLanguageFacet()
export const html=()=>new LanguageSupport(new Language(facet,new Plain(),[],"html"))
export const htmlCompletionSource=()=>null
