// Dependency-free DOM harness for application behavior. Visual checks use WebView2.
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const strings={en:require("../../locales/en.json"),ru:require("../../locales/ru.json")};
const app = ["tooltips.js","maintenance.js","app.js"].map(file =>
  fs.readFileSync(path.join(__dirname,"../web",file),"utf8")).join("\n");

function bridge(lang="en") {
  const sent=[];
  const window={addEventListener(){},chrome:{webview:{postMessage:msg=>sent.push(JSON.parse(msg))}}};
  const document={documentElement:{lang}};
  const source=fs.readFileSync(path.join(__dirname,"../web/binding.js"),"utf8");
  vm.runInNewContext(source,{window,document,TextEncoder,strings,systemLanguage:"en"})("test","main",256,16);
  return {wt:window.wt,sent,answer:window._wttest};
}

test("the WebView bridge rejects oversized UTF-8 before posting or reserving a slot", async ()=>{
  for (const lang of ["en","ru"]) {
    const {wt,sent,answer}=bridge(lang);
    for (let n=0;n<40;n++)
      await assert.rejects(wt("save",{profile:{source:"🌐".repeat(4)+"x"}}),lang==="ru"?/256 КБ/:/256 KB/);
    await assert.rejects(wt("clipboard",{text:"東".repeat(80)}),lang==="ru"?/объём/:/too large/);
    assert.equal(sent.length,0);
    const next=wt("preview",{profile:{source:"🌐".repeat(4)}});
    assert.equal(sent.length,1);
    answer(sent[0].id,true,"");
    assert.equal(await next,true);
  }
});

test("a full WebView request queue still accepts the native exit decision", async ()=>{
  const {wt,sent,answer}=bridge();
  const requests=Array.from({length:32},()=>wt("state"));
  await assert.rejects(wt("state"),/Please wait/);
  requests.push(wt("_confirm",{yes:false}));
  assert.equal(sent.length,33);
  assert.equal(sent.at(-1).method,"_confirm");
  assert.equal(sent.at(-1).params.yes,false);
  for (const msg of sent) answer(msg.id,true,"");
  assert.ok((await Promise.all(requests)).every(Boolean));
});

class Element {
  constructor(tag, doc, text = "") {
    this.tagName = tag.toUpperCase(); this.doc = doc; this.children = []; this.parent = null;
    this.attrs = {}; this.dataset = {}; this.listeners = {}; this._text = text;
    this.value = ""; this.hidden = false; this.disabled = false; this.className = "";
    this.classList = {
      add: x => {this.className = [...new Set([...this.className.split(" ").filter(Boolean), x])].join(" ");},
      remove: x => {this.className = this.className.split(" ").filter(v => v !== x).join(" ");},
      toggle: (x,enabled) => enabled ? this.classList.add(x) : this.classList.remove(x),
    };
  }
  get textContent() {return this._text + this.children.map(c => c.textContent).join("");}
  get parentElement() {return this.parent;}
  set title(value) {this.setAttribute("title",value);}
  get title() {return this.getAttribute("title") || "";}
  set textContent(v) {this._text = String(v); this.children = [];}
  get isConnected() {return this === this.doc.documentElement || !!this.parent?.isConnected;}
  append(...items) {
    for (let item of items) {
      if (!(item instanceof Element)) item = new Element("#text", this.doc, String(item));
      item.parent = this; this.children.push(item);
      if (this.tagName === "SELECT" && this.children.length === 1) this.value = item.value;
    }
  }
  replaceChildren(...items) {for (const child of this.children) child.parent = null; this.children = []; this._text = ""; this.append(...items);}
  setAttribute(k,v) {
    this.attrs[k] = String(v);
    if (k === "id") this.id = String(v);
    if (k === "class") this.className = String(v);
    if (k === "value") this.value = String(v);
    if (k === "type") this.type = String(v);
  }
  getAttribute(k) {return this.attrs[k] ?? null;}
  removeAttribute(k) {delete this.attrs[k];}
  click() {if (!this.disabled) this.dispatch("click");}
  select() {this.selectionStart=0; this.selectionEnd=this.value.length;}
  scrollIntoView() {}
  addEventListener(type, fn) {(this.listeners[type] ||= []).push(fn);}
  removeEventListener(type,fn) {this.listeners[type] = (this.listeners[type] || []).filter(f => f !== fn);}
  focus() {this.doc.activeElement = this;}
  matches(selector) {
    if (selector.includes(":not(:disabled)")) {if (this.disabled) return false; selector=selector.replace(":not(:disabled)","");}
    if (selector.startsWith("#")) return this.id === selector.slice(1);
    if (selector.startsWith(".")) return this.className.split(" ").includes(selector.slice(1));
    if (selector.startsWith("[")) return this.getAttribute(selector.slice(1,-1).split("=")[0]) !== null;
    return this.tagName === selector.toUpperCase();
  }
  querySelectorAll(selector) {
    const sels=selector.split(",").map(s => s.trim()), out=[];
    const walk=n => {for (const c of n.children) {if (sels.some(s => c.matches(s))) out.push(c); walk(c);}};
    walk(this); return out;
  }
  querySelector(s) {return this.querySelectorAll(s)[0] || null;}
  closest(s) {return this.matches(s) ? this : this.parent?.closest(s) || null;}
  contains(child) {return child === this || !!child?.parent && this.contains(child.parent);}
  dispatch(type, data={}) {
    const e={type,target:this,currentTarget:this,preventDefault(){},...data};
    for (const fn of this.listeners[type] || []) fn(e);
    return e;
  }
}
function harness(mode,kind="awg",preferences={},systemLanguage="ru") {
  const doc = {};
  doc.documentElement = new Element("html",doc);
  doc.createElement = tag => new Element(tag,doc);
  doc.createElementNS = (_,tag) => new Element(tag,doc);
  doc.createTextNode = text => new Element("#text",doc,text);
  doc.querySelector = s => doc.documentElement.querySelector(s);
  doc.querySelectorAll = s => doc.documentElement.querySelectorAll(s);
  doc.addEventListener = (...a) => doc.documentElement.addEventListener(...a);
  doc.removeEventListener = (...a) => doc.documentElement.removeEventListener(...a);
  for (const id of ["app","overlay","toast","help"]) {const n=doc.createElement("div"); n.setAttribute("id",id); doc.documentElement.append(n);}
  doc.querySelector("#overlay").hidden=true;
  const settings={language:"ru",theme:"dark",startup:"off",autoProfiles:[],closeToTray:true,confirmExit:true,
    confirmDisconnect:false,confirmDelete:false,confirmReconnect:false,notifications:true,global:false,
    rules:{apps:[],excludeApps:[],nets:["0.0.0.0/0","::/0"],excludeNets:[]},logLevel:"info",logLimit:1000,onFailure:"direct",...preferences};
  const state={online:true,version:"0.1",selected:"one",settings,logs:[],profiles:[
    {id:"one",name:"Example",kind,state:"off",endpoint:"192.0.2.1:51820",local:true,split:true}
  ]};
  const profile={id:"one",name:"Example",kind,source:"[Interface]\n",fields:{Address:"192.0.2.2/32"},
    options:{local:true,rules:{apps:[],excludeApps:[],nets:["0.0.0.0/0","::/0"],excludeNets:[]},bypassLan:"inherit",onFailure:"inherit"}};
  const maintenance={service:{client:"0.2.0",mode:"portable",status:"missing",action:"install"},
    updates:{channel:"stable",interval:"daily",notify:true,vpn:false,vpnProfile:"",last:0,next:0,available:"",phase:""}};
  const calls=[], intervals=[];
  const wt=async (method,params={}) => {
    calls.push([method,JSON.parse(JSON.stringify(params))]);
    if (method === "state") return structuredClone(state);
    if (method === "maintenance") return structuredClone(maintenance);
    if (method === "updateOptions") Object.assign(maintenance.updates,params);
    if (method === "checkUpdate") Object.assign(maintenance.updates,{phase:"available",available:"1.2.3-beta.1",notes:"<b>plain text</b>"});
    if (method === "skipUpdate") Object.assign(maintenance.updates,{phase:"skipped",available:""});
    if (method === "read" || method === "preview" || method === "save") return structuredClone(profile);
    if (method === "processes") return [
      {name:"reader.exe",user:"Test",path:"C:\\Demo\\reader.exe",current:true},
      {name:"reader.exe",user:"Test",path:"C:\\Demo\\reader.exe",current:true},
      {name:"agent.exe",user:"System",path:"",current:false},
      {name:"other.exe",user:"Guest",path:"C:\\Tools\\other.exe",current:false}
    ];
    if (method === "start") state.profiles[0].state="ready";
    if (method === "stop") state.profiles[0].state="off";
    if (method === "revoke") state.profiles[0].approved=false;
    if (method === "settings") state.settings=structuredClone(params.settings);
    return true;
  };
  const window={wtWindow:mode,wt,addEventListener(){},matchMedia:() => ({matches:false,addEventListener(){}})};
  const context={window,document:doc,Node:Element,strings,systemLanguage,console,Date,JSON,Promise,
    setInterval:fn => intervals.push(fn),setTimeout,clearTimeout,Uint8Array,btoa};
  vm.runInNewContext(app,context,{filename:"app.js"});
  const settle=async () => {for(let i=0;i<5;i++) await new Promise(resolve => setImmediate(resolve));};
  const all=() => doc.querySelectorAll("button");
  const byText=text => all().find(b => b.textContent === text);
  const byLabel=text => all().find(b => b.getAttribute("aria-label") === text);
  return {doc,window,state,profile,calls,intervals,settle,byText,byLabel,maintenance};
}

test("process picker searches, reloads and distinguishes name rules from full paths",async ()=>{
  const h=harness("settings","awg",{language:"en"});
  await h.settle();
  h.window.wtEvent("open",{section:"profiles",id:"one",tab:"split"}); await h.settle();
  const open=async ()=>{
    h.byLabel("Processes").focus();
    h.byLabel("Processes").click(); await h.settle();
    return h.doc.querySelector(".process-dialog");
  };
  const box=await open();
  const [filter,users,path]=box.querySelectorAll("input");
  const rows=()=>box.querySelectorAll(".process-row");
  const submit=box.querySelector(".primary");
  assert.ok(h.doc.activeElement===filter);
  assert.equal(rows().length,1);
  assert.ok(submit.disabled);
  users.checked=true; users.dispatch("change");
  assert.equal(rows().length,3);
  assert.match(rows()[0].textContent,/agent.exe/);
  box.querySelector(".process-sort").click();
  assert.match(rows()[0].textContent,/reader.exe/);
  filter.value="SYSTEM"; filter.dispatch("input");
  assert.equal(rows().length,1);
  rows()[0].click();
  assert.equal(submit.disabled,false);
  path.checked=true; path.dispatch("change");
  assert.equal(submit.disabled,true);
  assert.match(box.querySelector(".process-preview").textContent,/Path unavailable/);
  path.checked=false; path.dispatch("change");
  h.byText("Refresh").click(); await h.settle();
  assert.equal(h.calls.filter(([m])=>m==="processes").length,2);
  assert.equal(rows().length,1);
  assert.ok(submit.disabled);
  rows()[0].dispatch("dblclick"); await h.settle();
  const list=h.doc.querySelector(".rule-list");
  assert.equal(list.textContent,"agent.exe");
  const next=await open();
  const full=next.querySelectorAll("input").at(-1);
  full.checked=true; full.dispatch("change");
  next.querySelector("input").dispatch("keydown",{key:"ArrowDown"});
  next.querySelector(".process-list").dispatch("keydown",{key:"Enter"});
  await h.settle();
  assert.equal(list.children[1].textContent,"C:\\Demo\\reader.exe");
  await open(); h.doc.documentElement.dispatch("keydown",{key:"Escape"}); await h.settle();
  assert.equal(list.children.length,2);
  assert.ok(h.doc.activeElement===h.byLabel("Processes"));
});

test("process search ignores case but selections preserve distinct names and paths",async ()=>{
  const h=harness("settings","wg",{language:"en"});
  await h.settle();
  const wt=h.window.wt;
  const items=[
    {name:"Chrome.exe",path:"C:\\Apps\\Chrome.exe"},
    {name:"chrome.exe",path:"C:\\Apps\\chrome.exe"},
    {name:"Chrome.exe",path:"C:\\apps\\Chrome.exe"}
  ];
  h.window.wt=async (method,params)=>method==="processes"
    ? [...items,items[0]].map(p=>({...p,current:true,user:"Test"})) : wt(method,params);
  h.window.wtEvent("open",{section:"profiles",id:"one",tab:"split"}); await h.settle();
  for (const [i,full] of [[0,false],[1,false],[0,true],[2,true]]) {
    h.byLabel("Processes").click(); await h.settle();
    const box=h.doc.querySelector(".process-dialog");
    const [filter,,path]=box.querySelectorAll("input");
    filter.value="CHROME"; filter.dispatch("input");
    path.checked=full; path.dispatch("change");
    const rows=box.querySelectorAll(".process-row");
    assert.equal(rows.length,3);
    rows.find(row=>row.textContent.endsWith(items[i].path)).dispatch("dblclick");
    await h.settle();
  }
  const rules=h.doc.querySelector(".rule-list").children;
  assert.deepEqual(Array.from(rules,r=>r.textContent),[items[0].name,items[1].name,items[0].path,items[2].path]);
});

test("the rule add button is enabled only while its input has nonblank text",async ()=>{
  const h=harness("settings","wg",{language:"en"});
  await h.settle();
  h.window.wtEvent("open",{section:"profiles",id:"one",tab:"split"}); await h.settle();
  const input=h.doc.querySelectorAll("input").find(i=>i.getAttribute("placeholder")==="app.exe");
  const add=h.byLabel("Add"), list=h.doc.querySelector(".rule-list");
  const type=value=>{input.value=value; input.dispatch("input");};
  assert.ok(add.disabled);
  type("   ");
  assert.ok(add.disabled);
  type("test.exe");
  assert.ok(!add.disabled);
  type("");
  assert.ok(add.disabled);
  type("test.exe");
  add.click();
  assert.equal(list.textContent,"test.exe");
  assert.ok(add.disabled);
  list.querySelector("button").dispatch("keydown",{key:"F2"});
  assert.ok(!add.disabled);
  input.dispatch("keydown",{key:"Escape"});
  assert.ok(add.disabled);
});

test("double click moves each rule into its own input without changing the saved list",async ()=>{
  for (const local of [false,true]) {
    const rules={apps:["test.exe"],excludeApps:["extra.exe"],nets:["192.0.2.0/24"],excludeNets:["192.0.2.3"]};
    const h=harness("settings","wg",{global:true,rules});
    h.profile.options.rules=rules;
    await h.settle();
    h.window.wtEvent("open",local ? {section:"profiles",id:"one",tab:"split"} : {section:"network"});
    await h.settle();
    const lists=h.doc.querySelectorAll(".rule-list");
    assert.equal(lists.length,4);
    for (const list of lists) {
      const row=h.doc.querySelectorAll(".field-row").filter(row=>row.querySelector("input")?.getAttribute("placeholder"))[lists.indexOf(list)];
      const input=row.querySelector("input"), add=row.querySelector("button");
      assert.ok(add.disabled);
      const item=list.querySelector("button"), text=item.textContent;
      item.click(); item.click();
      assert.equal(item.isConnected,true);
      item.dispatch("dblclick");
      assert.ok(!add.disabled);
      assert.equal(input.value,text);
      assert.equal(h.doc.activeElement,input);
      assert.equal(list.querySelectorAll("button").length,0);
      assert.equal(input.selectionStart,0);
      assert.equal(input.selectionEnd,text.length);
      if (local) assert.equal(h.doc.querySelector("#editor-save").disabled,true);
      input.dispatch("keydown",{key:"Enter"});
      assert.equal(list.textContent,text);
      assert.equal(input.value,"");
      assert.ok(add.disabled);
    }
    if (local) assert.ok(h.doc.querySelector("#editor-save").disabled);
  }
});

test("editing a required network never publishes a temporary gap or removes the last destination",async ()=>{
  for (const local of [false,true]) {
    const h=harness("settings","socks5",{language:"en",global:true});
    await h.settle();
    h.window.wtEvent("open",local ? {section:"profiles",id:"one",tab:"split"} : {section:"network"});
    await h.settle();
    const list=h.doc.querySelectorAll(".rule-list")[2];
    const tools=h.doc.querySelectorAll(".rule-tools")[2].querySelectorAll("button");
    const rows=()=>list.children.map(n=>n.textContent);
    list.children[0].dispatch("keydown",{key:"F2"});
    const input=h.doc.activeElement;
    assert.equal(input.value,"0.0.0.0/0");
    assert.deepEqual(rows(),["::/0"]);
    list.children[0].dispatch("keydown",{key:"Delete"});
    input.value="192.0.2.0/24"; input.dispatch("keydown",{key:"Enter"});
    assert.deepEqual(rows(),["192.0.2.0/24"]);
    tools[2].click();
    list.children[0].dispatch("keydown",{key:"Delete"});
    assert.match(h.doc.querySelector("#toast").textContent,/at least one/i);
    list.children[0].dispatch("dblclick");
    input.value="203.0.113.1"; input.dispatch("input");
    assert.equal(list.querySelectorAll("button").length,0);
    if (!local) {
      await new Promise(resolve=>setTimeout(resolve,420)); await h.settle();
      assert.deepEqual(h.state.settings.rules.nets,["192.0.2.0/24"]);
    }
    input.dispatch("keydown",{key:"Escape"});
    assert.equal(input.value,"");
    assert.deepEqual(rows(),["192.0.2.0/24"]);
    list.children[0].dispatch("keydown",{key:"F2"});
    input.value="2001:db8::/32"; input.dispatch("keydown",{key:"Enter"});
    assert.deepEqual(rows(),["2001:db8::/32"]);
    if (local) {
      h.doc.querySelector("#editor-save").click(); await h.settle();
      assert.deepEqual(h.calls.find(([m])=>m==="save")[1].profile.options.rules.nets,["2001:db8::/32"]);
    } else {
      await new Promise(resolve=>setTimeout(resolve,420)); await h.settle();
      assert.deepEqual(h.state.settings.rules.nets,["2001:db8::/32"]);
    }
  }
});

