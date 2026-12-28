(() => {
  "use strict";

  const $ = (selector, root = document) => root.querySelector(selector);
  // Profiles can contain more rules or lines than a single variadic DOM
  // call accepts. append treats strings as text, including imported values.
  const append = (parent, children) => {
    for (const child of children.flat(Infinity)) {
      if (child != null && child !== false) parent.append(child);
    }
  };
  const node = (tag, attrs = {}, ...children) => {
    const n = document.createElement(tag);
    for (const [key, value] of Object.entries(attrs)) {
      if (value === undefined || value === null || value === false) continue;
      if (key === "class") n.className = value;
      else if (key === "text") n.textContent = value;
      else if (key === "on") for (const [event, fn] of Object.entries(value)) n.addEventListener(event, fn);
      else if (key === "checked" || key === "disabled" || key === "hidden" || key === "readOnly") n[key] = !!value;
      else if (key === "value") n.value = value;
      else n.setAttribute(key, value === true ? "" : String(value));
    }
    append(n,children);
    return n;
  };
  const help = createTooltips(node, () => language);
  const replace = (n, ...children) => {
    help.beforeReplace(n);
    n.replaceChildren();
    append(n,children);
  };
  const icons = {
    back:"M20 12H4m7-7-7 7 7 7", next:"m9 6 6 6-6 6",
    brand: "M2 5h4l2.2 11L11 7h3l2.8 9L19 5h4l-4.1 15h-4L12.5 11 10 20H6z",
    minus: "M5 12h14", close: "m6 6 12 12M18 6 6 18", square: "M5 5h14v14H5z",
    refresh:"M20 7v5h-5M4 17v-5h5m-4-1a8 8 0 0 1 14-4l1 5M4 12l1 5a8 8 0 0 0 14-4",
    down: "m6 9 6 6 6-6", plus: "M12 5v14M5 12h14", plusCircle:"M12 2a10 10 0 1 0 0 20 10 10 0 0 0 0-20ZM12 7v10M7 12h10", settings: "M9 3h6l.7 2.5 2 .9 2.4-1.1 2.5 4.3-2 1.8v2.2l2 1.8-2.5 4.3-2.4-1.1-2 .9L15 22H9l-.7-2.5-2-.9-2.4 1.1-2.5-4.3 2-1.8v-2.2l-2-1.8 2.5-4.3 2.4 1.1 2-.9L9 3Zm3 6a3 3 0 1 0 0 6 3 3 0 0 0 0-6Z",
    log: "M5 2h10l5 5v15H5zM15 2v6h5M8 12h9M8 16h9M8 19h6",
    info: "M12 2a10 10 0 1 0 0 20 10 10 0 0 0 0-20ZM12 10v7m0-10v1",
    profile: "M4 5h16v5H4zM4 14h16v5H4zM7 7.5h.2M7 16.5h.2M11 7.5h6M11 16.5h6",
    network: "M12 2a10 10 0 1 0 0 20 10 10 0 0 0 0-20ZM2 12h20M12 2c-6 5-6 15 0 20m0-20c6 5 6 15 0 20",
    shield: "m12 2 9 4v6c0 5-4 8-9 10-5-2-9-5-9-10V6l9-4Zm-4 10 3 3 5-6",
    advanced: "M12 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8ZM12 2v3m0 14v3M2 12h3m14 0h3M5 5l2 2m10 10 2 2M19 5l-2 2M7 17l-2 2",
    server: "M3 3h18v6H3zM3 15h18v6H3zM6 6h2m-2 12h2M11 6h7m-7 12h7",
    local: "M3 4h18v13H3zM8 21h8m-4-4v4",
    split: "M5 21v-6c0-4 7-5 7-10V3m-4 4 4-4 4 4m-4 5c5 0 7 3 7 7m-3-3 3 3 3-3",
    key: "M8 3a5 5 0 1 0 3 9l8 8 3-3-2-2 1-2-2-2-2 1-4-4a5 5 0 0 0-5-5Zm-2 5h.2",
    edit: "m4 16 12-12 4 4L8 20l-5 1 1-5Zm10-10 4 4",
    text: "M4 4h16v16H4zM8 8h8m-4 0v9m-3 0h6",
    copy: "M8 8h12v13H8zM4 16V3h12v3",
    trash: "M4 6h16M9 6V3h6v3m3 0-1 15H7L6 6m4 4v7m4-7v7",
    import: "M3 8V5h7l2 3h9v12H3V8Zm9 2v7m-3-3 3 3 3-3",
    export: "M4 7v14h16V7M12 2v13m-4-4 4 4 4-4",
    exportAll: "M3 16v5h18v-5M8 3v12m-3-3 3 3 3-3M16 3v12m-3-3 3 3 3-3",
    file: "M5 2h10l5 5v15H5zM15 2v6h5",
    folder: "M2 6h8l2 3h10v11H2z",
    up: "M12 21V3m-7 7 7-7 7 7",
    receive: "M12 3v18m-7-7 7 7 7-7",
    check: "m4 12 5 5L20 6", warning: "M12 2 1 21h22L12 2Zm0 6v6m0 3v1",
    globe: "M12 2a10 10 0 1 0 0 20 10 10 0 0 0 0-20ZM2 12h20M12 2c-6 5-6 15 0 20m0-20c6 5 6 15 0 20Z",
    terminal: "M3 4h18v16H3zM6 8l4 4-4 4m6 0h5"
  };
  const icon = (name, size = 20) => {
    const ns = "http://www.w3.org/2000/svg";
    const svg = document.createElementNS(ns, "svg");
    for (const [k,v] of Object.entries({viewBox:"0 0 24 24", width:size, height:size, "aria-hidden":"true"})) svg.setAttribute(k,v);
    const p = document.createElementNS(ns, "path");
    p.setAttribute("d", icons[name] || icons.info);
    p.setAttribute("fill", name === "brand" ? "currentColor" : "none");
    p.setAttribute("stroke", name === "brand" ? "none" : "currentColor");
    p.setAttribute("stroke-width", "1.7");
    p.setAttribute("stroke-linecap", "round"); p.setAttribute("stroke-linejoin", "round");
    svg.append(p); return svg;
  };
  const strings = {
    ru: {
      settings:"Параметры", profiles:"Профили", general:"Общие", network:"Сеть", security:"Безопасность", advanced:"Прочее", logs:"Журналы", about:"О программе",
      off:"Не подключено", starting:"Подключение", ready:"Готов", connected:"Подключено", stopping:"Отключение", error:"Ошибка подключения",
      selected:"Выбранный профиль", active:"Активно", split:"Раздельное туннелирование", edit:"Изменить", editText:"Изменить текст",
      uptime:"Время работы", send:"Отправлено", receive:"Получено", totalSent:"Всего отправлено", totalReceived:"Всего получено", ping:"Задержка", loss:"Потери",
      import:"Импортировать", log:"Журнал", noProfiles:"Нет профилей", addProfile:"Добавить профиль", connect:"Подключить", disconnect:"Отключить", close:"Закрыть", minimize:"Свернуть",
      save:"Сохранить", cancel:"Отмена", discard:"Отбросить", yes:"Да", no:"Нет", name:"Имя", create:"Создать", rename:"Переименовать", duplicate:"Дублировать",
      remove:"Удалить", export:"Экспорт", exportAll:"Экспорт всех", files:"Из файлов", link:"Из буфера обмена", open:"Открыть", errorTitle:"Ошибка", warning:"Предупреждение",
      unsaved:"Есть несохранённые изменения.", discardQuestion:"Сохранить изменения перед закрытием?", deleteQuestion:"Удалить профиль?", exit:"Выход", exitQuestion:"Отключить активные подключения при выходе?",
      remote:"Удалённый сервер", local:"Локальный интерфейс", dpi:"Защита DPI", connection:"Подключение",
      ruleStatus:"Состояние", applications:"Приложения", networks:"Сети", exceptionsOnly:"Исключения",
      allowedApps:"Туннелируемые приложения", excludeApps:"Нетуннелируемые приложения", allowedNets:"Туннелируемые сети и адреса", excludeNets:"Исключённые сети и адреса",
      networksRequired:"Нужна хотя бы одна сеть или IP-адрес. Чтобы заменить запись, дважды щёлкните по ней или нажмите F2.",
      pendingRule:"Нажмите Enter, чтобы применить правку правила, или Esc, чтобы отменить её.",
      duplicateRule:"Такое правило уже есть в списке. Измените значение или нажмите Esc.",
      editingRule:"Запись редактируется",
      localRules:"Использовать правила профиля", globalRules:"Глобальные правила", bypass:"Обход локальной сети", inherit:"По умолчанию", on:"Включено", disabled:"Выключено",
      failure:"При обрыве связи", block:"Блокировать (Kill Switch)", fallback:"Выбрать другой профиль", direct:"Напрямую", scripts:"Скрипты",
      add:"Добавить", folder:"Папка", file:"Файл", processes:"Процессы", up:"Выше", down:"Ниже", show:"Показать", hide:"Скрыть", generate:"Создать ключ",
      selectProcess:"Выбор процесса", processFilter:"Поиск по имени, пользователю или пути", allUsers:"Все пользователи",
      processName:"Процесс", processOwner:"Пользователь", processPath:"Путь к файлу", usePath:"Добавить полный путь",
      noPath:"Путь недоступен", nameOnly:"Путь недоступен. Снимите флажок, чтобы добавить процесс по имени.",
      matchName:"Правило действует для всех файлов с таким именем.", matchPath:"Правило действует только для выбранного файла.",
      loadingProcesses:"Загрузка процессов…", processFailed:"Не удалось получить список процессов.",
      multiConnect:"Разрешить одновременные подключения", multiBusy:"Чтобы выключить этот режим, оставьте не более одного активного подключения.",
      switchProfile:"Сменить профиль", switchQuestion:"Отключить текущий профиль и подключить выбранный?",
      startupSingle:"Подключать один профиль", startupProfile:"Профиль для автоподключения",
      hideExternalIP:"Скрывать внешний IP и местоположение", externalIP:"Внешний IP", locating:"Определяем внешний IP…", noIP:"Внешний IP недоступен",
      startup:"Запуск", startupOff:"Отключено", startupRestore:"Восстанавливать предыдущие", startupSelected:"Подключать выбранные", launch:"Запускать интерфейс при входе",
      minimized:"Запускать свёрнутым", connectOnLaunch:"Подключать при запуске интерфейса", closeToTray:"Сворачивать в трей при закрытии",
      confirmExit:"Спрашивать при выходе", disconnectOnExit:"Отключать подключения при выходе", confirmDisconnect:"Подтверждать отключение",
      confirmReconnect:"Подтверждать переподключение", confirmDelete:"Подтверждать удаление", notifications:"Уведомления в трее",
      language:"Язык", auto:"Автоматически", theme:"Тема", dark:"Тёмная", light:"Светлая", system:"Системная", encryption:"Шифровать профили через DPAPI",
      encryptionInfo:"DPAPI привязывает шифрование к компьютеру. Любой пользователь этого компьютера с копией файла сможет его расшифровать. Экспорт содержит открытые данные.", logLevel:"Уровень журнала", logLimit:"Максимум записей",
      createProfile:"Создать профиль", exportProfile:"Экспортировать", exportProfiles:"Экспортировать все",
      moveProfileUp:"Переместить профиль вверх", moveProfileDown:"Переместить профиль вниз",
      allProfiles:"Все профили", deletedProfile:"Удалённый профиль", globalFailure:"Действие по умолчанию", clearAll:"Очистить весь журнал",
      noLogs:"Записей пока нет", version:"Версия", aboutText:"Управление сетевыми подключениями для Windows 11.",
      scriptInfo:"Служба выполняет команды от имени SYSTEM после одобрения администратором на этом компьютере.", approve:"Разрешить скрипты",
      approveQuestion:"Разрешить указанные команды от имени SYSTEM? Выполняйте это только для доверенного профиля.",
      revoke:"Отозвать разрешение", revokeQuestion:"Запретить запуск скриптов при следующих событиях? Уже выполняющаяся команда продолжит работу.",
      scriptOffline:"Управление разрешениями доступно только при подключённой службе Windows.",
      approvedLabel:"Разрешено", approvalRequired:"Требует разрешения",
      secretExport:"Экспорт содержит ключи и пароли в открытом виде. Продолжить?", noSelection:"Выберите профиль", noFilters:"Нет правил",
      protocol:"Протокол", server:"Сервер", port:"Порт", user:"Имя пользователя", password:"Пароль", privateKey:"Приватный ключ", publicKey:"Публичный ключ",
      address:"Адрес", dns:"DNS", endpoint:"Адрес сервера", transport:"Транспорт", advancedFields:"Дополнительные параметры", text:"Текст",
      validation:"Проверить", refresh:"Обновить", createSocks:"Создать SOCKS5", importHint:"Импортируйте профиль из файла или по ссылке либо введите данные SOCKS5 вручную.",
      dropHint:"Можно перетащить файлы сюда", noResults:"Нет результатов", unknown:"Неизвестно",
      maximize:"Развернуть или восстановить",
      importLimit:"Выберите до 1000 файлов общим размером до 16 МБ. Размер одного профиля — до 256 КБ.",
      importSkipped:"пропущен", importActive:"активный профиль нельзя заменить",
      importReplaced:"одноимённый профиль из этого набора заменён", importInvalidName:"недопустимое имя файла",
      importRenamed:"имя из ссылки не подходит для Windows, профиль переименован",
      importOmitted:"Число сообщений, не поместившихся в окно", importRestored:"Настройки восстановлены. Автоподключение выключено.",
      reconnect:"Переподключить", changed:"Изменения вступят в силу после переподключения.", saveAndClose:"Сохранить и закрыть",
      disconnectQuestion:"Отключить выбранный профиль?", serviceOffline:"Для подключения туннелей требуется служба Windows.",
      copy:"Копировать", generateQuestion:"Заменить существующий приватный ключ?",
      profileOn:"Вкл. (профиль)", globalOn:"Вкл. (глобально)", mtu:"MTU", junk:"Мусорные пакеты",
      headers:"Магические заголовки", awgAdvanced:"AmneziaWG 3.x", configured:"Настроено", notConfigured:"Не настроено",
      awgKey:"Ключ защиты заголовков", awgPadding:"Дополнение пакета, байт", awgTrailers:"Случайные данные в конце пакета",
      awgTimers:"Таймеры и рукопожатие", awgPackets:"Описания пакетов I1–I5", awgRotate:"Интервал смены ключей, с",
      awgRetry:"Интервал повторной попытки, с", awgReject:"Срок действия ключей, с", awgKeepalive:"Тайм-аут поддержания связи, с",
      awgAttempts:"Число попыток рукопожатия", awgCookies:"Отключить cookie", awgUnset:"Не задано",
      awgWarning:"Ключ должен совпадать с ключом сервера. Храните его в секрете. Создавайте новый ключ только при настройке обеих сторон.",
      awgReplace:"Заменить ключ защиты заголовков? Понадобится настроить тот же ключ на сервере.",
      awgTimerHint:"Меняйте эти параметры только по согласованию с администратором сервера.",
      activeServer:"Активный сервер", savedServer:"Сохранённый сервер",
      ping:"Ping", rxLoss:"Потери (вх.)", tcpRetries:"Повторы TCP", reload:"Перечитать", discardClose:"Отбросить и закрыть",
      connectionStats:"Статистика соединения", backToPanel:"Назад на панель", latency:"Задержка", toProxy:"До прокси", viaProxy:"Через прокси",
      tcpSession:"TCP за сеанс", tcpTimeouts:"Таймауты TCP", tcpProbes:"Ранние повторы", retryShare:"Повторно отправлено",
      retryNote:"Доля байтов, отправленных до прокси повторно. По ней нельзя определить потери пакетов.",
      checkServer:"Сервер проверки", minuteAgo:"−60 с", now:"Сейчас", checkingLatency:"Измеряем задержку…", checkFailed:"Нет ответа на проверку",
      proxyChecks:"Измерять задержку через прокси", checksOff:"Проверка отключена", chartLabel:"Задержка через прокси за минуту",
      checkScope:"Общие интервалы для всех профилей SOCKS5 и Xray. Проверяется только выбранное подключение.",
      panelCheckSeconds:"Главная панель, с", statsCheckSeconds:"Подробная статистика, с", intervalRange:"Введите целое число от 1 до 3600 секунд.",
      resetIntervals:"Сбросить интервалы", emptyMinute:"За последнюю минуту нет измерений",
      keepalive:"Интервал поддержания связи", preshared:"Общий ключ", listenPort:"Порт прослушивания",
      kindMismatch:"Тип профиля изменился. Для AmneziaWG укажите параметры сервера во вкладке защиты DPI.",
      saveWarning:"Сохранить с предупреждениями?", createText:"Создать из текста",
      derivedPublic:"Публичный ключ из приватного", liveMTU:"MTU сеанса", tcpMss:"TCP MSS", udpPayload:"Данные UDP",
      kindChangeQuestion:"Тип профиля изменится. Сохранить изменения?",
      settingsUnavailable:"Не удалось сохранить настройки. Проверьте работу службы и повторите попытку.",
      rulesChanged:"Список правил изменился. Загружена актуальная версия. Повторите правку.",
      draftChanged:"Черновик изменился. Повторите действие.",
      savedReconnectFailed:"Изменения сохранены. Переподключение не завершено."
    },
    en: {
      settings:"Preferences", profiles:"Profiles", general:"General", network:"Network", security:"Security", advanced:"Advanced", logs:"Logs", about:"About",
      off:"Not connected", starting:"Connecting", ready:"Ready", connected:"Connected", stopping:"Disconnecting", error:"Connection error",
      selected:"Selected profile", active:"Active", split:"Split tunneling", edit:"Edit", editText:"Edit text",
      uptime:"Uptime", send:"Send", receive:"Receive", totalSent:"Total sent", totalReceived:"Total received", ping:"Latency", loss:"Loss",
      import:"Import", log:"Log", noProfiles:"No profiles", addProfile:"Add profile", connect:"Connect", disconnect:"Disconnect", close:"Close", minimize:"Minimize",
      save:"Save", cancel:"Cancel", discard:"Discard", yes:"Yes", no:"No", name:"Name", create:"Create", rename:"Rename", duplicate:"Duplicate",
      remove:"Delete", export:"Export", exportAll:"Export all", files:"From files", link:"From clipboard", open:"Open", errorTitle:"Error", warning:"Warning",
      unsaved:"There are unsaved changes.", discardQuestion:"Save changes before closing?", deleteQuestion:"Delete this profile?", exit:"Exit", exitQuestion:"Disconnect active connections when exiting?",
      remote:"Remote server", local:"Local interface", dpi:"DPI protection", connection:"Connection",
      ruleStatus:"Status", applications:"Applications", networks:"Networks", exceptionsOnly:"Excluded",
      allowedApps:"Tunneled applications", excludeApps:"Non-tunneled applications", allowedNets:"Tunneled networks and addresses", excludeNets:"Excluded networks and addresses",
      networksRequired:"At least one network or IP address is required. Double-click an entry or press F2 to replace it.",
      pendingRule:"Press Enter to apply the rule change or Esc to cancel it.",
      duplicateRule:"This rule is already on the list. Change the value or press Esc.",
      editingRule:"Editing an entry",
      localRules:"Use profile rules", globalRules:"Global rules", bypass:"Bypass local network", inherit:"Default", on:"Enabled", disabled:"Disabled",
      failure:"On connection loss", block:"Block (Kill Switch)", fallback:"Select another profile", direct:"Direct", scripts:"Scripts",
      add:"Add", folder:"Folder", file:"File", processes:"Processes", up:"Move up", down:"Move down", show:"Show", hide:"Hide", generate:"Generate key",
      selectProcess:"Select a process", processFilter:"Search by name, user or path", allUsers:"All users",
      processName:"Process", processOwner:"User", processPath:"File path", usePath:"Add full path",
      noPath:"Path unavailable", nameOnly:"Path unavailable. Clear the checkbox to add this process by name.",
      matchName:"The rule applies to all files with this name.", matchPath:"The rule applies only to the selected file.",
      loadingProcesses:"Loading processes…", processFailed:"Could not load the process list.",
      multiConnect:"Allow multiple connections", multiBusy:"To turn this off, disconnect all but one profile first.",
      switchProfile:"Switch profile", switchQuestion:"Disconnect the current profile and connect to the selected one?",
      startupSingle:"Connect one profile", startupProfile:"Startup profile",
      hideExternalIP:"Hide external IP and location", externalIP:"External IP", locating:"Checking external IP…", noIP:"External IP unavailable",
      startup:"Startup", startupOff:"Disabled", startupRestore:"Restore previous connections", startupSelected:"Connect selected profiles", launch:"Start app on sign-in",
      minimized:"Start minimized", connectOnLaunch:"Connect on app launch", closeToTray:"Minimize to tray when closed",
      confirmExit:"Confirm on exit", disconnectOnExit:"Disconnect on exit", confirmDisconnect:"Confirm disconnection",
      confirmReconnect:"Confirm reconnection", confirmDelete:"Confirm deletion", notifications:"Tray notifications",
      language:"Language", auto:"Automatic", theme:"Theme", dark:"Dark", light:"Light", system:"System", encryption:"Encrypt profiles with DPAPI",
      encryptionInfo:"DPAPI binds encryption to this computer. Anyone on this computer with a copy of the file can decrypt it. Exports contain plaintext data.", logLevel:"Log level", logLimit:"Maximum entries",
      createProfile:"Create profile", exportProfile:"Export", exportProfiles:"Export all",
      moveProfileUp:"Move profile up", moveProfileDown:"Move profile down",
      allProfiles:"All profiles", deletedProfile:"Deleted profile", globalFailure:"Default action", clearAll:"Clear all logs",
      noLogs:"No entries yet", version:"Version", aboutText:"Network connection management for Windows 11.",
      scriptInfo:"The service runs commands as SYSTEM after an administrator approves them on this computer.", approve:"Approve scripts",
      approveQuestion:"Allow these commands to run as SYSTEM? Only approve trusted profiles.",
      revoke:"Revoke permission", revokeQuestion:"Prevent scripts from running on future events? A command already running will continue.",
      scriptOffline:"Permission management requires the Windows service to be available.",
      approvedLabel:"Approved", approvalRequired:"Approval required",
      secretExport:"Exports contain plaintext keys and passwords. Continue?", noSelection:"Select a profile", noFilters:"No rules",
      protocol:"Protocol", server:"Server", port:"Port", user:"Username", password:"Password", privateKey:"Private key", publicKey:"Public key",
      address:"Address", dns:"DNS", endpoint:"Server address", transport:"Transport", advancedFields:"Advanced parameters", text:"Text",
      validation:"Validate", refresh:"Refresh", createSocks:"Create SOCKS5", importHint:"Import a file, paste a link or enter SOCKS5 details manually.",
      dropHint:"You can drop files here", noResults:"No results", unknown:"Unknown",
      maximize:"Maximize or restore",
      importLimit:"Choose up to 1,000 files totaling at most 16 MB. Each profile can be up to 256 KB.",
      importSkipped:"skipped", importActive:"an active profile cannot be replaced",
      importReplaced:"a profile with the same name in this batch was replaced", importInvalidName:"invalid filename",
      importRenamed:"renamed because the link name is invalid on Windows",
      importOmitted:"Additional messages that did not fit in this window", importRestored:"Settings restored. Auto-connect is off.",
      reconnect:"Reconnect", changed:"Reconnect to apply changes.", saveAndClose:"Save and close",
      disconnectQuestion:"Disconnect the selected profile?", serviceOffline:"The Windows service is required to connect tunnels.",
      copy:"Copy", generateQuestion:"Replace the existing private key?",
      profileOn:"On (profile)", globalOn:"On (global)", mtu:"MTU", junk:"Junk packets",
      headers:"Magic headers", awgAdvanced:"AmneziaWG 3.x", configured:"Configured", notConfigured:"Not configured",
      awgKey:"Header protection key", awgPadding:"Packet padding in bytes", awgTrailers:"Random data at the end of each packet",
      awgTimers:"Timers and handshake", awgPackets:"Packet descriptions I1–I5", awgRotate:"Key rotation interval (s)",
      awgRetry:"Retry interval (s)", awgReject:"Key lifetime (s)", awgKeepalive:"Keepalive timeout (s)",
      awgAttempts:"Handshake attempts", awgCookies:"Disable cookies", awgUnset:"Not set",
      awgWarning:"The key must match the server. Keep it secret. Generate a new key only when configuring both ends.",
      awgReplace:"Replace the header protection key? You will need to set the same key on the server.",
      awgTimerHint:"Change these settings only in consultation with your server administrator.",
      activeServer:"Active server", savedServer:"Saved server",
      ping:"Ping", rxLoss:"Packet loss (RX)", tcpRetries:"TCP retries", reload:"Reload", discardClose:"Discard and close",
      connectionStats:"Connection statistics", backToPanel:"Back to panel", latency:"Latency", toProxy:"To proxy", viaProxy:"Via proxy",
      tcpSession:"TCP this session", tcpTimeouts:"TCP timeouts", tcpProbes:"Early probes", retryShare:"Retransmitted",
      retryNote:"Share of bytes sent again to the proxy. This does not measure packet loss.",
      checkServer:"Test server", minuteAgo:"−60 s", now:"Now", checkingLatency:"Measuring latency…", checkFailed:"Check unavailable",
      proxyChecks:"Measure latency through the proxy", checksOff:"Checks disabled", chartLabel:"Latency via proxy over the last minute",
      checkScope:"These intervals apply to all SOCKS5 and Xray profiles. Only the selected connection is checked.",
      panelCheckSeconds:"Main panel, s", statsCheckSeconds:"Detailed statistics, s", intervalRange:"Enter a whole number from 1 to 3600 seconds.",
      resetIntervals:"Reset intervals", emptyMinute:"No measurements in the last minute",
      keepalive:"Persistent keepalive", preshared:"Preshared key", listenPort:"Listen port",
      kindMismatch:"The profile type changed. For AmneziaWG, enter the server parameters in the DPI tab.",
      saveWarning:"Save with warnings?", createText:"Create from text",
      derivedPublic:"Public key derived from the private key", liveMTU:"Session MTU", tcpMss:"TCP MSS", udpPayload:"UDP payload",
      kindChangeQuestion:"The profile type will change. Save the changes?",
      settingsUnavailable:"Settings could not be saved. Check the service and try again.",
      rulesChanged:"The rule list changed. The latest version was loaded. Please repeat your edit.",
      draftChanged:"The draft changed. Please try again.",
      savedReconnectFailed:"Changes were saved. Reconnection did not complete."
    }
  };
  for (const lang of ["ru","en"]) Object.assign(strings[lang],maintenanceText[lang]);
  const appName = document.title || "Tungsten";
  if (appName !== "Tungsten") document.documentElement.dataset.dev = "";
  let state = null, language = "ru", theme = "dark", currentWindow = window.wtWindow || "main";
  let updateAvailable="";
  let serviceUpgrade=false;
  const t = key => strings[language][key] || key;
  const call = (method, params = {}) => {
    if (typeof window.wt !== "function") return Promise.reject(new Error("Tungsten service unavailable"));
    return Promise.resolve(window.wt(method, params));
  };
  const iconButton = (name, label, fn, cls = "action", disabled = false) => node("button", {
    class:cls, type:"button", "aria-label":t(label), disabled, on:{click:fn}
  }, icon(name));
  const button = (label, fn, cls = "btn", ico = null, disabled = false) => node("button", {
    type:"button", class:cls, disabled, on:{click:fn}
  }, ico ? icon(ico, 16) : null, t(label));
  let toastTimer;
  function toast(message) {
    replace($("#toast"), node("div", {class:"toast", text:message}));
    clearTimeout(toastTimer); toastTimer = setTimeout(() => replace($("#toast")), 4000);
  }
  const report = err => toast(err && err.message ? err.message : t("errorTitle"));
  const run = fn => (...args) => { Promise.resolve().then(() => fn(...args)).catch(report); };
  const invoke = async (method, params) => {
    try {return await call(method,params);}
    finally {try {await refresh(true);} catch (_) { /* Preserve the operation's result. */ }}
  };
  const showError = async error => modal("errorTitle",node("p",{text:error?.message || t("errorTitle")}),[{label:"close",value:true}]);
  let editorRequest=0, activeDialog=null;
  async function modal(title, content, choices, {className="",leading=null}={}) {
    // A new decision such as Rename supersedes an earlier request to edit the card.
    // Informational reports can arrive during a decision and must wait their turn.
    if (choices.length>1) editorRequest++;
    while (activeDialog) await activeDialog;
    help.hide();
    const overlay = $("#overlay"), previous = document.activeElement;
    activeDialog = new Promise(resolve => {
      const finish = value => {
        overlay.hidden = true; replace(overlay);
        document.removeEventListener("keydown", keydown, true);
        if (previous && previous.isConnected) previous.focus();
        resolve(value);
      };
      const keydown = event => {
        if (event.key === "Escape") { event.preventDefault(); finish(null); }
        if (event.key === "Tab") {
          const items = [...overlay.querySelectorAll("button:not(:disabled), input:not(:disabled), select:not(:disabled), textarea:not(:disabled), [tabindex='0']")];
          if (!items.length) return;
          if (event.shiftKey && document.activeElement === items[0]) { event.preventDefault(); items.at(-1).focus(); }
          else if (!event.shiftKey && document.activeElement === items.at(-1)) { event.preventDefault(); items[0].focus(); }
        }
      };
      const actions = node("div", {class:"dialog-actions"}, leading, choices.map(c =>
        button(c.label, () => finish(c.value), "btn" + (c.primary ? " primary" : "") + (c.danger ? " danger" : ""))));
      replace(overlay, node("section", {class:("dialog "+className).trim(), role:"dialog", "aria-modal":"true", "aria-label":t(title)},
        node("h2", {text:t(title)}), content, actions));
      overlay.hidden = false; document.addEventListener("keydown", keydown, true);
      (overlay.querySelector("input,textarea,select") || actions.querySelector("button"))?.focus();
    });
    try {return await activeDialog;} finally {activeDialog=null;}
  }
  const confirm = async (title, message, danger = false, details = "") => (await modal(title, node("div", {},
    node("p", {text:t(message)}), details ? node("p", {text:details}) : null), [
    {label:"cancel",value:false}, {label:"yes",value:true,primary:!danger,danger}
  ])) === true;
  function frame() {
    const title = currentWindow === "main" ? appName : appName + " · " + t("settings");
    const bar = node("header", {class:"titlebar", on:{
      pointerdown: event => { if (event.button === 0 && !event.target.closest("button")) call("window", {action:"move"}).catch(report); },
      dblclick: event => { if (currentWindow === "settings" && !event.target.closest("button")) call("window",{action:"maximize"}).catch(report); }
    }}, node("span", {class:"brandmark"}, icon("brand",23)), node("span", {class:"window-title",text:title}),
    iconButton("minus","minimize",run(() => call("window",{action:"minimize"})),"title-button"),
    currentWindow === "settings" ? iconButton("square","maximize",run(() => call("window",{action:"maximize"})),"title-button") : null,
    iconButton("close","close",run(closeWindow),"title-button close"));
    const body = node("main", {id:"body", class:currentWindow === "main" ? "main-body" : "settings-body"});
    replace($("#app"), node("div", {class:"window"}, bar, body));
    return body;
  }
  async function closeWindow() {
    if (currentWindow === "settings") {
      if (!await mayLeaveEditor()) return;
      // The native window is hidden and reused. A discarded draft must not
      // prompt again the next time the panel opens Preferences.
      const editing=!!editor;
      clearEditor();
      if (editing) drawSettings(true);
      await call("window", {action:"close"});
    } else await closeMain();
  }
  async function closeMain() {
    if (state?.settings?.closeToTray) { await call("window",{action:"hide"}); return; }
    await quit();
  }
  async function quit() {
    const settings = state?.settings || {};
    let disconnect = !!settings.disconnectOnExit;
    if (settings.confirmExit && activeCount() > 0) {
      const choice = await modal("exit", node("p",{text:t("exitQuestion")}), [
        {label:"cancel",value:null}, {label:"no",value:false}, {label:"yes",value:true,primary:true}
      ]);
      if (choice === null) return;
      disconnect = choice;
    }
    await call("quit", {disconnect});
  }
  const activeCount = () => (state?.profiles || []).filter(running).length;
  function applyAppearance() {
    const s = settingsDraft || state?.settings || {};
    language = s.language === "en" || s.language === "ru" ? s.language : (navigator.language || "").toLowerCase().startsWith("ru") ? "ru" : "en";
    theme = s.theme === "light" || s.theme === "dark" ? s.theme : window.matchMedia("(prefers-color-scheme: light)").matches ? "light" : "dark";
    document.documentElement.lang = language;
    document.documentElement.dataset.theme = theme;
  }

  const profiles = () => state?.profiles || [];
  const positions=new Map();
  const summary = id => profiles()[positions.get(id)];
  const selected = () => summary(state?.selected);
  const running = p => !!p && (typeof p.active === "boolean" ? p.active : ["starting","ready","connected","stopping"].includes(p.state));
  const statusText = p => t(p?.state || "off");
  const dot = p => node("span", {class:"dot " + (p?.state || "off"), "aria-hidden":"true", "data-profile-id":p?.id});
  const sectionName = kind => kind === "wg" ? "WireGuard" : kind === "awg" ? "AmneziaWG" : kind === "socks5" ? "SOCKS5" : "Xray";
  const profileText = (p,kind=p?.kind) => p ? p.name+" · "+(kind==="wg" ? "WG" : kind==="awg" ? "AWG" : sectionName(kind)) : "";
  function profileLabel(p,kind=p.kind) {
    const type=sectionName(kind);
    return [node("span",{class:"profile-name",text:p.name}),
      node("span",{class:"profile-kind","aria-label":type,
        text:kind==="awg" ? "AWG" : kind==="wg" ? "WG" : type})];
  }
  function updateDots() {
    for (const n of document.querySelectorAll("[data-profile-id]")) {
      const p=summary(n.getAttribute("data-profile-id"));
      if (p && n.className !== "dot "+p.state) n.className="dot "+p.state;
    }
  }
  const openSettings = (section = "profiles", extra = {}) => call("openSettings", {section, ...extra});
  const numberFormats={ru:[],en:[]};
  function formatNumber(value,digits) {
    const formats=numberFormats[language];
    formats[digits] ||= new Intl.NumberFormat(language,{maximumFractionDigits:digits});
    return formats[digits].format(value);
  }
  const formatBytes = value => {
    let n = Math.max(0, Number(value) || 0), i = 0;
    const units = language === "ru" ? ["Б","КБ","МБ","ГБ","ТБ"] : ["B","KB","MB","GB","TB"];
    while (n >= 1024 && i < units.length - 1) { n /= 1024; i++; }
    return formatNumber(n,i ? 2 : 0) + " " + units[i];
  };
  const formatRate = value => {
    let n = Math.max(0, Number(value) || 0) * 8, i = 0;
    const units = language === "ru" ? ["бит/с","кбит/с","Мбит/с","Гбит/с"] : ["bps","kbps","Mbps","Gbps"];
    while (n >= 1000 && i < units.length - 1) { n /= 1000; i++; }
    return formatNumber(n,i ? 1 : 0) + " " + units[i];
  };
  const duration = since => {
    const seconds = Math.max(0, Math.floor(Date.now()/1000 - (Number(since) || Date.now()/1000)));
    return [Math.floor(seconds/3600), Math.floor(seconds/60)%60, seconds%60].map(n => String(n).padStart(2,"0")).join(":");
  };
  let mainBody, dropdownOpen = false, mainSignature = "", statsProfile = "";
  const isProxy = p => ["socks5","xray"].includes(p?.liveKind || p?.kind);
  const canCheck = p => state?.online && !state.serviceMismatch && !state.settings.disableProxyChecks &&
    isProxy(p) && running(p) && p.state==="connected";
  function showStatistics(open) {
    statsProfile=open ? state.selected : "";
    dropdownOpen=false;
    drawMain(true);
    $(open ? ".stats-back" : ".stats-open")?.focus();
  }
  function setDropdown(open) {
    dropdownOpen=open;
    drawMain(true);
    if (open) $(".dropdown")?.children[positions.get(state.selected) ?? 0]?.focus();
    else $(".select-trigger")?.focus();
  }
  async function selectProfile(id) {
    if (state.selected===id || !summary(id)) return;
    if (!state.settings.multiConnect && activeCount() && state.settings.confirmDisconnect &&
        !await confirm("switchProfile","switchQuestion",false,
          [profileText(selected(),selected()?.liveKind || selected()?.kind),profileText(summary(id))].filter(Boolean).join(" → "))) return;
    try {await invoke("select",{id});}
    catch (error) {await showError(error);}
  }
  async function toggleProfile(p) {
    if (!p) { await openSettings("profiles",{import:true}); return; }
    if (p.state === "stopping") return;
    if (running(p) && p.state !== "starting" && state.settings.confirmDisconnect && !await confirm("disconnect","disconnectQuestion",true,profileText(p,p.liveKind || p.kind))) return;
    try {await invoke(running(p) ? "stop" : "start", {id:p.id});}
    catch (error) {await showError(error);}
  }
  function drawMain(force = false) {
    const p = selected();
    if (!profiles().length || state.serviceMismatch) dropdownOpen=false;
    if (!isProxy(p) || !running(p) || p.id!==statsProfile || !state.online || state.serviceMismatch) statsProfile="";
    const signature = JSON.stringify([state?.online,state?.serviceMismatch,state?.selected,state?.settings?.global,state?.settings?.multiConnect,state?.settings?.disableProxyChecks, profiles().map(x => [x.id,x.name,x.kind]), p && [p.kind,p.liveKind,p.state,p.active,p.endpoint,p.local,p.global,p.split,p.error,p.changed,p.quality], activeCount(), language, dropdownOpen,statsProfile]);
    if (!mainBody || (!force && signature === mainSignature)) { updateDots(); updateStats(); return; }
    mainSignature = signature;
    if (state?.serviceMismatch) {
      replace(mainBody,node("div",{class:"empty"},icon("shield",42),note("buildMismatch","warn"),
        button("configureService",run(()=>openSettings("service")),"btn primary","settings")));
      return;
    }
    const actions = node("div",{class:"main-actions"},
      serviceUpgrade ? button("svc_upgrade",run(()=>openSettings("service")),"update-link","shield") :
        updateAvailable ? button(t("updateBadge")+" "+updateAvailable,run(()=>openSettings("about")),"update-link","receive") : null,
      iconButton("plusCircle","import",run(() => openSettings("profiles",{import:true}))),
      iconButton("log","log",run(() => openSettings("logs"))),
      iconButton("settings","settings",run(() => openSettings("profiles",{id:p?.id}))));
    if (statsProfile) {
      replace(mainBody,connectionStatistics(p),actions);
      updateStats();
      return;
    }
    const focused=document.activeElement;
    const focusedOption=dropdownOpen && focused?.closest(".dropdown");
    const focusedId=focusedOption && focused.querySelector(".dot")?.getAttribute("data-profile-id");
    const caption = node("label",{class:"label",text:t("selected"), id:"profile-label"});
    const select = node("div",{class:"profile-select"},
      node("div",{class:"selection-heading"},caption,state?.settings?.multiConnect ?
        node("span",{class:"active-count",text:t("active") + ": " + activeCount() + " / 5"}) : null),
      node("div",{class:"select-wrap"},
        node("button",{type:"button",class:"select-trigger", "aria-labelledby":"profile-label", "aria-expanded":String(dropdownOpen), disabled:!profiles().length,
          "aria-description":p ? p.name+" · "+sectionName(p.liveKind || p.kind) : null, "aria-haspopup":"listbox",
          on:{click:() => setDropdown(!dropdownOpen)}},
          p ? profileLabel(p,p.liveKind || p.kind) : node("span",{text:t("noProfiles")}),icon("down",16)),
        dropdownOpen ? node("div",{class:"dropdown", role:"listbox", "aria-labelledby":"profile-label"},
          profiles().map(item => node("button",{type:"button", role:"option", "aria-selected":String(item.id === p?.id),
            on:{click:run(() => selectFromList(item.id))}}, dot(item), profileLabel(item))),
          node("button",{type:"button",on:{click:run(async () => {setDropdown(false); await openSettings("profiles",{import:true});})}}, icon("plus",16),t("import"))) : null));
    const splitSource=p?.local ? t("profileOn") : (p?.global ?? state?.settings?.global) ? t("globalOn") : t("disabled");
    const split = p ? node("div",{class:"split-line"}, node("span",{},help.describe("ruleStatus",node("span",{text:t("split")}))," · "+splitSource),
      node("button",{type:"button",class:"small-button",on:{click:run(async () => {
        const answer = await modal("split",node("p",{text:t("edit")}),[
          {label:"localRules",value:"profile"},{label:"globalRules",value:"network"},{label:"cancel",value:null}
        ]);
        if (answer === "profile") await openSettings("profiles",{id:p.id,tab:"split"});
        if (answer === "network") await openSettings("network");
      })}}, t("edit"),icon("down",12))) : null;
    const stats = p && running(p) ? node("div",{class:"stats",id:"stats"},
      ["uptime","uptimeValue","send","totalSent","receive","totalReceived","ping","loss"].map(key => {
        const direction = key === "send" ? "up" : key === "receive" ? "receive" : null;
        const label = key === "loss" ? (isProxy(p) ? "tcpTimeouts" : "rxLoss") :
          key === "ping" && isProxy(p) ? (state.settings.disableProxyChecks ? "toProxy" : "viaProxy") : key;
        const caption = key === "uptimeValue" ? null : node("span",{text:t(label)});
        const stat = node("div",{class:"stat"},direction ? node("span",{class:"direction"},icon(direction,21)) : null,
          caption,key === "uptime" ? null : node("b",{id:"stat-"+key,text:"—"}));
        if (key === "ping") help.describe(isProxy(p) ? (label==="viaProxy" ? label : "tcpRTT") : "handshakeRTT",caption,stat);
        if (key === "loss") help.describe(label,caption,stat);
        return stat;
      })) : null;
    replace(mainBody,
      node("div",{class:"main-center"},
        node("div",{class:"logo", "aria-label":"Tungsten"},node("span",{class:"element-mark"},node("small",{text:"74"}),icon("brand",34)),node("span",{text:"TUNGSTEN"})),
        node("button",{type:"button",class:"power" + (running(p) ? " on" : "") +
          (["starting","ready","stopping"].includes(p?.state) ? " pending" : p?.state === "error" && running(p) ? " failed" : ""),
          "aria-label":t(running(p) ? "disconnect" : "connect"), "aria-pressed":String(running(p)), disabled:!p || p.state === "stopping" || !state?.online,
          on:{click:run(() => toggleProfile(p))}},node("span",{class:"power-knob"})),
        node("div",{class:"status",text:statusText(p)}),
        node("div",{class:"server",text:p?.endpoint || ""}),
        node("div",{class:"ip-slot"},node("div",{class:"external-ip",id:"external-ip",role:"status",hidden:true})),
        select,split,
        !state?.online ? node("div",{class:"service-notice"},t("serviceOffline"),
          button("configureService",run(()=>openSettings("service")),"service-link")) : null,
        node("div",{class:"location",text:[p?.error,p?.changed ? t("changed") : ""].filter(Boolean).join(" · ")}),
        stats,
        stats && isProxy(p) ? node("button",{type:"button",class:"stats-open",on:{click:()=>showStatistics(true)}},
          t("connectionStats"),icon("next",15)) : null,
        !p ? button("addProfile",run(() => openSettings("profiles",{import:true})),"btn","plus") : null),
      actions);
    if (focused?.matches(".select-trigger")) $(".select-trigger")?.focus({preventScroll:true});
    else if (focusedOption) {
      // Status changes rebuild the list. Keep the same profile or the final Import button.
      const index=focusedId ? positions.get(focusedId) ?? positions.get(state.selected) ?? 0 : profiles().length;
      $(".dropdown")?.children[index]?.focus();
    }
    updateStats();
  }
  const flagImages=new Map();
  function countryFlag(code) {
    if (!code) return null;
    const img=node("img",{class:"country-flag",alt:"",hidden:true});
    if (!flagImages.has(code)) flagImages.set(code,call("countryFlag",{text:code}).catch(()=>{
      flagImages.delete(code);
      return null;
    }));
    flagImages.get(code).then(src=>{
      if (!img.isConnected) return;
      if (src===null) $("#external-ip").dataset.signature="";
      else if (src) {img.src=src; img.hidden=false;}
    });
    return img;
  }
  function updateExternalIP(p) {
    const line=$("#external-ip");
    if (!line) return;
    const visible=state.online && !state.settings.hideExternalIP && p?.state==="connected" && running(p);
    const info=visible && p.externalIP;
    const sig=JSON.stringify([language,visible,info]);
    if (line.dataset.signature===sig) return;
    line.dataset.signature=sig;
    line.hidden=!visible;
    if (!visible) {replace(line); return;}
    if (!info?.address) {replace(line,node("span",{text:t(info ? "noIP" : "locating")})); return;}
    const code=/^[A-Z]{2}$/.test(info.country) ? info.country : "";
    const place=[code,info.city].filter(Boolean).join(", ");
    replace(line,countryFlag(code),
      node("span",{class:"exit-address",text:info.address,"aria-label":t("externalIP")+" "+info.address}),
      place ? node("span",{class:"exit-place",text:" ("+place+")"}) : null);
  }
  function connectionStatistics(p) {
    const row=(id,label,topic) => {
      const caption=node("span",{text:t(label)});
      const line=node("div",{class:"stats-row"},caption,node("b",{id:"stat-"+id,text:"—"}));
      help.describe(topic,caption,line);
      return line;
    };
    return node("section",{class:"main-center connection-stats",id:"stats"},
      node("div",{class:"stats-heading"},iconButton("back","backToPanel",()=>showStatistics(false),"stats-back"),
        node("h1",{text:t("connectionStats")})),
      node("div",{class:"stats-profile"},dot(p),node("span",{class:"profile-name",text:p.name}),
        " · "+sectionName(p.liveKind || p.kind)+" · ",node("span",{id:"stat-uptimeValue"})),
      node("h2",{text:t("latency")}),
      row("ping","toProxy","tcpRTT"),row("viaProxy","viaProxy","viaProxy"),
      node("div",{class:"stats-server",text:state.settings.disableProxyChecks ? t("checksOff") : t("checkServer")+" · speed.cloudflare.com"}),
      !state.settings.disableProxyChecks ? node("div",{id:"latency-chart"}) : null,
      node("h2",{text:t("tcpSession")}),
      row("tcpTimeouts","tcpTimeouts","tcpTimeouts"),row("tcpProbes","tcpProbes","tcpProbes"),
      row("loss","retryShare","tcpRetries"),
      node("div",{class:"stats-note"},icon("info",16),t("retryNote")));
  }
  function updateLatencyChart(p,now) {
    const chart=$("#latency-chart");
    if (!chart) return;
    const points=(p.latency || []).filter(v=>v.at>=now-60 && v.at<=now);
    const valid=points.filter(v=>v.ms>0);
    if (!valid.length) {
      chart.textContent=p.state!=="connected" ? statusText(p) :
        t(points.length ? "checkFailed" : p.latency?.length ? "emptyMinute" : "checkingLatency");
      return;
    }
    const shape=(tag,attrs)=>{
      const n=document.createElementNS("http://www.w3.org/2000/svg",tag);
      for (const [key,value] of Object.entries(attrs)) n.setAttribute(key,value);
      return n;
    };
    const svg=shape("svg",{viewBox:"0 0 320 54",preserveAspectRatio:"none",role:"img",
      "aria-label":t("chartLabel")+" · "+valid.map(v=>v.ms).join(", ")+(language==="ru" ? " мс" : " ms")});
    const peak=Math.max(50,...valid.map(v=>v.ms))*1.15;
    const maxGap=Math.max(state.settings.panelCheckSeconds,state.settings.statsCheckSeconds)+2;
    let previous;
    for (const point of points) {
      if (!point.ms) {previous=null; continue;}
      const x=4+312*(point.at-now+60)/60, y=50-46*point.ms/peak;
      if (previous && point.at-previous.at<=maxGap)
        svg.append(shape("line",{x1:previous.x,y1:previous.y,x2:x,y2:y,stroke:"currentColor","stroke-width":2}));
      const dot=shape("circle",{cx:x,cy:y,r:3,fill:"currentColor"});
      const title=shape("title",{});
      title.textContent=point.ms+(language==="ru" ? " мс" : " ms");
      dot.append(title); svg.append(dot);
      previous={x,y,at:point.at};
    }
    replace(chart,svg,node("div",{class:"chart-axis"},node("span",{text:t("minuteAgo")}),node("span",{text:t("now")})));
  }
  function updateStats() {
    const p = selected(), stats = $("#stats");
    updateExternalIP(p);
    if (!p || !stats) return;
    const number = value => value == null || !Number.isFinite(Number(value)) ? "—" :
      formatNumber(Number(value),2);
    const rtt=Number(p.rttMs);
    const ping=p.rttMs == null || !Number.isFinite(rtt) ? "—" :
      (rtt>0 && rtt<1 ? "<1" : number(rtt))+(language === "ru" ? " мс" : " ms");
    const percent = value => {
      if (value == null || !Number.isFinite(Number(value))) return "—";
      const n=Number(value);
      return n>0 && n<0.01 ? (language === "ru" ? "<0,01%" : "<0.01%") : number(n)+"%";
    };
    const proxy=isProxy(p), now=Math.floor(Date.now()/1000);
    const sample=canCheck(p) && p.latency?.at(-1);
    const interval=statsProfile ? state.settings.statsCheckSeconds : state.settings.panelCheckSeconds;
    const fresh=sample && sample.at>=now-interval-10 && sample.at<=now;
    const viaProxy=fresh && sample.ms>0 ? number(sample.ms)+(language==="ru" ? " мс" : " ms") : "—";
    const tcpTimeouts=p.quality==="tcp" ? number(p.tcpTimeouts ?? 0) : "—";
    const validCount=v => Number.isFinite(v) && v>=0;
    const recent=validCount(p.recentCount) && validCount(p.recentTotal) && p.recentTotal>0
      ? 100*p.recentCount/p.recentTotal : null;
    const values = statsProfile ? {uptimeValue:duration(p.since),ping,viaProxy,tcpTimeouts,
      tcpProbes:p.quality==="tcp" ? number(p.tcpProbes ?? 0) : "—",loss:percent(p.lossPercent)} :
      {uptimeValue:duration(p.since),send:formatRate(p.txRate),receive:formatRate(p.rxRate),totalSent:formatBytes(p.tx),totalReceived:formatBytes(p.rx),
        ping:proxy && !state.settings.disableProxyChecks ? viaProxy : ping,loss:proxy ? tcpTimeouts : percent(recent)};
    if (statsProfile) updateLatencyChart(p,now);
    for (const [key,value] of Object.entries(values)) {
      const n = $("#stat-"+key);
      if (!n) continue;
      if (n.textContent !== value) n.textContent = value;
      if (key === "send" || key === "receive")
        n.parentElement.classList.toggle("moving",(key === "send" ? p.txRate : p.rxRate) > 0);
    }
    // Keep an open tooltip current without rebuilding controls on each poll.
    const signature=JSON.stringify([language,proxy,Number.isFinite(p.rttMs),p.rttAt,p.lossCount,p.sampleCount,p.lossPercent,proxy && recent,fresh,sample?.at]);
    if (stats._qualitySignature === signature) return;
    stats._qualitySignature=signature;
    const measured=at=>{
      if (!Number.isFinite(at) || at<=0) return "";
      const date=new Date(at*1000);
      if (Number.isFinite(date.getTime())) {
        const time=[date.getHours(),date.getMinutes(),date.getSeconds()].map(v=>String(v).padStart(2,"0")).join(":");
        return "\n" + (language === "ru" ? "Измерено: " : "Measured: ") + time;
      }
      return "";
    };
    if (proxy) help.update("viaProxy",fresh ? (sample.ms ? measured(sample.at) : "\n"+t("checkFailed")) : "");
    let lossTitle="";
    if (validCount(p.lossCount) && validCount(p.sampleCount) && p.sampleCount>0) {
      const counts=number(p.lossCount)+" / "+number(p.sampleCount);
      lossTitle="\n"+(language === "ru" ? "За сеанс: " : "Session: ") +
        (proxy ? counts+(language === "ru" ? " байт" : " bytes") : percent(p.lossPercent)+" ("+counts+")");
    }
    if (proxy && recent != null) {
      lossTitle += "\n" + (language === "ru" ? "За последнюю минуту: " : "Last minute: ") + percent(recent);
    }
    help.update(proxy ? "tcpRTT" : "handshakeRTT",Number.isFinite(p.rttMs) ? measured(p.rttAt) : "");
    help.update(proxy ? "tcpRetries" : "rxLoss",lossTitle);
  }

  const sections = [
    ["profiles","profile"],["general","settings"],["network","network"],["security","shield"],["service","server"],["advanced","advanced"],["logs","log"],["about","info"]
  ];
  let settingsBody, page = "profiles", openedId = "", editor = null, editorMode = "form", editTab = "remote", baseline = "", importPage = false;
  let savingEditor=false, switchingEditor=false;
  const clone = obj => JSON.parse(JSON.stringify(obj));
  let cardInfo=null, cardLoading="", cardRequest=0;
  function forgetCard() {cardInfo=null; cardLoading=""; cardRequest++;}
  function loadCard(id) {
    if (cardInfo?.id === id || cardLoading === id) return;
    const request=++cardRequest;
    cardLoading=id;
    call("read",{id}).then(p => {
      if (request !== cardRequest || openedId !== id) return;
      const f=p.fields || {};
      const visible=["DNS","MTU","Jc","Jmin","Jmax","S1","S2","S3","S4","H1","H2","H3","H4"];
      const values={};
      for (const key of visible) values[key]=f[key] || "";
      values.awgConfigured=awgAdvancedKeys.some(k => !!f[k]);
      cardInfo={id,values,options:clone(p.options || defaultOptions()),warnings:(p.warnings || []).slice(0,20),expanded:new Set()};
      cardLoading="";
      const content=$("#profile-content"), pSummary=summary(id);
      if (content && pSummary && !editor && !importPage && page === "profiles") {
        const scroll=$("#profile-details")?.scrollTop || 0;
        drawCard(content,pSummary);
        const details=$("#profile-details"); if (details) details.scrollTop=scroll;
      }
    }).catch(error => {
      if (request === cardRequest) {cardLoading=""; report(error);}
    });
  }
  function labeledField(label, control, key = label, ...actions) {
    if (!control.id) control.setAttribute("id", "field-" + (++field.serial));
    const caption = node("label",{for:control.id,text:t(label)});
    help.describe(key,caption,control);
    return node("div",{class:"field"},caption,
      actions.length ? node("div",{class:"field-row"},control,actions) : control);
  }
  function field(label, value, change, opts = {}) {
    let control;
    if (opts.choices) {
      control = node("select",{on:{change:e => change(e.target.value)}},
        opts.choices.map(([v,label]) => node("option",{value:v,text:opts.literalLabels ? label : t(label)})));
      control.value = value ?? "";
    } else if (opts.multiline) {
      control = node("textarea",{rows:opts.rows || 3, value:value ?? "", on:{input:e => change(e.target.value)}});
    } else {
      control = node("input",{type:opts.secret ? "password" : opts.type || "text", value:value ?? "",
        autocomplete:"off", spellcheck:"false", min:opts.min, max:opts.max,
        on:{input:e => change(e.target.value)}});
    }
    const actions = opts.secret ? [check("show",false,v => {control.type = v ? "text" : "password";})] : [];
    return labeledField(label,control,opts.help,...actions);
  }
  field.serial = 0;
  function check(label, checked, change, key = label) {
    const input=node("input",{type:"checkbox",checked,on:{change:e => change(e.target.checked)}});
    const caption=typeof label==="string" ? help.describe(key,node("span",{text:t(label)}),input) : label;
    return node("label",{class:"check"},input,caption);
  }
  const note = (text, type = "") => node("div",{class:"note " + type, text:t(text)});
  function sectionHeader(label, ico) {
    const iconsFor = {connection:"server",dpi:"shield",split:"split",scripts:"terminal",allowedApps:"local",
      excludeApps:"local",allowedNets:"network",excludeNets:"network"};
    return node("h2",{class:"section-title"},icon(ico || iconsFor[label] || "info",19),node("span",{text:t(label)}));
  }
  async function mayLeaveEditor(restore=false) {
    // Native close and panel commands can arrive while a dialog has focus.
    // Leave its existing decision and keyboard handler in place.
    if (!restore && !$("#overlay").hidden) return false;
    // Native close and navigation can bypass the change event on a focused number field.
    const active=document.activeElement;
    if (active?.type==="number" && active.closest(".proxy-checks")) active.blur();
    if (savingEditor || switchingEditor) return false;
    if ($(".pending-rule")) {
      if (restore) await call("window",{action:"show"});
      if (!rulesReady()) return false;
    }
    if (!editor || JSON.stringify(editor) === baseline) return true;
    // A hidden picker on its own must never bring Preferences back on quit.
    // Restore only for unsaved edits and leave any pending dialog intact.
    if (restore) {
      await call("window",{action:"show"});
      if (!$("#overlay").hidden) return false;
    }
    const answer = await modal("unsaved",node("p",{text:t("discardQuestion")}),[
      {label:"cancel",value:null},{label:"discard",value:false,danger:true},{label:"save",value:true,primary:true}
    ]);
    if (answer === true) return await saveEditor();
    return answer === false;
  }
  function clearEditor() { editorRequest++; editor = null; baseline = ""; editorMode = "form"; editTab = "remote"; }
  async function navigate(next, params = {}) {
    if (!sections.some(([key]) => key === next)) next = "profiles";
    if (!await mayLeaveEditor()) return;
    clearEditor(); page = next; importPage = !!params.import;
    if (params.id || !summary(openedId) || state.settings.multiConnect) {
      const id = summary(params.id)?.id || selected()?.id || profiles()[0]?.id || "";
      if (openedId !== id) forgetCard();
      openedId = id;
    }
    if (params.create) { await createProfile(); return; }
    if (params.tab && openedId && page === "profiles") {
      await editProfile(openedId,"form",params.tab); return;
    }
    drawSettings(true);
    if (next === "logs") await refresh(true);
  }
  function drawSettings(force = false) {
    if (currentWindow !== "settings" || !settingsBody) return;
    if (state?.serviceMismatch) {
      page="service";
      const content=node("div",{class:"settings-page scroll"});
      replace(settingsBody,content);
      maintenance.mount(content,page);
      return;
    }
    if (!force && editor) { updateSidebar(); return; }
    const tabs = node("nav",{class:"settings-tabs","aria-label":t("settings")},
      sections.map(([key,ico]) => node("button",{type:"button",class:page === key ? "active" : "",
        "aria-current":page === key ? "page" : null, on:{click:run(() => navigate(key))}},icon(ico,30),t(key))));
    const workspace = node("div",{class:"workspace",id:"workspace"});
    replace(settingsBody,tabs,workspace);
    if (page === "profiles") drawProfiles(workspace);
    else drawSettingsPage(workspace);
  }
  const openImport=run(async () => {
    if (!await mayLeaveEditor()) return;
    clearEditor(); importPage=true; drawSettings(true);
  });
  function sidebar() {
    const p=summary(openedId);
    return node("aside",{class:"sidebar"},
      node("div",{class:"toolbar"},
        iconButton("plus","createProfile",run(createProfile),"tool-icon"),
        iconButton("import","import",openImport,"tool-icon"),
        iconButton("copy","duplicate",run(async () => {
          const p=summary(openedId);
          if (!p || !await mayLeaveEditor()) return;
          const current=beginEditorRequest();
          const result=await invoke("duplicate",{id:p.id});
          if (!current()) return;
          clearEditor(); openedId=result.id; importPage=false; forgetCard(); drawSettings(true);
          await selectFromList(result.id);
        }),"tool-icon",!p),
        iconButton("export","exportProfile",run(() => openedId && exportProfiles(openedId)),"tool-icon",!p),
        iconButton("exportAll","exportProfiles",run(() => exportProfiles()),"tool-icon"),
        node("span",{class:"tool-divider"}),
        iconButton("up","moveProfileUp",run(() => stepProfile(-1)),"tool-icon move-up"),
        iconButton("receive","moveProfileDown",run(() => stepProfile(1)),"tool-icon move-down")),
      node("div",{class:"list",id:"profile-list"}));
  }
  function updateMoveButtons() {
    const up=$(".move-up"), down=$(".move-down");
    const i=importPage || (editor && !editor.id) ? undefined : positions.get(openedId);
    const focused=document.activeElement;
    up.disabled=i===undefined || i===0;
    down.disabled=i===undefined || i===profiles().length-1;
    if (focused===up && up.disabled && !down.disabled) down.focus();
    if (focused===down && down.disabled && !up.disabled) up.focus();
  }
  // Slots are the gaps before each row, plus the gap before Import.
  let movingProfile="", pendingStep=Promise.resolve();
  function stepProfile(direction) {
    // Resolve each step after the previous write, including rapid clicks.
    const id=openedId;
    const step=()=>{
      const i=positions.get(id);
      if (i!==undefined) return moveProfile(id,direction<0 ? i-1 : i+2);
    };
    pendingStep=pendingStep.then(step,step);
    return pendingStep;
  }
  async function moveProfile(id,slot) {
    const from=positions.get(id);
    if (movingProfile || from===undefined || slot<0 || slot>profiles().length || slot===from || slot===from+1) return;
    movingProfile=id;
    try {await trackFile(invoke("moveProfile",{id,beforeId:profiles()[slot]?.id || ""}));}
    finally {movingProfile="";}
  }
  function startProfileDrag(e,id) {
    if (e.button!==0 || e.pointerType!=="mouse" || movingProfile || profiles().length<2) return;
    const row=e.currentTarget, list=row.parentElement, from=positions.get(id);
    const events=new AbortController(), options={signal:events.signal};
    let ghost, rows, marker, frame, x=e.clientX, y=e.clientY;
    function cancel() {
      events.abort();
      cancelAnimationFrame(frame);
      marker?.classList.remove("drop-before");
      ghost?.remove();
      row.classList.remove("drag-source");
      list.classList.remove("reordering");
    }
    function targetSlot(bounds) {
      if (x<bounds.left || x>=bounds.left+list.clientWidth || y<bounds.top || y>=bounds.bottom) return -1;
      // The final row is Import. It marks the end but never moves.
      let low=0, high=rows.length-1;
      while (low<high) {
        const mid=(low+high)>>1, rect=rows[mid].getBoundingClientRect();
        if (y<rect.top+rect.height/2) high=mid;
        else low=mid+1;
      }
      return low;
    }
    function indicate() {
      if (!row.isConnected) {cancel(); return;}
      const rect=list.getBoundingClientRect();
      const slot=targetSlot(rect);
      const next=slot===from || slot===from+1 ? null : rows[slot];
      if (marker!==next) {
        marker?.classList.remove("drop-before");
        marker=next;
        marker?.classList.add("drop-before");
      }
      // Leave both neighbours of the insertion line readable.
      const {width,height}=ghost.getBoundingClientRect();
      ghost.style.left=Math.min(Math.max(rect.right+8,x+12),innerWidth-width-5)+"px";
      ghost.style.top=Math.max(5,Math.min(y-height/2,innerHeight-height-5))+"px";
      cancelAnimationFrame(frame);
      if (slot<0) return;
      const delta=Math.max(0,y-rect.bottom+24)-Math.max(0,rect.top+24-y);
      if (delta) frame=requestAnimationFrame(() => {list.scrollTop+=delta/3;});
    }
    function move(event) {
      if (event.pointerId!==e.pointerId) return;
      if (!(event.buttons&1) || !row.isConnected) {cancel(); return;}
      x=event.clientX; y=event.clientY;
      if (!ghost) {
        if (Math.hypot(x-e.clientX,y-e.clientY)<5) return;
        // Capture on the list after the threshold so release cannot click
        // or double-click either profile. Ordinary clicks stay on the row.
        list.setPointerCapture(e.pointerId);
        rows=list.querySelectorAll(".profile-row");
        const p=summary(id);
        ghost=node("div",{class:"profile-ghost","aria-hidden":"true"},dot(p),profileLabel(p));
        list.append(ghost);
        list.classList.add("reordering");
        row.classList.add("drag-source");
        list.addEventListener("scroll",indicate,options);
      }
      indicate();
    }
    window.addEventListener("pointermove",move,options);
    window.addEventListener("pointerup",event=>{
      if (event.pointerId!==e.pointerId) return;
      x=event.clientX; y=event.clientY;
      const slot=ghost && row.isConnected ? targetSlot(list.getBoundingClientRect()) : -1;
      cancel();
      if (slot>=0) moveProfile(id,slot).catch(report);
    },options);
    window.addEventListener("pointercancel",cancel,options);
    window.addEventListener("lostpointercapture",cancel,options);
    window.addEventListener("blur",cancel,options);
    window.addEventListener("keydown",event=>{if (event.key==="Escape") cancel();},options);
  }
  function updateSidebar() {
    const list = $("#profile-list");
    if (!list) return;
    updateMoveButtons();
    const sig = JSON.stringify([profiles().map(p => [p.id,p.name,p.kind]),importPage,language]);
    if (list.dataset.signature === sig) {updateDots(); return;}
    list.dataset.signature = sig;
    list.classList.toggle("can-reorder",profiles().length>1);
    replace(list,node("div",{class:"list-heading"},icon("brand",20),t("profiles")),
      profiles().map(p => node("button",{type:"button",class:"profile-row" + (!importPage && p.id === openedId ? " selected" : ""),
        "aria-current":!importPage && p.id === openedId ? "true" : null,
        on:{pointerdown:e=>startProfileDrag(e,p.id),click:run(() => openProfile(p.id)),dblclick:run(async () => {
          if (editor || openedId!==p.id || !state.online || !$("#overlay").hidden) return;
          if (state.settings.multiConnect) {
            await pendingSelection;
            if (editor || openedId!==p.id || state.selected!==p.id || !state.settings.multiConnect || !$("#overlay").hidden) return;
          }
          if (state.selected===p.id) await toggleProfile(summary(p.id));
          else await selectProfile(p.id);
        })}},dot(p),profileLabel(p))),
      node("button",{type:"button",class:"profile-row import-row" + (importPage ? " selected" : ""),
        on:{click:openImport}},icon("plus",17),t("import")));
    const moved=positions.get(movingProfile);
    const reveal=moved===undefined ? list.querySelector(".selected") : list.querySelectorAll(".profile-row")[moved];
    reveal?.scrollIntoView?.({block:"nearest"});
  }
  // Compare each choice with the result of the previous one. If the panel
  // goes A → B → A while B is pending, the final A is a real selection.
  let pendingSelection=Promise.resolve(), selecting=0;
  function selectFromList(id) {
    if (dropdownOpen) setDropdown(false);
    if (currentWindow==="settings" && !state.settings.multiConnect) return;
    selecting++;
    pendingSelection=pendingSelection.then(async () => {
      if (currentWindow==="main" || state.settings.multiConnect) await selectProfile(id);
    }).finally(() => {
      selecting--;
      if (!selecting && currentWindow==="settings") followSelection();
    });
    return pendingSelection;
  }
  function followSelection() {
    if (selecting || !state.settings.multiConnect || editor || importPage || page!=="profiles" ||
        !selected() || state.selected===openedId) return;
    showProfile(state.selected);
    $("#profile-list")?.querySelector(".selected")?.scrollIntoView?.({block:"nearest"});
  }
  async function openProfile(id) {
    if (openedId===id && !editor && !importPage) return;
    if (editor && !await mayLeaveEditor()) return;
    clearEditor(); importPage = false;
    showProfile(id);
    await selectFromList(id);
  }
  function showProfile(id) {
    editorRequest++;
    openedId = id; forgetCard();
    const list=$("#profile-list"), content=$("#profile-content"), p=summary(id);
    if (!list || !content || !p) {drawSettings(true); return;}
    updateMoveButtons();
    // Keep the row alive so Windows can deliver the second click.
    for (const row of list.querySelectorAll(".profile-row")) {
      const current=row.querySelector(".dot")?.getAttribute("data-profile-id")===id;
      row.classList.toggle("selected",current);
      row.setAttribute("aria-current",String(current));
    }
    drawCard(content,p);
  }
  function drawProfiles(workspace) {
    const side = sidebar(), content = node("section",{class:"content",id:"profile-content"});
    replace(workspace,side,content); updateSidebar();
    if (editor) { drawEditor(content); return; }
    if (importPage || !profiles().length) { drawImport(content); return; }
    const p = summary(openedId);
    if (!p) {replace(content,node("div",{class:"empty",text:t("noSelection")})); return;}
    drawCard(content,p);
  }
  function ruleSummary(info,label,allowedLabel,excludedLabel,allowed,excluded) {
    const caption=node("span",{class:"muted",text:t(label)});
    help.describe(label,caption);
    if (!info || (!allowed.length && !excluded.length))
      return [caption,node("span",{text:info ? t("noFilters") : "—"})];
    const preview=allowed.length ? allowed.join(", ") : t("exceptionsOnly")+" · "+excluded.join(", ");
    const column=(heading,items) => node("div",{},node("strong",{text:t(heading)}),
      node("div",{class:"rule-values",text:items.join("\n") || "—"}));
    const panel=node("div",{class:"rule-columns",id:"rules-"+label,hidden:!info.expanded.has(label)},
      column(allowedLabel,allowed),column(excludedLabel,excluded));
    const toggle=node("button",{type:"button",class:"rule-summary",id:"toggle-"+label,
      "aria-controls":panel.id,"aria-expanded":String(!panel.hidden),on:{click:() => {
        panel.hidden=!panel.hidden;
        if (panel.hidden) info.expanded.delete(label); else info.expanded.add(label);
        toggle.setAttribute("aria-expanded",String(!panel.hidden));
        if (!panel.hidden) toggle.parentElement.scrollIntoView?.({block:"nearest"});
      }}},caption,node("span",{class:"rule-preview"},node("span",{text:preview}),icon("down",16)));
    return node("div",{class:"rule-group"},toggle,panel);
  }
  function cardRow(label,value,key=label) {
    return [help.describe(key,node("span",{class:"muted",text:t(label)})),node("span",{text:value || "—"})];
  }
  function updatePacketSizes(p,group=$("#packet-sizes")) {
    if (!group || !p || group.dataset.profile!==p.id) return;
    const liveWG=["wg","awg"].includes(p.liveKind || p.kind);
    const mtu=running(p) && liveWG ? p.tunnelMtu : null;
    const mss=running(p) && !liveWG ? p.tcpMss : null;
    const udp=running(p) && !liveWG ? p.udpPayload : null;
    const signature=[mtu,mss,udp,p.changed].join("/");
    if (group.dataset.signature===signature) return;
    group.dataset.signature=signature;
    const size=n=>n+(language==="ru" ? " Б" : " B");
    const saved=group.dataset.mtu;
    const auto=!saved || saved==="0";
    replace(group,
      saved!==undefined ? cardRow("mtu",auto ? t("auto")+(mtu && !p.changed ? " · "+size(mtu) : "") : saved,"MTU") : null,
      mtu && p.changed ? cardRow("liveMTU",size(mtu)) : null,
      mss ? cardRow("tcpMss",size(mss)) : null,
      udp ? cardRow("udpPayload",size(udp)) : null);
  }
  function drawCard(content,p) {
    const focused=document.activeElement?.closest(".rule-summary")?.id;
    const toolbar = node("div",{class:"toolbar"},
      node("span",{class:"push"}),
      button("edit",run(() => editProfile(p.id,"form")),"tool-action","edit"),
      button("editText",run(() => editProfile(p.id,"text")),"tool-action","text"),
      button("rename",run(() => renameProfile(p)),"tool-action",null,running(p)),
      button("remove",run(() => deleteProfile(p)),"tool-action","trash",running(p)));
    const info=cardInfo?.id === p.id ? cardInfo : null;
    const f=info?.values || {}, o=info?.options || defaultOptions();
    const rules=o.local ? (o.rules || {}) : state.settings.global ? (state.settings.rules || {}) : {};
    const row=cardRow;
    const sizes=node("div",{id:"packet-sizes",class:"packet-sizes"});
    sizes.dataset.profile=p.id;
    if (info && ["wg","awg"].includes(p.kind)) sizes.dataset.mtu=f.MTU;
    updatePacketSizes(p,sizes);
    const grid=(...rows) => node("div",{class:"details-grid"},rows);
    const configured=(...keys) => keys.some(k => !!f[k] && f[k] !== "0" && f[k] !== "false") ? t("configured") : t("notConfigured");
    const bypass=o.bypassLan === "inherit" ? !!state.settings.bypassLan : o.bypassLan === "on";
    const failure=o.onFailure && o.onFailure!=="inherit" ? t(o.onFailure) : t("inherit")+" ("+t(state.settings.onFailure)+")";
    const ruleSource=(info ? o.local : p.local) ? t("profileOn") : state.settings.global ? t("globalOn") : t("disabled");
    const details = node("div",{class:"scroll",id:"profile-details"},
      node("div",{class:"card-title"},node("h1",{text:p.name}),
        node("span",{class:"status-chip"},dot(p),statusText(p))),
      sectionHeader("connection"),
      grid(row("protocol",sectionName(p.kind)),
        p.savedEndpoint != null ? [row("savedServer",p.savedEndpoint),row("activeServer",p.endpoint)] : row("endpoint",p.endpoint),
        row("dns",f.DNS,"DNS"),
        sizes,row("bypass",t(bypass ? "on" : "disabled"))),
      ["wg","awg"].includes(p.kind) ? [sectionHeader("dpi"),grid(
        row("junk",configured("Jc","Jmin","Jmax")),
        row("headers",configured("S1","S2","S3","S4","H1","H2","H3","H4")),
        row("awgAdvanced",t(f.awgConfigured ? "configured" : "notConfigured"))
      )] : null,
      sectionHeader("split"),
      grid(row("ruleStatus",ruleSource),
        ruleSummary(info,"applications","allowedApps","excludeApps",rules.apps || [],rules.excludeApps || []),
        ruleSummary(info,"networks","allowedNets","excludeNets",rules.nets || [],rules.excludeNets || []),
        row("failure",info ? failure : "—")),
      p.hasScripts ? [sectionHeader("scripts"),grid(row("scripts",t(p.approved ? "approvedLabel" : "approvalRequired"))),
        !state.online ? note("scriptOffline","warn") : null] : null,
      p.changed ? note("changed","warn") : null,
      p.error ? node("div",{class:"note error",text:p.error}) : null,
      info?.warnings?.length ? node("details",{class:"note warn"},node("summary",{text:t("warning")}),
        info.warnings.map(w => node("p",{text:w}))) : null,
      node("div",{class:"button-row"},
        p.changed && running(p) ? button("reconnect",run(async () => {
          if (!state.settings.confirmReconnect || await confirm("reconnect","changed",false,profileText(p))) {
            await reconnectProfile(p.id);
          }
        }),"btn") : null,
        p.hasScripts && state.online ? (p.approved
          ? button("revoke",run(() => revokeProfile(p.id)),"btn","shield")
          : button("approve",run(() => approveProfile(p.id)),"btn","shield")) : null));
    replace(content,toolbar,details);
    if (focused) $("#"+focused,details)?.focus({preventScroll:true});
    loadCard(p.id);
  }
  async function reconnectProfile(id) {
    try {
      // Saving the current document with reconnect asks the service to check
      // conflicts before it stops the existing session.
      const profile=await call("read",{id});
      await invoke("save",{profile,mode:"text",reconnect:true});
      forgetCard(); drawSettings(true);
    } catch (error) {await showError(error);}
  }
  async function renameProfile(p) {
    const input=node("input",{value:p.name,autocomplete:"off"});
    const result=await modal("rename",node("div",{},node("p",{text:profileText(p)}),labeledField("name",input)),[
      {label:"cancel",value:false},{label:"save",value:true,primary:true}
    ]);
    if (result && input.value.trim()) {await invoke("rename",{id:p.id,name:input.value.trim()}); drawSettings(true);}
  }
  async function deleteProfile(p) {
    if (state.settings.confirmDelete && !await confirm("remove","deleteQuestion",true,profileText(p))) return;
    await invoke("delete",{id:p.id}); openedId = state.selected || profiles()[0]?.id || ""; drawSettings(true);
  }
  async function approveProfile(id) {
    const p = await call("read",{id});
    const keys = ["PreUp","PostUp","PreDown","PostDown"];
    const list = keys.filter(k => p.fields?.[k]).map(k => node("div",{class:"field"},
      help.describe(k,node("strong",{text:k})),node("pre",{class:"logs",text:p.fields[k]})));
    const result = await modal("approve",node("div",{},note("approveQuestion","warn"),list),[
      {label:"cancel",value:false},{label:"approve",value:true,danger:true}
    ]);
    if (result) {await invoke("approve",{id}); drawSettings(true);}
  }
  async function revokeProfile(id) {
    const result=await modal("revoke",node("p",{text:t("revokeQuestion")}),[
      {label:"cancel",value:false},{label:"revoke",value:true,danger:true}
    ]);
    if (!result || !state?.online) return;
    await invoke("revoke",{id});
    drawSettings(true);
  }
  // Exit must wait for file errors and dialogs as well as successful writes.
  const pendingFiles=new Set();
  async function trackFile(job) {
    pendingFiles.add(job);
    try {await job;} finally {pendingFiles.delete(job);}
  }
  async function exportProfiles(id) {
    const method=id ? "export" : "exportAll";
    if (await confirm(method,"secretExport",true)) await trackFile(call(method,{id}));
  }
  function importReport(result) {
    const messages=(result.messages || []).map(({label,text,code}) =>
      node("p",{text:label+" · "+(code ? t(code) : text)}));
    if (!messages.length && !result.omitted && !result.restored) return;
    return modal("import",node("div",{},
      messages.length ? node("div",{class:"release-notes",tabindex:0},messages) : null,
      result.omitted>0 ? node("p",{text:t("importOmitted")+" · "+formatNumber(result.omitted,0)}) : null,
      result.restored ? node("p",{text:t("importRestored")}) : null
    ),[{label:"close",value:true}]);
  }
  async function importProfiles(method,dropped) {
    if (dropped && !dropped.length) return;
    await trackFile(runImport(method,dropped));
  }
  async function runImport(method,dropped) {
    const current=beginEditorRequest();
    const params=dropped ? {files:await readDropped(dropped)} : {};
    const mayRestore=method==="importFiles" || dropped?.some(f=>/\.zip$/i.test(f.name));
    let finish;
    if (mayRestore) {
      // Finish earlier writes before the service restores a backup. Keep
      // accepting edits, but delay the next whole-settings write until the
      // restored values are known.
      while (settingsImport || settingsSaving || settingEdits.size) await persistSettings();
      settingsImport=new Promise(resolve=>{finish=resolve;});
    }
    let result;
    try {
      result=await call(method,params);
      if (mayRestore && result.restored) mergeSettings=needsFullState=true;
      const ids=result.ids || [];
      if (ids.includes(cardInfo?.id) || ids.includes(cardLoading)) forgetCard();
      // The import succeeded even if its follow-up poll failed. The next
      // settings write will still require a fresh state after a restore.
      try {await refresh(true);} catch (error) {report(error); return;}
      if (ids.length && current() && summary(ids[0])) {
        openedId=ids[0]; importPage=false; drawSettings(true);
        await selectFromList(openedId);
      } else if (ids.includes(openedId) && page==="profiles" && !editor && !importPage && summary(openedId)) {
        // A replaced card may have new details even if its summary stayed identical.
        loadCard(openedId);
      }
    } finally {
      if (mayRestore) {
        // A lost reply can follow a committed restore. Never send the old
        // auto-connect settings back with an unrelated edit.
        if (!result) mergeSettings=needsFullState=true;
        settingsImport=null;
        finish();
      }
      // Report completed work even after navigation or a failed state refresh.
      if (result) await importReport(result);
    }
  }
  async function readDropped(dropped) {
    // Validate the entire batch before allocating buffers or base64 strings.
    const maxTotal=16*1024*1024;
    let total=0;
    for (const f of dropped) {
      total+=f.size;
      if (dropped.length>1000 || total>maxTotal || (f.size>256*1024 && !/\.zip$/i.test(f.name)))
        throw new Error(t("importLimit"));
    }
    const files=[];
    for (const f of dropped) {
      const bytes=new Uint8Array(await f.arrayBuffer());
      let s="";
      for (let i=0;i<bytes.length;i+=0x8000) s+=String.fromCharCode(...bytes.subarray(i,i+0x8000));
      files.push({name:f.name,data:btoa(s)});
    }
    return files;
  }
  function drawImport(content) {
    const drop = node("div",{class:"empty drop-zone",on:{
      dragover:e => {e.preventDefault(); e.currentTarget.classList.add("dragging");},
      dragleave:e => e.currentTarget.classList.remove("dragging"),
      drop:e => {
        e.preventDefault(); e.currentTarget.classList.remove("dragging");
        // The browser clears the drag data store when the drop event returns.
        importProfiles("importDrop",Array.from(e.dataTransfer.files)).catch(report);
      }
    }},icon("import",56),node("h2",{text:t("addProfile")}),node("p",{class:"muted",text:t("importHint")}),
      node("div",{class:"button-row"},
        button("files",run(() => importProfiles("importFiles")),"btn primary","folder"),
        button("link",run(() => importProfiles("importLink")),"btn","copy"),
        button("createSocks",createSocks,"btn","plus")),
      node("p",{class:"dim",text:t("dropHint")}));
    replace(content,drop);
  }

  const defaultOptions = () => ({local:true, rules:{apps:[],excludeApps:[],nets:["0.0.0.0/0","::/0"],excludeNets:[]},bypassLan:"inherit",onFailure:"inherit"});
  function createSocks() {
    const names=new Set(profiles().filter(p => p.kind==="socks5").map(p => p.name.toLowerCase()));
    let name="SOCKS5";
    for (let i=2;names.has(name.toLowerCase());i++) name="SOCKS5 "+i;
    startProfile(name,"socks5","form");
    baseline=JSON.stringify(editor);
    $("#profile-content").querySelector(".scroll").querySelector("input").focus();
  }
  async function createProfile() {
    if (!await mayLeaveEditor()) return;
    const name=node("input",{value:"",placeholder:t("name"),autocomplete:"off"});
    const kind=node("select",{},["xray","awg","wg","socks5"].map(k => node("option",{value:k,text:sectionName(k)})));
    const answer=await modal("create",node("div",{},labeledField("name",name),labeledField("protocol",kind,"kind")),[
      {label:"cancel",value:null},{label:"createText",value:"text"},{label:"create",value:"form",primary:true}
    ]);
    if (!answer || !name.value.trim()) return;
    importPage=false;
    startProfile(name.value.trim(),kind.value,answer);
  }
  function startProfile(name,kind,mode) {
    clearEditor(); page="profiles";
    editor={id:"",name,kind,source:"",fields:{},options:defaultOptions()};
    if (kind === "xray" || kind === "socks5") {
      editor.fields.Protocol=kind === "socks5" ? "socks" : "vless";
      editor.fields.Port=kind === "socks5" ? "1080" : "443";
      editor.fields.DNS="1.1.1.1, 1.0.0.1";
    }
    editorMode=mode;
    if (mode === "text") {
      const nets=editor.options.rules.nets.join(", ");
      if (["wg","awg"].includes(editor.kind)) {
        editor.source="[Interface]\nPrivateKey = \nAddress = \nDNS = \n" +
          (editor.kind === "awg" ? "Jc = \nJmin = \nJmax = \n" : "") +
          "\n[Peer]\nPublicKey = \nEndpoint = \nAllowedIPs = "+nets+"\n";
      } else {
        const protocol=editor.kind === "socks5" ? "socks" : "vless";
        editor.source="#@wt:Kind = "+editor.kind+"\n#@wt:AllowedIPs = "+nets+"\n#@wt:DNS = "+editor.fields.DNS+"\noutbounds:\n  - protocol: "+protocol+"\n    settings:\n      address: \"\"\n      port: "+editor.fields.Port+
          (protocol === "vless" ? "\n      id: \"\"\n      encryption: none" : "")+"\n";
      }
    }
    drawSettings(true);
  }
  function editorDraft({id,revision,name,kind,source,fields,options,sections}) {
    // Diagnostics are derived on preview. Keep them out of every keystroke's
    // dirty check and out of the request sent back to the service.
    const draft=clone({id,revision,name,kind,source,fields,options});
    if (sections) proxySections.set(draft,new Map(Object.entries(sections)));
    draft.fields ||= {}; draft.options ||= defaultOptions(); draft.options.rules ||= defaultOptions().rules;
    return draft;
  }
  async function editProfile(id,mode="form",tab="remote") {
    if (!await mayLeaveEditor()) return;
    await readEditor(id,mode,tab);
  }
  // A read or duplicate may finish after another card action, navigation or
  // new edits. Only replace the same unchanged draft that started the request.
  function beginEditorRequest() {
    const request=++editorRequest, owner=editor, stamp=JSON.stringify(owner);
    return () => {
      if (request!==editorRequest || editor!==owner || savingEditor || switchingEditor) return false;
      if (owner && JSON.stringify(owner)!==stamp) {toast(t("draftChanged")); return false;}
      return true;
    };
  }
  async function readEditor(id,mode,tab) {
    const current=beginEditorRequest();
    const p=await call("read",{id});
    if (!current()) return;
    editor=editorDraft(p); editorMode=mode; editTab=tab; baseline=JSON.stringify(editor);
    openedId=id; importPage=false; page="profiles"; drawSettings(true);
  }
  function drawEditor(content) {
    // A restore can change the language and rebuild the window mid-save.
    content.inert=savingEditor;
    const dirty=!editor.id || JSON.stringify(editor)!==baseline;
    const saveButton=button("saveAndClose",run(() => saveEditor()),"tool-action","check",!dirty);
    saveButton.id="editor-save";
    const reloadButton=button("reload",run(() => readEditor(editor.id,editorMode,editTab)),"tool-action","refresh",!dirty || !editor.id);
    reloadButton.id="editor-reload";
    const toolbar=node("div",{class:"toolbar"},
      node("span",{class:"push"}),
      editor.id ? reloadButton : null,saveButton,
      button(editorMode === "form" ? "editText" : "edit",run(switchEditor),"tool-action",editorMode === "form" ? "text" : "edit"),
      button("discardClose",run(async () => {if (await mayLeaveEditor()) {clearEditor(); followSelection(); drawSettings(true);}}),"tool-action","close"));
    const nameField=editor.id ? node("div",{class:"editor-title",text:editor.name}) :
      node("div",{class:"editor-title new-title"},field("name",editor.name,v => {editor.name=v; markEditor();}));
    if (editorMode === "text") {
      const source=node("textarea",{class:"editor",value:editor.source || "",spellcheck:"false",wrap:"off", "aria-label":t("text"),
        on:{input:e => {editor.source=e.target.value; markEditor(); scheduleSyntax();},keydown:e => {
          if (e.key === "Tab" && !e.shiftKey && !e.ctrlKey && !e.altKey) {
            e.preventDefault(); const el=e.target, a=el.selectionStart,b=el.selectionEnd;
            el.setRangeText("  ",a,b,"end"); editor.source=el.value; markEditor(); scheduleSyntax();
          }
        },scroll:syncSyntax}});
      const syntax=node("pre",{class:"syntax",inert:true,"aria-hidden":"true"});
      const wrapper=node("div",{class:"code-wrap"},syntax,source);
      let syntaxTimer;
      function syncSyntax() {syntax.scrollTop=source.scrollTop; syntax.scrollLeft=source.scrollLeft;}
      function scheduleSyntax() {clearTimeout(syntaxTimer); syntaxTimer=setTimeout(renderSyntax,45);}
      function renderSyntax() {
        const value=source.value || "";
        // Bound syntax markup for both long lines and many short ones.
        const lines=value.length<=65536 && value.split("\n",4097);
        const plain=!lines || lines.length>4096;
        wrapper.classList.toggle("plain",plain);
        if (plain) {replace(syntax); return;}
        const parts=[];
        for (const [i,line] of lines.entries()) {
          if (i) parts.push("\n");
          if (/^\s*\[.*\]\s*$/.test(line)) parts.push(node("span",{class:"syntax-section",text:line}));
          else if (/^\s*#(?!@(?:wt|ws):)/i.test(line)) parts.push(node("span",{class:"syntax-comment",text:line}));
          else {
            // Find the separator first so long indented or unfinished lines
            // never backtrack through overlapping whitespace patterns.
            const end=line.search(/[:=]/);
            const start=end>0 ? line.match(/^\s*(?:-\s*)?/)[0].length : 0;
            if (start<end) parts.push(line.slice(0,start),node("span",{class:"syntax-key",text:line.slice(start,end+1)}),line.slice(end+1));
            else parts.push(line);
          }
        }
        replace(syntax,parts,"\n"); syncSyntax();
      }
      renderSyntax();
      replace(content,toolbar,nameField,node("div",{class:"text-pane"},wrapper,
        node("div",{class:"button-row"},button("validation",run(validateEditor),"btn","check"))));
      return;
    }
    const tabs=[["remote","server"],["local","local"],["split","split"]];
    if (["wg","awg"].includes(editor.kind)) tabs.push(["dpi","shield"]);
    else if (editor.kind === "xray") tabs.push(["advancedFields","advanced"]);
    if (!tabs.some(([k]) => k === editTab)) editTab="remote";
    const sub=node("div",{class:"subtabs"},tabs.map(([key,ico]) =>
      node("button",{type:"button",class:editTab === key ? "active" : "",on:{click:() => {if (rulesReady()) {editTab=key; drawEditor(content);}}}},icon(ico,19),t(key))));
    const body=node("div",{class:"scroll"});
    if (editTab === "split") body.append(ruleEditor(editor.options.rules, markEditor, editor.options.local,
      enabled => {editor.options.local=enabled; drawEditor(content);}, "localRules"),
      failureField(), bypassField());
    else if (editTab === "remote") body.append(...remoteFields());
    else if (editTab === "local") body.append(...localFields(),...scriptFields());
    else if (editTab === "dpi") body.append(...dpiFields());
    else body.append(...advancedXrayFields());
    replace(content,toolbar,nameField,sub,body);
  }
  function markEditor() {
    if (!editor) return;
    const dirty=!editor.id || JSON.stringify(editor)!==baseline;
    const save=$("#editor-save"), reload=$("#editor-reload");
    if (save) save.disabled=!dirty;
    if (reload) reload.disabled=!dirty;
  }
  const labels = {
    Endpoint:"endpoint", PublicKey:"publicKey", PresharedKey:"preshared", PersistentKeepalive:"keepalive",
    Address:"address", DNS:"dns", PrivateKey:"privateKey", Server:"server", Port:"port", Username:"user", Password:"password",
    Protocol:"protocol", Network:"transport", ScriptExecTimeout:"ScriptExecTimeout", MTU:"mtu", ListenPort:"listenPort"
  };
  const secretFields = new Set(["PrivateKey","PublicKey","PresharedKey","Password","UUID","HeaderProtectionKey"]);
  const shortFields=new Set(["MTU","ListenPort","Port","PersistentKeepalive","ScriptExecTimeout","Jc","Jmin","Jmax",
    "S1","S2","S3","S4","H1","H2","H3","H4","RekeyAfterTime","RekeyTimeout","RejectAfterTime",
    "KeepaliveTimeout","MaxHandshakeAttempts","AlterID"]);
  const protocolFields={
    vless:["UUID","Flow","Encryption"],vmess:["UUID","Encryption","AlterID"],trojan:["Password"],
    shadowsocks:["Password","Method"],socks:["Username","Password"]
  };
  function changeProtocol(value) {
    if (editor.fields.Protocol===value) return;
    proxySections.delete(editor);
    const allowed=new Set(protocolFields[value] || []);
    for (const key of ["UUID","Flow","Password","Method","Username","Encryption","AlterID"])
      if (!allowed.has(key)) delete editor.fields[key];
    for (const key of ["Network","Security","ServerName","Fingerprint","PublicKey","ShortID","Path","Host","ServiceName","ALPN"])
      delete editor.fields[key];
    editor.fields.Protocol=value;
  }
  const choices = {
    Protocol:[["vless","VLESS"],["vmess","VMess"],["trojan","Trojan"],["shadowsocks","Shadowsocks"],["socks","SOCKS5"]],
    Security:[["","—"],["none","none"],["tls","TLS"],["reality","REALITY"]],
    Network:[["","—"],["tcp","TCP"],["raw","RAW"],["ws","WebSocket"],["grpc","gRPC"],["xhttp","XHTTP"],["httpupgrade","HTTP Upgrade"]]
  };
  // Keep the parser's inactive sections and unsaved edits with this draft
  // only. Preview and save receive the controls for the selected modes.
  const proxySections=new WeakMap();
  function modeControls(key,value) {
    if (key==="Security") {
      if (value==="tls") return ["ServerName","Fingerprint","ALPN"];
      if (value==="reality") return ["ServerName","Fingerprint","PublicKey","ShortID"];
    } else {
      if (["ws","xhttp","splithttp","httpupgrade"].includes(value)) return ["Path","Host"];
      if (value==="grpc") return ["ServiceName"];
    }
    return [];
  }
  function changeProxyMode(key,value) {
    const values=editor.fields, previous=values[key];
    values[key]=value || undefined;
    if (previous===value) return;
    let sections=proxySections.get(editor);
    if (!sections) {sections=new Map(); proxySections.set(editor,sections);}
    const leaving={};
    for (const name of modeControls(key,previous)) {
      leaving[name]=values[name];
      // Retain key order for dirty checks when the user switches back.
      values[name]=undefined;
    }
    if (Object.keys(leaving).length) sections.set(previous,leaving);
    const target=sections.get(value);
    for (const name of modeControls(key,value)) {
      // Only a new section inherits shared controls. A configured section
      // can intentionally omit them, and an explicit clear must be sent.
      if (!target) values[name]=leaving[name] ?? "";
      else values[name]=Object.hasOwn(target,name) ? target[name] : "";
    }
  }
  function fieldTopic(key) {
    const protocol=editor.kind === "socks5" ? "socks" : editor.fields.Protocol;
    if (key === "PublicKey" && editor.kind === "xray") return "realityKey";
    if (key === "ServerName" && editor.fields.Security === "reality") return "realityServerName";
    if (key === "Server" && protocol === "socks") return "socksServer";
    if (key === "Password" && protocol === "shadowsocks") return "shadowsocksPassword";
    if (awgPackets.includes(key)) return "IPacket";
    return key;
  }
  function fields(keys) {
    return keys.map(key => {
      // Offer XHTTP once, preserving the spelling in an imported profile.
      const split=key==="Network" && (editor.fields.Network==="splithttp" || proxySections.get(editor)?.has("splithttp"));
      const items=split ? choices.Network.map(item=>item[0]==="xhttp" ? ["splithttp","XHTTP"] : item) : choices[key];
      const result=field(labels[key] || key,editor.fields[key] || "",value => {
        if (key === "Protocol" && !editor.source) changeProtocol(value);
        else if (key === "Network" || key === "Security") changeProxyMode(key,value);
        else editor.fields[key]=value;
        markEditor();
      }, {secret:secretFields.has(key), choices:items, help:fieldTopic(key)});
      if (shortFields.has(key)) result.classList.add("short-field");
      if (key === "MTU") result.querySelector("input").setAttribute("placeholder",t("auto"));
      if (key === "Protocol" && editor.source) result.querySelector("select").disabled=true;
      return result;
    });
  }
  function remoteFields() {
    if (["wg","awg"].includes(editor.kind))
      return fields(["Endpoint","PublicKey","PresharedKey","PersistentKeepalive"]);
    const auth={vless:["UUID","Flow"],vmess:["UUID"],trojan:["Password"],shadowsocks:["Password","Method"],socks:["Username","Password"]};
    const keys=editor.kind === "socks5" ? ["Server","Port","Username","Password"] :
      ["Protocol","Server","Port",...(auth[editor.fields.Protocol] || [])];
    const body=fields(keys);
    const protocol=body[0]?.querySelector("select");
    if (protocol && editor.kind === "xray") protocol.addEventListener("change",() => drawEditor($("#profile-content")));
    return body;
  }
  function advancedXrayFields() {
    const protocol=editor.fields.Protocol, network=editor.fields.Network, security=editor.fields.Security;
    const keys=["Network","Security",...modeControls("Security",security),...modeControls("Network",network)];
    if (protocol === "vmess") keys.push("Encryption","AlterID");
    const body=fields(keys);
    for (const part of body.slice(0,2)) part.querySelector("select").addEventListener("change",() => drawEditor($("#profile-content")));
    return body;
  }
  function localFields() {
    if (!["wg","awg"].includes(editor.kind)) return fields(["DNS"]);
    const [privateField]=fields(["PrivateKey"]);
    const privateInput=privateField.querySelector("input");
    const publicId="derived-key-"+(++field.serial);
    const publicInput=node("input",{id:publicId,readOnly:true,autocomplete:"off"});
    const copy=iconButton("copy","copy",run(() => call("clipboard",{text:publicInput.value})),"small-button",true);
    const publicField=labeledField("derivedPublic",publicInput,"derivedPublic",copy);
    let timer, revision=0;
    const owner=editor;
    function showPublic(value) {publicInput.value=value || ""; copy.disabled=!value;}
    function schedule() {
      const current=++revision, key=privateInput.value;
      clearTimeout(timer); showPublic("");
      if (!/^[A-Za-z0-9+/]{43}=$/.test(key)) return;
      timer=setTimeout(async () => {
        if (current!==revision || editor!==owner || !privateInput.isConnected) return;
        try {
          const result=await call("derive",{privateKey:key});
          if (current===revision && editor===owner && privateInput.isConnected && privateInput.value===key) showPublic(result.publicKey);
        } catch (_) { /* Invalid keys remain blank until corrected. */ }
      },250);
    }
    privateInput.addEventListener("input",schedule);
    const generate=button("generate",run(async () => {
      const previous=privateInput.value;
      if (previous && !await confirm("generate","generateQuestion",true)) return;
      generate.disabled=true;
      try {
        const keys=await call("generate");
        if (editor!==owner || !privateInput.isConnected || privateInput.value!==previous) return;
        ++revision; clearTimeout(timer);
        privateInput.value=keys.privateKey; owner.fields.PrivateKey=keys.privateKey;
        showPublic(keys.publicKey); markEditor();
      } finally {generate.disabled=false;}
    }),"small-button","key");
    privateField.querySelector(".field-row").append(generate);
    schedule();
    return [...fields(["Address","DNS"]),privateField,publicField,...fields(["MTU","ListenPort"])];
  }
  function scriptFields() {
    return [sectionHeader("scripts"),note(state?.online ? "scriptInfo" : "scriptOffline","warn"),...fields(["PreUp","PostUp","PreDown","PostDown","ScriptExecTimeout"])];
  }
  const openDpiGroups=new Set();
  const awgOptions={
    HeaderProtectionKey:"awgKey",ContentPaddingAddition:"awgPadding",RandomTrailers:"awgTrailers",
    RekeyAfterTime:"awgRotate",RekeyTimeout:"awgRetry",RejectAfterTime:"awgReject",
    KeepaliveTimeout:"awgKeepalive",MaxHandshakeAttempts:"awgAttempts",DisableCookies:"awgCookies"
  };
  const awgPackets=["I1","I2","I3","I4","I5"];
  const awgAdvancedKeys=[...Object.keys(awgOptions),...awgPackets];
  const awgSwitch = value => {
    const raw=String(value || "").trim();
    const enabled=/^(on|1|true|t|yes)$/i.test(raw);
    const disabled=/^(off|0|false|f|no)$/i.test(raw);
    const options=[["","awgUnset"],[enabled ? raw : "true","on"],[disabled ? raw : "false","disabled"]];
    if (raw && !enabled && !disabled) options.push([raw,raw]);
    return options;
  };
  function awgFields(update) {
    const draft=editor;
    const control=key => {
      const current=draft.fields[key] || "";
      const header=key==="HeaderProtectionKey";
      const toggle=key==="RandomTrailers" || key==="DisableCookies";
      const change=value => {draft.fields[key]=value; markEditor(); update();};
      const row=field(awgOptions[key],current,change,{secret:header,choices:toggle ? awgSwitch(current) : null,help:key});
      row.querySelector("label").append(node("small",{class:"dim",text:key}));
      if (!header) {
        row.classList.add("awg-option");
        if (!toggle) row.querySelector("input").setAttribute("placeholder",key==="ContentPaddingAddition" ? "N, A–B" : t("awgUnset"));
        return row;
      }
      row.classList.add("header-key");
      const input=row.querySelector("input");
      const copy=iconButton("copy","copy",run(() => call("clipboard",{text:input.value})),"small-button",!current);
      input.addEventListener("input",() => {copy.disabled=!input.value;});
      const generate=button("generate",run(async () => {
        const previous=input.value;
        if (previous && !await confirm("generate","awgReplace",true)) return;
        generate.disabled=true;
        try {
          const value=await call("generateHeaderKey");
          if (editor!==draft || !input.isConnected || input.value!==previous) return;
          input.type="password";
          row.querySelector(".check").querySelector("input").checked=false;
          input.value=value;
          copy.disabled=false;
          change(value);
        } finally { generate.disabled=false; }
      }));
      row.querySelector(".field-row").append(generate,copy);
      return row;
    };
    const timers=Object.keys(awgOptions).slice(3);
    const detail=(label,keys,items) => node("details",{class:"awg-more",open:keys.some(k => !!draft.fields[k])},
      node("summary",{text:t(label)}),node("div",{},items));
    return [
      node("div",{class:"awg-warning"},icon("info",18),node("span",{text:t("awgWarning")})),
      control("HeaderProtectionKey"),control("ContentPaddingAddition"),control("RandomTrailers"),
      detail("awgTimers",timers,[node("p",{class:"muted",text:t("awgTimerHint")}),timers.map(control)]),
      detail("awgPackets",awgPackets,fields(awgPackets))
    ];
  }
  function dpiFields() {
    const groups=[
      ["junk","network",["Jc","Jmin","Jmax"]],
      ["headers","key",["S1","S2","S3","S4","H1","H2","H3","H4"]],
      ["awgAdvanced","advanced",awgAdvancedKeys]
    ];
    return groups.map(([label,ico,keys]) => {
      const status=node("small",{class:"dim"});
      const update=() => {status.textContent=t(keys.some(k => !!editor.fields[k]) ? "configured" : "notConfigured");};
      const body=node("div",{class:"card-body",hidden:!openDpiGroups.has(label),on:{input:update,change:update}});
      const fill=() => {
        if (!body.children.length) body.append(...(label==="awgAdvanced" ? awgFields(update) : fields(keys)));
      };
      if (!body.hidden) fill();
      update();
      const toggle=node("button",{type:"button",class:"card-head","aria-expanded":String(!body.hidden),on:{click:() => {
        body.hidden=!body.hidden;
        if (body.hidden) openDpiGroups.delete(label); else {openDpiGroups.add(label); fill();}
        toggle.setAttribute("aria-expanded",String(!body.hidden));
      }}},icon(ico,22),node("span",{class:"grow"},node("strong",{text:t(label)}),
        status),icon("down",16));
      help.describe(label,toggle.querySelector("strong"),toggle);
      return node("section",{class:"card dpi-card"},toggle,body);
    });
  }
  const failureChoices=[["direct","direct"],["fallback","fallback"],["block","block"]];
  function failureField() {
    return field("failure",editor.options.onFailure || "inherit",v => {editor.options.onFailure=v; markEditor();},
      {choices:[["inherit","inherit"],...failureChoices]});
  }
  function bypassField() {
    return field("bypass",editor.options.bypassLan || "inherit",v => {editor.options.bypassLan=v; markEditor();},
      {choices:[["inherit","inherit"],["on","on"],["off","disabled"]]});
  }
  function enableDialogDrag(dialog) {
    const handle=dialog.querySelector("h2");
    let drag=null;
    handle.addEventListener("pointerdown",e=>{
      if (e.button!==0 || !e.isPrimary) return;
      e.preventDefault();
      const rect=dialog.getBoundingClientRect();
      drag={x:e.clientX-rect.left,y:e.clientY-rect.top};
      handle.setPointerCapture(e.pointerId);
    });
    handle.addEventListener("pointermove",e=>{
      if (!drag || !handle.hasPointerCapture(e.pointerId)) return;
      // The grid centers the dialog. CSS clamps the offset on resize too.
      dialog.style.setProperty("--dx",(e.clientX-drag.x-(innerWidth-dialog.offsetWidth)/2)+"px");
      dialog.style.setProperty("--dy",(e.clientY-drag.y-(innerHeight-dialog.offsetHeight)/2)+"px");
    });
    handle.addEventListener("lostpointercapture",()=>{drag=null;});
  }
  async function pickProcess() {
    if (activeDialog) return null;
    const filter=node("input",{type:"search",placeholder:t("processFilter"),"aria-label":t("processFilter"),autocomplete:"off",spellcheck:"false"});
    const list=node("div",{class:"process-list",role:"listbox",tabindex:0,"aria-label":t("processes")});
    const preview=node("div",{class:"process-preview",role:"status"});
    const headers=node("div",{class:"process-columns process-head"});
    const collator=new Intl.Collator(language,{numeric:true,sensitivity:"base"});
    let data=[], rows=[], selected=null, sort="name", order=1, all=false, full=false, message="";
    const reload=button("refresh",load,"btn","refresh");
    const content=node("div",{class:"process-body"},
      node("div",{class:"process-tools"},filter,check("allUsers",false,v=>{all=v; render();}),reload),
      node("div",{class:"process-table"},headers,list),preview);
    const result=modal("selectProcess",content,[{label:"cancel",value:false},{label:"add",value:true,primary:true}],{
      className:"process-dialog",leading:check("usePath",false,v=>{full=v; update();})
    });
    enableDialogDrag(content.closest(".process-dialog"));
    const accept=$("#overlay").querySelector(".primary");
    const value=()=>selected && (full ? selected.path : selected.name);
    function update() {
      accept.disabled=!value();
      const unavailable=full && selected && !selected.path;
      preview.classList.toggle("warn",!!unavailable);
      preview.textContent=unavailable ? t("nameOnly") : selected ? value() : t(full ? "matchPath" : "matchName");
    }
    function select(p,scroll=false) {
      const previous=rows.indexOf(selected);
      if (previous>=0) list.children[previous].setAttribute("aria-selected","false");
      selected=p;
      const current=list.children[rows.indexOf(p)];
      if (current) {
        current.setAttribute("aria-selected","true");
        list.setAttribute("aria-activedescendant",current.id);
        if (scroll) current.scrollIntoView({block:"nearest"});
      } else list.removeAttribute("aria-activedescendant");
      update();
    }
    function render() {
      const term=filter.value.trim().toLowerCase();
      rows=data.filter(p=>(all || p.current) && p.search.includes(term))
        .sort((a,b)=>order*collator.compare(a[sort],b[sort]) || collator.compare(a.name,b.name) || collator.compare(a.path,b.path));
      for (const h of headers.children) h.setAttribute("data-order",h.dataset.column===sort ? (order===1 ? "asc" : "desc") : "");
      replace(list,rows.length ? rows.map((p,i)=>node("div",{class:"process-columns process-row",role:"option",id:"process-"+i,
        "aria-selected":"false",on:{
          click:()=>{select(p); list.focus({preventScroll:true});},
          dblclick:()=>{select(p); if (!accept.disabled) accept.click();}
        }},
        node("span",{class:"process-name"},p.icon ? node("img",{src:p.icon,alt:"",width:16,height:16}) : icon("local",16),node("span",{text:p.name})),
        node("span",{text:p.user || "—"}),node("span",{class:p.path?"":"dim",text:p.path || t("noPath")}))) :
        node("div",{class:"process-empty",text:message || t("noResults")}));
      list.scrollTop=0;
      select(rows.includes(selected) ? selected : null,true);
    }
    for (const [key,label] of [["name","processName"],["user","processOwner"],["path","processPath"]]) {
      const header=button(label,()=>{
        order=sort===key ? -order : 1; sort=key; render();
      },"process-sort");
      header.dataset.column=key;
      header.append(icon("down",14));
      headers.append(header);
    }
    async function load() {
      reload.disabled=true; data=[]; message=t("loadingProcesses"); render();
      try {
        const processes=await call("processes");
        // A rule identifies an executable, so merge identical instances.
        const unique=new Map();
        for (const p of processes) {
          const user=p.user || "", path=p.path || "";
          const search=[p.name,user,path].join("\n").toLowerCase();
          const key=p.current+"\n"+search;
          if (!unique.has(key) || p.icon) unique.set(key,{...p,user,path,search});
        }
        data=[...unique.values()]; message="";
      } catch (_) {message=t("processFailed");}
      reload.disabled=false;
      if (content.isConnected) render();
    }
    function navigate(event) {
      if (event.key==="Enter" && !event.isComposing) {
        event.preventDefault();
        if (!selected && rows.length===1) select(rows[0]);
        if (!accept.disabled) accept.click();
        return;
      }
      if (!rows.length) return;
      const i=rows.indexOf(selected);
      let next;
      if (event.key==="ArrowDown") next=Math.min(i+1,rows.length-1);
      else if (event.key==="ArrowUp") next=i<0 ? rows.length-1 : Math.max(0,i-1);
      else if (event.target===list && event.key==="Home") next=0;
      else if (event.target===list && event.key==="End") next=rows.length-1;
      else return;
      event.preventDefault(); list.focus(); select(rows[next],true);
    }
    filter.addEventListener("input",render);
    filter.addEventListener("keydown",navigate);
    list.addEventListener("keydown",navigate);
    load();
    return await result ? value() : null;
  }
  function rulesReady(root) {
    const pending=$(".pending-rule",root);
    if (!pending) return true;
    pending.focus(); toast(t("pendingRule")); return false;
  }
  function ruleEditor(rules,change,enabled,setEnabled,label) {
    const root=node("div",{});
    const toggle=check(label,enabled,value=>{
      if (rulesReady()) setEnabled(value);
      else toggle.querySelector("input").checked=enabled;
    });
    root.append(toggle);
    if (!enabled) return root;
    const specs=[["apps","allowedApps"],["excludeApps","excludeApps"],["nets","allowedNets"],["excludeNets","excludeNets"]];
    for (const [key,labelKey] of specs) {
      // Move a row to the input visually. Keep the saved list intact until
      // confirmation, including while global settings auto-save other edits.
      const values=[...(rules[key] || [])];
      const list=node("div",{class:"rule-list",tabindex:-1,"aria-label":t(labelKey)});
      const title=sectionHeader(labelKey);
      const required=key==="nets";
      const entry=node("input",{"aria-label":t(labelKey),placeholder:key.toLowerCase().includes("apps") ? "app.exe" : "192.0.2.0/24",autocomplete:"off"});
      help.describe(labelKey,title.querySelector("span"),entry);
      const addButton=iconButton("plus","add",() => add(entry.value),"small-button",true);
      let index=-1, editing=null;
      const updateAdd=() => {
        addButton.disabled=!entry.value.trim();
        entry.classList.toggle("pending-rule",entry.value.trim()!==(editing?.value ?? ""));
      };
      const setEntry=value => {entry.value=value; updateAdd();};
      entry.addEventListener("input",updateAdd);
      const publish=() => {
        const next=values.slice();
        if (editing) next.splice(editing.index,0,editing.value);
        rules[key]=next;
        change(key);
      };
      const edit=i => {
        if (i<0 || i>=values.length) return;
        if (entry.matches(".pending-rule")) {entry.focus(); toast(t("pendingRule")); return;}
        if (editing) {
          values.splice(editing.index,0,editing.value);
          if (i>=editing.index) i++;
        }
        editing={index:i,value:values.splice(i,1)[0]};
        index=-1;
        redraw();
        setEntry(editing.value);
        entry.focus(); entry.select();
      };
      const remove=i => {
        if (i<0 || i>=values.length) return;
        if (required && !editing && values.length===1) {toast(t("networksRequired")); return;}
        values.splice(i,1);
        if (editing && editing.index>i) editing.index--;
        index=Math.min(i,values.length-1);
        publish(); redraw();
        const target=index<0 ? list : list.children[index];
        target.focus({preventScroll:true});
        target.scrollIntoView({block:"nearest"});
      };
      const redraw=() => {
        replace(list,values.length ? values.map((v,i) => node("button",{type:"button",class:i===index?"selected":"",
          on:{
            // Keep the first click's target alive for the native double-click.
            click:() => {
              list.children[index]?.classList.remove("selected");
              index=i; list.children[i].classList.add("selected");
            },
            dblclick:()=>edit(i),
            keydown:e=>{
              if (e.key==="Delete") {e.preventDefault(); remove(i);}
              if (e.key==="F2") {e.preventDefault(); edit(i);}
            }
          }},v)) : node("span",{class:"dim",text:t(editing ? "editingRule" : "noFilters")}));
      };
      const add=v => {
        v=String(v || "").trim();
        if (!v) return;
        const unchanged=editing && v===editing.value;
        if (!unchanged && values.includes(v)) {
          toast(t("duplicateRule")); entry.focus(); return;
        }
        if (editing) {
          index=editing.index;
          values.splice(index,0,v);
          editing=null;
        } else values.push(v);
        setEntry("");
        if (!unchanged) publish();
        redraw();
      };
      entry.addEventListener("keydown",e => {
        if (e.key === "Enter") {e.preventDefault(); add(entry.value);}
        if (e.key === "Escape") {e.preventDefault(); if (editing) add(editing.value); else setEntry("");}
      });
      const move=delta => {
        const n=index+delta; if (index<0 || n<0 || n>=values.length) return;
        [values[index],values[n]]=[values[n],values[index]]; index=n; publish(); redraw();
      };
      const pick=async kind => {const result=await call("pick",{kind}); if (result && entry.isConnected) add(result);};
      const pickProcesses=async () => {
        const value=await pickProcess();
        if (value && entry.isConnected) add(value);
      };
      root.append(title,
        node("div",{class:"rule-tools"},
          key.toLowerCase().includes("apps") ? [
            iconButton("folder","folder",run(() => pick("folder")),"small-button"),
            iconButton("file","file",run(() => pick("file")),"small-button"),
            iconButton("local","processes",run(pickProcesses),"small-button")] : null,
          iconButton("up","up",() => move(-1),"small-button"),iconButton("receive","down",() => move(1),"small-button"),
          iconButton("trash","remove",() => remove(index),"small-button")),
        node("div",{class:"field-row"},entry,addButton),list);
      redraw();
    }
    return root;
  }
  function warningList(warnings) {
    return node("div",{class:"release-notes",tabindex:0,text:warnings.join("\n\n")});
  }
  async function validateEditor() {
    const result=await call("preview",{profile:clone(editor),mode:editorMode});
    if (result.warnings?.length) await modal("warning",warningList(result.warnings),[{label:"close",value:true}]);
    else toast(language === "ru" ? "Проверка завершена" : "Validation complete");
    return result;
  }
  async function switchEditor() {
    if (switchingEditor || savingEditor || !editor || !rulesReady()) return;
    const owner=editor, stamp=JSON.stringify(editor), clean=stamp===baseline;
    switchingEditor=true;
    try {
      const result=await call("preview",{profile:clone(owner),mode:editorMode});
      if (editor!==owner || JSON.stringify(editor)!==stamp) {toast(t("draftChanged")); return;}
      editor=editorDraft(result);
      if (clean) baseline=JSON.stringify(editor);
      editorMode=editorMode === "form" ? "text" : "form"; drawSettings(true);
    } finally {switchingEditor=false;}
  }
  async function saveEditor() {
    if (!editor || savingEditor || switchingEditor || !rulesReady()) return false;
    savingEditor=true;
    const content=$("#profile-content");
    if (content) content.inert=true;
    try {return await saveEditorImpl();}
    catch (error) {await showError(error); return false;}
    finally {
      savingEditor=false;
      const current=$("#profile-content");
      if (current) current.inert=false;
      markEditor();
    }
  }
  async function finishSave(id) {
    const created=!editor.id;
    openedId=id; clearEditor(); forgetCard(); importPage=false;
    try {await refresh(true);} catch (_) { /* The write already completed. */ }
    drawSettings(true);
    if (created) await selectFromList(id);
  }
  async function saveEditorImpl() {
    const snapshot=clone(editor), mode=editorMode;
    const preview=await call("preview",{profile:snapshot,mode});
    if (preview.kind && preview.kind!==editor.kind) {
      const allowed=mode==="text" || (editor.kind==="wg" && preview.kind==="awg");
      if (!allowed) {
        await modal("warning",node("p",{text:t("kindMismatch")}),[{label:"close",value:true}]); return false;
      }
      if (!await confirm("warning","kindChangeQuestion",true)) return false;
    }
    if (preview.warnings?.length) {
      const proceed=await modal("warning",node("div",{},warningList(preview.warnings),
        node("p",{text:t("saveWarning")})),[{label:"cancel",value:false},{label:"save",value:true,primary:true}]);
      if (!proceed) return false;
    }
    const p=summary(editor.id);
    let reconnect=false;
    if (running(p)) {
      if (state.settings.confirmReconnect) {
        const answer=await modal("save",node("p",{text:language==="ru" ? "Переподключить профиль после сохранения?" : "Reconnect the profile after saving?"}),[
          {label:"cancel",value:null},{label:"save",value:false},{label:"reconnect",value:true,primary:true}]);
        if (answer === null) return false;
        reconnect=answer;
      } else reconnect=true;
    }
    let result;
    try {result=await call("save",{profile:snapshot,mode,reconnect});}
    catch (error) {
      // The service can commit the document and then fail to restart the
      // transport. Reconcile before offering another save.
      if (snapshot.id && reconnect && typeof preview.source==="string") {
        let saved;
        try {saved=await call("read",{id:snapshot.id});} catch (_) {}
        if (saved && saved.source===preview.source && saved.name===preview.name &&
            JSON.stringify(saved.options)===JSON.stringify(preview.options)) {
          await finishSave(saved.id);
          await showError(new Error(t("savedReconnectFailed")+" "+(error.message || "")));
          return true;
        }
      }
      try {await refresh(true);} catch (_) {}
      throw error;
    }
    await finishSave(result.id);
    return true;
  }

  let settingsDraft=null, settingsBase=null, settingsTimer, settingsSaving=null, settingsImport=null;
  let needsFullState=false, mergeSettings=false, settingEdits=new Set();
  function changeSetting(key,value) {
    if (!settingsDraft) return;
    settingsDraft[key]=value;
    queueSetting(key);
  }
  function queueSetting(key) {
    settingEdits.add(key);
    clearTimeout(settingsTimer);
    if (key==="onFailure" || key==="multiConnect" || key==="hideExternalIP" || key==="disableProxyChecks") persistSettings().catch(report);
    else settingsTimer=setTimeout(() => persistSettings().catch(report),350);
    if (key === "language" || key === "theme") {
      const previousLanguage=language;
      applyAppearance();
      if (language!==previousLanguage) rebuildAppearance();
    }
  }
  function mergeSettingEdits(latest) {
    const next={...latest};
    for (const key of settingEdits) {
      if (!key.startsWith("rules.")) {
        next[key]=settingsDraft[key];
        continue;
      }
      // Lists can route or exclude traffic. If both sides edited the same
      // list, keep the restored rules intact instead of combining policies.
      const list=key.slice("rules.".length), draft=settingsDraft.rules[list];
      const current=JSON.stringify(latest.rules?.[list] || []);
      if (current!==JSON.stringify(settingsBase?.rules?.[list] || [])) {
        if (current!==JSON.stringify(draft)) toast(t("rulesChanged"));
        settingEdits.delete(key);
        continue;
      }
      next.rules={...next.rules,[list]:draft};
    }
    return next;
  }
  function syncSettings(full) {
    // Both the service and the local editor return a revision. The offline
    // placeholder has none and must never become the basis of a write.
    if (!state.online && !state.revision) {
      settingsDraft ??=clone(state.settings);
      mergeSettings=needsFullState=true;
      return;
    }
    if (needsFullState || settingsSaving) return;
    let next=state.settings;
    if (mergeSettings) {
      if (!full) {needsFullState=true; return;}
      next=mergeSettingEdits(state.settings);
      mergeSettings=false;
      if (!settingsImport && settingEdits.size) {
        clearTimeout(settingsTimer); settingsTimer=setTimeout(()=>persistSettings().catch(report),0);
      }
    } else if (settingEdits.size) return;
    settingsBase=state.settings;
    if (JSON.stringify(settingsDraft)===JSON.stringify(next)) return;
    settingsDraft=clone(next);
    if (settingsBody && !editor && ["general","network","security","advanced","logs"].includes(page)) {
      settingsBody.dataset.externalSettings="true";
    }
  }
  function rebuildAppearance() {
    // Language changes require new labels. Preserve the current control and
    // scroll positions when its place in the form is unchanged.
    const root=$("#app"), active=document.activeElement, path=[];
    let current=active;
    while (current && current!==root && current.parentElement) {
      path.unshift(Array.from(current.parentElement.children).indexOf(current));
      current=current.parentElement;
    }
    const restore=current===root && path.length>0;
    let selection;
    try {if (typeof active?.selectionStart==="number") selection=[active.selectionStart,active.selectionEnd];} catch (_) {}
    const scrolls=Array.from(document.querySelectorAll(".scroll"),n=>[n.scrollLeft,n.scrollTop]);
    if (currentWindow==="main") {mainBody=frame(); mainSignature=""; drawMain(true);}
    else {settingsBody=frame(); drawSettings(true);}
    if (restore) {
      let next=root;
      for (const index of path) next=next?.children[index];
      if (next && next.tagName===active.tagName) {
        next.focus({preventScroll:true});
        if (selection) try {next.setSelectionRange(...selection);} catch (_) {}
      }
    }
    Array.from(document.querySelectorAll(".scroll")).forEach((n,i)=>{
      if (scrolls[i]) {n.scrollLeft=scrolls[i][0]; n.scrollTop=scrolls[i][1];}
    });
  }
  function resetSettingsDraft() {
    clearTimeout(settingsTimer);
    settingEdits.clear();
    settingsDraft=clone(settingsBase || state.settings);
    applyAppearance();
    settingsBody=frame();
    drawSettings(true);
  }
  async function persistSettings() {
    if (settingsImport) {await settingsImport; return persistSettings();}
    if (settingsSaving) {await settingsSaving; return persistSettings();}
    if (!settingEdits.size) return;
    if (mergeSettings) {
      // A failed poll after restore must not let an old snapshot turn
      // auto-connect back on. Retry before flushing any queued edits.
      try {await refresh(true);} catch (err) {resetSettingsDraft(); throw err;}
      if (mergeSettings) {
        const error=new Error(t("settingsUnavailable"));
        resetSettingsDraft();
        throw error;
      }
      return persistSettings();
    }
    const writing=settingEdits, snapshot=clone(settingsDraft);
    settingEdits=new Set();
    try {
      settingsSaving=call("settings",{settings:snapshot,settingsBase});
      await settingsSaving;
      settingsBase=snapshot;
      // The service may normalize the submitted settings. Fetch a fresh full
      // snapshot after the write, even if an older poll is still in flight.
      needsFullState=true;
    } catch (error) {
      mergeSettings=needsFullState=true;
      if (!settingEdits.size) resetSettingsDraft();
      else {
        for (const key of writing) settingEdits.add(key);
        clearTimeout(settingsTimer); settingsTimer=setTimeout(() => persistSettings().catch(report),350);
      }
      throw error;
    } finally {settingsSaving=null;}
    if (settingEdits.size) return persistSettings();
    await refresh(true);
  }
  function settingSelect(key,label,choices) {
    return field(label,settingsDraft[key] ?? "",v => changeSetting(key,v),{choices});
  }
  function settingCheck(key,label) {
    return check(label,!!settingsDraft[key],v => changeSetting(key,v),key === "bypassLan" ? "globalBypass" : key);
  }
  function proxyCheckSettings() {
    const inputs=[];
    const seconds=key=>{
      const input=node("input",{type:"number",min:1,max:3600,step:1,value:settingsDraft[key],disabled:settingsDraft.disableProxyChecks});
      const commit=()=>{
        const n=Number(input.value);
        if (!Number.isInteger(n) || n<1 || n>3600) {
          input.value=settingsDraft[key];
          toast(t("intervalRange"));
          return;
        }
        input.value=n;
        if (settingsDraft[key]!==n) changeSetting(key,n);
      };
      input.addEventListener("change",commit);
      input.addEventListener("keydown",e=>{
        if(e.key==="Enter") {e.preventDefault(); commit();}
        if(e.key==="Escape") input.value=settingsDraft[key];
      });
      inputs.push(input);
      return labeledField(key,input,"proxyCheckInterval");
    };
    const fields=node("div",{class:"field-grid"},seconds("panelCheckSeconds"),seconds("statsCheckSeconds"));
    const reset=button("resetIntervals",()=>{
      inputs[0].value=30; inputs[1].value=5;
      changeSetting("panelCheckSeconds",30);
      changeSetting("statsCheckSeconds",5);
    },"service-link",null,settingsDraft.disableProxyChecks);
    const enabled=check("proxyChecks",!settingsDraft.disableProxyChecks,value=>{
      for (const input of inputs) input.disabled=!value;
      reset.disabled=!value;
      changeSetting("disableProxyChecks",!value);
    });
    return node("div",{class:"proxy-checks"},enabled,node("div",{class:"muted",text:t("checkScope")}),fields,reset);
  }
  function fold(label,ico,body,open=true) {
    const panel=node("div",{class:"card-body",hidden:!open},body);
    const toggle=node("button",{type:"button",class:"card-head","aria-expanded":String(open),on:{click:() => {
      if (!panel.hidden && !rulesReady(panel)) return;
      panel.hidden=!panel.hidden; toggle.setAttribute("aria-expanded",String(!panel.hidden));
    }}},icon(ico,24),node("span",{class:"grow"},node("strong",{text:t(label)})),icon("down",16));
    return node("section",{class:"card"},toggle,panel);
  }
  const maintenance=createMaintenance({node,replace,button,note,field,check,fold,call,run,confirm,modal,report,t,
    locale:()=>language,refresh,save:persistSettings,navigate,
    connectionProfiles:()=>state?.settings?.multiConnect ? profiles().map(p=>[p.id,profileText(p,p.liveKind || p.kind)]) : null});
  function startupProfiles() {
    const ids=settingsDraft.autoProfiles || [];
    if (!settingsDraft.multiConnect) {
      const select=node("select",{on:{change:e=>changeSetting("autoProfiles",e.target.value ? [e.target.value] : [])}},
        node("option",{value:"",text:t("noSelection")}),profiles().map(p=>node("option",{value:p.id,text:profileText(p)})));
      select.value=ids[0] || "";
      return labeledField("startupProfile",select);
    }
    return node("div",{class:"startup-list"},profiles().map(p =>
      check(profileLabel(p),ids.includes(p.id),v => {
        const next=new Set(settingsDraft.autoProfiles || []); v ? next.add(p.id) : next.delete(p.id);
        changeSetting("autoProfiles",[...next]);
      })));
  }
  function drawSettingsPage(workspace) {
    if (!settingsDraft) {replace(workspace,node("div",{class:"empty",text:t("unknown")})); return;}
    const content=node("div",{class:"scroll settings-page",id:"settings-page"});
    replace(workspace,content);
    if (page === "general") {
      const multi=check("multiConnect",!!settingsDraft.multiConnect,v=>{
        if (!v && activeCount()>1) {
          multi.querySelector("input").checked=true;
          toast(t("multiBusy")); return;
        }
        changeSetting("multiConnect",v);
        rebuildAppearance();
      });
      content.append(node("h1",{text:t("general")}),
        fold("startup","advanced",[
          multi,
          settingSelect("startup","startup",[["off","startupOff"],["restore","startupRestore"],["selected",settingsDraft.multiConnect ? "startupSelected" : "startupSingle"]]),
          settingsDraft.startup === "selected" ? startupProfiles() : null,
          settingCheck("launch","launch"),settingCheck("minimized","minimized"),settingCheck("connectOnLaunch","connectOnLaunch")
        ]),fold("exit","shield",[
          settingCheck("confirmDisconnect","confirmDisconnect"),settingCheck("confirmExit","confirmExit"),
          settingCheck("confirmReconnect","confirmReconnect"),settingCheck("confirmDelete","confirmDelete"),
          settingCheck("disconnectOnExit","disconnectOnExit"),settingCheck("closeToTray","closeToTray"),
          settingCheck("notifications","notifications")
        ]));
      const startup=content.querySelector("select");
      startup?.addEventListener("change",() => drawSettings(true));
    } else if (page === "network") {
      content.append(node("h1",{text:t("network")}),
        fold("globalRules","split",ruleEditor(settingsDraft.rules ||= defaultOptions().rules,
          key => queueSetting("rules."+key),!!settingsDraft.global,v => {
            changeSetting("global",v);
            drawSettings(true);
          },"globalRules")),
        fold("bypass","network",settingCheck("bypassLan","bypass")),
        fold("failure","shield",settingSelect("onFailure","globalFailure",failureChoices)),
        fold("connectionStats","globe",proxyCheckSettings()));
    } else if (page === "security") {
      content.append(node("h1",{text:t("security")}),fold("encryption","shield",[
        note("encryptionInfo","warn"),check("encryption",!!settingsDraft.encryption,run(async value => {
          if (value && !await confirm("encryption","encryptionInfo",true)) {drawSettings(true); return;}
          changeSetting("encryption",value);
        }))
      ]));
    } else if (page === "service") {
      content.append(node("h1",{text:t("service")}));
      maintenance.mount(content,page);
    } else if (page === "advanced") {
      content.append(node("h1",{text:t("advanced")}),fold("appearance","settings",[node("div",{class:"field-grid"},
        settingSelect("language","language",[["auto","auto"],["ru","Русский"],["en","English"]]),
        settingSelect("theme","theme",[["dark","dark"],["light","light"],["system","system"]])
      ),settingCheck("hideExternalIP","hideExternalIP")]));
      maintenance.mount(content,page);
    } else if (page === "logs") {
      content.append(node("h1",{text:t("logs")}),
        node("div",{class:"field-grid"},
          settingSelect("logLevel","logLevel",[["error","errorTitle"],["warning","warning"],["info","info"],["debug","Debug"]]),
          field("logLimit",settingsDraft.logLimit || 1000,v => {
            const n=Number(v); if (Number.isInteger(n) && n>0 && n<=5000) changeSetting("logLimit",n);
          },{type:"number",min:1,max:5000})),
        node("div",{class:"button-row"},
          node("select",{id:"log-profile","aria-label":t("profiles"),on:{change:e=>{logProfile=e.target.value; updateLogs();}}}),
          button("clearAll",run(async () => {await invoke("clearLogs"); updateLogs();}),"btn","trash"),
          button("copy",run(async () => {
            await call("clipboard",{text:$("#log-output")._textToCopy});
          }),"btn","copy")),
        node("div",{class:"logs log-output",id:"log-output"}));
      updateLogs();
    } else if (page === "about") {
      content.append(node("div",{class:"about-brand"},icon("brand",52),node("h1",{text:appName})),
        node("p",{text:t("aboutText")}),node("p",{class:"muted",id:"client-version",text:t("version")+" "+(state.version || "—")}));
      maintenance.mount(content,page);
    }
  }
  let logProfile="";
  const logFormats={};
  function logText(logs,labels) {
    const format=logFormats[language] ||= new Intl.DateTimeFormat(language,{
      year:"numeric",month:"numeric",day:"numeric",hour:"numeric",minute:"2-digit",second:"2-digit"
    });
    let at=null, when="";
    return logs.map(e => {
      if (e.at!==at) {
        at=e.at;
        when=format.format(at*1000);
      }
      const label=e.profileId ? (labels.get(e.profileId) || t("deletedProfile"))+" · " : "";
      return when+" ["+e.level+"] "+label+e.message;
    }).join("\n");
  }
  function updateLogs() {
    const output=$("#log-output"); if (!output) return;
    const logs=state?.logs || [];
    const filter=$("#log-profile");
    const signature=JSON.stringify(profiles().map(p=>[p.id,p.name,p.kind]));
    if (filter.dataset.signature!==signature) {
      filter.dataset.signature=signature;
      const names=new Set(), duplicates=new Set();
      for (const p of profiles()) {
        const name=p.name.toLowerCase();
        if (names.has(name)) duplicates.add(name);
        names.add(name);
      }
      filter.labelsById=new Map(profiles().map(p=>[p.id,duplicates.has(p.name.toLowerCase()) ? profileText(p) : p.name]));
      if (!summary(logProfile)) logProfile="";
      replace(filter,node("option",{value:"",text:t("allProfiles")}),
        ...Array.from(filter.labelsById,([value,text])=>node("option",{value,text})));
      filter.value=logProfile;
    } else if (output._entries===logs && output._profile===logProfile) return;
    const parent=output.closest(".scroll"), nearBottom=parent && parent.scrollHeight-parent.scrollTop-parent.clientHeight < 30;
    output._entries=logs;
    // One selectable text node even at the 5000-entry limit.
    output._profile=logProfile;
    output._textToCopy=logText(logProfile ? logs.filter(e=>e.profileId===logProfile) : logs,filter.labelsById);
    output.textContent=output._textToCopy || t("noLogs");
    if (nearBottom && parent) parent.scrollTop=parent.scrollHeight;
  }
  let refreshing=null, refreshPending=false, lastCardSig="";
  async function refreshOnce() {
      const previousLanguage=language;
      const request=currentWindow === "settings" && page === "logs" ? {logs:true} : {};
      if (currentWindow==="main" && !document.hidden && canCheck(selected())) {
        request.id=state.selected;
        request.mode=statsProfile===state.selected ? "latencyDetails" : "latencyPanel";
      }
      const full=needsFullState;
      if(state?.revision && !full)request.revision=state.revision;
      if(request.logs && request.revision && state.logRevision)request.logRevision=state.logRevision;
      if(full) needsFullState=false;
      let result;
      try {result=await call("state",request);}
      catch (error) {if(full) needsFullState=true; throw error;}
      if(Array.isArray(result.updates)){
        if(!state || result.revision!==state.revision)throw new Error(t("errorTitle"));
        for(const p of result.updates) {
          const i=positions.get(p.id);
          if(i!==undefined)state.profiles[i]=p;
        }
        // The service changes the base revision for structural changes
        // and connection state transitions. Counters only touch the panel.
        if(currentWindow==="main") updateStats();
        else if(page==="profiles" && !editor) updatePacketSizes(summary(openedId));
        else if(request.logs && (!result.logRevision || result.logRevision!==state.logRevision)) {
          state.logs=result.logs || [];
          state.logRevision=result.logRevision;
          if(page==="logs")updateLogs();
        }
        return;
      }
      const mismatchChanged=!!state?.serviceMismatch!==!!result.serviceMismatch;
      state=result;
      positions.clear();
      profiles().forEach((p,i)=>positions.set(p.id,i));
      syncSettings(full);
      applyAppearance();
      if (currentWindow === "main") {
        if (mainBody && language !== previousLanguage) {rebuildAppearance(); return;}
        if (!mainBody) {
          mainBody=frame(); mainSignature="";
        }
        drawMain();
      } else {
        const previousId=openedId;
        if (!editor && !importPage && !summary(openedId)) {
          openedId=selected()?.id || profiles()[0]?.id || "";
          if (previousId) {editorRequest++; forgetCard();}
        }
        if (settingsBody && language !== previousLanguage) {rebuildAppearance(); return;}
        if (!settingsBody || mismatchChanged) {
          settingsBody=frame(); drawSettings(true);
        } else if (page==="profiles" && openedId!==previousId) {
          // A lost service can remove every profile. Discard its active card
          // and rebuild the sidebar actions when profiles become available.
          drawSettings(true);
        } else {
          updateSidebar(); followSelection(); updateLogs();
          if (settingsBody.dataset.externalSettings === "true" && !editor) {
            delete settingsBody.dataset.externalSettings; rebuildAppearance();
          }
          const p=summary(openedId);
          if (editor || page!=="profiles" || importPage || !p) return;
          const sig=JSON.stringify([p.id,p.name,p.kind,p.endpoint,p.savedEndpoint,p.state,p.error,p.active,p.changed,p.local,p.split,p.hasScripts,p.approved,state.online,state.settings.global,state.settings.bypassLan,state.settings.onFailure,
            !p.local && state.settings.global ? state.settings.rules : null]);
          if (sig !== lastCardSig) {
            const content=$("#profile-content"), oldScroll=$("#profile-details")?.scrollTop || 0;
            if (content) {drawCard(content,p); const details=$("#profile-details"); if(details) details.scrollTop=oldScroll;}
          }
          lastCardSig=sig;
          updatePacketSizes(p);
        }
      }
  }
  async function refresh(force=false) {
    if (refreshing) {
      if (force) refreshPending=true;
      return refreshing;
    }
    refreshing=(async () => {
      do {
        refreshPending=false;
        await refreshOnce();
      } while (refreshPending);
    })();
    try {await refreshing;} finally {refreshing=null;}
  }
  async function handleEvent(type,data) {
    if (type==="cancelExit") {document.documentElement.inert=false; return;}
    if (document.documentElement.inert) return;
    if (type === "open" && currentWindow === "settings") {
      // A hidden window may not have seen a newly imported profile yet.
      if (!state || (data?.id && !summary(data.id))) await refresh(true);
      await navigate(data?.section || "profiles",data || {});
    } else if (type === "close") await closeWindow();
    else if (type === "state") await refresh(true);
    else if (type==="service" && currentWindow==="main") {
      serviceUpgrade=data.action==="upgrade" && !data.managed;
      if (mainBody) drawMain(true);
    }
    else if (type==="update") {
      if (currentWindow==="main" && updateAvailable!==data.available) {
        updateAvailable=data.available;
        if (mainBody) drawMain(true);
      } else if ($("#maintenance")) await maintenance.load();
    }
  }
  window.wtEvent=(type,data={}) => {handleEvent(type,data).catch(report);};
  // The host calls this before a full application exit when Preferences is open.
  window.wtConfirmClose=async () => {
    try {
      if (!await mayLeaveEditor(true)) return false;
      const owner=editor, stamp=JSON.stringify(editor);
      // Desktop update options and service settings are separate writes.
      // An edit in either panel can arrive while the other write finishes.
      do {
        const show=pendingFiles.size && call("window",{action:"show"});
        await Promise.all([show,persistSettings(),maintenance.pendingOptions,...pendingFiles]);
      } while (maintenance.pendingOptions || pendingFiles.size || settingsSaving || settingEdits.size);
      // An import or settings write can outlive the original exit decision.
      if (editor && (editor!==owner || JSON.stringify(editor)!==stamp) && !await mayLeaveEditor(true)) return false;
      // The service may take time to disconnect. Do not accept new edits
      // after the host has received the final decision.
      document.documentElement.inert=true;
      return true;
    } catch (err) {
      await call("window",{action:"show"});
      report(err); return false;
    }
  };
  document.addEventListener("click",event => {
    if (dropdownOpen && !event.target.closest(".select-wrap")) {dropdownOpen=false; drawMain(true);}
  });
  document.addEventListener("keydown",event => {
    if (document.documentElement.inert || !$("#overlay").hidden) return;
    if (event.key === "Escape" && dropdownOpen) {setDropdown(false); return;}
    if (event.key === "Escape" && statsProfile) {showStatistics(false); return;}
    if (editor && (event.ctrlKey || event.metaKey) && !event.shiftKey && !event.altKey && event.key.toLowerCase() === "s") {
      event.preventDefault(); saveEditor().catch(report);
    }
    if (["ArrowDown","ArrowUp"].includes(event.key)) {
      if (!dropdownOpen) {
        if (event.target.matches?.(".select-trigger")) {event.preventDefault(); setDropdown(true);}
        return;
      }
      const items=[...$(".dropdown").querySelectorAll("button")];
      if (!items.length) return;
      event.preventDefault(); const i=items.indexOf(document.activeElement);
      items[(i+(event.key==="ArrowDown"?1:-1)+items.length)%items.length].focus();
    }
  });
  window.matchMedia("(prefers-color-scheme: light)").addEventListener("change",() => {
    if (state?.settings?.theme === "system") applyAppearance();
  });
  document.addEventListener("visibilitychange",() => {
    if (!document.hidden) refresh(true).catch(() => {});
  });
  async function boot() {
    try {await refresh();}
    catch (err) {
      if (!$("#body")) {
        const body=frame(); body.append(node("div",{class:"empty",text:t("errorTitle")}));
        if(currentWindow==="main") mainBody=body; else settingsBody=body;
      }
    }
    let tick=0;
    setInterval(() => {
      if (document.hidden) return;
      refresh().catch(() => {});
      if (currentWindow==="settings" && $("#maintenance") && (++tick%4===0 || $(".downloading"))) maintenance.load().catch(()=>{});
    },1000);
  }
  boot();
})();
