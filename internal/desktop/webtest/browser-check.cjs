// Isolated Edge checks using synthetic data. No service, driver, or network.
const {chromium} = require("playwright");
const fs = require("node:fs");
const path = require("node:path");
const assert = require("node:assert/strict");
const root=path.resolve(__dirname,"../../..");
const out=path.join(root,".research","ui-check");
fs.mkdirSync(out,{recursive:true});
const web=path.join(root,"internal","desktop","web");
const strings={en:require("../../locales/en.json"),ru:require("../../locales/ru.json")};
const i18n=`const strings = ${JSON.stringify(strings).replaceAll("<","\\u003c")}, systemLanguage = "en";\n`;
const product=process.argv.includes("--dev")?"Tungsten Dev":"Tungsten";
const html=fs.readFileSync(path.join(web,"index.html"),"utf8")
  .replace("<!--PRODUCT-->",product)
  .replace("<!--CSS-->",() => fs.readFileSync(path.join(web,"style.css"),"utf8"))
  .replace("<!--JS-->",() => i18n+["tooltips.js","maintenance.js","app.js"].map(file =>
    fs.readFileSync(path.join(web,file),"utf8")).join("\n"));
const installMock=mode => {
  const options=() => ({local:true,rules:{
    apps:["demo.exe","C:\\Example\\VeryLongApplicationDirectoryForLayoutChecks\\Application.exe","reader.exe"],
    excludeApps:["helper.exe"],nets:["192.0.2.0/24","2001:db8::/32"],excludeNets:["192.0.2.1"]
  },bypassLan:"inherit",onFailure:"inherit"});
  const settings={language:"ru",theme:"dark",startup:"off",autoProfiles:[],launch:false,minimized:false,connectOnLaunch:false,
    closeToTray:true,confirmExit:true,disconnectOnExit:false,confirmDisconnect:false,confirmReconnect:false,confirmDelete:false,
    notifications:true,encryption:false,bypassLan:false,global:false,rules:{apps:[],excludeApps:[],nets:["0.0.0.0/0","::/0"],excludeNets:[]},logLevel:"info",logLimit:1000,onFailure:"direct"};
  const profiles=[
    {id:"one",name:"Дом",kind:"awg",state:"connected",active:true,quality:"handshake",rttMs:57.25,rttAt:1700000000,lossPercent:0.12,lossCount:120,sampleCount:100000,recentCount:12,recentTotal:3000,endpoint:"192.0.2.1:51820",since:Math.floor(Date.now()/1000)-1234,tx:1240000,rx:5120000,txRate:23000,rxRate:51000,local:true,split:true},
    {id:"two",name:"Работа",kind:"xray",state:"ready",active:true,quality:"tcp",endpoint:"proxy.example:443",local:true,split:true},
    {id:"three",name:"SOCKS",kind:"socks5",state:"off",endpoint:"proxy.example:1080",local:true,split:false}
  ];
  settings.multiConnect=true;
  Object.assign(profiles[0],{hasScripts:true,approved:true,tunnelMtu:1400,externalIP:{address:"203.0.113.42",country:"NL",city:"Amsterdam"}});
  // Both the service and the local editor publish a revision. Only a
  // disconnected service placeholder has no saved settings to edit.
  const data={online:true,revision:"fixture",version:"0.1.0",selected:"one",profiles,settings,logs:[]};
  const sample={id:"one",name:"Дом",kind:"awg",source:"[Interface]\nAddress = 192.0.2.2/32\n",
    fields:{Address:"192.0.2.2/32",Endpoint:"192.0.2.1:51820",DNS:"192.0.2.53",S4:"20"},options:options()};
  window.wtWindow=mode; window.__calls=[];
  const last=Math.floor(Date.now()/60000)*60;
  window.__maintenance={service:{mode:"portable",client:"0.2.1-beta.3",service:"0.2.0",action:"upgrade",status:"running",removable:true},
    updates:{channel:"beta",interval:"weekly",notify:true,vpn:false,vpnProfile:"",signed:true,last,next:last+7*86400,available:"0.2.1-beta.4",phase:"available",notes:"Synthetic release notes."}};
  window.__state=data;
  window.wt=async (method,params={}) => {
    window.__calls.push([method,params]);
    if(method==="state") {
      profiles[0].txRate++; profiles[0].rxRate++; profiles[0].tx+=16;
      return structuredClone({...data,logs:params.logs ? data.logs : []});
    }
    if(method==="maintenance") return structuredClone(window.__maintenance);
    if(method==="updateOptions") Object.assign(window.__maintenance.updates,params);
    if(method==="countryFlag") return "data:image/svg+xml;base64,"+btoa('<svg xmlns="http://www.w3.org/2000/svg" width="18" height="12"><path fill="#ae1c28" d="M0 0h18v4H0z"/><path fill="white" d="M0 4h18v4H0z"/><path fill="#21468b" d="M0 8h18v4H0z"/></svg>');
    if(method==="processes") return [
      {name:"Agent.exe",user:"System",current:false,path:""},
      {name:"Demo.exe",user:"Lab",current:true,path:"C:\\Applications\\Demo.exe",
        icon:"data:image/svg+xml;base64,"+btoa('<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"><rect width="16" height="16" rx="3" fill="#087dbd"/><path fill="#fff" d="M4 4l8 4-8 4z"/></svg>')},
      {name:"Reader.exe",user:"Guest",current:false,path:"C:\\Applications\\Reader\\Reader.exe"},
      ...Array.from({length:20},(_,i)=>({name:"Sample"+i+".exe",user:"Lab",current:true,path:"C:\\Demo\\Very long application path for layout checks\\Version "+i+"\\Sample"+i+".exe"}))
    ];
    if(method==="read") return structuredClone(sample);
    if(method==="importDrop") return {omitted:27,messages:Array.from({length:200},(_,i)=>
      ({label:"Example",text:"Warning "+(i+1)+" "+"x".repeat(120)}))};
    if(method==="preview" || method==="save") return structuredClone(params.profile);
    if(method==="settings") data.settings=structuredClone(params.settings);
    if(method==="revoke") profiles.find(p=>p.id===params.id).approved=false;
    if(method==="select") data.selected=params.id;
    if(method==="moveProfile") {
      const [moved]=profiles.splice(profiles.findIndex(p=>p.id===params.id),1);
      profiles.splice(params.beforeId ? profiles.findIndex(p=>p.id===params.beforeId) : profiles.length,0,moved);
    }
    if(method==="start" || method==="stop") profiles.find(p=>p.id===params.id).state=method==="start"?"ready":"off";
    return true;
  };
  const interval=window.setInterval.bind(window);
  window.setInterval=(fn,ms,...args) => {
    if(ms===1000) {window.__tick=fn; return 1;}
    return interval(fn,ms,...args);
  };
};
// Simulate the native host failing to disconnect after it received consent.
// Only cancelExit may re-enable input while this window is still alive.
async function resumeAfterExit(page) {
  assert.ok(await page.evaluate(()=>document.documentElement.inert));
  await page.evaluate(()=>window.wtEvent("cancelExit"));
  assert.ok(!await page.evaluate(()=>document.documentElement.inert));
}