test("a pending replacement cannot silently save or restore the original catch-all",async ()=>{
  const h=harness("settings","xray",{language:"en"});
  h.profile.options.rules.nets=["0.0.0.0/0","192.0.2.0/24"];
  await h.settle();
  h.window.wtEvent("open",{section:"profiles",id:"one",tab:"split"}); await h.settle();
  const list=h.doc.querySelectorAll(".rule-list")[2];
  list.children[0].dispatch("keydown",{key:"F2"});
  const input=h.doc.activeElement;
  input.value="192.0.2.0/24"; input.dispatch("input"); input.dispatch("keydown",{key:"Enter"});
  assert.match(h.doc.querySelector("#toast").textContent,/already/);
  h.doc.documentElement.dispatch("keydown",{key:"s",ctrlKey:true});
  h.byText("Edit text").click(); await h.settle();
  assert.equal(await h.window.wtConfirmClose(),false);
  assert.equal(h.doc.activeElement,input);
  assert.match(h.doc.querySelector("#toast").textContent,/Enter.*Esc/);
  assert.ok(!h.calls.some(([m])=>m==="preview" || m==="save"));
  input.value="198.51.100.0/24"; input.dispatch("input"); input.dispatch("keydown",{key:"Enter"});
  h.doc.documentElement.dispatch("keydown",{key:"s",ctrlKey:true}); await h.settle();
  assert.deepEqual(h.calls.find(([m])=>m==="save")[1].profile.options.rules.nets,["198.51.100.0/24","192.0.2.0/24"]);
});

test("folder selection adds a path to the requested list and cancellation keeps the pending edit",async ()=>{
  const h=harness("settings","wg",{language:"en"});
  const folder="C:\\Demo\\Папка с пробелами";
  const original=h.window.wt;
  const results=[folder,""];
  h.window.wt=async(method,params)=>{
    if (method!=="pick") return original(method,params);
    assert.equal(params.kind,"folder");
    return results.shift();
  };
  await h.settle();
  h.window.wtEvent("open",{section:"profiles",id:"one",tab:"split"}); await h.settle();
  const [apps,excluded]=h.doc.querySelectorAll(".rule-list");
  const select=h.doc.querySelectorAll(".rule-tools")[1].querySelector("button");
  select.click(); await h.settle();
  assert.equal(apps.querySelectorAll("button").length,0);
  assert.equal(excluded.textContent,folder);
  excluded.querySelector("button").dispatch("dblclick");
  const input=h.doc.activeElement;
  select.click(); await h.settle();
  assert.equal(results.length,0);
  assert.equal(input.value,folder);
  assert.equal(excluded.querySelectorAll("button").length,0);
  input.dispatch("keydown",{key:"Enter"});
  assert.equal(excluded.textContent,folder);
  h.doc.querySelector("#editor-save").click(); await h.settle();
  assert.deepEqual(h.calls.find(([m])=>m==="save")[1].profile.options.rules.excludeApps,[folder]);
});

test("split rule deletion keeps the next or last row selected, F2 focuses the input",async ()=>{
  const h=harness("settings","wg",{language:"en",global:true,rules:{apps:["a.exe","b.exe","c.exe","d.exe"]}});
  await h.settle();
  h.window.wtEvent("open",{section:"network"}); await h.settle();
  const list=h.doc.querySelector(".rule-list");
  list.children[1].click();
  h.byLabel("Delete").click();
  assert.equal(h.doc.activeElement.textContent,"c.exe");
  assert.equal(h.doc.activeElement,list.querySelector(".selected"));
  list.children[2].dispatch("keydown",{key:"Delete"});
  assert.equal(h.doc.activeElement.textContent,"c.exe");
  list.children[1].dispatch("dblclick");
  assert.equal(h.doc.activeElement.value,"c.exe");
  list.children[0].dispatch("keydown",{key:"F2"});
  assert.equal(h.doc.activeElement.value,"a.exe");
  assert.equal(h.doc.activeElement.selectionEnd,5);
});

test("moving a rule to the input keeps global settings intact until confirmation",async ()=>{
  const h=harness("settings","awg",{language:"en",global:true,rules:{apps:["a.exe","b.exe","c.exe"]}});
  await h.settle();
  h.window.wtEvent("open",{section:"network"}); await h.settle();
  const list=h.doc.querySelector(".rule-list");
  const input=h.doc.querySelectorAll(".field-row").find(row=>row.querySelector("input")?.getAttribute("placeholder")==="app.exe").querySelector("input");
  list.children[1].dispatch("dblclick");
  assert.deepEqual(list.children.map(c=>c.textContent),["a.exe","c.exe"]);
  assert.ok(!list.querySelector(".selected"));
  input.value="replacement.exe"; input.dispatch("input");
  await new Promise(resolve=>setTimeout(resolve,420)); await h.settle();
  assert.deepEqual(h.state.settings.rules.apps,["a.exe","b.exe","c.exe"]);
  assert.ok(!h.calls.some(([m])=>m==="settings"));
  input.dispatch("keydown",{key:"Escape"});
  assert.equal(input.value,"");
  assert.deepEqual(list.children.map(c=>c.textContent),["a.exe","b.exe","c.exe"]);
  list.children[1].dispatch("keydown",{key:"F2"});
  assert.equal(input.value,"b.exe");
  assert.deepEqual(list.children.map(c=>c.textContent),["a.exe","c.exe"]);
  input.value="replacement.exe"; h.byLabel("Add").click();
  assert.deepEqual(list.children.map(c=>c.textContent),["a.exe","replacement.exe","c.exe"]);
  await new Promise(resolve=>setTimeout(resolve,420)); await h.settle();
  assert.deepEqual(h.state.settings.rules.apps,["a.exe","replacement.exe","c.exe"]);
});

test("editing a rule leaves duplicates and neighboring rows intact when moving or deleting",async ()=>{
  const h=harness("settings","awg",{language:"en",global:true,rules:{apps:["a.exe","b.exe","c.exe"]}});
  await h.settle(); h.window.wtEvent("open",{section:"network"}); await h.settle();
  const list=h.doc.querySelector(".rule-list");
  const input=h.doc.querySelectorAll(".field-row").find(row=>row.querySelector("input")?.getAttribute("placeholder")==="app.exe").querySelector("input");
  list.children[1].dispatch("dblclick");
  input.value="a.exe"; input.dispatch("keydown",{key:"Enter"});
  assert.deepEqual(list.children.map(c=>c.textContent),["a.exe","c.exe"]);
  list.children[1].click(); h.byLabel("Move up").click();
  input.value="new.exe"; input.dispatch("keydown",{key:"Enter"});
  assert.deepEqual(list.children.map(c=>c.textContent),["c.exe","new.exe","a.exe"]);
  list.children[1].dispatch("dblclick"); list.children[0].dispatch("keydown",{key:"Delete"});
  assert.equal(input.value,"new.exe");
  input.dispatch("keydown",{key:"Escape"});
  assert.deepEqual(list.children.map(c=>c.textContent),["new.exe","a.exe"]);
});

test("the profile selector opens on the selected row and returns keyboard focus after selection",async ()=>{
  const h=harness("main","wg",{language:"en"}); await h.settle();
  h.state.profiles.push({id:"two",name:"Second",kind:"wg",state:"off"});
  h.state.selected="two";
  const original=h.window.wt;
  h.window.wt=(method,params)=>{
    if (method==="select") h.state.selected=params.id;
    return original(method,params);
  };
  h.intervals[0](); await h.settle();
  const key=key=>h.doc.documentElement.dispatch("keydown",{key,target:h.doc.activeElement});
  h.doc.querySelector(".select-trigger").focus(); key("ArrowDown");
  assert.equal(h.doc.activeElement.getAttribute("aria-selected"),"true");
  key("ArrowUp"); assert.match(h.doc.activeElement.textContent,/Example/);
  Object.assign(h.state.profiles[1],{state:"connected",active:true});
  h.state.profiles.reverse();
  h.intervals[0](); await h.settle();
  assert.ok(h.doc.activeElement.isConnected);
  assert.match(h.doc.activeElement.textContent,/Example/);
  h.doc.activeElement.click(); await h.settle();
  assert.equal(h.state.selected,"one");
  assert.ok(h.doc.activeElement===h.doc.querySelector(".select-trigger"));
  key("ArrowDown"); key("Escape");
  assert.ok(h.doc.activeElement===h.doc.querySelector(".select-trigger"));
  assert.equal(h.doc.activeElement.getAttribute("aria-expanded"),"false");
});

test("quick panel choices can return to the original profile before the first reply",async ()=>{
  for (const multiConnect of [false,true]) {
    const h=harness("main","wg",{language:"en",multiConnect}); await h.settle();
    h.state.profiles.push({id:"two",name:"Second",kind:"wg",state:"off"});
    h.intervals[0](); await h.settle();
    const original=h.window.wt, sent=[];
    let release;
    h.window.wt=async(method,params)=>{
      if (method==="select") {
        sent.push(params.id);
        if (params.id==="two") await new Promise(resolve=>{release=resolve;});
        h.state.selected=params.id;
      }
      return original(method,params);
    };
    for (const index of [1,0]) {
      h.doc.querySelector(".select-trigger").click();
      h.doc.querySelector(".dropdown").children[index].click(); await h.settle();
      assert.equal(h.doc.querySelector(".dropdown"),null);
    }
    assert.deepEqual(sent,["two"]);
    release(); await h.settle();
    assert.deepEqual(sent,["two","one"]);
    assert.equal(h.state.selected,"one");
  }
});

test("single profile switch honors confirmation, multi-connect selection stays independent",async ()=>{
  for(const multiConnect of [false,true]){
    const h=harness("main","wg",{language:"en",multiConnect,confirmDisconnect:true});
    Object.assign(h.state.profiles[0],{state:"connected",active:true});
    h.state.profiles.push({id:"two",name:"Second",kind:"wg",state:"off"});
    await h.settle(); h.intervals[0](); await h.settle();
    assert.equal(!!h.doc.querySelector(".active-count"),multiConnect);
    const choose=async ()=>{
      h.doc.querySelector(".select-trigger").click();
      h.doc.querySelector(".dropdown").children[1].click(); await h.settle();
    };
    if (!multiConnect) {
      await choose(); h.byText("Cancel").click(); await h.settle();
      assert.ok(!h.calls.some(([m])=>m==="select"));
    }
    await choose();
    if (!multiConnect) {h.byText("Yes").click(); await h.settle();}
    assert.deepEqual(h.calls.filter(([m])=>["start","stop","select"].includes(m)),[["select",{id:"two"}]]);
  }
});

test("tray exit waits for overlapping mode and privacy writes without opening Preferences",async ()=>{
  const h=harness("settings","awg",{language:"en",multiConnect:false,hideExternalIP:false});
  await h.settle();
  const original=h.window.wt, writes=[];
  h.window.wt=async (method,params)=>{
    if (method==="settings") await new Promise(resolve=>writes.push(resolve));
    return original(method,params);
  };
  const enable=async (section,name)=>{
    h.window.wtEvent("open",{section}); await h.settle();
    const option=h.doc.querySelectorAll(".check").find(c=>c.textContent===name).querySelector("input");
    option.checked=true; option.dispatch("change");
  };
  await enable("general","Allow multiple connections");
  assert.equal(writes.length,1);
  await enable("advanced","Hide external IP and location");
  let closed=false;
  const exit=h.window.wtConfirmClose().then(ok=>{closed=ok;});
  await h.settle();
  assert.equal(closed,false);
  assert.equal(writes.length,1);
  writes[0](); await h.settle();
  assert.equal(writes.length,2);
  assert.equal(closed,false);
  writes[1](); await exit;
  assert.ok(closed && h.state.settings.multiConnect && h.state.settings.hideExternalIP);
  const [first,second]=h.calls.filter(([m])=>m==="settings").map(([,p])=>p);
  assert.equal(first.settingsBase.multiConnect,false);
  assert.deepEqual(second.settingsBase,first.settings);
  assert.ok(!h.calls.some(([m,p])=>m==="window" && p.action==="show"));
});

test("external IP tracks the selected connection and is removed when hidden",async ()=>{
  const h=harness("main","awg",{language:"en"});
  const p=h.state.profiles[0];
  const tick=async ()=>{h.intervals[0](); await h.settle();};
  await h.settle();
  Object.assign(p,{state:"connected",active:true}); await tick();
  const line=()=>h.doc.querySelector("#external-ip");
  assert.match(line().textContent,/Checking/);
  p.externalIP={address:"2001:db8::8",country:"NL",city:"Amsterdam"}; await tick();
  assert.equal(line().textContent,"2001:db8::8 (NL, Amsterdam)");
  assert.ok(line().children[0].matches(".country-flag"));
  assert.deepEqual(h.calls.filter(([m])=>m==="countryFlag"),[["countryFlag",{text:"NL"}]]);
  h.state.settings.hideExternalIP=true; await tick();
  assert.ok(line().hidden); assert.equal(line().textContent,"");
  h.state.settings.hideExternalIP=false; p.externalIP={address:""}; await tick();
  assert.match(line().textContent,/unavailable/);
  p.externalIP={address:"203.0.113.42"}; await tick();
  assert.equal(line().textContent,"203.0.113.42");
  assert.equal(line().querySelector(".country-flag"),null);
  p.state="ready"; await tick();
  assert.ok(line().hidden);
});

test("country flags retry a failed bridge request and discard failed cache entries",async ()=>{
  const h=harness("main","awg",{language:"en"});
  const original=h.window.wt;
  let attempts=0;
  h.window.wt=async (method,params)=>{
    if (method==="countryFlag") {
      attempts++;
      if (attempts===1) throw new Error("bridge busy");
      return "data:image/svg+xml;base64,QQ==";
    }
    return original(method,params);
  };
  await h.settle();
  const p=h.state.profiles[0];
  Object.assign(p,{state:"connected",active:true,externalIP:{address:"192.0.2.1",country:"NL"}});
  h.intervals[0](); await h.settle();
  assert.equal(attempts,1);
  h.intervals[0](); await h.settle();
  assert.equal(attempts,2);
  const flag=h.doc.querySelector(".country-flag");
  assert.equal(flag.src,"data:image/svg+xml;base64,QQ==");
  assert.equal(flag.hidden,false);
});

test("mismatched builds offer maintenance instead of connection controls",async ()=>{
  for (const mode of ["main","settings"]) {
    const h=harness(mode,"wg",{language:"en"});
    await h.settle();
    Object.assign(h.state,{online:false,serviceMismatch:true,profiles:[],selected:""});
    Object.assign(h.maintenance.service,{mode:"portable",status:"running",mismatch:true,action:"upgrade",
      service:"0.2.0",clientHash:"a".repeat(64),installedHash:"b".repeat(64)});
    h.intervals[0](); await h.settle();
    assert.match(h.doc.querySelector("#app").textContent,/builds differ/);
    assert.equal(h.doc.querySelector(".power"),null);
    assert.equal(h.doc.querySelector(".select-trigger"),null);
    if (mode==="main") {
      h.byText("Configure service").click(); await h.settle();
      assert.ok(h.calls.some(([m,p])=>m==="openSettings" && p.section==="service"));
    } else {
      assert.match(h.doc.querySelector("#maintenance").textContent,/aaaaaaaaaaaa.*bbbbbbbbbbbb/);
      h.byText("Update service").click(); await h.settle();
      h.byText("Cancel").click(); await h.settle();
      assert.ok(!h.calls.some(([m])=>m==="manageService"));
      h.state.serviceMismatch=false; h.state.online=true;
      h.intervals[0](); await h.settle();
      assert.ok(h.byText("Profiles"));
    }
  }
});

test("losing the service clears stale connected cards and rereads details on recovery",async ()=>{
  const h=harness("settings","awg",{language:"en"}); await h.settle();
  const tick=async()=>{h.intervals[0](); await h.settle();};
  const profile=h.state.profiles[0];
  Object.assign(profile,{state:"connected",active:true}); await tick();
  assert.equal(h.doc.querySelector(".status-chip").textContent,"Connected");
  Object.assign(h.state,{online:false,selected:"",profiles:[]}); await tick();
  assert.ok(!h.doc.querySelector(".card-title") && h.byLabel("Export").disabled);
  h.profile.fields.DNS="192.0.2.53";
  Object.assign(profile,{state:"off",active:false});
  Object.assign(h.state,{online:true,selected:"one",profiles:[profile]}); await tick();
  assert.match(h.doc.querySelector("#profile-details").textContent,/192\.0\.2\.53/);
  assert.ok(!h.byLabel("Export").disabled);
});

test("offline panel links to the service page, with setup controls locked",async ()=>{
  const panel=harness("main","awg",{language:"en"});
  panel.state.online=false; await panel.settle(); panel.intervals[0]();await panel.settle();
  panel.byText("Configure service").dispatch("click"); await panel.settle();
  assert.ok(panel.calls.some(([m,p])=>m==="openSettings" && p.section==="service"));
  const h=harness("settings","awg",{language:"en"});
  await h.settle(); h.window.wtEvent("open",{section:"service"});await h.settle();
  h.byText("Install service").dispatch("click");await h.settle();
  assert.ok(h.calls.some(([m,p])=>m==="manageService"&&p.action==="install"));
  Object.assign(h.maintenance.service,{mode:"setup",managed:true,removable:true});
  h.window.wtEvent("open",{section:"service"});await h.settle();
  assert.ok(!h.byText("Install service")&&!h.byText("Remove service"));
  assert.match(h.doc.querySelector("#maintenance").textContent,/Setup manages/);
});

test("service errors keep the translated reason when the profile store also fails",async ()=>{
  for (const [language, install, cancelled] of [
    ["ru","Установить службу","Операция отменена."],
    ["en","Install service","Operation cancelled."]
  ]) {
    const h=harness("settings","awg",{language});
    await h.settle(); h.window.wtEvent("open",{section:"service"}); await h.settle();
    const original=h.window.wt;
    h.window.wt=async(method,params)=>{
      if (method==="manageService") throw new Error("cancelled\nSynthetic store failure");
      return original(method,params);
    };
    h.byText(install).click(); await h.settle();
    assert.equal(h.doc.querySelector("#toast").textContent,cancelled+"\nSynthetic store failure");
  }
});

