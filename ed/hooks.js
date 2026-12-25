// What a module can add to the editor. It pushes to these lists before the editor starts.
export const hooks={
  visual:[],   // () => a CodeMirror extension, for the page as it looks
  always:[],   // the same, also for the Markdown view
  buttons:[],  // {name, label, title, after, run(ed)}: a toolbar button behind the one called after
  kinds:[],    // {name, match(doc,line) => {from,to,last} or null, widget(block,state), solid, lines(block)}: blocks shown in place; last is the last line read
  inline:[],   // {re, draw(text) => element}: marks inside a table cell or box; re is a source with one group
  start:[],    // ed => {}: the editor is ready
  changed:[],  // ed => {}: the text changed
  before:[],   // async ed => {}: before a save
  refused:[],  // async (ed, response) => true if it showed why the save failed
  upload:null, // async file => name of the image page
  words:{save:"Save",saving:"Saving"},
}
// ed, the editor itself: view, form, key, status, dirty, text(), set(text), put(base,text), clean(), touch(), now(), leave().
