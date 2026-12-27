// The native host owns update preferences and decides which operations
// are available. The profile list supplies labels for the VPN selector.
const maintenanceText = {
  ru: {
    appearance:"Внешний вид", updateBadge:"Обновить до",
    service:"Служба", configureService:"Настроить службу", serviceTitle:"Служба Windows",
    deployment:"Тип установки", portable:"Portable", setup:"Установленная версия", clientVersion:"Версия клиента",
    serviceVersion:"Версия службы", serviceState:"Состояние", svc_running:"Работает", svc_stopped:"Остановлена",
    buildMismatch:"Клиент и служба из разных сборок. Управление подключениями недоступно. Действующие туннели могут оставаться активными.",
    svc_pending:"Изменение состояния…", svc_broken:"Требуется восстановление", svc_missing:"Не установлена",
    svc_unknown:"Не удалось проверить", svc_install:"Установить службу", svc_start:"Запустить",
    svc_restart:"Перезапустить", svc_upgrade:"Обновить службу", svc_remove:"Удалить службу", svc_repair:"Восстановить",
    managedBySetup:"Службой управляет установщик Tungsten. Для восстановления запустите установщик повторно.",
    needsService:"Установите службу для подключения туннелей. Профили и настройки сохранятся.",
    removeService:"Подключения прервутся. Профили сохранятся, а разрешения на выполнение скриптов будут сброшены. Удалить службу?",
    interruptService:"Активные подключения прервутся. Во время остановки службы трафик может идти напрямую. Продолжить?",
    doingService:"Ожидание подтверждения и завершения операции…", maintenanceFailed:"Не удалось завершить операцию. Проверьте состояние службы.",
    package:"Не удалось проверить файлы или права доступа. Распакуйте полный архив в отдельную папку.",
    setupBusy:"Закройте другие экземпляры Tungsten и дождитесь завершения установки.",
    ownerMismatch:"Хранилище принадлежит другому пользователю Windows.", olderVersion:"Откат службы на старую версию запрещён.",
    recoveryRequired:"Восстановление не завершено. Резервные файлы оставлены для проверки администратором.",
    cancelled:"Операция отменена.", setupFailed:"Установщик не запущен или запрос прав отменён.",
    appUpdates:"Обновление приложения", updateChannel:"Канал обновлений", stable:"Стабильный", beta:"Бета",
    updateInterval:"Проверять обновления", daily:"Ежедневно", weekly:"Раз в неделю", monthly:"Раз в 30 дней", never:"Только вручную",
    updateNotifications:"Уведомлять о новых версиях в трее", nextCheck:"Следующая проверка", lastCheck:"Последняя проверка",
    updateVPN:"Использовать VPN для обновлений", updateVPNProfile:"Профиль", updateVPNAuto:"Автоматически",
    updateVPNMissing:"Профиль недоступен", vpnFailed:"Не удалось использовать выбранный VPN. Прямое соединение не включено.",
    updateVia:"Через VPN",
    checkUpdate:"Проверить обновления", checking:"Проверяем обновления…", current:"Установлена последняя версия.",
    available:"Доступна версия", skipUpdate:"Пропустить версию", skipped:"Версия пропущена.", changes:"Что нового",
    installUpdate:"Скачать и установить", openRelease:"Открыть релиз на GitHub", downloading:"Загрузка", launching:"Запуск установщика…",
    failed:"Не удалось получить обновление с GitHub. Повторите попытку позже.", untrusted:"Проверка обновления не пройдена. Установка заблокирована.",
    noKey:"В этой сборке нет ключа проверки. Скачайте установщик со страницы выпуска.", soon:"В ближайшее время",
    updateQuestion:"После загрузки Tungsten закроется, а служба перезапустится. Подключения прервутся, и трафик может пойти напрямую. Продолжить?"
  },
  en: {
    appearance:"Appearance", updateBadge:"Update to",
    service:"Service", configureService:"Configure service", serviceTitle:"Windows service", deployment:"Installation",
    portable:"Portable", setup:"Installed", clientVersion:"Client version", serviceVersion:"Service version", serviceState:"Status",
    svc_running:"Running", svc_stopped:"Stopped", svc_pending:"Changing state…", svc_broken:"Repair required",
    buildMismatch:"Client and service builds differ. Connection controls are unavailable. Existing tunnels may still be active.",
    svc_missing:"Not installed", svc_unknown:"Unavailable", svc_install:"Install service", svc_start:"Start",
    svc_restart:"Restart", svc_upgrade:"Update service", svc_remove:"Remove service", svc_repair:"Repair",
    managedBySetup:"Tungsten Setup manages this service. Run Setup again to repair it.",
    needsService:"Install the service to connect tunnels. Your profiles and settings will be kept.",
    removeService:"Connections will stop. Profiles will be kept and script approvals will be cleared. Remove the service?",
    interruptService:"Active connections will stop. Traffic may go directly through Windows while the service is down. Continue?",
    doingService:"Waiting for approval and completion…", maintenanceFailed:"Operation failed. Check the service status.",
    package:"Cannot verify files or permissions. Extract the full archive into a separate folder.",
    setupBusy:"Close other instances of Tungsten and wait for Setup to finish.",
    ownerMismatch:"The profile store belongs to another Windows user.", olderVersion:"Service downgrades are blocked.",
    recoveryRequired:"Rollback incomplete. Backup files were retained for administrator review.",
    cancelled:"Operation cancelled.", setupFailed:"Setup did not start or elevation was cancelled.",
    appUpdates:"Application updates", updateChannel:"Update channel", stable:"Stable", beta:"Beta",
    updateInterval:"Check for updates", daily:"Daily", weekly:"Weekly", monthly:"Every 30 days", never:"Manually only",
    updateNotifications:"Show update notifications in the system tray", nextCheck:"Next check", lastCheck:"Last checked",
    updateVPN:"Use VPN for updates", updateVPNProfile:"Profile", updateVPNAuto:"Automatic",
    updateVPNMissing:"Profile unavailable", vpnFailed:"Could not use the selected VPN. No direct connection was attempted.",
    updateVia:"Via VPN",
    checkUpdate:"Check for updates", checking:"Checking for updates…", current:"Tungsten is up to date.",
    available:"Version available", skipUpdate:"Skip this version", skipped:"Version skipped.", changes:"What’s new",
    installUpdate:"Download and install", openRelease:"Open release on GitHub", downloading:"Downloading", launching:"Starting Setup…",
    failed:"Could not get the update from GitHub. Try again later.", untrusted:"Update verification failed. Installation blocked.",
    noKey:"This build has no verification key. Get the installer from the release page.", soon:"Shortly",
    updateQuestion:"After the download, Tungsten will close and the service will restart. Connections will stop and traffic may go directly through Windows. Continue?"
  }
};