test("advanced owns update preferences and About offers the right release action",async ()=>{
  for(const mode of ["portable","setup"]){
    const h=harness("settings","awg",{language:"en"});
    h.maintenance.service.mode=mode; await h.settle();
    h.window.wtEvent("open",{section:"advanced"});await h.settle();
    let panel=h.doc.querySelector("#maintenance");
    const channel=panel.querySelector("select");
    channel.value="beta";channel.dispatch("change");await h.settle();
    assert.deepEqual(h.calls.find(([m])=>m==="updateOptions")[1],{channel:"beta",interval:"daily",notify:true,vpn:false,vpnProfile:""});
    h.window.wtEvent("open",{section:"about"});await h.settle();
    assert.equal(h.doc.querySelectorAll("select").length,0);
    h.byText("Check for updates").dispatch("click");await h.settle();
    h.byText("What’s new").dispatch("click");await h.settle();
    assert.equal(h.doc.querySelector(".release-notes").textContent,"<b>plain text</b>");
    h.doc.querySelector(".dialog").querySelector("button").dispatch("click");await h.settle();
    if(mode==="portable"){
      assert.ok(!h.byText("Download and install"));
      h.byText("Open release on GitHub").dispatch("click");await h.settle();
      assert.ok(h.calls.some(([m])=>m==="openRelease"));
      assert.ok(!h.calls.some(([m])=>m==="installUpdate"));
    }else{
      h.byText("Open release on GitHub").dispatch("click");await h.settle();
      assert.ok(h.calls.some(([m])=>m==="openRelease"));
      h.byText("Download and install").dispatch("click");await h.settle();
      assert.ok(!h.calls.some(([m])=>m==="installUpdate"));
      h.byText("Yes").dispatch("click");await h.settle();
      assert.ok(h.calls.some(([m])=>m==="installUpdate"));
    }
    h.byText("Skip this version").dispatch("click");await h.settle();
    assert.ok(!h.byText("Skip this version"));
  }
});

test("VPN update preferences preserve profile IDs and display literal profile names",async ()=>{
  for (const language of ["en","ru"]) {
    const h=harness("settings","awg",{language,multiConnect:true});
    h.state.profiles.push({id:"two",name:"stable",kind:"xray",liveKind:"wg",state:"connected",active:true});
    await h.settle(); h.intervals[0](); await h.settle();
    h.window.wtEvent("open",{section:"advanced"}); await h.settle();
    const panel=()=>h.doc.querySelector("#maintenance");
    const vpn=()=>panel().querySelectorAll("input")[1];
    assert.equal(panel().querySelectorAll("select").length,2);
    assert.equal(!!vpn().checked,false);
    vpn().checked=true; vpn().dispatch("change"); await h.settle();
    const profile=panel().querySelectorAll("select")[2];
    assert.equal(profile.children[0].textContent,language==="ru"?"Автоматически":"Automatic");
    assert.equal(profile.children[2].textContent,"stable · WG");
    profile.value="two"; profile.dispatch("change"); await h.settle();
    const channel=panel().querySelector("select");
    channel.value="beta"; channel.dispatch("change"); await h.settle();
    assert.deepEqual(h.calls.filter(([m])=>m==="updateOptions").at(-1)[1],
      {channel:"beta",interval:"daily",notify:true,vpn:true,vpnProfile:"two"});
    h.state.profiles.pop();
    h.intervals[0](); await h.settle();
    h.window.wtEvent("update"); await h.settle();
    assert.equal(panel().querySelectorAll("select")[2].children.at(-1).textContent,
      language==="ru"?"Профиль недоступен":"Profile unavailable");
  }
});

test("cached Setup download waits for VPN options and stops if they fail during confirmation",async ()=>{
  for (const fail of [false,true]) {
    const h=harness("settings","awg",{language:"en"});
    h.maintenance.service.mode="setup";
    Object.assign(h.maintenance.updates,{signed:true,available:"1.2.3",phase:"available"});
    await h.settle();
    h.byText("Advanced").click(); await h.settle();
    const original=h.window.wt;
    let finish;
    h.window.wt=async(method,params)=>{
      if (method==="updateOptions") await new Promise((resolve,reject)=>{
        finish=()=>fail ? reject(new Error("synthetic VPN write failure")) : resolve();
      });
      return original(method,params);
    };
    const vpn=h.doc.querySelector("#maintenance").querySelectorAll("input")[1];
    vpn.checked=true; vpn.dispatch("change"); await h.settle();
    h.byText("About").click(); await h.settle();
    h.byText("Download and install").click(); await h.settle();
    const actions=()=>h.calls.map(([method])=>method).filter(m=>m==="updateOptions" || m==="installUpdate");
    if (fail) {
      finish(); await h.settle();
      h.byText("Yes").click(); await h.settle();
      assert.deepEqual(actions(),[]);
      assert.match(h.doc.querySelector("#toast").textContent,/synthetic VPN write failure/);
    } else {
      h.byText("Yes").click(); await h.settle();
      assert.deepEqual(actions(),[]);
      finish(); await h.settle();
      assert.deepEqual(actions(),["updateOptions","installUpdate"]);
      assert.equal(h.maintenance.updates.vpn,true);
      h.byText("Advanced").click(); await h.settle();
      assert.equal(h.doc.querySelector(".update-vpn-profile"),null);
    }
  }
});

test("quick changes to the update channel, interval and tray preference survive a check",async ()=>{
  const h=harness("settings","awg",{language:"en"});
  await h.settle();
  h.window.wtEvent("open",{section:"advanced"});await h.settle();
  const panel=h.doc.querySelector("#maintenance");
  const [channel,interval]=panel.querySelectorAll("select");
  const notify=panel.querySelector("input");
  channel.value="beta";channel.dispatch("change");
  interval.value="weekly";interval.dispatch("change");
  notify.checked=false;notify.dispatch("change");
  h.byText("Check for updates").dispatch("click");
  await h.settle();
  const calls=h.calls.filter(([m])=>m==="updateOptions"||m==="checkUpdate");
  assert.deepEqual(calls.map(([m])=>m),["updateOptions","updateOptions","updateOptions","checkUpdate"]);
  assert.deepEqual(calls[2][1],{channel:"beta",interval:"weekly",notify:false,vpn:false,vpnProfile:""});
});

test("update options wait for saved values before accepting the first edit",async ()=>{
  const h=harness("settings","awg",{language:"en"}); await h.settle();
  Object.assign(h.maintenance.updates,{channel:"beta",interval:"never"});
  const original=h.window.wt;
  let release;
  h.window.wt=async(method,params)=>{
    if (method==="maintenance" && !release) await new Promise(resolve=>{release=resolve;});
    return original(method,params);
  };
  h.byText("Advanced").click(); await h.settle();
  const controls=()=>h.doc.querySelector("#maintenance").querySelectorAll("select,input");
  assert.equal(controls().length,4);
  assert.ok(controls().every(el=>el.disabled));
  release(); await h.settle();
  assert.ok(controls().every(el=>!el.disabled));
  const notify=h.doc.querySelector("#maintenance").querySelector("input");
  notify.checked=false; notify.dispatch("change"); await h.settle();
  assert.deepEqual(h.calls.find(([m])=>m==="updateOptions")[1],{channel:"beta",interval:"never",notify:false,vpn:false,vpnProfile:""});
});

test("overlapping maintenance polls cannot undo an accepted update option",async ()=>{
  const h=harness("settings","awg",{language:"en"}); await h.settle();
  h.byText("Advanced").click(); await h.settle();
  const original=h.window.wt, polls=[];
  h.window.wt=(method,params)=>{
    const reply=original(method,params);
    if (method==="maintenance" && polls.length<2)
      return new Promise(resolve=>polls.push(()=>resolve(reply)));
    return reply;
  };
  const [channel,interval]=h.doc.querySelector("#maintenance").querySelectorAll("select");
  channel.value="beta"; channel.dispatch("change");
  interval.value="weekly"; interval.dispatch("change");
  await h.settle();
  h.window.wtEvent("update"); await h.settle();
  assert.equal(polls.length,2);
  polls[0](); await h.settle();
  polls[1](); await h.settle();
  const writes=h.calls.filter(([m])=>m==="updateOptions");
  assert.equal(writes.length,2);
  assert.deepEqual(writes[1][1],{channel:"beta",interval:"weekly",notify:true,vpn:false,vpnProfile:""});
  assert.equal(h.doc.querySelector("#maintenance").querySelector("select").value,"beta");
});

test("tray exit waits for queued update options and later edits to general settings",async ()=>{
  const h=harness("settings","awg",{language:"en"}); await h.settle();
  h.byText("Advanced").click(); await h.settle();
  const original=h.window.wt, writes=[];
  h.window.wt=async(method,params)=>{
    if (method==="updateOptions") await new Promise(resolve=>writes.push(resolve));
    return original(method,params);
  };
  const [channel,interval]=h.doc.querySelector("#maintenance").querySelectorAll("select");
  channel.value="beta"; channel.dispatch("change"); await h.settle();
  let exited=false;
  const close=h.window.wtConfirmClose().then(ok=>{exited=ok;}); await h.settle();
  assert.equal(exited,false);
  interval.value="weekly"; interval.dispatch("change");
  h.byText("General").click(); await h.settle();
  const notifications=h.doc.querySelectorAll(".check").find(el=>el.textContent==="Tray notifications").querySelector("input");
  notifications.checked=false; notifications.dispatch("change");
  writes[0](); await h.settle();
  assert.equal(exited,false);
  writes[1](); await close;
  assert.equal(exited,true);
  assert.equal(h.maintenance.updates.channel,"beta");
  assert.equal(h.maintenance.updates.interval,"weekly");
  assert.equal(h.state.settings.notifications,false);
});

test("failed update-option writes restore the control and leave exit available for retry",async ()=>{
  const h=harness("settings","awg",{language:"en"}); await h.settle();
  h.byText("Advanced").click(); await h.settle();
  const original=h.window.wt;
  let fail;
  h.window.wt=(method,params)=>method==="updateOptions" ? new Promise((_,reject)=>{fail=reject;}) : original(method,params);
  const channel=h.doc.querySelector("#maintenance").querySelector("select");
  channel.value="beta"; channel.dispatch("change"); await h.settle();
  const close=h.window.wtConfirmClose(); await h.settle();
  fail(new Error("synthetic write failure"));
  assert.equal(await close,false);
  assert.equal(h.doc.querySelector("#maintenance").querySelector("select").value,"stable");
  assert.match(h.doc.querySelector("#toast").textContent,/synthetic write failure/);
  assert.equal(await h.window.wtConfirmClose(),true);
});

test("tray exit reports a cancelled option even when the next queued write succeeds",async ()=>{
  const h=harness("settings","awg",{language:"en"}); await h.settle();
  h.byText("Advanced").click(); await h.settle();
  const original=h.window.wt, writes=[];
  h.window.wt=async(method,params)=>{
    if (method==="updateOptions" && writes.length<2)
      await new Promise((resolve,reject)=>writes.push({params,resolve,reject}));
    return original(method,params);
  };
  const controls=()=>h.doc.querySelector("#maintenance").querySelectorAll("select");
  const [channel,interval]=controls();
  channel.value="beta"; channel.dispatch("change");
  interval.value="weekly"; interval.dispatch("change"); await h.settle();
  assert.equal(writes.length,1);
  h.window.wtEvent("close"); await h.settle();
  let decision;
  const close=h.window.wtConfirmClose().then(ok=>{decision=ok;}); await h.settle();
  writes[0].reject(new Error("cancelled")); await h.settle();
  assert.equal(decision,undefined);
  assert.equal(writes[1].params.channel,"stable");
  writes[1].resolve(); await close;
  assert.equal(decision,false);
  assert.ok(h.calls.some(([m,p])=>m==="window" && p.action==="show"));
  assert.match(h.doc.querySelector("#toast").textContent,/Operation cancelled/);
  assert.deepEqual(controls().map(el=>el.value),["stable","weekly"]);
  const retry=controls()[0];
  retry.value="beta"; retry.dispatch("change"); await h.settle();
  assert.equal(h.maintenance.updates.channel,"beta");
  assert.equal(h.maintenance.updates.interval,"weekly");
  assert.equal(await h.window.wtConfirmClose(),true);
});

test("only captions for documented topics trigger help in either language",async () => {
  const catalog=Object.fromEntries(Object.keys(strings.en).filter(k=>k.startsWith("help."))
    .map(k=>[k.slice(5),{ru:strings.ru[k],en:strings.en[k]}]));
  for (const key of ["text","show","active","send","totalReceived","theme","language","name","confirmDelete"])
    assert.ok(!Object.hasOwn(catalog,key),key);
  for (const [key,entry] of Object.entries(catalog)) {
    assert.match(entry.ru,/[а-яё]/i,key);
    assert.match(entry.en,/[a-z]/i,key);
    assert.doesNotMatch(entry.en,/[а-яё]/i,key);
  }
  for (const language of ["ru","en"]) {
    const seen=new Set();
    function checkHelp(h) {
      const {doc}=h;
      assert.equal(doc.querySelectorAll("[title]").length,0,"native tooltips bypass the hover rules");
      for (const el of doc.querySelectorAll("input,textarea,select,button,b,.server,.profile-name,.rule-list,.rule-preview,.editor"))
        assert.equal(el.closest("[data-help]"),null,el.id || el.tagName);
      for (const el of doc.querySelectorAll("[data-help]")) {
        const key=el.getAttribute("data-help");
        assert.ok(["LABEL","SPAN","STRONG"].includes(el.tagName),key);
        assert.ok(catalog[key],key);
        const id="help-"+key;
        const tip=doc.querySelector("#"+id);
        assert.equal(tip.getAttribute("role"),"tooltip");
        assert.equal(tip.textContent,catalog[key][language]);
        assert.ok(tip.hidden);
        seen.add(key);
        if (el.getAttribute("for")) assert.equal(doc.querySelector("#"+el.getAttribute("for")).getAttribute("aria-describedby"),id);
      }
      for (const el of doc.querySelectorAll("[aria-describedby]")) {
        const id=el.getAttribute("aria-describedby");
        assert.ok(doc.querySelectorAll("[data-help]").some(n=>"help-"+n.getAttribute("data-help")===id),id);
      }
      assert.ok(!doc.querySelectorAll("button,label,span").some(n=>n.textContent.trim()==="?"));
    }
    for (const [kind,Protocol,Security,Network] of [
      ["wg"],["awg"],["socks5"],["xray","vless","reality","ws"],["xray","vmess","tls","grpc"],
      ["xray","trojan","tls","xhttp"],["xray","vless","tls","splithttp"],["xray","shadowsocks"],["xray","socks"]
    ]) {
      const h=harness("settings",kind,{language});
      if (Protocol) h.profile.fields={Protocol,Security,Network};
      await h.settle();
      checkHelp(h);
      h.byText(language==="ru"?"Изменить":"Edit").dispatch("click"); await h.settle();
      const count=h.doc.querySelector(".subtabs").children.length;
      for (let i=0;i<count;i++) {
        h.doc.querySelector(".subtabs").children[i].dispatch("click");
        for (const group of h.doc.querySelectorAll(".dpi-card")) group.querySelector("button").dispatch("click");
        checkHelp(h);
      }
      h.byText(language==="ru"?"Изменить текст":"Edit text").dispatch("click"); await h.settle();
      checkHelp(h);
      assert.equal(h.doc.querySelector(".editor").getAttribute("aria-describedby"),null);
    }
    const prefs=harness("settings","awg",{language,global:true,startup:"selected",multiConnect:true});
    prefs.maintenance.updates.vpn=true;
    await prefs.settle();
    for (const section of ["general","security","advanced","logs","network"]) {
      prefs.window.wtEvent("open",{section}); await prefs.settle();
      checkHelp(prefs);
    }
    prefs.doc.querySelector(".rule-tools").querySelectorAll("button")[2].dispatch("click"); await prefs.settle();
    checkHelp(prefs);
    for (const kind of ["awg","socks5"]) {
      for (const mode of ["main","settings"]) {
        const h=harness(mode,kind,{language}); await h.settle();
        Object.assign(h.state.profiles[0],{active:true,state:"connected",hasScripts:true,changed:true,
          savedEndpoint:"192.0.2.2:443",tunnelMtu:1400,tcpMss:1448,udpPayload:1462});
        h.intervals[0](); await h.settle();
        checkHelp(h);
        if (mode==="settings") {
          h.window.wtEvent("open",{section:"profiles",create:true}); await h.settle();
          checkHelp(h);
        }
      }
    }
    assert.deepEqual(Object.keys(catalog).filter(key=>!seen.has(key)),[],"unreachable help topics");
  }
});

test("packet sizes distinguish saved settings, live protocol and missing measurements",async () => {
  const h=harness("settings","awg"); await h.settle();
  const sizes=()=>h.doc.querySelector("#packet-sizes").textContent;
  assert.equal(sizes(),"MTUАвтоматически");
  const p=h.state.profiles[0];
  Object.assign(p,{state:"connected",active:true,tunnelMtu:1400});
  h.intervals[0](); await h.settle();
  assert.equal(sizes(),"MTUАвтоматически · 1400 Б");
  const saved=harness("settings","wg");
  saved.profile.fields.MTU="1340"; await saved.settle();
  Object.assign(saved.state.profiles[0],{state:"connected",active:true,changed:true,liveKind:"awg",tunnelMtu:1380});
  saved.intervals[0](); await saved.settle();
  assert.equal(saved.doc.querySelector("#packet-sizes").textContent,"MTU1340MTU сеанса1380 Б");
  const proxy=harness("settings","xray",{language:"en"});
  await proxy.settle();
  proxy.state.revision="session";
  const summary=proxy.state.profiles[0];
  Object.assign(summary,{state:"connected",active:true});
  proxy.intervals[0](); await proxy.settle();
  const group=proxy.doc.querySelector("#packet-sizes");
  assert.equal(group.textContent,"");
  proxy.window.wt=async()=>({revision:"session",updates:[{...summary,tcpMss:1448,udpPayload:1462}]});
  proxy.intervals[0](); await proxy.settle();
  assert.equal(proxy.doc.querySelector("#packet-sizes"),group);
  assert.equal(group.textContent,"TCP MSS1448 BUDP payload1462 B");
});

test("main selects and starts a profile without contacting a probe",async () => {
  const h=harness("main"); await h.settle();
  const power=h.doc.querySelector(".power"); assert.ok(power);
  power.dispatch("click"); await h.settle();
  assert.ok(h.calls.some(([m,p]) => m === "start" && p.id === "one"));
  assert.ok(h.doc.querySelector(".power").className.includes("on"));
  assert.match(h.doc.querySelector(".power").className,/pending/);
  assert.ok(h.calls.every(([m]) => ["state","start"].includes(m)));
});

