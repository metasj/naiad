// The font of titles and headings is each reader's choice, kept in this browser.
const font=document.getElementById("font")
if(font) font.onchange=()=>{document.cookie="font="+font.value+";path=/;samesite=lax;max-age="+(font.value?31536000:0);document.documentElement.classList.toggle("fell",font.value=="fell")}