async function checkProfileOrder(page,language,scale) {
  const rows=page.locator("#profile-list .profile-row");
  const up=page.locator(".move-up"), down=page.locator(".move-down");
  const order=()=>rows.locator(".dot").evaluateAll(items=>items.map(el=>el.dataset.profileId));
  const actions=()=>page.evaluate(()=>window.__calls.filter(([m])=>["moveProfile","select","start","stop"].includes(m)));
  const drag=async (from,to)=>{
    const a=await rows.nth(from).boundingBox(), b=await rows.nth(to).boundingBox();
    await page.mouse.move(a.x+56,a.y+a.height/2);
    await page.mouse.down();
    await page.mouse.move(b.x+58,b.y+3,{steps:5});
    assert.ok(await rows.nth(to).evaluate(el=>el.classList.contains("drop-before")));
    const preview=await page.locator(".profile-ghost").boundingBox();
    assert.ok(preview && preview.x>=a.x+a.width);
  };
  await page.evaluate(()=>{window.__calls.length=0;});
  assert.ok(await up.isDisabled() && await down.isEnabled());
  assert.ok(await page.locator(".sidebar .toolbar").evaluate(el=>el.scrollWidth<=el.clientWidth));
  await down.press("Enter");
  assert.deepEqual(await order(),["two","one","three"]);
  assert.ok(await up.isEnabled() && await down.isEnabled());
  await down.click();
  assert.deepEqual(await order(),["two","three","one"]);
  assert.ok(await down.isDisabled());
  await drag(2,0);
  await page.screenshot({path:path.join(out,`move-up-${language}-${scale}.png`)});
  await page.mouse.up();
  assert.deepEqual(await order(),["one","two","three"]);
  await drag(1,3);
  await page.screenshot({path:path.join(out,`move-down-${language}-${scale}.png`)});
  await page.keyboard.press("Escape");
  await page.mouse.up();
  assert.equal(await page.locator(".profile-ghost,.drop-before,.drag-source").count(),0);
  await drag(1,3);
  await page.mouse.move(350,300);
  assert.equal(await page.locator(".drop-before").count(),0);
  await page.mouse.up();
  assert.equal((await actions()).length,3);
  await drag(1,3);
  await page.mouse.up();
  assert.deepEqual(await order(),["one","three","two"]);
  await drag(2,1);
  await page.mouse.up();
  assert.deepEqual(await order(),["one","two","three"]);
  assert.deepEqual(await actions(),[
    ["moveProfile",{id:"one",beforeId:"three"}],["moveProfile",{id:"one",beforeId:""}],
    ["moveProfile",{id:"one",beforeId:"two"}],["moveProfile",{id:"two",beforeId:""}],
    ["moveProfile",{id:"two",beforeId:"three"}]
  ]);
  assert.equal(await page.locator(".profile-row.selected .dot").getAttribute("data-profile-id"),"one");
}

async function checkProfileAutoScroll(page) {
  const list=page.locator("#profile-list"), box=await list.boundingBox();
  const source=await list.locator(".selected").boundingBox();
  const scroll=await list.evaluate(el=>el.scrollTop);
  await page.mouse.move(source.x+40,source.y+source.height/2);
  await page.mouse.down();
  await page.mouse.move(box.x+40,box.y+6,{steps:5});
  await page.waitForFunction(top=>document.querySelector("#profile-list").scrollTop<top-50,scroll,{timeout:3000});
  await page.mouse.move(box.x+40,box.y+60);
  const anchor=await list.locator(".drop-before .dot").getAttribute("data-profile-id");
  await page.mouse.up();
  assert.ok(await list.locator("[data-profile-id=extra59]").evaluate((el,id)=>
    el.parentElement.nextElementSibling.querySelector(".dot").dataset.profileId===id,anchor));
}

async function checkUpdateUI(page,language,scale) {
  const ru=language==="ru";
  const capture=name=>page.screenshot({path:path.join(out,`updates-${name}-${language}-${scale}.png`)});
  const panel=page.locator("#maintenance");
  await page.evaluate(()=>window.wtEvent("open",{section:"advanced"}));
  const toggle=panel.getByRole("checkbox",{name:ru?"Использовать VPN для обновлений":"Use VPN for updates"});
  const profile=panel.locator(".update-vpn-profile select");
  assert.equal(await profile.count(),0);
  await toggle.focus();
  await page.keyboard.press("Space");
  await profile.waitFor({timeout:3000});
  assert.equal(await profile.inputValue(),"");
  await page.keyboard.press("Tab");
  assert.ok(await profile.evaluate(el=>el===document.activeElement));
  assert.ok(await panel.locator("button").evaluateAll(items=>items.every(el=>el.getBoundingClientRect().bottom<=innerHeight)));
  await page.mouse.move(2,2);
  await page.setViewportSize({width:800,height:720});
  await page.evaluate(()=>{document.activeElement.blur(); document.querySelector("#settings-page").scrollTop=0;});
  assert.ok(await profile.evaluate(el=>{
    const r=el.getBoundingClientRect(), label=el.labels[0].getBoundingClientRect();
    return label.right<r.left && label.top>=r.top && label.bottom<=r.bottom && r.right<=innerWidth;
  }));
  await capture("vpn");
  await profile.selectOption("two");
  await page.waitForFunction(()=>window.__maintenance.updates.vpnProfile==="two");
  await page.evaluate(()=>document.activeElement.blur());
  await capture("profile");
  await page.setViewportSize({width:410,height:480});
  await profile.scrollIntoViewIfNeeded();
  assert.ok(await panel.evaluate(el=>el.scrollWidth<=el.clientWidth+1));
  await profile.selectOption("");
  await toggle.uncheck();
  await profile.waitFor({state:"detached",timeout:3000});
  await page.setViewportSize({width:800,height:610});
  await page.evaluate(()=>window.wtEvent("open",{section:"about"}));
  const release=panel.getByRole("button",{name:ru?"Открыть релиз на GitHub":"Open release on GitHub"});
  const install=panel.getByRole("button",{name:ru?"Скачать и установить":"Download and install"});
  await release.waitFor({timeout:3000});
  assert.equal(await install.count(),0);
  await capture("portable");
  const setMode=mode=>page.evaluate(mode=>{
    window.__maintenance.service.mode=mode;
    window.wtEvent("update",{available:window.__maintenance.updates.available});
  },mode);
  await setMode("setup");
  await install.waitFor({timeout:3000});
  assert.equal(await release.count(),1);
  assert.ok(await panel.locator("button").evaluateAll(items=>items.every(el=>{
    const r=el.getBoundingClientRect();
    return r.left>=0 && r.right<=innerWidth && r.bottom<=innerHeight && el.scrollWidth<=el.clientWidth+1;
  })));
  await capture("setup");
  await release.press("Enter");
  await page.waitForFunction(()=>window.__calls.some(([m])=>m==="openRelease"));
  assert.ok(!await page.evaluate(()=>window.__calls.some(([m])=>m==="installUpdate")));
  const setProgress=downloading=>page.evaluate(active=>{
    const u=window.__maintenance.updates;
    Object.assign(u,active ? {phase:"downloading",vpn:true,route:window.__state.profiles[0].name,progress:47}
      : {phase:"available",vpn:false,route:"",progress:0});
    window.wtEvent("update",{available:u.available});
  },downloading);
  await setProgress(true);
  await panel.locator(".update-route").waitFor({timeout:3000});
  assert.match(await panel.locator(".downloading").textContent(),/47%/);
  assert.ok(await release.isDisabled());
  await capture("download");
  await setProgress(false);
  await setMode("portable");
  await install.waitFor({state:"detached",timeout:3000});
}