test("compact updates preserve the selected controls, actual policy, and idle measurements",async () => {
  const h=harness("main"); await h.settle();
  const p=h.state.profiles[0];
  h.state.revision="first";
  Object.assign(p,{state:"connected",active:true,local:false,global:true,changed:true,kind:"xray",liveKind:"awg",rttMs:34,recentCount:0,recentTotal:100,txRate:128,rxRate:0});
  h.intervals[0](); await h.settle();
  const power=h.doc.querySelector(".power"),loss=h.doc.querySelector("#stat-loss");
  const tx=h.doc.querySelector("#stat-send").parentElement,rx=h.doc.querySelector("#stat-receive").parentElement;
  assert.match(tx.className,/moving/);
  assert.doesNotMatch(rx.className,/moving/);
  assert.equal(loss.textContent,"0%");
  assert.match(h.doc.querySelector(".split-line").textContent,/глобаль/i);
  assert.match(loss.parentElement.textContent,/Потери/);
  const wt=h.window.wt;
  h.window.wt=async(method,params) => {
    if(method==="state" && params.revision==="first") return {revision:"first",updates:[{...p,recentCount:21,recentTotal:10000,txRate:0,rxRate:1024}]};
    return wt(method,params);
  };
  h.intervals[0](); await h.settle();
  assert.equal(h.doc.querySelector(".power"),power);
  assert.doesNotMatch(tx.className,/moving/);
  assert.match(rx.className,/moving/);
  assert.equal(h.doc.querySelector("#stat-loss"),loss);
  assert.equal(loss.textContent,"0,21%");
  assert.equal(h.doc.querySelector("#stat-ping").textContent,"34 мс");
});

test("settings opens the profile editor and polling preserves an in-progress edit",async () => {
  const h=harness("settings"); await h.settle();
  h.byText("Изменить").dispatch("click"); await h.settle();
  assert.ok(h.calls.some(([m]) => m === "read"));
  const input=h.doc.querySelector("input"); assert.ok(input);
  input.value="Edited"; input.dispatch("input"); input.focus();
  h.intervals[0](); await h.settle();
  assert.equal(h.doc.activeElement,input);
  assert.equal(input.value,"Edited");
  h.byText("Сохранить и закрыть").dispatch("click"); await h.settle();
  const save=h.calls.find(([m]) => m === "save");
  assert.ok(save); assert.equal(save[1].profile.fields.Endpoint,"Edited"); assert.equal(save[1].mode,"form");
});

test("the gear reopens the panel selection even when preferences last showed a different profile",async () => {
  const panel=harness("main"), prefs=harness("settings");
  const second={id:"two",name:"Studio",kind:"wg",state:"off"};
  for (const h of [panel,prefs]) {
    Object.assign(h.state.profiles[0],{active:true,state:"connected"});
    h.state.profiles.push(second);
    await h.settle();
    h.intervals[0](); await h.settle();
  }
  const card=()=>prefs.doc.querySelector(".card-title").querySelector("h1").textContent;
  const open=async id=>{
    panel.state.selected=id;
    panel.intervals[0](); await panel.settle();
    panel.byLabel("Параметры").dispatch("click"); await panel.settle();
    const [method,data]=panel.calls.at(-1);
    assert.equal(method,"openSettings");
    assert.deepEqual(data,{section:"profiles",id});
    prefs.window.wtEvent("open",data); await prefs.settle();
  };
  assert.equal(card(),"Example");
  assert.equal(prefs.byText("Отключить"),undefined);
  await open("two");
  assert.equal(card(),"Studio");
  assert.equal(prefs.byText("Подключить"),undefined);
  prefs.doc.querySelector(".profile-row").dispatch("click"); await prefs.settle();
  prefs.intervals[0](); await prefs.settle();
  assert.equal(card(),"Example");
  await open("two");
  assert.equal(card(),"Studio");
  // Preferences has not polled since the panel imported and selected this profile.
  const third={id:"three",name:"Latest",kind:"wg",state:"off"};
  panel.state.profiles.push(third); prefs.state.profiles.push(third);
  await open("three");
  assert.equal(card(),"Latest");
  assert.ok(prefs.calls.some(([m,p])=>m==="read" && p.id==="three"));
  assert.ok(![...panel.calls,...prefs.calls].some(([m])=>["select","start","stop"].includes(m)));
});