function createMaintenance({node,replace,button,note,field,check,fold,call,run,confirm,modal,report,t,locale,refresh,save,navigate,connectionProfiles}) {
  let service={},updates={channel:"stable",interval:"daily",notify:true,vpn:false,vpnProfile:""},pending=false,serial=0;
  let loaded=false,saving=null,profileSignature="";
  const stamp = time => time ? new Date(time*1000).toLocaleString(locale()) : "—";
  const row = (label,value) => node("div",{class:"maintenance-row"},node("span",{class:"muted",text:t(label)}),value);
  const localError = error => new Error(t(error?.message || "maintenanceFailed"));
  async function load() {
    const id=++serial;
    const result=await call("maintenance");
    if (id!==serial || !result?.updates) return;
    const signature=result.updates.vpn ? JSON.stringify(connectionProfiles()) : "";
    if (loaded && signature===profileSignature && JSON.stringify(result.service)===JSON.stringify(service) && JSON.stringify(result.updates)===JSON.stringify(updates)) return;
    profileSignature=signature;
    service=result.service; updates=result.updates; loaded=true;
    render();
  }
  async function action(method,params) {
    try {await call(method,params);}
    catch (e) {report(localError(e));}
    finally {await load();}
  }
  const edits=[];
  function change(key,value) {
    edits.push({[key]:value});
    if (saving) return;
    saving=Promise.resolve().then(saveOptions);
    return saving;
  }
  // Exit waits for the entire queue. An accepted edit must not hide an
  // earlier failure, and a failed edit must not block independent changes.
  async function saveOptions() {
    let failure;
    try {
      while (edits.length) {
        const options={channel:updates.channel,interval:updates.interval,notify:updates.notify,vpn:!!updates.vpn,vpnProfile:updates.vpnProfile || "",...edits.shift()};
        try {
          await call("updateOptions",options);
          // A poll can supersede load(). Base the next write on the
          // options the host just accepted even if that happens.
          Object.assign(updates,options);
          render();
          await load();
        } catch (error) {
          failure ||= localError(error);
          render();
        }
      }
      if (failure) throw failure;
    } finally {saving=null;}
  }
  async function manage(actionName) {
    if (pending) return;
    if (actionName==="remove") {
      if (!await confirm("svc_remove","removeService",true)) return;
    } else if (["restart","upgrade","repair"].includes(actionName) && !await confirm("svc_"+actionName,"interruptService")) return;
    await save();
    pending=true; render();
    try {await action("manageService",{action:actionName});}
    finally {pending=false; render(); await refresh(true);}
  }
  function servicePanel() {
    const s=service;
    const build=(version,hash)=>hash ? version+" · "+hash.slice(0,12) : version || "—";
    const action=name=>button("svc_"+name,run(()=>manage(name)),name==="remove"?"btn danger":"btn primary","shield",pending);
    return [
      row("serviceState",node("strong",{class:"service-state "+s.status,text:t("svc_"+(s.status||"unknown"))})),
      row("deployment",t(s.mode||"portable")),row("clientVersion",build(s.client,s.clientHash)),row("serviceVersion",build(s.service,s.installedHash)),
      s.mismatch ? note("buildMismatch","warn") : null,
      s.managed ? note("managedBySetup") : s.status==="missing" ? note("needsService") : null,
      !s.managed ? node("div",{class:"button-row"},s.action ? action(s.action) : null,
        s.repairable ? action("repair") : null,s.removable ? action("remove") : null) : null,
      pending ? note("doingService") : null
    ];
  }
  async function updateAction(method) {
    while (saving) await saving;
    await action(method);
  }
  function updatePanel(advanced) {
    const u=updates;
    const busy=["checking","downloading","launching"].includes(u.phase);
    const checkNow=button("checkUpdate",run(()=>updateAction("checkUpdate")),"btn","refresh",busy);
    const options=(key,label,values)=>field(label,u[key],run(v=>change(key,v)),{choices:values.map(v=>[v,v])});
    const pick=()=>node("div",{class:"field-grid"},
      options("channel","updateChannel",["stable","beta"]),options("interval","updateInterval",["daily","weekly","monthly","never"]));
    const connections=advanced && u.vpn && connectionProfiles();
    const vpnProfile=()=>{
      const choices=[["",t("updateVPNAuto")],...connections];
      if (u.vpnProfile && !connections.some(([id])=>id===u.vpnProfile))
        choices.push([u.vpnProfile,t("updateVPNMissing")]);
      return node("div",{class:"update-vpn-profile"},field("updateVPNProfile",u.vpnProfile || "",
        run(v=>change("vpnProfile",v)),{choices,literalLabels:true,help:"updateVPNProfile"}));
    };
    const status=u.phase && u.phase!=="available" ? node("div",{role:"status",class:"update-status "+u.phase,
      text:t(u.phase)+(u.phase==="downloading"?" "+u.progress+"%":"")}) : null;
    const route=u.route && ["checking","downloading"].includes(u.phase) ?
      node("div",{class:"muted update-route",text:t("updateVia")+" · "+u.route}) : null;
    if (advanced) return [pick(),row(u.interval==="never"?"lastCheck":"nextCheck",
      u.interval==="never"?stamp(u.last):u.next*1000>Date.now()?stamp(u.next):t("soon")),
      check("updateNotifications",u.notify,run(v=>change("notify",v))),
      check("updateVPN",!!u.vpn,run(v=>change("vpn",v))),
      connections ? vpnProfile() : null,route,
      node("div",{class:"button-row"},checkNow,status || (u.available?
        button(t("available")+" "+u.available,run(()=>navigate("about")),"service-link update-result") : null))];
    const setup=service.mode==="setup" && u.signed!==false;
    const primary=setup?"installUpdate":"openRelease";
    const install=async ()=>{
      if (setup) {
        // A failed write clears saving while the confirmation is still open.
        const pendingOptions=saving;
        if (!await confirm("installUpdate","updateQuestion")) return;
        await pendingOptions;
      }
      await save();
      if (setup) await updateAction(primary);
      else await action(primary);
    };
    return [row("lastCheck",stamp(u.last)),status,route,
      u.available ? node("div",{class:"release-info"},
        node("strong",{text:t("available")+" "+u.available}),
        service.mode==="setup" && !setup ? note("noKey","warn") : null,
        node("div",{class:"button-row"},
          u.phase==="downloading" ? button("cancel",run(()=>action("cancelUpdate"))) :
          button(primary,run(install),"btn primary",setup?"receive":"globe",busy),
          setup ? button("openRelease",run(()=>action("openRelease")),"btn","globe",busy) : null,
          u.notes ? button("changes",run(()=>modal("changes",node("div",{class:"release-notes",text:u.notes}),[{label:"close",value:true}]))) : null,
          button("skipUpdate",run(()=>action("skipUpdate")),"btn",null,busy))) : null,
      node("div",{class:"button-row"},checkNow)];
  }
  function render() {
    const host=document.querySelector("#maintenance");
    if (!host) return;
    const page=host.getAttribute("data-section");
    const focus=host.contains(document.activeElement)?document.activeElement:null;
    const controls="button,select,input";
    const index=focus?[...host.querySelectorAll(controls)].indexOf(focus):-1;
    replace(host,...(page==="service"?servicePanel():updatePanel(page==="advanced")));
    // Saving one option submits all options. Never submit the placeholders.
    if (page==="advanced" && (!loaded || ["checking","downloading","launching"].includes(updates.phase)))
      for(const field of host.querySelectorAll("select,input")) field.disabled=true;
    if (index>=0) host.querySelectorAll(controls)[index]?.focus({preventScroll:true});
    const version=document.querySelector("#client-version");
    if (version&&service.client) version.textContent=t("version")+" "+service.client+" · "+t(service.mode);
  }
  function mount(content,page) {
    content.append(fold(page==="service"?"serviceTitle":"appUpdates",page==="service"?"server":"refresh",
      node("div",{id:"maintenance","data-section":page})));
    render(); load().catch(report);
  }
  return {mount,load,get pendingOptions() {return saving;}};
}
