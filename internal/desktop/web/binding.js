((token,kind,maxMessage,maxProfile) => {
 "use strict";
 const pending=new Map();
 let serial=0;
 // UTF-8 needs at most three bytes per UTF-16 code unit. Normal requests
 // can skip a second allocation for measuring the encoded message.
 function tooLarge(text,limit) {
  return text.length>limit || (text.length>limit/3 && new TextEncoder().encode(text).length>limit);
 }
 Object.defineProperty(window,"wtWindow",{value:kind});
 Object.defineProperty(window,"wtBusy",{get:()=>pending.size!==0});
 Object.defineProperty(window,"wt",{value:(method,params={})=>new Promise((resolve,reject)=>{
  const messages=strings[document.documentElement.lang] || strings[systemLanguage];
  // A native exit waits for _confirm even when every normal slot is busy.
  if(pending.size>=(method==="_confirm"?33:32)) throw new Error(messages["bridge.busy"]);
  if(typeof params?.profile?.source==="string" && tooLarge(params.profile.source,maxProfile))
   throw new Error(messages["bridge.profileTooLarge"]);
  const id=++serial;
  const message=JSON.stringify({token,id,method,params});
  if(tooLarge(message,maxMessage)) throw new Error(messages["bridge.requestTooLarge"]);
  pending.set(id,{resolve,reject});
  try {window.chrome.webview.postMessage(message)}
  catch(e){pending.delete(id);reject(e)}
 })});
 Object.defineProperty(window,"_wt"+token,{value:(id,value,message)=>{
  const call=pending.get(id);if(!call)return;
  pending.delete(id);
  if(message)call.reject(new Error(message));else call.resolve(value)
 }});
 window.addEventListener("DOMContentLoaded",()=>window.wt("_ready"));
 if(window.wtWindow==="settings"){
  const edges=document.createElement("div");
  edges.id="wt-edges";
  for(const [code,cursor,css] of [
   [10,"w","left:0;top:7px;bottom:7px;width:4px"], [11,"e","right:0;top:7px;bottom:7px;width:4px"],
   [12,"n","top:0;left:7px;right:7px;height:4px"], [15,"s","bottom:0;left:7px;right:7px;height:4px"],
   [13,"nw","left:0;top:0"],[14,"ne","right:0;top:0"],[16,"sw","left:0;bottom:0"],[17,"se","right:0;bottom:0"]
  ]){
   const edge=document.createElement("div");
   edge.style.cssText="position:fixed;z-index:2000;touch-action:none;cursor:"+cursor+"-resize;"+(cursor.length===2?"width:7px;height:7px;":"")+css;
   edge.addEventListener("pointerdown",e=>{
    if(e.button!==0)return;
    e.preventDefault();window.wt("window",{action:"resize-"+code}).catch(()=>{});
   });
   edges.append(edge);
  }
  document.body.append(edges);
 }
 window.addEventListener("dragover",event=>event.preventDefault());
 window.addEventListener("drop",event=>event.preventDefault());
})
