// A page of definitions opens at the one that was asked for, unless it is in sight already.
const hit=document.getElementById("hit")
if(hit&&!location.hash&&hit.getBoundingClientRect().bottom>innerHeight*.8) hit.scrollIntoView()