test("Cancel keeps the current draft and Discard on close lets the gear switch profiles",async () => {
  const h=harness("settings"); await h.settle();
  h.byText("Изменить текст").dispatch("click"); await h.settle();
  const source=h.doc.querySelector(".editor");
  source.value+="# draft"; source.dispatch("input");
  h.state.profiles.push({id:"two",name:"Studio",kind:"wg",state:"off"});
  h.window.wtEvent("open",{section:"profiles",id:"two"}); await h.settle();
  h.byText("Отмена").dispatch("click"); await h.settle();
  assert.equal(h.doc.querySelector(".editor"),source);
  assert.match(source.value,/# draft/);
  h.byLabel("Закрыть").dispatch("click"); await h.settle();
  const prompt=h.doc.querySelector(".dialog");
  h.window.wtEvent("close"); await h.settle();
  assert.ok(prompt && h.doc.querySelector(".dialog")===prompt);
  h.byText("Отбросить").dispatch("click"); await h.settle();
  assert.ok(h.calls.some(([m,p])=>m==="window" && p.action==="close"));
  h.window.wtEvent("open",{section:"profiles",id:"two"}); await h.settle();
  assert.equal(h.doc.querySelector("#overlay").hidden,true);
  assert.equal(h.doc.querySelector(".card-title").querySelector("h1").textContent,"Studio");
  assert.ok(!h.calls.some(([m])=>m==="save"));
});

test("text highlighting keeps indentation, separators and unfinished lines intact",async () => {
  const h=harness("settings","awg",{language:"en"}); await h.settle();
  h.profile.source=["[Interface]","  DNS = 192.0.2.1","  - protocol: socks"," ".repeat(2048)+"unfinished","# comment"].join("\n");
  h.byText("Edit text").click(); await h.settle();
  assert.equal(h.doc.querySelector(".syntax").textContent,h.profile.source+"\n");
  assert.deepEqual(h.doc.querySelectorAll(".syntax-key").map(n=>n.textContent),["DNS =","protocol:"]);
});

test("documents with many short lines remain editable without syntax markup",async () => {
  const h=harness("settings","awg",{language:"en"}); await h.settle();
  h.profile.source="[Interface]\n"+"\n".repeat(32000)+"# last line";
  h.byText("Edit text").click(); await h.settle();
  assert.equal(h.doc.querySelector("textarea").value,h.profile.source);
  assert.ok(h.doc.querySelector(".code-wrap").matches(".plain"));
  assert.equal(h.doc.querySelector(".syntax").textContent,"");
});

test("the profile card and validation translate diagnostics without interpreting arguments",async () => {
  for (const language of ["en","ru"]) {
    const h=harness("settings","awg",{language:language==="en" ? "ru" : "en"});
    h.profile.warnings=[{code:"profileUnsupportedField",args:["$&%s","12"]}];
    await h.settle();
    h.state.settings.language=language;
    h.intervals[0](); await h.settle();
    const expected=language==="en" ? "Unsupported field in [$&%s] at line 12" :
      "Неподдерживаемое поле в секции [$&%s] в строке 12";
    assert.equal(h.doc.querySelector("details").querySelector("p").textContent,expected);
    h.byText(language==="en" ? "Edit text" : "Изменить текст").click(); await h.settle();
    h.byText(language==="en" ? "Validate" : "Проверить").click(); await h.settle();
    assert.equal(h.doc.querySelector(".release-notes").textContent,expected);
  }
});

test("validation shows all diagnostics as text without copying them back into the draft",async () => {
  const h=harness("settings","awg",{language:"en"}); await h.settle();
  h.profile.warnings=Array.from({length:500},(_,i)=>({text:"<b>Warning "+i+"</b>"}));
  h.byText("Edit text").click(); await h.settle();
  h.byText("Validate").click(); await h.settle();
  const messages=h.doc.querySelector(".release-notes");
  assert.equal(messages.textContent,h.profile.warnings.map(w=>w.text).join("\n\n"));
  assert.equal(messages.children.length,0);
  const input=h.calls.find(([m])=>m==="preview")[1].profile;
  assert.equal(input.source,h.profile.source);
  assert.equal(input.warnings,undefined);
});

test("late editor reads respect newer navigation and edits",async () => {
  const h=harness("settings","awg",{language:"en"}); await h.settle();
  const original=h.window.wt;
  const pending=[];
  h.window.wt=(method,params)=>method==="read" ? new Promise(resolve=>pending.push(resolve)) : original(method,params);
  h.byText("Edit").click(); await h.settle();
  h.byText("Edit text").click(); await h.settle();
  pending.pop()(structuredClone(h.profile)); await h.settle();
  const input=h.doc.querySelector(".editor");
  input.value+="# changed"; input.dispatch("input");
  pending.shift()(structuredClone(h.profile)); await h.settle();
  assert.ok(h.doc.querySelector(".editor")===input);
  h.doc.querySelector("#editor-reload").click(); await h.settle();
  input.value+=" again"; input.dispatch("input");
  pending.shift()(structuredClone(h.profile)); await h.settle();
  assert.ok(h.doc.querySelector(".editor")===input);
  assert.match(input.value,/changed again$/);
  assert.match(h.doc.querySelector("#toast").textContent,/draft changed/);
  h.doc.querySelector("#editor-reload").click(); await h.settle();
  pending.shift()(structuredClone(h.profile)); await h.settle();
  assert.equal(h.doc.querySelector(".editor").value,h.profile.source);
  assert.equal(h.doc.querySelector("#editor-save").disabled,true);
});

test("an editor read finishing after navigation leaves the new page open",async () => {
  const h=harness("settings","wg",{language:"en"}); await h.settle();
  const original=h.window.wt;
  let release;
  h.window.wt=(method,params)=>method==="read" ? new Promise(resolve=>{release=resolve;}) : original(method,params);
  h.byText("Edit").click(); await h.settle();
  h.byText("Network").click(); await h.settle();
  release(structuredClone(h.profile)); await h.settle();
  assert.ok(h.byText("Global rules"));
  assert.ok(!h.doc.querySelector("#editor-save"));
});

test("a late duplicate preserves a new editor and text typed after a discard decision",async () => {
  for (const alreadyEditing of [false,true]) {
    const h=harness("settings","awg",{language:"en"}); await h.settle();
    const original=h.window.wt;
    let release;
    h.window.wt=(method,params)=>method==="duplicate" ? new Promise(resolve=>{release=resolve;}) : original(method,params);
    if (alreadyEditing) {
      h.byText("Edit text").click(); await h.settle();
      const old=h.doc.querySelector(".editor");
      old.value+="# first"; old.dispatch("input");
    }
    h.byLabel("Duplicate").click(); await h.settle();
    if (alreadyEditing) h.byText("Discard").click();
    else h.byText("Edit text").click();
    await h.settle();
    const input=h.doc.querySelector(".editor");
    input.value+="# new text"; input.dispatch("input");
    h.state.profiles.push({...h.state.profiles[0],id:"two",name:"Copy"});
    release({id:"two"}); await h.settle();
    assert.ok(h.doc.querySelector(".editor")===input);
    assert.match(input.value,/# new text$/);
    assert.equal(h.doc.querySelector("#editor-save").disabled,false);
    assert.match(h.doc.querySelector("#profile-list").textContent,/Copy/);
  }
});

test("a new card dialog supersedes pending editor reads even when cancelled",async () => {
  const h=harness("settings","wg",{language:"en"}); await h.settle();
  const original=h.window.wt;
  let release;
  h.window.wt=(method,params)=>method==="read" ? new Promise(resolve=>{release=resolve;}) : original(method,params);
  for (const cancelFirst of [false,true]) {
    h.byText("Edit text").click(); await h.settle();
    h.byText("Rename").click(); await h.settle();
    if (cancelFirst) {h.byText("Cancel").click(); await h.settle();}
    release(structuredClone(h.profile)); await h.settle();
    assert.ok(h.doc.querySelector(".card-title") && !h.doc.querySelector(".editor"));
    if (!cancelFirst) {h.byText("Cancel").click(); await h.settle();}
  }
});

test("hidden pages unload after settings writes, preserving drafts and open decisions",async () => {
  const main=harness("main"); await main.settle();
  main.window.wtEvent("release",1); await main.settle();
  assert.deepEqual(main.calls.at(-1),["_release",{hideID:1}]);

  const h=harness("settings","awg",{language:"en"}); await h.settle();
  h.byText("General").click(); await h.settle();
  const input=h.doc.querySelectorAll(".check").find(el=>el.textContent==="Tray notifications").querySelector("input");
  input.checked=false; input.dispatch("change");
  h.window.wtEvent("release",2); await h.settle();
  assert.equal(h.state.settings.notifications,false);
  assert.deepEqual(h.calls.at(-1),["_release",{hideID:2}]);
  h.byText("Profiles").click(); await h.settle();
  h.byText("Edit text").click(); await h.settle();
  const editor=h.doc.querySelector(".editor");
  editor.value+="# changed"; editor.dispatch("input");
  h.window.wtEvent("release",3); await h.settle();
  assert.ok(editor.isConnected && editor.value.endsWith("# changed"));
  h.window.wtEvent("close"); await h.settle();
  h.window.wtEvent("release",4); await h.settle();
  assert.equal(h.calls.filter(([m])=>m==="_release").length,1);
  h.byText("Discard").click(); await h.settle();
  h.window.wtEvent("release",5); await h.settle();
  assert.deepEqual(h.calls.at(-1),["_release",{hideID:5}]);
});

test("tray exit checks text typed while an earlier settings write was finishing",async () => {
  const h=harness("settings","awg",{language:"en"}); await h.settle();
  const original=h.window.wt;
  let release;
  h.window.wt=async(method,params)=>{
    if (method==="settings") await new Promise(resolve=>{release=resolve;});
    return original(method,params);
  };
  h.byText("Advanced").click(); await h.settle();
  const hide=h.doc.querySelectorAll(".check").find(el=>el.textContent==="Hide external IP and location").querySelector("input");
  hide.checked=true; hide.dispatch("change");
  const exit=h.window.wtConfirmClose(); await h.settle();
  h.byText("Profiles").click(); await h.settle();
  h.byText("Edit text").click(); await h.settle();
  const input=h.doc.querySelector(".editor");
  input.value+="# changed"; input.dispatch("input");
  release(); await h.settle();
  assert.ok(h.doc.querySelector(".dialog") && h.byText("Discard"));
  h.byText("Cancel").click();
  assert.equal(await exit,false);
  assert.ok(input.isConnected && input.value.endsWith("# changed"));
});

test("exit locks Preferences until the host reports a failed disconnect",async () => {
  const h=harness("settings","awg",{language:"en"}); await h.settle();
  h.byText("Edit text").click(); await h.settle();
  const editor=h.doc.querySelector(".editor");
  assert.ok(await h.window.wtConfirmClose());
  assert.equal(h.doc.documentElement.inert,true);
  h.doc.documentElement.dispatch("keydown",{key:"s",ctrlKey:true});
  h.window.wtEvent("open",{section:"network"});
  h.window.wtEvent("close"); await h.settle();
  assert.ok(editor.isConnected && !h.calls.some(([m])=>m==="preview" || m==="save"));
  h.window.wtEvent("cancelExit"); await h.settle();
  assert.equal(h.doc.documentElement.inert,false);
  editor.value+="# changed"; editor.dispatch("input");
  const close=h.window.wtConfirmClose(); await h.settle();
  h.byText("Cancel").click();
  assert.equal(await close,false);
  assert.ok(!h.doc.documentElement.inert && editor.isConnected);
});

test("a language change keeps a saving editor locked until the operation completes",async () => {
  const h=harness("settings","awg",{language:"en"}); await h.settle();
  h.byText("Edit text").click(); await h.settle();
  const input=h.doc.querySelector(".editor");
  input.value+="# changed"; input.dispatch("input");
  const original=h.window.wt;
  let fail;
  h.window.wt=(method,params)=>method==="preview" ? new Promise((_,reject)=>{fail=reject;}) : original(method,params);
  h.byText("Save and close").click(); await h.settle();
  assert.ok(h.doc.querySelector("#profile-content").inert);
  h.state.settings.language="ru";
  h.intervals[0](); await h.settle();
  const live=h.doc.querySelector("#profile-content");
  assert.ok(!input.isConnected && live.inert);
  fail(new Error("synthetic validation failure")); await h.settle();
  h.doc.querySelector(".dialog").querySelector("button").click(); await h.settle();
  assert.ok(live.isConnected && !live.inert);
  assert.match(live.querySelector(".editor").value,/# changed$/);
  assert.equal(live.querySelector("#editor-save").disabled,false);
});

test("a late profile read cannot replace or stall the latest gear selection",async () => {
  const h=harness("settings"); await h.settle();
  h.state.profiles.push({id:"two",name:"Studio",kind:"wg",state:"off"});
  const original=h.window.wt;
  let release;
  h.window.wt=(method,params)=>{
    if (method==="read" && params.id==="two") return new Promise(resolve=>{release=resolve;});
    return original(method,params);
  };
  const open=async id=>{h.window.wtEvent("open",{section:"profiles",id}); await h.settle();};
  await open("two");
  await open("one");
  release({fields:{MTU:"1111"}}); await h.settle();
  assert.doesNotMatch(h.doc.querySelector("#profile-details").textContent,/1111/);
  h.window.wt=(method,params)=>method==="read" ? {fields:{MTU:"1333"}} : original(method,params);
  await open("two");
  assert.match(h.doc.querySelector("#profile-details").textContent,/1333/);
});

test("quality metrics distinguish zero, missing and TCP timeouts",async () => {
  const h=harness("main"); await h.settle();
  Object.assign(h.state.profiles[0],{state:"connected",active:true,quality:"handshake",rttMs:57.25,lossPercent:0,recentCount:0,recentTotal:500});
  h.intervals[0](); await h.settle();
  assert.equal(h.doc.querySelector("#stat-loss").textContent,"0%");
  assert.match(h.doc.querySelector("#stat-ping").textContent,/57,25|57\.25/);
  assert.ok(h.doc.querySelector("#stats").textContent.includes("Потери (вх.)"));
  h.state.profiles[0].rttMs=0.03; h.intervals[0](); await h.settle();
  assert.equal(h.doc.querySelector("#stat-ping").textContent,"<1 мс");
  Object.assign(h.state.profiles[0],{kind:"socks5",quality:"",rttMs:null,lossPercent:null});
  h.intervals[0](); await h.settle();
  assert.equal(h.doc.querySelector("#stat-loss").textContent,"—");
  assert.equal(h.doc.querySelector("#stat-ping").textContent,"—");
  assert.match(h.doc.querySelector("#stats").textContent,/Таймауты TCP/);
});

test("proxy Ping displays passive TCP samples on the main panel",async () => {
  for (const kind of ["socks5","xray"]) {
    const h=harness("main",kind,{language:"en"}); await h.settle();
    const p=h.state.profiles[0];
    const tick=async()=>{h.intervals[0](); await h.settle();};
    Object.assign(p,{state:"ready",active:true});
    await tick(); await tick();
    assert.equal(h.doc.querySelector("#stat-ping").textContent,"—");
    Object.assign(p,{state:"connected",quality:"tcp",rttMs:58.83,tcpTimeouts:4});
    await tick();
    const ping=h.doc.querySelector("#stat-ping");
    assert.match(ping.parentElement.textContent,/Ping/);
    assert.equal(ping.textContent,"58.83 ms");
    assert.match(statHelp(ping),/Windows/);
    assert.equal(h.doc.querySelector("#stat-loss").textContent,"4");
    p.rttMs=0.6;
    await tick();
    assert.equal(ping.textContent,"<1 ms");
    assert.ok(!h.calls.some(([m,r])=>m==="state" && (r.mode || r.id)));
    Object.assign(p,{active:false,state:"off"});
    await tick();
    assert.equal(h.doc.querySelector("#stats"),null);
    assert.ok(h.doc.querySelector(".power"));
  }
});

test("an active errored session can be stopped",async () => {
  const h=harness("main"); await h.settle();
  Object.assign(h.state.profiles[0],{state:"error",active:true});
  h.intervals[0](); await h.settle();
  h.doc.querySelector(".power").dispatch("click"); await h.settle();
  assert.ok(h.calls.some(([m]) => m === "stop"));
  assert.ok(!h.calls.some(([m]) => m === "start"));
});

test("log timestamps follow the current language on the same log page",async ()=>{
  const h=harness("settings","wg",{language:"en"}); await h.settle();
  const at=new Date(2026,1,13,14,30,15).getTime()/1000;
  h.state.logs=[{at,level:"info",message:"test"}];
  h.byText("Logs").click(); await h.settle();
  assert.match(h.doc.querySelector("#log-output").textContent,/2\/13\/2026/);
  h.state.settings.language="ru";
  h.intervals[0](); await h.settle();
  assert.match(h.doc.querySelector("#log-output").textContent,/13\.02\.2026.+14:30:15/);
});

test("log names, profile filter and copy use profile identities and include warnings",async ()=>{
  const h=harness("settings","awg",{language:"en"});
  h.state.profiles.push({id:"two",name:"Example",kind:"xray"},{id:"three",name:"Third",kind:"wg"});
  h.state.logs=["one","two","three","removed",""].map((profileId,i)=>({profileId,at:1,level:"warning",message:"event "+i}));
  await h.settle();
  h.byText("Logs").click(); await h.settle();
  const output=h.doc.querySelector("#log-output"), filter=h.doc.querySelector("#log-profile");
  assert.match(output.textContent,/Example · AWG · event 0/);
  assert.match(output.textContent,/Example · Xray · event 1/);
  assert.match(output.textContent,/Third · event 2/);
  assert.match(output.textContent,/Deleted profile · event 3/);
  assert.match(output.textContent,/\[warning\] event 4/);
  filter.value="two"; filter.dispatch("change");
  assert.equal(output.textContent.split("\n").length,1);
  assert.match(output.textContent,/Example · Xray · event 1/);
  h.byText("Copy").click(); await h.settle();
  assert.equal(h.calls.find(([m])=>m==="clipboard")[1].text,output.textContent);
  h.state.profiles[1].name="Second";
  h.intervals[0](); await h.settle();
  assert.equal(filter.value,"two");
  assert.match(output.textContent,/Second · event 1/);
  h.state.profiles.splice(1,1);
  h.intervals[0](); await h.settle();
  assert.equal(filter.value,"");
  assert.equal(output.textContent.split("\n").length,5);
});

test("profile arrows move the open row without switching connections or losing edits",async ()=>{
  const h=harness("settings","awg",{language:"en",multiConnect:false});
  const up=()=>h.byLabel("Move profile up"), down=()=>h.byLabel("Move profile down");
  await h.settle();
  assert.ok(up().disabled && down().disabled);
  h.state.profiles[0].active=true;
  h.state.profiles.push({id:"two",name:"Second",kind:"wg",state:"off"});
  const original=h.window.wt;
  const moves=[];
  h.window.wt=async(method,params)=>{
    if (method==="read") return {...h.profile,...h.state.profiles.find(p=>p.id===params.id)};
    if (method==="moveProfile") {
      moves.push([params.id,params.beforeId]);
      h.state.profiles.reverse();
      return true;
    }
    return original(method,params);
  };
  h.window.wtEvent("state"); await h.settle();
  h.doc.querySelectorAll(".profile-row")[1].click(); await h.settle();
  assert.ok(!up().disabled && down().disabled);
  h.byText("Edit text").click(); await h.settle();
  const input=h.doc.querySelector(".editor");
  input.value+="# draft"; input.dispatch("input");
  up().click(); await h.settle();
  assert.ok(up().disabled && !down().disabled);
  assert.equal(h.doc.querySelector(".profile-name").textContent,"Second");
  down().click(); await h.settle();
  assert.deepEqual(moves,[["two","one"],["two",""]]);
  assert.equal(h.doc.querySelector(".profile-name").textContent,"Example");
  assert.ok(input.isConnected && input.value.endsWith("# draft"));
  assert.equal(h.doc.querySelector("#editor-save").disabled,false);
  assert.equal(h.calls.some(([m])=>["save","select","start","stop"].includes(m)),false);
});

test("rapid arrow clicks use the order returned after each write",async ()=>{
  const h=harness("settings","awg",{language:"en"});
  h.state.profiles.push({id:"two",name:"Second",kind:"wg",state:"off"},{id:"three",name:"Third",kind:"wg",state:"off"});
  await h.settle(); h.window.wtEvent("state"); await h.settle();
  const original=h.window.wt, anchors=[];
  h.window.wt=async(method,params)=>{
    if (method!=="moveProfile") return original(method,params);
    anchors.push(params.beforeId);
    const profiles=h.state.profiles;
    const [item]=profiles.splice(profiles.findIndex(p=>p.id===params.id),1);
    profiles.splice(params.beforeId ? profiles.findIndex(p=>p.id===params.beforeId) : profiles.length,0,item);
    return true;
  };
  const down=h.byLabel("Move profile down");
  down.click(); down.click(); down.click(); await h.settle();
  assert.deepEqual(anchors,["three",""]);
  assert.equal(down.disabled,true);
});

test("profile list follows multi-connect selection and double click toggles only that row",async ()=>{
  const h=harness("settings","awg",{language:"en",multiConnect:true});
  h.state.profiles.push({id:"two",name:"Second",kind:"wg",state:"off"});
  const original=h.window.wt;
  h.window.wt=async(method,params)=>{
    if(method==="select") h.state.selected=params.id;
    if(method==="read") return {...h.profile,...h.state.profiles.find(p=>p.id===params.id)};
    return original(method,params);
  };
  await h.settle(); h.intervals[0](); await h.settle();
  const row=h.doc.querySelectorAll(".profile-row")[1];
  row.click(); await h.settle();
  assert.equal(h.state.selected,"two");
  assert.deepEqual(h.calls.filter(([m])=>["select","start","stop"].includes(m)),[["select",{id:"two"}]]);
  h.state.selected="one"; h.window.wtEvent("state"); await h.settle();
  assert.equal(h.doc.querySelector(".selected").querySelector(".profile-name").textContent,"Example");
  row.click(); row.click(); row.dispatch("dblclick"); await h.settle();
  assert.deepEqual(h.calls.filter(([m])=>m==="start"),[["start",{id:"two"}]]);
  h.byText("Edit").click(); await h.settle();
  const input=h.doc.querySelector("#profile-content").querySelector("input");
  input.value="synthetic change"; input.dispatch("input");
  h.state.selected="one"; h.window.wtEvent("state"); await h.settle();
  assert.ok(input.isConnected);
  assert.equal(h.doc.querySelector(".selected").querySelector(".profile-name").textContent,"Second");
});

test("logs are requested only while the log page is open",async () => {
  const h=harness("settings"); await h.settle();
  assert.ok(h.calls.filter(([m]) => m === "state").every(([,p]) => !p.logs));
  h.byText("Журналы").dispatch("click"); await h.settle();
  assert.ok(h.calls.some(([m,p]) => m === "state" && p.logs));
  h.byText("Общие").dispatch("click"); await h.settle();
  h.intervals[0](); await h.settle();
  assert.ok(!h.calls.filter(([m]) => m === "state").at(-1)[1].logs);
});

test("unchanged log replies preserve the list, a new empty revision clears it",async () => {
  const h=harness("settings"); await h.settle();
  h.state.revision="base";
  h.intervals[0](); await h.settle();
  const original=h.window.wt;
  const requests=[];
  let version=8;
  h.window.wt=async(method,params={})=>{
    if (method==="clearLogs") {version++;return true;}
    if (method==="state" && params.logs) {
      requests.push(params.logRevision);
      const result={revision:"base",updates:[],logRevision:version};
      if(version===8 && !params.logRevision)result.logs=[{at:1,level:"info",message:"synthetic-entry"}];
      return result;
    }
    return original(method,params);
  };
  h.byText("Журналы").dispatch("click"); await h.settle();
  const output=h.doc.querySelector("#log-output");
  assert.match(output.textContent,/synthetic-entry/);
  const entries=output._entries;
  h.intervals[0](); await h.settle();
  assert.deepEqual(requests,[undefined,8]);
  assert.equal(entries,output._entries);
  assert.match(output.textContent,/synthetic-entry/);
  h.byText("Очистить весь журнал").dispatch("click"); await h.settle();
  assert.equal(output.textContent,"Записей пока нет");
});

test("card disclosures keep both rule columns and focus across a status change",async () => {
  const h=harness("settings");
  h.profile.options.rules={apps:["first.exe","second.exe"],excludeApps:["helper.exe"],nets:null,excludeNets:["192.0.2.1"]};
  await h.settle();
  const apps=()=>h.doc.querySelector("#toggle-applications");
  const networks=()=>h.doc.querySelector("#toggle-networks");
  assert.equal(apps().getAttribute("aria-expanded"),"false");
  assert.match(networks().textContent,/Исключения.*192\.0\.2\.1/);
  apps().focus(); apps().dispatch("click");
  assert.deepEqual(h.doc.querySelector("#rules-applications").querySelectorAll(".rule-values").map(n=>n.textContent),
    ["first.exe\nsecond.exe","helper.exe"]);
  h.state.profiles[0].state="ready"; h.intervals[0](); await h.settle();
  assert.equal(h.doc.activeElement,apps());
  assert.equal(h.doc.querySelector("#rules-applications").hidden,false);
  assert.equal(h.doc.querySelector("#rules-networks").hidden,true);
  apps().dispatch("click");
  assert.equal(h.doc.querySelector("#rules-applications").hidden,true);
  assert.ok(h.calls.every(([method])=>["state","read"].includes(method)));
});

test("card summaries follow global rules and hide disabled filters",async () => {
  const h=harness("settings");
  h.profile.options.local=h.state.profiles[0].local=false;
  h.profile.options.rules.apps=["unused.exe"];
  h.state.settings.global=true;
  h.state.settings.rules.apps=["global.exe"];
  await h.settle();
  h.intervals[0](); await h.settle();
  const card=()=>h.doc.querySelector("#profile-details");
  assert.match(card().textContent,/global\.exe/);
  assert.doesNotMatch(card().textContent,/unused\.exe/);
  h.state.settings.rules.apps=["updated.exe"]; h.intervals[0](); await h.settle();
  assert.match(card().textContent,/updated\.exe/);
  h.state.settings.global=false; h.intervals[0](); await h.settle();
  assert.equal(card().querySelectorAll(".rule-summary").length,0);
  assert.doesNotMatch(card().textContent,/\.exe/);
});

test("badges follow profile type changes and distinguish the running session",async () => {
  for (const mode of ["settings","main"]) {
    const h=harness(mode,"wg"); await h.settle();
    assert.equal(h.doc.querySelector(".profile-kind").textContent,"WG");
    Object.assign(h.state.profiles[0],{kind:"xray",liveKind:"awg",state:"connected",active:true});
    h.state.profiles.push({id:"two",kind:"socks5",name:"Test",state:"off"});
    h.intervals[0](); await h.settle();
    if (mode==="main") {
      assert.equal(h.doc.querySelector(".profile-kind").textContent,"AWG");
      h.doc.querySelector(".select-trigger").dispatch("click");
    }
    const list=h.doc.querySelector(mode==="main" ? ".dropdown" : "#profile-list");
    assert.deepEqual(list.querySelectorAll(".profile-kind").map(n=>n.textContent),["Xray","SOCKS5"]);
    h.state.profiles[1].kind="awg"; h.intervals[0](); await h.settle();
    assert.equal(h.doc.querySelectorAll(".profile-kind").at(-1).getAttribute("aria-label"),"AmneziaWG");
  }
});

test("missing failure option inherits direct in the card and the form",async () => {
  const h=harness("settings");
  delete h.profile.options.onFailure;
  await h.settle();
  assert.match(h.doc.querySelector("#profile-details").textContent,/При обрыве связиПо умолчанию \(Напрямую\)/);
  h.byText("Изменить").dispatch("click"); await h.settle();
  h.byText("Раздельное туннелирование").dispatch("click");
  assert.doesNotMatch(h.doc.querySelector("#profile-content").textContent,/При обрыве связи|Резервный профиль/);
  h.byText("Дополнительно").click();
  const field=h.doc.querySelectorAll("label").find(n=>n.textContent==="При обрыве связи");
  assert.equal(field.parent.querySelector("select").value,"inherit");
  assert.equal(h.doc.querySelector("#editor-save").disabled,true);
});

test("card sections and fields match the editor tabs for each protocol and language",async () => {
  for (const language of ["en","ru"]) for (const kind of ["wg","awg","xray","socks5"]) {
    const h=harness("settings",kind,{language,bypassLan:true});
    const tr=strings[language];
    h.state.profiles[0].hasScripts=true;
    Object.assign(h.profile.fields,{DNS:"192.0.2.53",ListenPort:"55777",PersistentKeepalive:"25",
      Protocol:"vless",Network:"splithttp",Security:"reality",Jc:"0",RandomTrailers:"false",
      HeaderProtectionKey:"hidden-value",Path:"hidden-value",Host:"hidden-value",ShortID:"hidden-value",
      PublicKey:"hidden-value",PrivateKey:"hidden-value",PreUp:"hidden-value",Username:"hidden-value",UUID:"hidden-value"});
    await h.settle();
    h.intervals[0](); await h.settle();
    const card=h.doc.querySelector("#profile-details");
    const headings=card.querySelectorAll(".section-title").map(el=>el.textContent);
    const groups=card.querySelectorAll(".details-grid").map(el=>el.textContent);
    const wireguard=kind==="wg" || kind==="awg";
    const order=["remote","local","split",...(wireguard ? ["dpi"] : kind==="xray" ? ["transport"] : []),"profileAdvanced"];
    assert.deepEqual(headings,order.map(k=>tr[k]));
    assert.equal(groups.length,order.length);
    assert.doesNotMatch(card.textContent,/hidden-value/);
    assert.ok(groups[0].includes(h.state.profiles[0].endpoint));
    assert.ok(groups[1].includes("192.0.2.53") && groups[1].includes(tr.scripts));
    assert.equal(groups[1].includes("55777"),wireguard);
    assert.ok(groups[2].includes(tr.bypass+tr.inherit+" ("+tr.on+")"));
    assert.ok(!groups[2].includes(tr.failure) && !groups[2].includes(tr.fallbackProfile));
    assert.ok(groups.at(-1).startsWith(tr.failure) && groups.at(-1).endsWith(tr.fallbackProfile+tr.noFallback));
    if (wireguard) {
      assert.ok(groups[0].includes(tr.keepalive+"25"));
      assert.ok(groups[1].includes("192.0.2.2/32") && groups[1].includes("MTU"));
      assert.ok(groups[3].includes(tr.junk+tr.configured) && groups[3].includes(tr.awgAdvanced+tr.configured));
    } else if (kind==="xray") {
      assert.ok(groups[0].includes("VLESS"));
      assert.equal(groups[3],tr.transportType+"XHTTP"+tr.transportSecurity+"REALITY");
    }
    h.byText(tr.edit).click(); await h.settle();
    assert.deepEqual(h.doc.querySelector(".subtabs").children.map(el=>el.textContent),headings);
  }
});

test("all profile editors keep fallback IDs across form and text previews and allow cycles",async () => {
  for (const kind of ["wg","awg","socks5","xray"]) {
    const h=harness("settings",kind,{language:"en"});
    await h.settle();
    h.state.profiles.push(
      {id:"two",name:"Backup",kind:"wg",state:"off",fallbackId:"one"},
      {id:"three",name:"Backup",kind:"socks5",state:"connected",active:true}
    );
    h.intervals[0](); await h.settle();
    const real=h.window.wt;
    h.window.wt=async (method,params)=>method==="preview" ? structuredClone(params.profile) : real(method,params);
    h.byText("Edit").click(); await h.settle();
    const advanced=()=>h.doc.querySelector(".subtabs").children.at(-1);
    const fallback=()=>h.doc.querySelector("#fallback-profile");
    assert.equal(advanced().textContent,"Advanced");
    advanced().click();
    assert.deepEqual(fallback().children.map(o=>[o.value,o.textContent]),[
      ["","None"],["two","Backup · WG"],["three","Backup · SOCKS5"]
    ]);
    assert.equal(fallback().value,"");
    fallback().value="three"; fallback().dispatch("change");
    assert.equal(h.doc.querySelector("#editor-save").disabled,false);
    fallback().value=""; fallback().dispatch("change");
    assert.equal(h.doc.querySelector("#editor-save").disabled,true);
    fallback().value="two"; fallback().dispatch("change");
    fallback().focus();
    h.state.profiles.push({id:"four",name:"Imported",kind:"awg",state:"off"});
    h.intervals[0](); await h.settle();
    assert.ok(fallback()===h.doc.activeElement && fallback().value==="two");
    assert.equal(fallback().children.at(-1).textContent,"Imported · AWG");
    h.byText("Edit text").click(); await h.settle();
    assert.equal(h.doc.querySelector(".editor").value,h.profile.source);
    h.byText("Edit").click(); await h.settle();
    assert.equal(fallback().value,"two");
    h.byText("Save and close").click(); await h.settle();
    assert.equal(h.calls.find(([m])=>m==="save")[1].profile.fallbackId,"two");
  }
});

test("clearing only a fallback link skips reconnect and preserves the original source",async () => {
  const h=harness("settings","wg",{language:"en",confirmReconnect:true});
  await h.settle();
  Object.assign(h.state.profiles[0],{fallbackId:"two",state:"connected",active:true});
  h.state.profiles.push({id:"two",name:"Backup",kind:"wg",state:"off"});
  h.profile.fallbackId="two";
  h.profile.revision="original";
  h.intervals[0](); await h.settle();
  const original=h.window.wt;
  h.window.wt=async (method,params)=>{
    if (method!=="preview") return original(method,params);
    if (params.mode==="form") return {...params.profile,source:"# formatted\n"+params.profile.source};
    return structuredClone(params.profile);
  };
  h.byText("Edit").click(); await h.settle();
  h.byText("Edit text").click(); await h.settle();
  h.byText("Edit").click(); await h.settle();
  h.doc.querySelector(".subtabs").children.at(-1).click();
  const fallback=h.doc.querySelector("#fallback-profile");
  assert.equal(fallback.value,"two");
  fallback.value=""; fallback.dispatch("change");
  h.byText("Edit text").click(); await h.settle();
  h.byText("Edit").click(); await h.settle();
  assert.equal(h.doc.querySelector("#editor-save").disabled,false);
  h.byText("Save and close").click(); await h.settle();
  const saved=h.calls.find(([m])=>m==="save")[1];
  assert.deepEqual(saved,{mode:"fallback",profile:{id:"one",revision:"original",fallbackId:""}});
});

test("Ctrl+S after undoing a fallback selection leaves the connection alone",async () => {
  const h=harness("settings","wg",{language:"en",confirmReconnect:false});
  await h.settle();
  Object.assign(h.state.profiles[0],{state:"connected",active:true});
  h.state.profiles.push({id:"two",name:"Backup",kind:"wg",state:"off"});
  h.intervals[0](); await h.settle();
  h.byText("Edit").click(); await h.settle();
  h.doc.querySelector(".subtabs").children.at(-1).click();
  const fallback=h.doc.querySelector("#fallback-profile");
  fallback.value="two"; fallback.dispatch("change");
  fallback.value=""; fallback.dispatch("change");
  assert.equal(h.doc.querySelector("#editor-save").disabled,true);
  h.doc.documentElement.dispatch("keydown",{key:"s",ctrlKey:true}); await h.settle();
  assert.ok(!h.calls.some(([m])=>m==="preview" || m==="save"));
});

test("fallback card follows a renamed target and text edits preserve the saved link",async () => {
  const h=harness("settings","wg",{language:"en"});
  await h.settle();
  h.state.profiles[0].fallbackId=h.profile.fallbackId="two";
  h.state.profiles.push({id:"two",name:"Backup",kind:"xray",state:"off"});
  h.intervals[0](); await h.settle();
  assert.match(h.doc.querySelector("#profile-details").textContent,/Fallback profileBackup · Xray/);
  h.state.profiles[1].name="Office";
  h.intervals[0](); await h.settle();
  assert.match(h.doc.querySelector("#profile-details").textContent,/Fallback profileOffice · Xray/);
  h.byText("Edit text").click(); await h.settle();
  const input=h.doc.querySelector(".editor");
  input.value+="# changed"; input.dispatch("input");
  h.byText("Save and close").click(); await h.settle();
  assert.equal(h.calls.find(([m])=>m==="save")[1].profile.fallbackId,"two");
});

test("opening split and DPI does not modify nullable rules",async () => {
  const h=harness("settings"); await h.settle();
  h.profile.options.rules={apps:null,excludeApps:null,nets:null,excludeNets:null};
  h.byText("Изменить").dispatch("click"); await h.settle();
  h.byText("Раздельное туннелирование").dispatch("click"); await h.settle();
  assert.equal(h.doc.querySelector("#editor-save").disabled,true);
  h.byText("Защита DPI").dispatch("click"); await h.settle();
  assert.equal(h.doc.querySelector("#editor-save").disabled,true);
  assert.equal(h.doc.querySelector("#editor-reload").disabled,true);
});

for (const kind of ["wg","awg"]) test(`${kind} hides unused controls and retains imported fields on save`,async () => {
  const h=harness("settings",kind);
  const imported={Table:"off",Jd:"4",Id:"demo",Ip:"1",Ib:"2",Socks5Proxy:"proxy.example:1080",Socks5ProxyPassword:"synthetic"};
  Object.assign(h.profile.fields,imported);
  await h.settle();
  const card=h.doc.querySelector("#profile-details").textContent;
  assert.doesNotMatch(card,/SOCKS5|proxy\.example|Маскировка протокола/);
  assert.match(card,/Мусорные пакетыНе настроено/);
  h.byText("Изменить").dispatch("click"); await h.settle();
  assert.deepEqual(h.doc.querySelector(".subtabs").children.map(b=>b.textContent),
    ["Удалённый сервер","Локальный интерфейс","Раздельное туннелирование","Защита DPI","Дополнительно"]);
  h.byText("Локальный интерфейс").dispatch("click");
  assert.ok(!h.doc.querySelectorAll("label").some(n=>n.textContent==="Table"));
  h.byText("Защита DPI").dispatch("click");
  const groups=h.doc.querySelectorAll(".dpi-card");
  assert.deepEqual(groups.map(g=>g.querySelector("strong").textContent),["Мусорные пакеты","Магические заголовки","AmneziaWG 3.x"]);
  groups[0].querySelector("button").dispatch("click");
  assert.deepEqual(groups[0].querySelectorAll("label").map(n=>n.textContent),["Jc","Jmin","Jmax"]);
  assert.equal(h.doc.querySelector("#editor-save").disabled,true);
  h.byText("Удалённый сервер").dispatch("click");
  const input=h.doc.querySelector("input");
  input.value="192.0.2.9:51820"; input.dispatch("input");
  h.byText("Сохранить и закрыть").dispatch("click"); await h.settle();
  const saved=h.calls.find(([m])=>m==="save")[1].profile;
  for (const [key,value] of Object.entries(imported)) assert.equal(saved.fields[key],value);
});

test("drop copies every file during dispatch and refreshes a replaced profile card",async () => {
  const h=harness("settings","awg",{language:"en"}); await h.settle();
  h.window.wtEvent("open",{section:"profiles",import:true}); await h.settle();
  const original=h.window.wt;
  let imported, prevented=false;
  h.window.wt=(method,params)=>{
    if (method!=="importDrop") return original(method,params);
    imported=params.files;
    h.profile.fields.DNS="192.0.2.53";
    return {ids:["one"],messages:[]};
  };
  const files=["one.conf","two.yaml"].map((name,i)=>({name,size:2,arrayBuffer:async()=>new Uint8Array([0,i])}));
  const zone=h.doc.querySelector(".drop-zone");
  zone.dispatch("dragover");
  const event=zone.dispatch("drop",{dataTransfer:{files},preventDefault:()=>{prevented=true;}});
  event.currentTarget=null; files.length=0;
  assert.equal(prevented,true);
  assert.doesNotMatch(zone.className,/dragging/);
  await h.settle();
  assert.deepEqual(JSON.parse(JSON.stringify(imported)),[{name:"one.conf",data:"AAA="},{name:"two.yaml",data:"AAE="}]);
  assert.match(h.doc.querySelector("#profile-details").textContent,/192\.0\.2\.53/);
});

test("oversized drops are rejected before reading even the first file",async () => {
  const h=harness("settings","awg",{language:"en"}); await h.settle();
  h.window.wtEvent("open",{section:"profiles",import:true}); await h.settle();
  let reads=0;
  const file=(name,size)=>({name,size,arrayBuffer:async()=>{reads++; return new Uint8Array();}});
  const small=file("one.conf",10);
  for (const files of [[small,file("two.yaml",256*1024+1)],[small,file("big.ZIP",16*1024*1024)],Array(1001).fill(small)]) {
    h.doc.querySelector(".drop-zone").dispatch("drop",{dataTransfer:{files}}); await h.settle();
    assert.match(h.doc.querySelector("#toast").textContent,/16 MB/);
  }
  assert.equal(reads,0);
  assert.ok(!h.calls.some(([m])=>m==="importDrop"));
});

test("import reports localize outcomes and retain plain diagnostics, omissions and restored settings",async () => {
  for (const language of ["en","ru"]) {
    const h=harness("settings","awg",{language}); await h.settle();
    h.window.wtEvent("open",{section:"profiles",import:true}); await h.settle();
    const original=h.window.wt;
    const messages=["importSkipped","importActive","importReplaced","importInvalidName","importRenamed"]
      .map((code,i)=>({label:"№"+(i+1),code}));
    messages.push({label:"Example · WG",code:"profileUnsupportedField",args:["Interface","8"]});
    messages.push({label:"Example · WG",text:"<b>plain text</b>"});
    h.window.wt=(method,params)=>method==="importFiles" ? {ids:[],messages,omitted:7,restored:true} : original(method,params);
    h.byText(language==="en" ? "From files" : "Из файлов").click(); await h.settle();
    const dialog=h.doc.querySelector(".dialog");
    const lines=dialog.querySelectorAll("p").map(p=>p.textContent);
    assert.deepEqual(lines,language==="en" ? [
      "№1 · skipped","№2 · an active profile cannot be replaced",
      "№3 · a profile with the same name in this batch was replaced","№4 · invalid filename",
      "№5 · renamed because the link name is invalid on Windows",
      "Example · WG · Unsupported field in [Interface] at line 8",
      "Example · WG · <b>plain text</b>","Additional messages that did not fit in this window · 7",
      "Settings restored. Auto-connect is off."
    ] : [
      "№1 · пропущен","№2 · активный профиль нельзя заменить",
      "№3 · одноимённый профиль из этого набора заменён","№4 · недопустимое имя файла",
      "№5 · имя из ссылки не подходит для Windows, профиль переименован",
      "Example · WG · Неподдерживаемое поле в секции [Interface] в строке 8",
      "Example · WG · <b>plain text</b>","Число сообщений, не поместившихся в окно · 7",
      "Настройки восстановлены. Автоподключение выключено."
    ]);
    assert.equal(dialog.querySelector("b"),null);
  }
});

test("late imports keep the editor and wait for an outstanding discard decision before reporting",async () => {
  const h=harness("settings","awg",{language:"en",multiConnect:true}); await h.settle();
  h.window.wtEvent("open",{section:"profiles",import:true}); await h.settle();
  const original=h.window.wt;
  let release;
  h.window.wt=(method,params)=>method==="importLink" ? new Promise(resolve=>{release=resolve;}) : original(method,params);
  h.byText("From clipboard").click(); await h.settle();
  h.doc.querySelector(".profile-row").click(); await h.settle();
  h.byText("Edit text").click(); await h.settle();
  const input=h.doc.querySelector(".editor");
  input.value+="# draft"; input.dispatch("input"); input.focus();
  h.window.wtEvent("close"); await h.settle();
  const question=h.doc.querySelector(".dialog");
  assert.ok(question && h.byText("Discard"));
  h.state.profiles.push({...h.state.profiles[0],id:"two",name:"Imported"});
  release({ids:["two"],messages:[{label:"Imported",text:"Review this field"}]}); await h.settle();
  assert.ok(h.doc.querySelector(".dialog")===question);
  h.byText("Cancel").click(); await h.settle();
  assert.match(h.doc.querySelector(".dialog").textContent,/Imported · Review this field/);
  h.doc.documentElement.dispatch("keydown",{key:"Escape"}); await h.settle();
  assert.ok(!h.doc.querySelector(".dialog") && h.doc.activeElement===input && input.isConnected);
  assert.match(input.value,/# draft$/);
  assert.ok(!h.calls.some(([m])=>m==="select" || m==="save" || m==="window"));
});

test("navigation during a dropped file read keeps the new page and still reports restoration",async () => {
  const h=harness("settings","awg",{language:"en",multiConnect:true}); await h.settle();
  h.window.wtEvent("open",{section:"profiles",import:true}); await h.settle();
  const original=h.window.wt;
  let release;
  const file={name:"backup.zip",size:1,arrayBuffer:()=>new Promise(resolve=>{release=resolve;})};
  h.window.wt=(method,params)=>method==="importDrop" ? {ids:["two"],messages:[],restored:true} : original(method,params);
  h.doc.querySelector(".drop-zone").dispatch("drop",{dataTransfer:{files:[file]}});
  h.byText("Network").click(); await h.settle();
  const controls=h.byText("Global rules");
  h.state.profiles.push({...h.state.profiles[0],id:"two",name:"Restored"});
  release(new Uint8Array([0])); await h.settle();
  assert.ok(controls && controls.isConnected);
  assert.match(h.doc.querySelector(".dialog").textContent,/Settings restored. Auto-connect is off/);
  assert.ok(!h.calls.some(([m])=>m==="select"));
});

test("a restore waits for prior settings and merges only explicit newer edits, even after a failed poll",async () => {
  for (const failPoll of [false,true]) {
    const h=harness("settings","awg",{language:"en",startup:"restore",connectOnLaunch:true}); await h.settle();
    const original=h.window.wt, writes=[];
    let releaseWrite, releaseImport, fail=false;
    h.window.wt=async(method,params)=>{
      if (method==="settings") {
        writes.push(structuredClone(params.settings));
        if (writes.length===1) await new Promise(resolve=>{releaseWrite=resolve;});
      }
      if (method==="importFiles") return new Promise(resolve=>{releaseImport=resolve;});
      if (method==="state" && fail) {fail=false; throw new Error("state unavailable");}
      return original(method,params);
    };
    const set=async(section,label,value)=>{
      h.byText(section).click(); await h.settle();
      const input=h.doc.querySelectorAll(".check").find(el=>el.textContent===label).querySelector("input");
      input.checked=value; input.dispatch("change");
    };
    await set("Advanced","Hide external IP and location",true);
    h.window.wtEvent("open",{section:"profiles",import:true}); await h.settle();
    h.byText("From files").click(); await h.settle();
    assert.equal(releaseImport,undefined);
    releaseWrite(); await h.settle();
    assert.equal(h.state.settings.hideExternalIP,true);
    await set("General","Tray notifications",false);
    // Force a flush during the import instead of waiting for the debounce timer.
    let exited=false;
    const close=h.window.wtConfirmClose().then(ok=>{exited=ok;}); await h.settle();
    assert.equal(writes.length,1);
    Object.assign(h.state.settings,{startup:"off",connectOnLaunch:false,logLimit:321});
    fail=failPoll;
    releaseImport({ids:[],messages:[],restored:true}); await h.settle();
    const report=h.doc.querySelector(".dialog");
    assert.match(report.textContent,/Settings restored/);
    assert.ok(h.calls.some(([m,p])=>m==="window" && p.action==="show"));
    assert.equal(exited,false);
    report.querySelector("button").click(); await close; await h.settle();
    assert.equal(exited,true);
    assert.equal(writes.length,2);
    assert.equal(writes[1].notifications,false);
    assert.equal(writes[1].startup,"off");
    assert.equal(writes[1].connectOnLaunch,false);
    assert.equal(writes[1].logLimit,321);
    assert.equal(writes[1].hideExternalIP,true);
  }
});

test("a restore preserves global rule lists unless that specific list has an uncontested edit",async () => {
  for (const gesture of ["toggle","add","conflict"]) {
    const rules={apps:["old.exe"],excludeApps:[],nets:["192.0.2.0/24"],excludeNets:[]};
    const h=harness("settings","awg",{language:"en",global:gesture!=="toggle",rules}); await h.settle();
    const original=h.window.wt;
    let release;
    h.window.wt=(method,params)=>method==="importFiles" ? new Promise(resolve=>{release=resolve;}) : original(method,params);
    h.window.wtEvent("open",{section:"profiles",import:true}); await h.settle();
    h.byText("From files").click(); await h.settle();
    h.byText("Network").click(); await h.settle();
    if (gesture==="toggle") {
      const input=h.doc.querySelector(".check").querySelector("input");
      input.checked=true; input.dispatch("change");
    } else {
      const input=h.doc.querySelectorAll("input").find(i=>i.getAttribute("placeholder")==="app.exe");
      input.value="new.exe"; input.dispatch("keydown",{key:"Enter"});
    }
    const restored={apps:[gesture==="add" ? "old.exe" : "restored.exe"],excludeApps:["other.exe"],nets:["198.51.100.0/24"],excludeNets:[]};
    h.state.settings.rules=restored;
    release({ids:[],restored:true}); await h.settle();
    h.doc.querySelector(".dialog").querySelector("button").click(); await h.settle();
    assert.ok(await h.window.wtConfirmClose());
    const writes=h.calls.filter(([m])=>m==="settings");
    assert.equal(h.state.settings.global,true);
    assert.deepEqual(h.state.settings.rules,gesture==="add" ? {...restored,apps:["old.exe","new.exe"]} : restored);
    if (gesture==="conflict") {
      assert.equal(writes.length,0);
      assert.match(h.doc.querySelector("#toast").textContent,/rule list changed/);
    } else {
      assert.equal(writes.length,1);
      assert.deepEqual(writes[0][1].settingsBase.rules,restored);
    }
  }
});

test("a stale editor keeps its draft and sends the original revision after a mode switch",async ()=>{
  const h=harness("settings","awg",{language:"en"}); await h.settle();
  h.profile.revision="original";
  h.byText("Edit text").click(); await h.settle();
  const text=h.doc.querySelector(".editor");
  text.value+="# changed"; text.dispatch("input");
  const original=h.window.wt;
  let saved;
  h.window.wt=async(method,params)=>{
    if (method==="preview") return params.profile;
    if (method==="save") {saved=params.profile; throw new Error("The profile has changed.");}
    return original(method,params);
  };
  h.profile.revision="replaced";
  h.byText("Edit").click(); await h.settle();
  h.byText("Save and close").click(); await h.settle();
  assert.equal(saved.revision,"original");
  assert.match(saved.source,/# changed/);
  assert.match(h.doc.querySelector(".dialog").textContent,/profile has changed/);
  h.doc.querySelector(".dialog").querySelector("button").click(); await h.settle();
  assert.ok(!h.doc.querySelector("#editor-save").disabled);
  h.byText("Edit text").click(); await h.settle();
  assert.match(h.doc.querySelector(".editor").value,/# changed/);
});

test("tray exit waits from the first file read through the last import dialog",async () => {
  for (const stage of ["file","drop","clipboard","selection"]) {
    const h=harness("settings","awg",{language:"en",multiConnect:true}); await h.settle();
    h.window.wtEvent("open",{section:"profiles",import:true}); await h.settle();
    const original=h.window.wt;
    let resume;
    const wait=()=>new Promise(resolve=>{resume=resolve;});
    h.window.wt=async(method,params)=>{
      if (["importFiles","importDrop","importLink"].includes(method)) {
        if (stage==="drop" || stage==="clipboard") await wait();
        if (stage!=="selection") return {messages:[{label:"Sample",text:"Review this field"}]};
        h.state.profiles.push({...h.state.profiles[0],id:"two",name:"Imported"});
        return {ids:["two"]};
      }
      if (method==="select") {await wait(); throw new Error("Cannot select");}
      return original(method,params);
    };
    if (stage==="selection") h.byText("From files").click();
    else if (stage==="clipboard") h.byText("From clipboard").click();
    else {
      const file={name:stage==="file"?"one.zip":"one.conf",size:1,arrayBuffer:async()=>{
        if (stage==="file") await wait();
        return new Uint8Array([0]);
      }};
      h.doc.querySelector(".drop-zone").dispatch("drop",{dataTransfer:{files:[file]}});
    }
    await h.settle();
    h.window.wtEvent("close"); await h.settle();
    let exited;
    const close=h.window.wtConfirmClose().then(ok=>{exited=ok;});
    await h.settle();
    assert.equal(exited,undefined,stage);
    resume(); await h.settle();
    const dialog=h.doc.querySelector(".dialog");
    assert.match(dialog.textContent,stage==="selection" ? /Cannot select/ : /Review this field/);
    assert.equal(exited,undefined,stage);
    assert.equal(h.calls.filter(([m])=>m==="window").at(-1)[1].action,"show");
    dialog.querySelector("button").click(); await close;
    assert.equal(exited,true,stage);
  }
});

test("an export write error is visible before a second exit attempt",async () => {
  const h=harness("settings","awg",{language:"en"}); await h.settle();
  const original=h.window.wt;
  let rejectExport;
  h.window.wt=(method,params)=>method==="exportAll"
    ? new Promise((_,reject)=>{rejectExport=reject;}) : original(method,params);
  h.byLabel("Export all").click(); await h.settle();
  h.byText("Yes").click(); await h.settle();
  const close=h.window.wtConfirmClose(); await h.settle();
  rejectExport(new Error("Cannot save backup"));
  assert.equal(await close,false);
  assert.match(h.doc.querySelector("#toast").textContent,/Cannot save backup/);
  assert.equal(await h.window.wtConfirmClose(),true);
});

test("a missing restore reply or service outage cannot overwrite unrelated settings",async () => {
  for (const scenario of ["replyLost","recovery","offline","restoredOffline"]) {
    const h=harness("settings","awg",{language:"en",startup:"restore",connectOnLaunch:true,onFailure:"block"});
    await h.settle();
    const original=h.window.wt;
    let offline=false, finish;
    h.window.wt=async(method,params)=>{
      if (method==="importFiles") {
        if (scenario==="restoredOffline") {offline=true; return {restored:true};}
        await new Promise(resolve=>{finish=resolve;});
        Object.assign(h.state.settings,{startup:"off",connectOnLaunch:false});
        throw new Error("Result unknown");
      }
      if (method==="state" && offline) return {...h.state,online:false,revision:"",profiles:[],
        settings:{...h.state.settings,onFailure:"direct"}};
      return original(method,params);
    };
    if (scenario==="replyLost" || scenario==="restoredOffline") {
      h.window.wtEvent("open",{section:"profiles",import:true}); await h.settle();
      h.byText("From files").click(); await h.settle();
    } else {
      offline=true; h.window.wtEvent("state"); await h.settle();
    }
    if (scenario==="restoredOffline") {
      h.doc.querySelector(".dialog").querySelector("button").click(); await h.settle();
    } else {
      h.byText("General").click(); await h.settle();
      const input=h.doc.querySelectorAll(".check").find(el=>el.textContent==="Tray notifications").querySelector("input");
      input.checked=false; input.dispatch("change");
      if (scenario==="recovery") offline=false;
      finish?.(); await h.settle();
    }
    if (scenario==="offline") {
      assert.equal(await h.window.wtConfirmClose(),false);
      assert.match(h.doc.querySelector("#toast").textContent,/Settings could not be saved/);
    }
    assert.equal(await h.window.wtConfirmClose(),true,scenario);
    assert.equal(h.calls.filter(([m])=>m==="settings").length,offline?0:1,scenario);
    assert.equal(h.state.settings.onFailure,"block");
    assert.equal(h.state.settings.notifications,offline);
    if (scenario==="replyLost") {
      assert.equal(h.state.settings.startup,"off");
      assert.equal(h.state.settings.connectOnLaunch,false);
    }
  }
});

test("first SOCKS5 profile needs only a server, without importing or connecting",async () => {
  const h=harness("settings","socks5");
  await h.settle();
  h.state.profiles=[]; h.state.selected="";
  h.intervals[0](); await h.settle();
  h.calls.length=0;
  h.window.wtEvent("open",{section:"profiles",import:true}); await h.settle();
  h.byText("Создать SOCKS5").click(); await h.settle();
  const inputs=h.doc.querySelector("#profile-content").querySelectorAll("input");
  assert.deepEqual(inputs.slice(0,5).map(n=>n.value),["SOCKS5","","1080","",""]);
  assert.equal(h.doc.activeElement,inputs[1]);
  assert.equal(inputs[4].type,"password");
  inputs[1].value="proxy.example"; inputs[1].dispatch("input");
  h.byText("Сохранить и закрыть").click(); await h.settle();
  const saved=h.calls.find(([m])=>m==="save")[1];
  assert.equal(saved.mode,"form");
  assert.equal(saved.profile.kind,"socks5");
  assert.equal(saved.profile.id,"");
  assert.deepEqual(saved.profile.options.rules.nets,["0.0.0.0/0","::/0"]);
  assert.deepEqual(saved.profile.fields,{Protocol:"socks",Port:"1080",Server:"proxy.example",DNS:"1.1.1.1, 1.0.0.1"});
  assert.ok(!h.calls.some(([m])=>m.startsWith("import") || m==="start" || m==="read"));
});

test("new SOCKS5 draft avoids name collisions and closes back to import",async () => {
  const h=harness("settings","awg",{language:"en"});
  await h.settle();
  h.state.profiles[0].name="socks5";
  h.state.profiles[0].kind="socks5";
  h.intervals[0](); await h.settle();
  h.window.wtEvent("open",{section:"profiles",import:true}); await h.settle();
  h.byText("Create SOCKS5").click(); await h.settle();
  assert.equal(h.doc.querySelector(".new-title").querySelector("input").value,"SOCKS5 2");
  h.byText("Discard and close").click(); await h.settle();
  assert.ok(h.byText("From files") && h.byText("From clipboard") && h.byText("Create SOCKS5"));
  assert.ok(!h.calls.some(([m])=>m==="save" || m==="start"));
});

test("startup distinguishes profiles with the same name",async () => {
  for (const language of ["ru","en"]) {
    const h=harness("settings","wg",{language,startup:"selected"});
    await h.settle();
    h.state.profiles.push({id:"two",name:"Example",kind:"xray",state:"off"});
    h.intervals[0](); await h.settle(); h.window.wtEvent("open",{section:"general"}); await h.settle();
    const options=h.doc.querySelectorAll("option").filter(n=>n.value==="one" || n.value==="two");
    assert.deepEqual(options.map(n=>n.textContent),["Example · WG","Example · Xray"]);
  }
});

test("switch confirmation identifies both profile types",async () => {
  for (const language of ["ru","en"]) {
    const h=harness("main","wg",{language,multiConnect:false,confirmDisconnect:true});
    await h.settle();
    Object.assign(h.state.profiles[0],{state:"connected",active:true});
    h.state.profiles.push({id:"two",name:"Example",kind:"xray",state:"off"});
    h.intervals[0](); await h.settle();
    h.doc.querySelector(".select-trigger").click();
    h.doc.querySelector(".dropdown").children[1].click(); await h.settle();
    const dialog=h.doc.querySelector("#overlay");
    assert.match(dialog.textContent,/Example · WG → Example · Xray/);
  }
});

test("delete confirmation identifies the profile type",async () => {
  for (const language of ["ru","en"]) {
    const h=harness("settings","socks5",{language,confirmDelete:true});
    await h.settle(); h.window.wtEvent("open",{section:"profiles",id:"one"}); await h.settle();
    h.byText(language==="ru"?"Удалить":"Delete").click(); await h.settle();
    assert.match(h.doc.querySelector("#overlay").textContent,/Example · SOCKS5/);
  }
});

test("removing a fallback target warns even if ordinary confirmations are disabled",async () => {
  for (const language of ["ru","en"]) {
    const h=harness("settings","socks5",{language,confirmDelete:false});
    await h.settle();
    for (const id of ["two","three"]) h.state.profiles.push({id,name:id,kind:"wg",state:"off",fallbackId:"one"});
    h.intervals[0](); await h.settle();
    const remove=()=>h.byText(strings[language].remove).click();
    remove(); await h.settle();
    assert.match(h.doc.querySelector(".dialog").textContent,/Example · SOCKS5/);
    assert.equal(h.doc.querySelector(".warn").textContent,strings[language].deleteFallback.replace("%d","2"));
    h.byText(strings[language].cancel).click(); await h.settle();
    assert.ok(!h.calls.some(([m])=>m==="delete"));
    remove(); await h.settle();
    h.byText(strings[language].yes).click(); await h.settle();
    assert.deepEqual(h.calls.filter(([m])=>m==="delete"),[["delete",{id:"one"}]]);
  }
});

test("new SOCKS5 name can match another type",async () => {
  const h=harness("settings","xray",{language:"en"});
  h.state.profiles[0].name="SOCKS5";
  await h.settle(); h.window.wtEvent("open",{section:"profiles",import:true}); await h.settle();
  h.byText("Create SOCKS5").click(); await h.settle();
  assert.equal(h.doc.querySelector(".new-title").querySelector("input").value,"SOCKS5");
});

test("standalone SOCKS5 still edits server and credentials",async () => {
  const h=harness("settings","socks5");
  h.profile.fields={Server:"proxy.example",Port:"1080",Username:"demo",Password:"synthetic"};
  await h.settle();
  assert.doesNotMatch(h.doc.querySelector("#profile-details").textContent,/MTU|SOCKS5 прокси/);
  h.byText("Изменить").dispatch("click"); await h.settle();
  const inputs=h.doc.querySelector("#profile-content").querySelectorAll("input");
  assert.deepEqual(inputs.slice(0,4).map(n=>n.value),["proxy.example","1080","demo","synthetic"]);
  assert.equal(inputs[3].type,"password");
});

test("changing a new Xray protocol removes incompatible fields",async () => {
  const h=harness("settings"); await h.settle();
  h.profile.id=""; h.profile.kind="xray"; h.profile.source="";
  h.profile.fields={Protocol:"vless",Server:"example.test",Port:"443",UUID:"synthetic",Flow:"vision",Security:"reality",PublicKey:"synthetic"};
  h.state.profiles[0].kind="xray";
  h.byText("Изменить").dispatch("click"); await h.settle();
  const select=h.doc.querySelector(".scroll").querySelector("select");
  select.value="shadowsocks"; select.dispatch("change"); await h.settle();
  h.byText("Сохранить и закрыть").dispatch("click"); await h.settle();
  const saved=h.calls.find(([m])=>m==="save")[1].profile.fields;
  assert.equal(saved.Protocol,"shadowsocks");
  for (const key of ["UUID","Flow","Security","PublicKey"]) assert.equal(saved[key],undefined);
});

test("a WG draft can be converted to AWG through text",async () => {
  const h=harness("settings"); await h.settle();
  h.profile.kind="wg"; h.state.profiles[0].kind="wg";
  const original=h.window.wt;
  h.window.wt=async (method,params) => {
    if (method==="preview") return {...structuredClone(params.profile),kind:"awg"};
    return original(method,params);
  };
  h.byText("Изменить текст").dispatch("click"); await h.settle();
  const input=h.doc.querySelector(".editor"); input.value="[Interface]\nJc = 4\n"; input.dispatch("input");
  h.byText("Сохранить и закрыть").dispatch("click"); await h.settle();
  h.byText("Да").dispatch("click"); await h.settle();
  const saved=h.calls.find(([m])=>m==="save")[1];
  assert.equal(saved.mode,"text"); assert.match(saved.profile.source,/Jc = 4/);
});

test("active edits offer reconnect and preserve a deferred change",async () => {
  const h=harness("settings"); await h.settle();
  Object.assign(h.state.profiles[0],{state:"connected",active:true});
  h.state.settings.confirmReconnect=true; h.intervals[0](); await h.settle();
  const original=h.window.wt;
  h.window.wt=async (method,params) => {
    const result=await original(method,params);
    if (method==="save") h.state.profiles[0].changed=!params.reconnect;
    return result;
  };
  h.byText("Изменить").dispatch("click"); await h.settle();
  const input=h.doc.querySelector(".scroll").querySelector("input");
  input.value="198.51.100.1:51820"; input.dispatch("input");
  h.byText("Сохранить и закрыть").dispatch("click"); await h.settle();
  h.byText("Сохранить").dispatch("click"); await h.settle();
  const saved=h.calls.find(([m])=>m==="save")[1];
  assert.equal(saved.reconnect,false);
  assert.ok(h.doc.querySelector("#profile-details").textContent.includes("после переподключения"));
  assert.ok(h.byText("Переподключить"));
});

test("a conflict refreshes status and stays visible",async () => {
  const h=harness("main"); await h.settle();
  const original=h.window.wt;
  h.window.wt=async (method,params) => {
    if (method==="start") {
      Object.assign(h.state.profiles[0],{state:"error",active:false,error:"Конфликт профилей"});
      throw new Error("Конфликт профилей");
    }
    return original(method,params);
  };
  h.doc.querySelector(".power").dispatch("click"); await h.settle();
  assert.equal(h.doc.querySelector("#overlay").hidden,false);
  assert.match(h.doc.querySelector("#overlay").textContent,/Конфликт профилей/);
  assert.ok(h.doc.querySelector(".status").textContent.includes("Ошибка"));
  assert.ok(!h.doc.querySelector(".power").className.includes(" on"));
});

test("a committed edit is not offered for saving again after restart failure",async () => {
  const h=harness("settings"); await h.settle();
  Object.assign(h.state.profiles[0],{state:"connected",active:true});
  h.state.settings.confirmReconnect=false; h.intervals[0](); await h.settle();
  const original=h.window.wt;
  let committed=null;
  h.window.wt=async (method,params) => {
    if (method==="preview") return {...structuredClone(params.profile),source:"[Interface]\n# updated\n"};
    if (method==="save") {
      assert.equal(params.reconnect,true);
      committed={...structuredClone(params.profile),source:"[Interface]\n# updated\n"};
      Object.assign(h.state.profiles[0],{state:"error",active:false,error:"Restart failed"});
      throw new Error("Изменения записаны. Restart failed");
    }
    if (method==="read" && committed) return structuredClone(committed);
    return original(method,params);
  };
  h.byText("Изменить").dispatch("click"); await h.settle();
  const input=h.doc.querySelector(".scroll").querySelector("input");
  input.value="198.51.100.2:51820"; input.dispatch("input");
  h.byText("Сохранить и закрыть").dispatch("click"); await h.settle();
  assert.equal(h.doc.querySelector("#overlay").hidden,false);
  assert.match(h.doc.querySelector("#overlay").textContent,/Изменения сохранены/);
  assert.equal(h.doc.querySelector("#editor-save"),null);
});

test("saved and active endpoints stay separate until reconnect",async () => {
  const h=harness("settings"); await h.settle();
  const p=h.state.profiles[0];
  Object.assign(p,{state:"connected",active:true,changed:true,savedEndpoint:"192.0.2.9:51820"});
  h.intervals[0](); await h.settle();
  const card=()=>h.doc.querySelector("#profile-details").textContent;
  assert.match(card(),/Сохранённый сервер192\.0\.2\.9:51820/);
  assert.match(card(),/Активный сервер192\.0\.2\.1:51820/);
  p.endpoint=p.savedEndpoint; delete p.savedEndpoint; p.changed=false;
  h.intervals[0](); await h.settle();
  assert.doesNotMatch(card(),/Активный сервер|192\.0\.2\.1:51820/);
  assert.match(card(),/192\.0\.2\.9:51820/);
});

test("AWG header key generation is explicit and preserves imported flag spelling",async () => {
  const h=harness("settings"); await h.settle();
  h.profile.fields.RandomTrailers="On";
  h.profile.fields.DisableCookies="0";
  const bridge=h.window.wt;
  let generated=0;
  h.window.wt=async(method,params) => {
    if (method==="generateHeaderKey") {generated++;return "synthetic-generated-header";}
    return bridge(method,params);
  };
  h.byText("Изменить").dispatch("click"); await h.settle();
  h.byText("Защита DPI").dispatch("click"); await h.settle();
  const group=h.doc.querySelectorAll(".dpi-card").find(g=>g.querySelector("strong").textContent==="AmneziaWG 3.x");
  group.querySelector("button").dispatch("click");
  assert.deepEqual(group.querySelectorAll("select").map(n=>n.value),["On","0"]);
  const row=group.querySelector(".header-key"), input=row.querySelector("input");
  const generate=h.byText("Создать ключ");
  const copy=h.byLabel("Копировать");
  assert.equal(generated,0); assert.equal(copy.disabled,true);
  assert.equal(h.doc.querySelector("#editor-save").disabled,true);
  generate.dispatch("click"); await h.settle();
  assert.equal(generated,1);
  assert.equal(input.type,"password");
  assert.equal(input.value,"synthetic-generated-header");
  assert.equal(h.doc.querySelector("#editor-save").disabled,false);
  assert.ok(!h.calls.some(([m])=>m==="clipboard"));
  copy.dispatch("click"); await h.settle();
  assert.equal(h.calls.find(([m])=>m==="clipboard")[1].text,input.value);
  generate.dispatch("click"); await h.settle();
  h.byText("Отмена").dispatch("click"); await h.settle();
  assert.equal(generated,1);
  assert.equal(input.value,"synthetic-generated-header");
});

test("AWG parameters in a WG form can change the parsed type",async () => {
  const h=harness("settings"); await h.settle();
  h.profile.kind="wg"; h.state.profiles[0].kind="wg";
  const original=h.window.wt;
  h.window.wt=async (method,params) => method==="preview"
    ? {...structuredClone(params.profile),kind:"awg"} : original(method,params);
  h.byText("Изменить").dispatch("click"); await h.settle();
  h.byText("Защита DPI").dispatch("click"); await h.settle();
  h.doc.querySelector(".dpi-card").querySelector("button").dispatch("click");
  const label=h.doc.querySelectorAll("label").find(n=>n.textContent==="Jc");
  const input=label.parent.querySelector("input"); input.value="4"; input.dispatch("input");
  h.byText("Сохранить и закрыть").dispatch("click"); await h.settle();
  h.byText("Да").dispatch("click"); await h.settle();
  const saved=h.calls.find(([m])=>m==="save")[1];
  assert.equal(saved.mode,"form"); assert.equal(saved.profile.fields.Jc,"4");
});

test("reconnect uses a preflighted save instead of stopping first",async () => {
  const h=harness("settings"); await h.settle();
  Object.assign(h.state.profiles[0],{state:"error",active:true,changed:true});
  h.state.settings.confirmReconnect=false; h.intervals[0](); await h.settle();
  h.byText("Переподключить").dispatch("click"); await h.settle();
  const saved=h.calls.find(([m])=>m==="save")[1];
  assert.equal(saved.mode,"text"); assert.equal(saved.reconnect,true);
  assert.ok(!h.calls.some(([m])=>m==="stop"));
});

test("a delayed mode switch never overwrites newer edits",async () => {
  const h=harness("settings"); await h.settle();
  const original=h.window.wt; let release;
  h.window.wt=async (method,params) => method==="preview"
    ? new Promise(resolve=>{release=()=>resolve(structuredClone(params.profile));})
    : original(method,params);
  h.byText("Изменить").dispatch("click"); await h.settle();
  h.byText("Изменить текст").dispatch("click"); await h.settle();
  const input=h.doc.querySelector(".scroll").querySelector("input");
  input.value="newer.example:443"; input.dispatch("input");
  release(); await h.settle();
  assert.equal(h.doc.querySelector(".scroll").querySelector("input"),input);
  assert.equal(input.value,"newer.example:443");
  assert.match(h.doc.querySelector("#toast").textContent,/Черновик изменился/);
});

function statHelp(value) {
  const control=value.parentElement;
  assert.equal(control.title,"");
  return value.doc.querySelector("#"+control.getAttribute("aria-describedby")).textContent;
}

test("quality tooltips show only observed data and preserve idle values in both languages",async () => {
  for (const language of ["ru","en"]) {
    const h=harness("main"); await h.settle();
    h.state.settings.language=language;
    const p=h.state.profiles[0];
    Object.assign(p,{state:"connected",active:true,quality:"handshake",rttMs:0.5,rttAt:1700000000,
      lossPercent:0.12,lossCount:240,sampleCount:200000,recentCount:1,recentTotal:100000});
    h.intervals[0](); await h.settle();
    const ping=h.doc.querySelector("#stat-ping"), loss=h.doc.querySelector("#stat-loss");
    assert.equal(loss.textContent,language==="ru" ? "<0,01%" : "<0.01%");
    assert.match(statHelp(ping),language==="ru" ? /Измерено: \d\d:\d\d:\d\d/ : /Measured: \d\d:\d\d:\d\d/);
    assert.match(statHelp(loss),language==="ru" ? /За сеанс: 0,12% \(240 \/ 200\s000\)/ : /Session: 0\.12% \(240 \/ 200,000\)/);
    assert.match(statHelp(loss),language==="ru" ? /последние 10 минут/ : /last 10 minutes/);
    const title=statHelp(loss);
    delete p.recentTotal;
    p.recentCount=0;
    h.intervals[0](); await h.settle();
    assert.equal(h.doc.querySelector("#stat-loss"),loss);
    assert.equal(loss.textContent,"—");
    assert.equal(statHelp(loss),title);
    Object.assign(p,{kind:"socks5",quality:"tcp",rttAt:0,lossPercent:0,lossCount:0,sampleCount:0,recentTotal:0});
    h.intervals[0](); await h.settle();
    const next=h.doc.querySelector("#stat-loss");
    assert.equal(next.textContent,"0");
    assert.doesNotMatch(statHelp(next),/Session:|За сеанс:/);
    assert.doesNotMatch(statHelp(h.doc.querySelector("#stat-ping")),/Measured:|Измерено:/);
  }
});

async function xrayForm(h) {
  await h.settle();
  h.byText("Edit").click(); await h.settle();
  h.byText("Transport").click();
  const control=name=>h.doc.querySelector("#profile-content").querySelectorAll("label")
    .find(el=>el.textContent===name)?.parent.querySelector("select,input");
  function edit(name,value) {
    const el=control(name);
    el.value=value;
    el.dispatch(el.tagName==="SELECT" ? "change" : "input");
  }
  return {control,edit};
}

test("Xray selectors use the configured section and keep unsaved controls per mode",async () => {
  const h=harness("settings","xray",{language:"en"});
  h.profile.fields={Protocol:"vless",Network:"splithttp",Path:"/x",Host:"x.example",Security:"tls",
    ServerName:"tls.example",Fingerprint:"chrome",ALPN:"h2"};
  h.profile.sections={
    ws:{Path:"/ws",Host:"ws.example"},grpc:{ServiceName:"demo"},httpupgrade:{},
    reality:{ServerName:"other.example",Fingerprint:"firefox",PublicKey:"synthetic"}
  };
  const {control,edit}=await xrayForm(h);
  const xhttpChoices=()=>control("Transport type").children.filter(item=>item.textContent==="XHTTP").map(item=>item.value);
  assert.deepEqual(xhttpChoices(),["splithttp"]);
  assert.equal(control("Path").value,"/x");
  edit("Transport type","ws");
  assert.equal(control("Path").value,"/ws");
  assert.equal(control("Host").value,"ws.example");
  edit("Transport type","httpupgrade");
  assert.equal(control("Host").value,"");
  assert.deepEqual(xhttpChoices(),["splithttp"]);
  edit("Transport type","splithttp");
  edit("Security","none");
  edit("Security","tls");
  assert.equal(control("ALPN").value,"h2");
  assert.equal(h.doc.querySelector("#editor-save").disabled,true);

  edit("ALPN","http/1.1");
  edit("Security","reality");
  assert.equal(control("ServerName").value,"other.example");
  assert.equal(control("Fingerprint").value,"firefox");
  assert.equal(control("Public key").value,"synthetic");
  assert.equal(control("ALPN"),undefined);
  edit("ShortID","abcd");
  edit("Security","tls");
  assert.equal(control("ALPN").value,"http/1.1");
  assert.equal(control("ServerName").value,"tls.example");
  edit("Security","reality");
  assert.equal(control("ShortID").value,"abcd");
  edit("Security","tls");
  edit("Transport type","ws");
  edit("Host","");
  edit("Path","/x");
  edit("Transport type","grpc");
  assert.equal(control("ServiceName").value,"demo");
  edit("ServiceName","unsaved");
  edit("Transport type","ws");
  assert.equal(control("Path").value,"/x");
  assert.equal(control("Host").value,"");
  assert.ok(!h.calls.some(([method])=>method==="preview"));
  h.byText("Save and close").click(); await h.settle();
  const preview=h.calls.find(([m])=>m==="preview")[1].profile;
  const saved=h.calls.find(([m])=>m==="save")[1].profile;
  assert.deepEqual(saved,preview);
  assert.equal(saved.sections,undefined);
  assert.deepEqual(saved.fields,{Protocol:"vless",Network:"ws",Path:"/x",Host:"",Security:"tls",
    ServerName:"tls.example",Fingerprint:"chrome",ALPN:"http/1.1"});
});

test("Xray reload replaces inactive drafts and new sections inherit shared controls",async () => {
  const h=harness("settings","xray",{language:"en"});
  h.profile.fields={Protocol:"vless",Network:"ws",Host:"front.example",Path:"/socket"};
  h.profile.sections={xhttp:{Path:"/first"}};
  const {control,edit}=await xrayForm(h);
  assert.ok(!control("Transport type").children.some(item=>item.value==="splithttp"));
  edit("Transport type","xhttp");
  assert.equal(control("Host").value,"");
  edit("Path","/edited");
  edit("Transport type","ws");
  edit("Transport type","xhttp");
  assert.equal(control("Path").value,"/edited");
  edit("Transport type","grpc");
  h.profile.sections.xhttp.Path="/reloaded";
  h.doc.querySelector("#editor-reload").click(); await h.settle();
  edit("Transport type","xhttp");
  assert.equal(control("Path").value,"/reloaded");
  edit("Transport type","httpupgrade");
  assert.equal(control("Path").value,"/reloaded");
  h.byText("Edit text").click(); await h.settle();
  h.profile.sections.xhttp.Path="/preview";
  h.byText("Edit").click(); await h.settle();
  edit("Transport type","xhttp");
  assert.equal(control("Path").value,"/preview");
});

test("switching TLS to Reality drops a hidden edited ALPN",async () => {
  const h=harness("settings"); await h.settle();
  Object.assign(h.profile,{id:"",kind:"xray",source:"",fields:{Protocol:"vless",Security:"tls",ALPN:"h2"}});
  h.state.profiles[0].kind="xray";
  h.byText("Изменить").dispatch("click"); await h.settle();
  h.byText("Транспорт").dispatch("click"); await h.settle();
  const label=h.doc.querySelectorAll("label").find(n=>n.textContent==="ALPN");
  assert.ok(label);
  const alpn=label.parent.querySelector("input"); alpn.value="h2,http/1.1"; alpn.dispatch("input");
  const security=h.doc.querySelectorAll("label").find(n=>n.textContent===strings.ru.transportSecurity);
  const select=security.parent.querySelector("select"); select.value="reality"; select.dispatch("change");
  await h.settle();
  h.byText("Сохранить и закрыть").dispatch("click"); await h.settle();
  const saved=h.calls.find(([m])=>m==="save")[1].profile.fields;
  assert.equal(saved.Security,"reality");
  assert.equal(saved.ALPN,undefined);
});

test("script permissions stay off the card and apply only to saved scripts",async () => {
  for (const language of ["ru","en"]) {
    const h=harness("settings"); await h.settle();
    h.state.settings.language=language;
    Object.assign(h.state.profiles[0],{hasScripts:true,approved:true});
    h.intervals[0](); await h.settle();
    const tr=strings[language];
    const card=h.doc.querySelector("#profile-details");
    assert.ok(card.textContent.includes(tr.scripts+tr.approvedLabel));
    assert.equal(card.querySelector(".btn"),null);
    h.byText(tr.edit).click(); await h.settle();
    h.doc.querySelector(".subtabs").children[1].click();
    const permission=h.doc.querySelector("#script-permission");
    assert.ok(permission.checked);
    const draft=h.doc.querySelector(".scroll").querySelector("input");
    draft.value="192.0.2.6/32"; draft.dispatch("input");
    permission.checked=false; permission.dispatch("change"); await h.settle();
    h.byText(tr.cancel).click(); await h.settle();
    assert.ok(!h.calls.some(([m])=>m==="revoke"));
    assert.ok(permission.checked && h.state.profiles[0].approved);
    permission.checked=false; permission.dispatch("change"); await h.settle();
    h.doc.querySelector("#overlay").querySelectorAll("button").find(b=>b.textContent===tr.yes).click(); await h.settle();
    assert.deepEqual(h.calls.find(([m])=>m==="revoke")[1],{id:"one"});
    assert.equal(h.state.profiles[0].approved,false);
    assert.ok(!permission.checked && draft.isConnected && draft.value==="192.0.2.6/32");
    permission.checked=true; permission.dispatch("change"); await h.settle();
    h.byText(tr.cancel).click(); await h.settle();
    assert.ok(!permission.checked && !h.calls.some(([m])=>m==="approve" || m==="save"));
    const profiles=h.state.profiles;
    Object.assign(h.state,{online:false,profiles:[]});
    h.intervals[0](); await h.settle();
    assert.ok(!permission.isConnected);
    assert.equal(h.doc.querySelector("#script-permission"),null);
    const content=h.doc.querySelector("#profile-content");
    assert.ok(content.textContent.includes(tr.scriptOffline) && !content.textContent.includes("undefined"));
    Object.assign(h.state,{online:true,profiles});
    h.intervals[0](); await h.settle();
    assert.ok(h.doc.querySelector("#script-permission") && !content.textContent.includes(tr.scriptOffline));
    assert.ok(draft.isConnected && draft.value==="192.0.2.6/32");
  }
});

test("idle proxy Ping retains its last measurement time until cleared",async () => {
  const h=harness("main","xray"); await h.settle();
  const p=h.state.profiles[0];
  Object.assign(p,{state:"connected",active:true,quality:"tcp",rttMs:12.4,rttAt:1700000000,
    tcpTimeouts:2});
  h.intervals[0](); await h.settle();
  const ping=h.doc.querySelector("#stat-ping");
  assert.match(statHelp(ping),/Измерено:/);
  h.intervals[0](); await h.settle();
  assert.equal(ping.textContent,"12,4 мс");
  assert.match(statHelp(ping),/Измерено:/);
  delete p.rttMs;
  h.intervals[0](); await h.settle();
  assert.equal(ping.textContent,"—");
  assert.doesNotMatch(statHelp(ping),/Измерено:/);
});

test("full snapshots and live updates keep selected and live transport metrics separate",async () => {
  const h=harness("main"); await h.settle();
  const original=h.window.wt;
  h.state.revision="r1";
  h.state.profiles=[{id:"one",name:"One",kind:"awg",liveKind:"awg",state:"connected",active:true,
    quality:"handshake",rttMs:20,rttAt:1700000000,lossPercent:2,lossCount:2,sampleCount:100},
    {id:"two",name:"Two",kind:"xray",liveKind:"xray",state:"ready",active:true,
      quality:"tcp",rttMs:45,rttAt:1700000100,tcpTimeouts:1}];
  h.window.wt=async (method,params) => {
    const full=await original(method,params);
    if (method==="state" && params.revision===h.state.revision)
      return {revision:h.state.revision,updates:structuredClone(h.state.profiles.filter(p=>p.active)),logs:[]};
    return full;
  };
  h.intervals[0](); await h.settle();
  const ping=h.doc.querySelector("#stat-ping");
  assert.match(ping.textContent,/20/);
  h.state.profiles[0].rttMs=21; h.intervals[0](); await h.settle();
  assert.equal(h.doc.querySelector("#stat-ping"),ping);
  h.state.selected="two"; h.state.revision="r2"; h.intervals[0](); await h.settle();
  assert.equal(h.doc.querySelector("#stat-ping").textContent,"45 мс");
  assert.match(h.doc.querySelector("#stat-ping").parentElement.textContent,/Ping/);
  assert.match(statHelp(h.doc.querySelector("#stat-loss")),/TCP/);
  // Saved kind changes while the old transport remains active.
  Object.assign(h.state.profiles[1],{kind:"awg",liveKind:"xray",changed:true});
  h.state.revision="r3"; h.intervals[0](); await h.settle();
  assert.match(h.doc.querySelector("#stats").textContent,/Таймауты TCP/);
  assert.match(h.doc.querySelector(".location").textContent,/переподключения/);
  assert.match(h.doc.querySelector("#stat-ping").textContent,/45/);
  Object.assign(h.state.profiles[1],{liveKind:"awg",quality:"handshake",rttMs:null,rttAt:0,
    lossPercent:null,lossCount:0,sampleCount:0,changed:false});
  h.state.revision="r4"; h.intervals[0](); await h.settle();
  assert.equal(h.doc.querySelector("#stat-ping").textContent,"—");
  assert.equal(h.doc.querySelector("#stat-loss").textContent,"—");
  assert.doesNotMatch(statHelp(h.doc.querySelector("#stat-ping")),/Измерено:/);
});

test("automatic language follows the native host on startup and after a manual selection",async () => {
  for (const system of ["en","ru"]) {
    const h=harness("settings","awg",{language:"auto"},system); await h.settle();
    const check=language=>{
      assert.equal(h.doc.documentElement.lang,language);
      assert.ok(h.byText(language==="en" ? "Edit" : "Изменить"));
    };
    check(system);
    const explicit=system==="en" ? "ru" : "en";
    h.state.settings.language=explicit;
    h.intervals[0](); await h.settle();
    check(explicit);
    h.state.settings.language="auto";
    h.intervals[0](); await h.settle();
    check(system);
    assert.equal(h.calls.filter(([method])=>method==="settings").length,0);
  }
});

test("external theme changes preserve editor focus and language changes restore it",async () => {
  const h=harness("settings"); await h.settle();
  h.byText("Изменить").dispatch("click"); await h.settle();
  const input=h.doc.querySelector(".scroll").querySelector("input");
  input.value="198.51.100.1:51820"; input.dispatch("input"); input.focus();
  h.state.settings.theme="light"; h.intervals[0](); await h.settle();
  assert.equal(h.doc.activeElement,input);
  assert.equal(h.doc.documentElement.dataset.theme,"light");
  h.state.settings.language="en"; h.intervals[0](); await h.settle();
  assert.equal(h.doc.documentElement.lang,"en");
  assert.equal(h.doc.activeElement?.value,"198.51.100.1:51820");
  assert.equal(h.doc.querySelector(".scroll").querySelector("input").value,"198.51.100.1:51820");
});

test("settings save fetches normalized full state after an older poll completes",async () => {
  const h=harness("settings"); await h.settle();
  const original=h.window.wt;
  h.state.revision="r1";
  let gate=false, release, sentFull=false;
  h.window.wt=async (method,params) => {
    if (method==="state") {
      const old=structuredClone(h.state);
      if (gate) {gate=false; await new Promise(resolve=>{release=resolve;});}
      if (params.revision===old.revision) return {revision:old.revision,updates:[],logs:[]};
      if (old.revision==="r2" && !params.revision) sentFull=true;
      return old;
    }
    const result=await original(method,params);
    if (method==="settings") {h.state.settings.theme="system"; h.state.revision="r2";}
    return result;
  };
  h.intervals[0](); await h.settle();
  h.byText("Прочее").dispatch("click"); await h.settle();
  const theme=h.doc.querySelector(".settings-page").querySelectorAll("select")[1];
  theme.value="light"; theme.dispatch("change");
  gate=true; h.intervals[0](); await h.settle();
  await new Promise(resolve=>setTimeout(resolve,400)); await h.settle();
  assert.equal(typeof release,"function");
  release(); await h.settle();
  assert.equal(sentFull,true);
  assert.equal(h.doc.documentElement.dataset.theme,"dark");
  assert.equal(h.doc.querySelector(".settings-page").querySelectorAll("select")[1].value,"system");
});