(async () => {
  // Real scrollbar gutters matter for textarea selection at the end of a file.
  const browser=await chromium.launch({channel:"msedge",headless:true,ignoreDefaultArgs:["--hide-scrollbars"],
    args:["--disable-background-networking","--disable-component-update","--no-first-run"]});
  const failures=[];
  try {
    for (const scale of [1,1.25,1.5]) {
      for (const mode of ["main","settings"]) {
        const viewport=mode==="main"?{width:390,height:610}:{width:800,height:610};
        const context=await browser.newContext({viewport,deviceScaleFactor:scale,offline:true});
        await context.route("**/*",route=>route.abort());
        const page=await context.newPage();
        page.on("pageerror",error=>failures.push(error.message));
        await page.evaluate(installMock,mode);
        await page.setContent(html);
        await page.locator(mode==="main"?".power":".card-title").waitFor();
        assert.equal((await page.locator(".window-title").textContent()).split(" · ")[0],product);
        assert.equal(await page.locator(".brandmark").evaluate(el=>getComputedStyle(el).color),
          product==="Tungsten Dev"?"rgb(255, 171, 67)":"rgb(86, 197, 255)");
        await page.screenshot({path:path.join(out,`${mode}-${scale}.png`)});
        const checkNarrowLayout=async () => {
          const sizes=mode==="main" ? [[390,530],[390,430]] : [[700,570],[634,530],[556,480],[463,430],[410,480]];
          for (const [width,height] of sizes) {
            await page.setViewportSize({width,height});
            const clipped=await page.evaluate(()=>{
              const footer=document.querySelector(".main-actions")?.getBoundingClientRect();
              const controls=document.querySelectorAll(".settings-tabs button,.toolbar button,.subtabs button,.main-actions button,.stat,.power-knob");
              return [...controls].filter(el=>{
                const r=el.getBoundingClientRect();
                if (el.matches(".stat") && r.bottom>footer.top+1) return true;
                if (el.matches(".power-knob") && r.right>el.parentElement.getBoundingClientRect().right) return true;
                return r.left<0 || r.right>innerWidth+1 || r.bottom>innerHeight+1 || el.scrollWidth>el.clientWidth+1;
              }).map(el=>el.className || el.textContent);
            });
            assert.deepEqual(clipped,[],mode+" "+width+"x"+height);
          }
          await page.setViewportSize(viewport);
        };
        if(mode==="settings") {
          const tooltip=page.locator('#help [role="tooltip"]:visible');
          const noHelp=async () => {
            await page.waitForTimeout(500);
            assert.equal(await tooltip.count(),0);
          };
          const checkHelp=async (id,pattern) => {
            await tooltip.waitFor({timeout:2200});
            assert.equal(await tooltip.count(),1);
            assert.equal(await tooltip.getAttribute("id"),"help-"+id);
            assert.match(await tooltip.textContent(),pattern);
            assert.ok(await tooltip.evaluate(el=>{
              const {top,left,right,bottom}=el.getBoundingClientRect();
              const label=document.querySelector("[data-help]:hover").getBoundingClientRect();
              const gap=Math.max(label.top-bottom,top-label.bottom);
              return gap>=4 && gap<=6 && right>label.left && left<label.right &&
                getComputedStyle(el).fontSize==="13px" && top>=7 && left>=7 && right<=innerWidth-7 && bottom<=innerHeight-7 &&
                el.scrollWidth<=el.clientWidth+1 && el.scrollHeight<=el.clientHeight+1;
            }));
          };
          await checkNarrowLayout();
          for (const language of ["en","ru"]) {
            await page.evaluate(lang=>{
              window.__state.settings.language=lang;
              window.__state.settings.global=true;
              window.__state.settings.rules.apps=["draft.exe"];
              window.__tick();
            },language);
            await page.waitForFunction(lang=>document.documentElement.lang===lang,language);
            await checkUpdateUI(page,language,scale);
            await page.evaluate(()=>{
              window.__state.logs=[
                {profileId:"one",level:"info",at:1700000000,message:"Connection confirmed"},
                {profileId:"two",level:"warning",at:1700000005,message:"External IP lookup failed (timeout)"}
              ];
              window.wtEvent("open",{section:"logs"});
            });
            const filter=page.locator("#log-profile");
            await page.locator("#log-output").filter({hasText:"Работа · External IP"}).waitFor({timeout:3000});
            await page.screenshot({path:path.join(out,"logs-"+language+"-"+scale+".png")});
            await filter.selectOption("one");
            assert.doesNotMatch(await page.locator("#log-output").textContent(),/timeout/);
            await filter.selectOption("");
            await page.evaluate(()=>window.wtEvent("open",{section:"profiles",id:"one"}));
            const details=page.locator("#profile-details");
            await details.locator("#packet-sizes").waitFor();
            const tr=strings[language];
            assert.deepEqual(await details.locator(".section-title").allTextContents(),
              [tr.remote,tr.local,tr.split,tr.dpi,tr.profileAdvanced]);
            assert.ok((await details.locator(".details-grid").last().textContent()).includes(tr.fallbackProfile+tr.noFallback));
            for (const [width,height] of [[410,480],[634,530],[850,905]]) {
              await page.setViewportSize({width,height});
              assert.ok(await details.evaluate(el=>el.scrollWidth<=el.clientWidth+1 &&
                [...el.querySelectorAll(".details-grid,.section-title")].every(section=>section.scrollWidth<=section.clientWidth+1)),
                language+" profile summary "+width);
            }
            await page.screenshot({path:path.join(out,`profile-summary-${language}-${scale}.png`)});
            await page.setViewportSize(viewport);
            const labels=language==="ru" ? ["Создать профиль","Импортировать","Дублировать","Экспортировать","Экспортировать все","Переместить профиль вверх","Переместить профиль вниз"]
              : ["Create profile","Import","Duplicate","Export","Export all","Move profile up","Move profile down"];
            for (const [i,label] of labels.entries()) {
              await page.locator(".sidebar .tool-icon").nth(i).hover();
              await tooltip.waitFor({timeout:2000});
              assert.equal(await tooltip.textContent(),label);
            }
            await checkProfileOrder(page,language,scale);
            await page.evaluate(()=>window.wtEvent("open",{section:"profiles",import:true}));
            assert.ok(await page.locator(".move-up").isDisabled() && await page.locator(".move-down").isDisabled());
            const addSocks=page.getByRole("button",{name:language==="ru"?"Создать SOCKS5":"Create SOCKS5"});
            await addSocks.waitFor();
            const beforeDrop=await page.locator(".drop-zone").evaluate(el=>{
              const start=window.__calls.length;
              const transfer=new DataTransfer();
              for (const name of ["first.conf","second.yaml"]) transfer.items.add(new File(["test"],name));
              el.dispatchEvent(new DragEvent("drop",{dataTransfer:transfer,cancelable:true,bubbles:true}));
              transfer.items.clear();
              return start;
            });
            await page.waitForFunction(start=>window.__calls.slice(start).some(([m])=>m==="importDrop"),beforeDrop,{timeout:2000});
            const dropped=await page.evaluate(start=>window.__calls.slice(start).find(([m])=>m==="importDrop")[1].files,beforeDrop);
            assert.deepEqual(dropped,[{name:"first.conf",data:"dGVzdA=="},{name:"second.yaml",data:"dGVzdA=="}]);
            const report=page.getByRole("dialog"), messages=report.locator(".release-notes");
            await messages.waitFor({timeout:3000});
            await page.setViewportSize({width:463,height:430});
            assert.equal(await messages.locator("p").count(),200);
            assert.match(await report.textContent(),language==="ru" ? /Число сообщений.+27/ : /Additional messages.+27/);
            assert.ok(await messages.evaluate(el=>el.scrollHeight>el.clientHeight && el.scrollWidth<=el.clientWidth+1));
            await page.keyboard.press("Shift+Tab");
            assert.ok(await messages.evaluate(el=>document.activeElement===el));
            await page.keyboard.press("End");
            await page.waitForFunction(()=>document.activeElement.scrollTop>0,null,{timeout:2000});
            await page.keyboard.press("Tab");
            assert.ok(await report.getByRole("button").evaluate(el=>document.activeElement===el && el.getBoundingClientRect().bottom<=innerHeight));
            await page.keyboard.press("Enter");
            await report.waitFor({state:"hidden",timeout:2000});
            await page.setViewportSize(viewport);
            await page.screenshot({path:path.join(out,`add-profile-${language}-${scale}.png`)});
            for (const [width,height] of [[800,610],[634,530],[463,430],[410,480]]) {
              await page.setViewportSize({width,height});
              assert.ok(await page.locator(".drop-zone").evaluate(el=>{
                const buttons=[...el.querySelectorAll("button")];
                return buttons.length===3 && el.scrollHeight<=el.clientHeight+1 && el.scrollWidth<=el.clientWidth+1 &&
                  buttons.every(b=>b.scrollWidth<=b.clientWidth+1);
              }),language+" add profile "+width);
            }
            await page.setViewportSize(viewport);
            await addSocks.press("Enter");
            const server=page.locator("#profile-content .scroll input").first();
            assert.ok(await server.evaluate(el=>document.activeElement===el));
            await page.screenshot({path:path.join(out,`new-socks-${language}-${scale}.png`)});
            await page.locator(".subtabs button").nth(1).click();
            const dns=page.getByLabel("DNS",{exact:true});
            assert.equal(await dns.inputValue(),"1.1.1.1, 1.0.0.1");
            await dns.focus();
            assert.ok(await dns.evaluate(el=>document.activeElement===el && el.scrollWidth<=el.clientWidth+1));
            await page.locator('label[data-help="DNS"]').hover();
            await checkHelp("DNS",language==="ru"?/порт 53.*Общие запросы Windows/:/port 53.*Shared Windows queries/);
            await page.screenshot({path:path.join(out,`dns-${language}-${scale}.png`)});
            await page.locator(".subtabs button").last().press("Enter");
            const profileFailure=page.getByLabel(strings[language].failure,{exact:true});
            assert.deepEqual(await profileFailure.evaluate(el=>Array.from(el.options,o=>o.value)),["inherit","direct","block"]);
            const fallback=page.getByLabel(strings[language].fallbackProfile,{exact:true});
            assert.deepEqual(await fallback.evaluate(el=>Array.from(el.options,o=>o.value)),["","one","two","three"]);
            assert.equal(await fallback.inputValue(),"");
            await page.keyboard.press("Tab");
            assert.ok(await profileFailure.evaluate(el=>el===document.activeElement));
            await page.keyboard.press("Tab");
            assert.ok(await fallback.evaluate(el=>el===document.activeElement));
            await fallback.selectOption("two");
            await page.screenshot({path:path.join(out,`fallback-${language}-${scale}.png`)});
            await page.locator('label[data-help="fallbackProfile"]').hover();
            await checkHelp("fallbackProfile",language==="ru"?/правила маршрутизации/:/routing rules/);
            await page.keyboard.press("Escape");
            await checkNarrowLayout();
            await fallback.selectOption("");
            await page.locator(".subtabs button").nth(2).click();
            assert.equal(await profileFailure.count()+await fallback.count(),0);
            const networks=page.locator(".rule-list").nth(2).locator("button");
            assert.deepEqual(await networks.allTextContents(),["0.0.0.0/0","::/0"]);
            await networks.first().press("F2");
            const address=page.locator('input[aria-describedby="help-allowedNets"]');
            assert.ok(await address.evaluate(el=>el===document.activeElement && el.selectionEnd===el.value.length));
            await address.press("Escape");
            for (const key of ["allowedApps","excludeApps"]) {
              await page.locator('h2 [data-help="'+key+'"]').hover();
              await checkHelp(key,language==="ru"?/Регистр важен\./:/Case-sensitive\./);
              await page.screenshot({path:path.join(out,`${key}-${language}-${scale}.png`)});
            }
            await page.locator('h2 [data-help="allowedNets"]').hover();
            await checkHelp("allowedNets",/0\.0\.0\.0\/0.*::\/0/);
            await page.screenshot({path:path.join(out,`networks-${language}-${scale}.png`)});
            assert.ok(await page.locator("#editor-save").evaluate(el=>el.getBoundingClientRect().bottom<=innerHeight));
            await page.evaluate(()=>window.wtEvent("open",{section:"advanced"}));
            await page.locator('[data-help="hideExternalIP"]').hover();
            await checkHelp("hideExternalIP",language==="ru"?/FreeIPAPI и резервному сервису ipify/:/FreeIPAPI and the backup service, ipify/);
            await page.evaluate(()=>window.wtEvent("open",{section:"network"}));
            const failure=page.getByLabel(language==="ru"?"Действие по умолчанию":"Default action",{exact:true});
            assert.deepEqual(await failure.evaluate(el=>Array.from(el.options,o=>o.value)),["direct","block"]);
            assert.equal(await failure.inputValue(),"direct");
            await failure.selectOption("block");
            await page.waitForFunction(()=>window.__state.settings.onFailure==="block");
            await failure.scrollIntoViewIfNeeded();
            await page.screenshot({path:path.join(out,"failure-"+language+"-"+scale+".png")});
            await failure.selectOption("direct");
            await page.waitForFunction(()=>window.__state.settings.onFailure==="direct");
            const first=page.locator(".rule-list").first();
            await networks.first().press("F2");
            await address.fill("198.51.100.0/24");
            const globalSwitch=page.locator(".card-body .check input").first();
            await globalSwitch.click();
            assert.ok(await globalSwitch.isChecked());
            const rulesHeader=page.locator(".card-head").first();
            await rulesHeader.click();
            assert.equal(await rulesHeader.getAttribute("aria-expanded"),"true");
            assert.equal(await address.inputValue(),"198.51.100.0/24");
            assert.ok(await address.evaluate(el=>document.activeElement===el));
            await address.press("Escape");
            assert.deepEqual(await networks.allTextContents(),["0.0.0.0/0","::/0"]);
            const input=page.locator('.field-row input[placeholder="app.exe"]').first();
            const addRule=page.locator(".rule-tools + .field-row button").first();
            assert.ok(await addRule.isDisabled());
            await input.fill("   ");
            assert.ok(await addRule.isDisabled());
            await first.getByText("draft.exe").dblclick();
            assert.equal(await input.inputValue(),"draft.exe");
            assert.ok(await addRule.isEnabled());
            assert.equal(await first.locator("button").count(),0);
            assert.ok(await input.evaluate(el=>document.activeElement===el && el.selectionStart===0 && el.selectionEnd===el.value.length));
            await input.press("Enter");
            assert.ok(await addRule.isDisabled());
            assert.deepEqual(await first.locator("button").allTextContents(),["draft.exe"]);
            const picker=page.getByRole("button",{name:language==="ru"?"Процессы":"Processes",exact:true}).first();
            await picker.click();
            const dialog=page.locator(".process-dialog");
            await dialog.waitFor();
            assert.ok(await dialog.locator("input[type=search]").evaluate(el=>el===document.activeElement));
            const before=await dialog.boundingBox();
            const title=await dialog.locator("h2").boundingBox();
            await page.mouse.move(title.x+15,title.y+10);
            await page.mouse.down();
            await page.mouse.move(title.x+51,title.y+36,{steps:5});
            await page.mouse.up();
            const after=await dialog.boundingBox();
            assert.ok(after.x-before.x>30 && after.y-before.y>20,"process picker must move by its title");
            assert.ok(await dialog.locator("input[type=search]").evaluate(el=>el===document.activeElement));
            await dialog.locator(".process-name img").evaluate(img=>img.decode());
            assert.equal(await page.evaluate(async ()=>{
              const start=window.__calls.length;
              return await window.wtConfirmClose() && !window.__calls.slice(start).some(([m,p])=>m==="window" && p.action==="show");
            }),true,"a clean picker must not restore Preferences when quitting");
            await resumeAfterExit(page);
            await dialog.getByRole("checkbox").first().check();
            await dialog.getByRole("option").first().click();
            assert.equal(await dialog.locator(".primary").isEnabled(),true);
            await page.screenshot({path:path.join(out,`processes-${language}-${scale}.png`)});
            await dialog.getByRole("checkbox").last().check();
            assert.equal(await dialog.locator(".primary").isDisabled(),true);
            const search=dialog.locator("input[type=search]");
            await search.fill("Version 18");
            await dialog.getByRole("option").click();
            const preview=dialog.locator(".process-preview");
            assert.equal(await preview.textContent(),"C:\\Demo\\Very long application path for layout checks\\Version 18\\Sample18.exe");
            for (const [width,height] of [[800,610],[634,530],[410,480]]) {
              await page.setViewportSize({width,height});
              assert.ok(await preview.evaluate(el=>el.scrollWidth<=el.clientWidth+1 && el.scrollHeight<=el.clientHeight+1));
              assert.ok(await dialog.evaluate(el=>el.scrollHeight<=el.clientHeight+1 && [...el.querySelectorAll("button,input,.process-list")].every(c=>{
                const r=c.getBoundingClientRect();
                return r.left>=0 && r.top>=0 && r.right<=innerWidth+1 && r.bottom<=innerHeight+1 && c.scrollWidth<=c.clientWidth+1;
              })),language+" process dialog "+width);
            }
            await page.setViewportSize(viewport);
            await search.fill("demo.exe");
            await search.press("ArrowDown");
            await page.keyboard.press("Enter");
            await first.getByText("C:\\Applications\\Demo.exe",{exact:true}).waitFor();
            assert.ok(await picker.evaluate(el=>document.activeElement===el));
            await page.waitForTimeout(410);
          }
          await page.evaluate(()=>window.wtEvent("open",{section:"profiles"}));
          await page.locator("#packet-sizes").waitFor();
          assert.match(await page.locator("#packet-sizes").textContent(),/Автоматически · 1400 Б/);
          assert.deepEqual(await page.locator(".profile-row .profile-kind").allTextContents(),["AWG","Xray","SOCKS5"]);
          const apps=page.locator("#toggle-applications"),nets=page.locator("#toggle-networks");
          assert.equal(await page.locator(".rule-columns:visible").count(),0);
          assert.ok(await apps.locator(".rule-preview span").evaluate(el=>el.scrollWidth>el.clientWidth && el.clientHeight<25));
          await apps.press("Enter");
          await page.locator("#rules-applications").waitFor();
          await page.keyboard.press("Tab");
          await page.keyboard.press("Space");
          assert.equal(await nets.getAttribute("aria-expanded"),"true");
          assert.equal(await page.locator(".rule-columns:visible").count(),2);
          assert.ok(await page.locator(".rule-columns").evaluateAll(els=>els.every(el=>
            el.children[0].offsetTop===el.children[1].offsetTop && el.scrollWidth<=el.clientWidth+1)));
          await apps.click();
          await nets.scrollIntoViewIfNeeded();
          await page.screenshot({path:path.join(out,`rules-${scale}.png`)});
          await nets.click();
          assert.equal(await page.locator(".rule-columns:visible").count(),0);
          assert.equal(await page.locator("#profile-details .btn").count(),0);
          await page.locator("#toggle-applications .rule-preview").hover();
          await noHelp();
          await page.locator("#toggle-applications .muted").hover();
          await checkHelp("applications",/исключение/);
          await page.locator("#toggle-applications .rule-preview").hover();
          assert.equal(await tooltip.count(),0);
          await page.getByRole("button",{name:"Изменить",exact:true}).click();
          await page.locator(".subtabs").waitFor();
          await page.locator(".subtabs button").nth(1).click();
          const permission=page.getByRole("checkbox",{name:strings.ru.scriptPermission});
          assert.ok(await permission.isChecked());
          await permission.click();
          await page.getByRole("dialog").getByRole("button",{name:"Отмена"}).click();
          assert.ok(await permission.isChecked());
          assert.equal(await page.evaluate(()=>window.__calls.filter(([m])=>m==="revoke").length),0);
          await permission.click();
          await page.getByRole("dialog").getByRole("button",{name:"Да",exact:true}).click();
          await page.waitForFunction(()=>!document.querySelector("#script-permission").checked);
          assert.equal(await page.evaluate(()=>window.__calls.filter(([m])=>m==="revoke").length),1);
          await page.locator(".subtabs button").first().click();
          await checkNarrowLayout();
          await page.screenshot({path:path.join(out,`editor-${scale}.png`)});
          const endpoint=page.locator('input[aria-describedby="help-Endpoint"]');
          const caption=page.locator('label[data-help="Endpoint"]');
          await caption.hover();
          await checkHelp("Endpoint",/UDP/);
          await page.keyboard.press("Meta+Shift+s");
          await caption.evaluate(el=>{
            el.dispatchEvent(new FocusEvent("focusout",{bubbles:true}));
            window.dispatchEvent(new Event("blur"));
            el.dispatchEvent(new PointerEvent("pointerout",{bubbles:true,relatedTarget:null}));
          });
          await checkHelp("Endpoint",/UDP/);
          assert.equal(await page.evaluate(()=>window.__calls.filter(([m])=>m==="save" || m==="preview").length),0);
          await page.keyboard.press("Escape");
          assert.equal(await tooltip.count(),0);
          const rect=await caption.boundingBox();
          await page.mouse.move(rect.x+rect.width+20,rect.y+rect.height/2);
          await noHelp();
          await endpoint.hover();
          await noHelp();
          await endpoint.click();
          await page.keyboard.press("Tab");
          assert.equal(await page.locator(":focus").getAttribute("aria-describedby"),"help-PublicKey");
          await noHelp();
          await page.keyboard.press("F1");
          await noHelp();
          await page.getByRole("button",{name:"Раздельное туннелирование"}).click();
          assert.equal(await tooltip.count(),0);
          await page.locator(".check input").first().hover();
          await noHelp();
          await page.locator('.check [data-help="localRules"]').hover();
          await checkHelp("localRules",/заменяют/);
          const exclude=page.locator('h2 [data-help="excludeApps"]');
          await exclude.hover();
          await checkHelp("excludeApps",/Исключение/);
          await page.screenshot({path:path.join(out,`help-rules-${scale}.png`)});
          await exclude.evaluate(n=>n.closest(".scroll").scrollTop=50);
          await tooltip.waitFor({state:"hidden",timeout:1000});
          await page.locator(".rule-list button").first().hover();
          await noHelp();
          assert.equal(await page.locator("#editor-save").isDisabled(),true);
          const tabs=page.locator(".subtabs button");
          assert.equal(await tabs.count(),5);
          assert.ok(await tabs.evaluateAll(items=>items.every(el=>el.scrollWidth<=el.clientWidth+1)));
          await tabs.nth(2).focus();
          await page.keyboard.press("Tab");
          await page.keyboard.press("Enter");
          await page.getByRole("button",{name:"Защита DPI"}).and(page.locator(".active")).waitFor();
          assert.equal(await page.locator("#editor-save").isDisabled(),true);
          const headers=page.locator('.card-head [data-help="headers"]');
          await headers.click();
          await page.locator('label[data-help="S4"]').hover();
          await checkHelp("S4",/1500 − 80 − 20 = 1400/);
          await page.screenshot({path:path.join(out,`help-s4-${scale}.png`)});
          await page.keyboard.press("Escape");
          await headers.click();
          await page.getByRole("button",{name:/AmneziaWG 3\.x/}).click();
          const awg=page.locator(".header-key");
          await awg.waitFor();
          assert.equal(await awg.locator("input").first().getAttribute("type"),"password");
          assert.equal(await awg.getByRole("button",{name:"Копировать"}).isDisabled(),true);
          assert.equal(await awg.evaluate(el=>{
            const body=el.closest(".card-body");
            return body.clientWidth>=body.scrollWidth-1;
          }),true);
          assert.equal(await page.locator("#editor-save").isDisabled(),true);
          await page.screenshot({path:path.join(out,`dpi-${scale}.png`)});
          await page.getByRole("button",{name:"Раздельное туннелирование"}).click();
          await page.screenshot({path:path.join(out,`split-${scale}.png`)});
          const input=page.locator(".rule-tools + .field-row input").first();
          await input.fill("Изменённый профиль"); await input.focus();
          const before=await input.evaluate(el=>({same:document.activeElement===el,scroll:el.closest(".scroll").scrollTop}));
          await page.evaluate(async () => {for(let i=0;i<30;i++){window.__tick(); for(let j=0;j<12;j++)await Promise.resolve();}});
          const after=await input.evaluate(el=>({same:document.activeElement===el,scroll:el.closest(".scroll").scrollTop,value:el.value}));
          assert.equal(before.same,true); assert.equal(after.same,true); assert.equal(after.value,"Изменённый профиль");
          assert.equal(before.scroll,after.scroll);
          await page.getByRole("button",{name:"Локальный интерфейс"}).click();
          assert.match(await page.locator("#toast").textContent(),/Enter.*Esc/);
          assert.ok(await input.evaluate(el=>document.activeElement===el));
          await input.press("Escape");
          await page.getByRole("button",{name:"Локальный интерфейс"}).click();
          await page.screenshot({path:path.join(out,`local-${scale}.png`)});
          const mtu=page.locator('input[aria-describedby="help-MTU"]');
          assert.equal(await mtu.getAttribute("placeholder"),"Автоматически");
          assert.equal(await mtu.inputValue(),"");
          await page.locator('label[data-help="MTU"]').hover();
          await checkHelp("MTU",/пути до сервера.*S4.*AmneziaWG/);
          await page.screenshot({path:path.join(out,`help-mtu-ru-${scale}.png`)});
          await page.keyboard.press("Escape");
          await page.evaluate(() => {
            const original=window.wt; window.__derives=[];
            window.wt=async (method,params) => {
              if (method==="derive") return new Promise(resolve=>window.__derives.push({key:params.privateKey,resolve}));
              return original(method,params);
            };
            window.__restoreWt=()=>{window.wt=original;};
          });
          const privateKey=page.locator(".scroll input[type=password]").first();
          await privateKey.fill("A".repeat(43)+"=");
          await page.waitForFunction(()=>window.__derives.length===1);
          await privateKey.fill("B".repeat(43)+"=");
          await page.waitForFunction(()=>window.__derives.length===2);
          await page.evaluate(()=>window.__derives[1].resolve({publicKey:"new-public"}));
          const publicKey=page.locator("input[id^=derived-key-]");
          await publicKey.waitFor();
          assert.equal(await publicKey.inputValue(),"new-public");
          await page.evaluate(()=>window.__derives[0].resolve({publicKey:"old-public"}));
          assert.equal(await publicKey.inputValue(),"new-public");
          await page.evaluate(()=>window.__restoreWt());
          await page.locator('label[data-help="derivedPublic"]').hover();
          await checkHelp("derivedPublic",/приватного ключа клиента/);
          await page.screenshot({path:path.join(out,`help-key-${scale}.png`)});
          assert.doesNotMatch(await tooltip.textContent(),/new-public|B{10}/);
          assert.ok(await publicKey.evaluate(input=>{
            const tip=document.getElementById(input.getAttribute("aria-describedby")).getBoundingClientRect();
            return tip.bottom <= input.getBoundingClientRect().top || tip.top >= input.getBoundingClientRect().bottom;
          }));
          await page.keyboard.press("Escape");
          await privateKey.focus();
          await page.evaluate(() => {
            const input=document.activeElement, original=window.wt;
            input.setSelectionRange(2,5);
            let language="ru", theme="light";
            window.__appearance=(l,t)=>{language=l; theme=t; window.__tick();};
            window.__restoreAppearance=()=>{window.wt=original; window.__tick();};
            window.wt=async (method,params)=>{
              const result=await original(method,params);
              if (method==="state") {result.settings.language=language; result.settings.theme=theme;}
              return result;
            };
            window.__focusedInput=input; window.__tick();
          });
          await page.waitForFunction(()=>document.documentElement.dataset.theme==="light");
          assert.equal(await page.evaluate(()=>document.activeElement===window.__focusedInput),true);
          await page.evaluate(()=>window.__appearance("en","light"));
          await page.waitForFunction(()=>document.documentElement.lang==="en");
          assert.deepEqual(await tabs.allTextContents(),["Remote server","Local interface","Split tunneling","DPI protection","Advanced"]);
          assert.deepEqual(await page.evaluate(()=>({tag:document.activeElement.tagName,
            start:document.activeElement.selectionStart,end:document.activeElement.selectionEnd})),{tag:"INPUT",start:2,end:5});
          await checkNarrowLayout();
          await page.locator('label[data-help="derivedPublic"]').hover();
          await checkHelp("derivedPublic",/derives this key/);
          await page.screenshot({path:path.join(out,`help-en-${scale}.png`)});
          await page.keyboard.press("Escape");
          await page.locator('label[data-help="MTU"]').hover();
          await checkHelp("MTU",/path to the server.*AmneziaWG S4/);
          await page.screenshot({path:path.join(out,`help-mtu-en-${scale}.png`)});
          await page.evaluate(()=>window.__restoreAppearance());
          await page.waitForFunction(()=>document.documentElement.lang==="ru");
          assert.equal(await tooltip.count(),0);
          const interactions=await page.evaluate(() => {
            const buttons=[...document.querySelectorAll(".subtabs button")], samples=[];
            for(let i=0;i<100;i++) {
              const start=performance.now(); buttons[i%buttons.length].click(); samples.push(performance.now()-start);
            }
            samples.sort((a,b)=>a-b);
            return {count:samples.length,p50:samples[50],p95:samples[95],max:samples.at(-1)};
          });
          console.log("editor tabs",scale,JSON.stringify(interactions));
          await page.getByRole("button",{name:"Изменить текст"}).click();
          await page.locator(".code-wrap .editor").waitFor();
          assert.ok(await page.locator(".syntax-section").count());
          const source=page.locator(".code-wrap .editor");
          const longLine="Long = "+"abcdefghij".repeat(16);
          await source.fill(["[Interface]","PrivateKey = synthetic",...Array(90).fill("# row"),
            longLine,"","# Extra settings","LastEntry = demo","EndMarker = end",""].join("\n"));
          await page.locator(".syntax-key").filter({hasText:"EndMarker"}).waitFor();
          await source.hover();
          await noHelp();
          for (const end of [true,false]) {
            await source.evaluate((el,end)=>{
              el.scrollTop=el.scrollHeight;
              el.scrollLeft=end ? el.scrollWidth : 0;
            },end);
            await page.waitForFunction(()=>{
              const s=document.querySelector(".syntax"),t=document.querySelector(".editor");
              return t.scrollTop>0 && s.scrollTop===t.scrollTop && s.scrollLeft===t.scrollLeft;
            },null,{timeout:1500});
          }
          // Select a word using its visible syntax position, not a textarea offset.
          const last=await page.locator(".syntax-key").filter({hasText:"LastEntry"}).boundingBox();
          await page.mouse.dblclick(last.x+last.width/3,last.y+last.height/2);
          assert.equal(await source.evaluate(el=>el.value.slice(el.selectionStart,el.selectionEnd).trim()),"LastEntry");
          await page.keyboard.press("Meta+Shift+s");
          assert.equal(await page.evaluate(()=>window.__calls.filter(([m])=>m==="save").length),0);
          await noHelp();
          await page.screenshot({path:path.join(out,'selection-'+scale+'.png')});
          // Files above the highlighting limit use only the native textarea.
          await source.fill("# synthetic row\n".repeat(4200)+"LastEntry = demo\n");
          await page.locator(".code-wrap.plain").waitFor({timeout:2000});
          assert.ok(await source.evaluate(el=>{
            const start=el.value.indexOf("LastEntry");
            el.setSelectionRange(start,start+9);
            return el.value.slice(el.selectionStart,el.selectionEnd)==="LastEntry" &&
              getComputedStyle(el,"::selection").color===getComputedStyle(el).color;
          }));
          await page.evaluate(() => {window.__closeResult=window.wtConfirmClose();});
          await page.getByRole("dialog").getByRole("button",{name:"Отмена"}).click();
          assert.equal(await page.evaluate(()=>window.__closeResult),false);
          assert.ok(await page.evaluate(()=>window.__calls.some(([m,p])=>m==="window" && p.action==="show")));
          await page.evaluate(() => {window.__closeResult=window.wtConfirmClose();});
          await page.getByRole("dialog").getByRole("button",{name:"Отбросить"}).click();
          assert.equal(await page.evaluate(()=>window.__closeResult),true);
          const beforeExit=await source.inputValue();
          await source.evaluate(el=>el.focus());
          await page.keyboard.insertText("ignored during disconnect");
          assert.equal(await source.inputValue(),beforeExit);
          await resumeAfterExit(page);
          await page.getByRole("button",{name:"Отбросить и закрыть"}).click();
          await page.getByRole("dialog").getByRole("button",{name:"Отбросить"}).click();
          await page.getByRole("button",{name:"Прочее"}).click();
          await page.locator(".settings-page select").first().selectOption("en");
          await page.getByRole("button",{name:"Advanced",exact:true}).waitFor();
          await page.locator(".settings-page select").nth(1).selectOption("light");
          assert.equal(await page.locator("html").getAttribute("data-theme"),"light");
          await page.locator(".settings-page select").nth(1).hover();
          await noHelp();
          await page.locator(".settings-page select").first().selectOption("ru");
          await page.getByRole("button",{name:"Прочее"}).waitFor();
          await page.locator(".settings-tabs button").first().click();
          await page.locator(".sidebar .tool-icon").first().click();
          const dialog=page.getByRole("dialog");
          await dialog.locator("select").hover();
          await noHelp();
          await dialog.locator('label[data-help="kind"]').hover();
          await checkHelp("kind",/VLESS/);
          await page.keyboard.press("Escape");
          assert.equal(await tooltip.count(),0);
          assert.equal(await dialog.isVisible(),true);
          await page.keyboard.press("Escape");
          assert.equal(await dialog.isVisible(),false);
          await page.evaluate(()=>{
            const profiles=window.__state.profiles;
            for(let i=0;i<60;i++) profiles.push({...profiles[2],id:"extra"+i,name:"Extra "+i});
            window.wtEvent("open",{section:"profiles",id:"extra59"});
          });
          await page.locator(".card-title h1").filter({hasText:"Extra 59"}).waitFor({timeout:2000});
          assert.ok(await page.locator(".profile-row.selected").evaluate(el=>{
            const r=el.getBoundingClientRect(),list=el.parentElement.getBoundingClientRect();
            return r.top>=list.top && r.bottom<=list.bottom+1;
          }));
          await checkProfileAutoScroll(page);
        } else {
          assert.equal(await page.locator("#external-ip").textContent(),"203.0.113.42 (NL, Amsterdam)");
          assert.ok(await page.locator(".country-flag").evaluate(el=>el.naturalWidth>0));
          await checkNarrowLayout();
          assert.equal(await page.locator(".select-trigger .profile-kind").textContent(),"AWG");
          await page.locator(".select-trigger").click();
          assert.deepEqual(await page.locator(".dropdown .profile-kind").allTextContents(),["AWG","Xray","SOCKS5"]);
          await page.locator(".select-trigger").click();
          assert.equal(await page.locator("#stat-loss").textContent(),"0,4%");
          await page.locator("#stat-loss").hover();
          await page.waitForTimeout(500);
          assert.equal(await page.locator('#help [role="tooltip"]:visible').count(),0);
          const statHelp=async key=>{
            const stat=page.locator("#stat-"+key);
            await stat.locator("..").locator("[data-help]").hover();
            const visible=page.locator('#help [role="tooltip"]:visible');
            await visible.waitFor({timeout:2200});
            assert.equal(await visible.getAttribute("id"),await stat.evaluate(n=>n.parentElement.getAttribute("aria-describedby")));
            assert.ok(await visible.evaluate(el=>{
              const rect=el.getBoundingClientRect();
              return rect.top>=7 && rect.left>=7 && rect.bottom<=innerHeight-7 && rect.right<=innerWidth-7;
            }));
            return visible.textContent();
          };
          assert.match(await statHelp("ping"),/Измерено: \d\d:\d\d:\d\d/);
          assert.match(await statHelp("loss"),/За сеанс: 0,12%/);
          await page.screenshot({path:path.join(out,`help-loss-${scale}.png`)});
          await page.evaluate(() => {
            window.__state.settings.language="en";
            window.__tick();
          });
          await page.waitForFunction(()=>document.querySelector("#stat-loss")?.textContent==="0.4%");
          assert.match(await statHelp("loss"),/Session: 0\.12%/);
          await page.screenshot({path:path.join(out,`help-loss-en-${scale}.png`)});
          await checkNarrowLayout();
          const metrics=await page.evaluate(async () => {
            const samples=[];
            for(let i=0;i<1000;i++) {
              const start=performance.now(); window.__tick();
              for(let j=0;j<12;j++)await Promise.resolve();
              samples.push(performance.now()-start);
            }
            samples.sort((a,b)=>a-b);
            return {count:samples.length,p50:samples[500],p95:samples[950],max:samples.at(-1),calls:window.__calls.length};
          });
          console.log("snapshot",scale,JSON.stringify(metrics));
          assert.equal(metrics.calls,1003);
          const gating=await page.evaluate(async () => {
            const original=window.wt; let attempts=0, release;
            const gate=new Promise(resolve=>{release=resolve;});
            window.wt=async (method,params) => {
              if(method==="state") {attempts++; await gate;}
              return original(method,params);
            };
            for(let i=0;i<100;i++) window.__tick();
            const before=attempts; release(); await new Promise(resolve=>setTimeout(resolve,0));
            const after=attempts; window.wt=original;
            return {before,after};
          });
          assert.deepEqual(gating,{before:1,after:1});
          await page.locator(".select-trigger").click();
          await page.getByRole("option").last().click();
          await page.locator(".select-trigger .profile-kind").filter({hasText:"SOCKS5"}).waitFor();
          await page.getByRole("button",{name:"Preferences",exact:true}).click();
          assert.ok(await page.evaluate(()=>window.__calls.some(([m,p])=>m==="openSettings" && p.section==="profiles" && p.id==="three")));
          await page.getByRole("button",{name:"Close",exact:true}).click();
          assert.ok(await page.evaluate(()=>window.__calls.some(([m,p])=>m==="window" && p.action==="hide")));
          await page.mouse.move(2,2);
          for (const language of ["ru","en"]) {
            await page.evaluate(lang=>{
              window.__state.settings.language=lang;
              const now=Math.floor(Date.now()/1000);
              Object.assign(window.__state.profiles[2],{name:lang==="ru"?"Париж":"Paris",state:"connected",active:true,
                since:now-67,externalIP:{address:"203.0.113.8",country:"NL",city:"Amsterdam"},
                quality:"tcp",rttMs:58.83,rttAt:now,tx:277176,rx:116234650,tcpTimeouts:0});
              window.__tick();
            },language);
            await page.locator("#stat-ping").waitFor();
            await page.waitForFunction(lang=>document.documentElement.lang===lang,language);
            const select=page.locator(".select-trigger");
            await select.press("ArrowDown");
            await page.locator(".dropdown [aria-selected=true]:focus").waitFor({timeout:2000});
            await page.keyboard.press("ArrowUp");
            assert.equal(await page.locator(".dropdown :focus .profile-kind").textContent(),"Xray");
            await page.keyboard.press("Escape");
            assert.ok(await select.evaluate(el=>document.activeElement===el && el.getAttribute("aria-expanded")==="false"));
            assert.equal(await page.locator("#stat-loss").textContent(),"0");
            assert.equal(await page.locator("#stat-ping").textContent(),language==="ru"?"58,83 мс":"58.83 ms");
            assert.match(await page.locator("#stat-ping").locator("..").textContent(),/Ping/);
            await page.screenshot({path:path.join(out,`proxy-${language}-${scale}.png`)});
            for (const height of [610,530,430]) {
              await page.setViewportSize({width:390,height});
              const checkFit=async () => {
                const overflow=await page.locator(".main-center").evaluate(el=>[el.className,el.scrollHeight-el.clientHeight,el.scrollWidth-el.clientWidth]);
                assert.ok(overflow[1]<=1 && overflow[2]<=1,language+" proxy panel "+height+" "+overflow);
                assert.ok(await page.locator(".main-actions").evaluate(el=>el.getBoundingClientRect().bottom<=innerHeight));
              };
              await checkFit();
              const positions=()=>page.locator(".power,.status,.server,.select-trigger").evaluateAll(items=>items.map(el=>{
                const {left,width,top}=el.getBoundingClientRect();
                return [Math.round(left+width/2),top];
              }));
              const connected=await positions();
              await page.evaluate(()=>{window.__state.selected="one";window.__state.profiles[0].active=false;window.__state.profiles[0].state="off";window.__tick();});
              await page.locator(".power:not(.on)").waitFor();
              assert.deepEqual(await positions(),connected,language+" panel moved at "+height);
              await page.evaluate(()=>{window.__state.selected="three";window.__tick();});
              await page.locator("#stat-ping").waitFor();
            }
            await page.setViewportSize(viewport);
            const conflict=language==="ru"
              ? "Конфликт профилей «Office · SOCKS5» и «Office · Xray» (одно приложение: demo)"
              : "“Office · SOCKS5” and “Office · Xray” both route traffic for “demo”.";
            await page.evaluate(message=>{
              const original=window.wt;
              window.wt=async (method,params)=>{
                if(method==="start"){
                  window.wt=original;
                  Object.assign(window.__state.profiles[2],{state:"error",error:message});
                  throw new Error(message);
                }
                return original(method,params);
              };
              Object.assign(window.__state.profiles[2],{state:"off",active:false,error:""});
              window.__tick();
            },conflict);
            await page.locator(".power:not(.on)").click({timeout:3000});
            const dialog=page.getByRole("dialog",{name:language==="ru"?"Ошибка":"Error",exact:true});
            await dialog.waitFor({timeout:3000});
            assert.equal(await dialog.locator("p").textContent(),conflict);
            assert.ok(await dialog.evaluate(el=>el.scrollWidth<=el.clientWidth && el.scrollHeight<=el.clientHeight));
            const close=dialog.getByRole("button",{name:language==="ru"?"Закрыть":"Close",exact:true});
            assert.ok(await close.evaluate(el=>el===document.activeElement && el.getBoundingClientRect().bottom<=innerHeight));
            await page.screenshot({path:path.join(out,`conflict-${language}-${scale}.png`)});
            await page.keyboard.press("Enter");
            await dialog.waitFor({state:"hidden",timeout:3000});
            await page.evaluate(()=>{window.__state.profiles[2].error="";});
          }
        }
        for(const language of ["ru","en"]){
          await page.evaluate(async lang=>{
            window.__state.settings.language=lang;
            window.__state.online=false;
            window.__state.profiles.forEach(p=>{p.state="off";p.active=false;});
            window.wtEvent("update",{available:"0.2.1-beta.4"});
            window.__tick();
          },language);
          if(mode==="main"){
            const link=page.locator(".service-link");
            await link.waitFor();
            await link.focus();
            await page.keyboard.press("Enter");
            assert.ok(await page.evaluate(()=>window.__calls.some(([m,p])=>m==="openSettings"&&p.section==="service")));
            await page.screenshot({path:path.join(out,`offline-${language}-${scale}.png`)});
          }else{
            for(const section of ["service","advanced","about"]){
              await page.evaluate(s=>window.wtEvent("open",{section:s}),section);
              await page.locator(`#maintenance[data-section="${section}"] button`).first().waitFor({timeout:3000});
              assert.ok(await page.locator("#maintenance button").evaluateAll(items=>items.every(el=>{
                const r=el.getBoundingClientRect();
                return r.left>=0 && r.right<=innerWidth && r.bottom<=innerHeight && el.scrollWidth<=el.clientWidth+1;
              })),section+" "+language+" controls should fit before focus");
              await page.locator("#maintenance button").first().focus();
              if(section==="about") {
                await page.evaluate(()=>{window.__maintenance.service.mode="setup";window.wtEvent("update",{available:"0.2.1-beta.4"});});
                await page.locator("#maintenance button.primary").filter({hasText:language==="ru"?"Скачать":"Download"}).waitFor({timeout:2000});
              }
              await page.screenshot({path:path.join(out,`${section}-${language}-${scale}.png`)});
            }
          }
          const clipped=await page.evaluate(()=>[...document.querySelectorAll(".settings-tabs,#maintenance button,.service-link,.main-actions button")].filter(el=>{
            const r=el.getBoundingClientRect();
            return r.width && (r.left<0||r.right>innerWidth+1||r.bottom>innerHeight+1||el.scrollWidth>el.clientWidth+1);
          }).map(el=>el.textContent));
          assert.deepEqual(clipped,[]);
        }
        if (mode==="settings") {
          await page.evaluate(()=>window.wtEvent("open",{section:"general"}));
          const multiple=page.getByRole("checkbox",{name:"Allow multiple connections"});
          await multiple.uncheck();
          await page.waitForFunction(()=>window.__state.settings.multiConnect===false);
          await page.locator(".settings-page select").first().selectOption("selected");
          await page.waitForFunction(()=>window.__state.settings.startup==="selected");
          await page.evaluate(()=>{
            window.__state.profiles[1].name=window.__state.profiles[0].name;
            window.__tick();
          });
          let currentLanguage="en";
          for (const language of ["ru","en"]) {
            await page.evaluate(()=>window.wtEvent("open",{section:"advanced"}));
            await page.getByLabel(currentLanguage==="ru"?"Язык":"Language",{exact:true}).selectOption(language);
            await page.waitForFunction(lang=>document.documentElement.lang===lang,language);
            await page.waitForFunction(lang=>window.__state.settings.language===lang,language);
            await page.evaluate(()=>window.wtEvent("open",{section:"general"}));
            const startup=page.getByLabel(language==="ru"?"Профиль для автоподключения":"Startup profile");
            await startup.waitFor();
            const options=await startup.locator("option").allTextContents();
            const name=await page.evaluate(()=>window.__state.profiles[0].name);
            assert.deepEqual(options.slice(1,3),[name+" · AWG",name+" · Xray"]);
            for (const id of ["one","two"]) {
              await startup.selectOption(id);
              await page.waitForFunction(value=>window.__state.settings.autoProfiles[0]===value,id);
              assert.equal(await startup.inputValue(),id);
            }
            await page.screenshot({path:path.join(out,`single-${language}-${scale}.png`)});
            currentLanguage=language;
          }
          await page.evaluate(()=>{
            window.__state.profiles[1].name="Работа";
            window.__tick();
          });
          await page.evaluate(()=>window.wtEvent("open",{section:"advanced"}));
          await page.getByRole("checkbox",{name:"Hide external IP and location"}).check();
          await page.waitForFunction(()=>window.__state.settings.hideExternalIP===true);
          await page.evaluate(()=>{
            window.__state.online=true;
            Object.assign(window.__state.profiles[0],{active:true,state:"connected"});
            window.__state.settings.confirmDisconnect=true;
            window.__tick();
          });
          await page.evaluate(()=>window.wtEvent("open",{section:"profiles",id:"one"}));
          const second=page.locator(".profile-row").nth(1);
          await second.dblclick();
          await page.getByRole("dialog",{name:"Switch profile"}).getByRole("button",{name:"Cancel"}).click();
          assert.equal(await page.evaluate(()=>window.__state.selected),"one");
          await second.dblclick();
          await page.getByRole("dialog",{name:"Switch profile"}).getByRole("button",{name:"Yes"}).click();
          await page.waitForFunction(()=>window.__state.selected==="two");
          await page.evaluate(()=>{window.__state.settings.multiConnect=true;window.__state.selected="one";window.__tick();});
          await page.locator(".profile-row.selected .dot[data-profile-id=one]").waitFor({timeout:3000});
          await page.evaluate(()=>{window.__state.settings.confirmDisconnect=false; window.__calls.length=0; window.__tick();});
          await second.dblclick();
          await page.waitForFunction(()=>window.__calls.some(([m,p])=>(m==="stop" || m==="start") && p.id==="two"),null,{timeout:3000});
          assert.equal(await page.evaluate(()=>window.__state.selected),"two");
        }
        await context.close();
      }
    }
    assert.deepEqual(failures,[]);
  } finally {await browser.close();}
})().catch(err=>{console.error(err);process.exitCode=1;});
