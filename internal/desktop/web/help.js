// Stable field IDs, independent of the displayed labels. Keep translations together.
const fieldHelp = {
  updateChannel: {
    ru: "В стабильном канале выходят готовые версии. В бета-канале можно раньше попробовать новые функции. Смена канала не откатит установленную версию.",
    en: "Stable offers final releases. Beta lets you try new features earlier. Changing channels keeps the installed version."
  },
  updateInterval: {
    ru: "Tungsten проверяет GitHub, пока приложение запущено. Установку нужно подтвердить отдельно.",
    en: "Tungsten checks GitHub while the app is running. You decide when to install an update."
  },
  updateVPN: {
    ru: "Tungsten проверяет и загружает обновления через активный VPN. Без VPN используется обычное соединение. При обрыве VPN запрос прерывается. Браузер открывает GitHub по своим правилам.",
    en: "Tungsten checks for and downloads updates through an active VPN. Without a VPN, it uses the normal connection. A VPN failure stops the request. Your browser uses its own routing for GitHub."
  },
  updateVPNProfile: {
    ru: "В автоматическом режиме Tungsten использует профиль с главной панели, если он подключён. Иначе выбирает первое активное подключение в списке. Если указать профиль вручную, другие туннели использоваться не будут.",
    en: "Automatic uses the profile on the main panel if it’s connected, then the first active profile in the list. If you choose a specific profile, Tungsten won’t use any other tunnel."
  },
  kind: {
    ru: "Для файла .conf выберите WireGuard или AmneziaWG. Для VLESS, VMess, Trojan и Shadowsocks выберите Xray.",
    en: "Choose WireGuard or AmneziaWG for a .conf file. Choose Xray for VLESS, VMess, Trojan or Shadowsocks."
  },

  // WireGuard — https://www.wireguard.com/quickstart/
  Endpoint: {
    ru: "Имя или IP-адрес сервера и UDP-порт, например vpn.example:51820. Для IPv6 нужны скобки, как в [2001:db8::1]:51820.",
    en: "Server name or IP address and UDP port, for example vpn.example:51820. Put IPv6 addresses in brackets, as in [2001:db8::1]:51820."
  },
  PublicKey: {
    ru: "По этому ключу клиент проверяет, что подключился к нужному серверу. Возьмите PublicKey в Base64 из секции [Peer] клиентского файла.",
    en: "The client uses this key to identify the server. Copy the Base64 PublicKey from [Peer] in the client configuration."
  },
  PresharedKey: {
    ru: "Дополнительный секрет, общий для клиента и сервера. Если в секции [Peer] нет PresharedKey, оставьте поле пустым.",
    en: "An extra secret shared by the client and server. Leave blank if [Peer] has no PresharedKey."
  },
  PersistentKeepalive: {
    ru: "За роутером клиент может потерять связь при простое. Чтобы сохранить соединение, отправляйте служебный пакет каждые 25 секунд. 0 отключает отправку.",
    en: "A router can drop an idle connection. Sending a keepalive packet every 25 seconds can keep it open. Set to 0 to disable."
  },
  Address: {
    ru: "Внутренний IP-адрес клиента с длиной префикса, например 192.0.2.2/32. Несколько адресов разделяйте запятыми.",
    en: "The client’s address inside the tunnel, including its prefix length, for example 192.0.2.2/32. Separate addresses with commas."
  },
  DNS: {
    ru: "Укажите IP-адреса через запятую. Собственные запросы приложений на порт 53 идут по правилам маршрутизации. Общие запросы Windows идут через первый активный профиль с DNS, даже для программ вне туннеля.",
    en: "Separate server IPs with commas. Apps that send their own queries on port 53 follow the routing rules. Shared Windows queries use the first active profile with DNS, even for apps outside the tunnel."
  },
  PrivateKey: {
    ru: "Секретный ключ клиента из секции [Interface]. Если создадите новый ключ, обновите публичный ключ клиента на сервере.",
    en: "The client’s secret key from [Interface]. If you generate a new one, update the client’s public key on the server."
  },
  derivedPublic: {
    ru: "Tungsten вычисляет этот ключ из приватного ключа клиента. Скопируйте его в секцию [Peer] на сервере, чтобы сервер узнал клиента.",
    en: "Tungsten derives this key from the client’s private key. Copy it to [Peer] on the server so it can identify the client."
  },
  MTU: {
    ru: "Максимальный размер IP-пакета в туннеле. Оставьте поле пустым для автоматического выбора с учётом пути до сервера и S4 в AmneziaWG. Вручную можно задать 576–9000 байт.",
    en: "Maximum IP packet size inside the tunnel. Leave blank to account for the path to the server and AmneziaWG S4 automatically. You can set 576–9000 bytes manually."
  },
  liveMTU: {
    ru: "Сейчас туннель использует этот предел размера пакета. Новое значение MTU начнёт действовать после переподключения.",
    en: "The current tunnel still uses this packet size limit. Reconnect to apply the saved MTU."
  },
  tcpMss: {
    ru: "Сколько байтов данных помещается в один сегмент TCP. Windows определяет этот предел для каждого соединения с прокси. Показан последний замер.",
    en: "How many data bytes fit in one TCP segment. Windows sets this limit per proxy connection. This is the latest reading."
  },
  udpPayload: {
    ru: "Сколько данных помещается в один UDP-пакет без фрагментации. Оценка учитывает MTU пути до прокси по данным Windows, заголовки и буфер Xray.",
    en: "How much data fits in one UDP packet without fragmentation. The estimate uses the path MTU Windows reports for the relay, packet headers and the Xray buffer size."
  },
  ListenPort: {
    ru: "Локальный UDP-порт для WireGuard. Оставьте поле пустым для автоматического выбора. Одновременно работающим профилям нужны разные порты.",
    en: "The local UDP port for WireGuard. Leave blank to pick a free port automatically. Profiles running at the same time need different ports."
  },
  PreUp: {
    ru: "Команда cmd.exe для подготовки к запуску туннеля. Служба выполняет её от имени SYSTEM после одобрения администратором.",
    en: "A cmd.exe command to prepare for tunnel startup. Once an administrator approves it, the service runs it as SYSTEM."
  },
  PostUp: {
    ru: "Служба запускает команду один раз за сеанс, когда сервер впервые подтвердит связь.",
    en: "The service runs this command once per session, when the server first confirms the connection."
  },
  PreDown: {
    ru: "Служба запускает команду перед закрытием туннеля. Если PostUp ещё работает, служба сначала останавливает его.",
    en: "Runs just before the tunnel closes. The service stops any running PostUp command first."
  },
  PostDown: {
    ru: "К моменту запуска этой команды туннель уже закрыт. Для действий через туннель используйте PreDown.",
    en: "The tunnel has closed by the time this command runs. Use PreDown for work that needs the tunnel."
  },
  ScriptExecTimeout: {
    ru: "Через 1–600 секунд служба остановит команду и её дочерние процессы. По умолчанию у каждой команды есть 30 секунд. Изменение требует нового одобрения.",
    en: "Seconds allowed per command (1–600, default 30). On timeout the service stops the command and its child processes. Changes require new approval."
  },

  // AmneziaWG — https://docs.amnezia.org/documentation/amnezia-wg/
  // https://github.com/amnezia-vpn/amneziawg-go/tree/v3.1.20261221
  Jc: {
    ru: "Сколько пакетов со случайными данными отправить перед запросом на соединение, чтобы скрыть его среди других пакетов. 0 отключает отправку.",
    en: "Number of random packets sent before a handshake to make the request less distinctive. Set to 0 to send none."
  },
  Jmin: {
    ru: "Нижняя граница размера случайного пакета в байтах. Если Jmin и Jmax равны, все пакеты будут одного размера.",
    en: "Smallest random packet size in bytes. Set Jmin and Jmax equal to send fixed-size packets."
  },
  Jmax: {
    ru: "Верхняя граница размера случайного пакета в байтах. Она должна быть не меньше Jmin. Большие пакеты могут разделиться на части.",
    en: "Largest random packet size in bytes. Use at least Jmin. Oversized packets may be fragmented."
  },
  S1: {
    ru: "Сколько случайных байтов добавить в начало запроса на рукопожатие. Без префикса запрос занимает 148 байт. Укажите S1 сервера.",
    en: "Bytes of random data added before the 148-byte handshake initiation. Use the server’s S1 value."
  },
  S2: {
    ru: "Сколько случайных байтов добавить в начало ответа на рукопожатие. Без префикса ответ занимает 92 байта. Укажите S2 сервера.",
    en: "Bytes of random data added before the 92-byte handshake response. Use the server’s S2 value."
  },
  S3: {
    ru: "Длина случайного префикса в байтах для ответа с cookie. Такой ответ отправляется при высокой нагрузке. Укажите S3 сервера.",
    en: "Length in bytes of the random prefix on cookie replies sent under load. Use the server’s S3 value."
  },
  S4: {
    ru: "Сколько случайных байтов сервер ожидает в начале каждого пакета данных. При MTU интерфейса 1500 и S4 = 20 туннелю доступно до 1500 − 80 − 20 = 1400 байт. Путь до сервера может ограничить размер сильнее.",
    en: "Random bytes the server expects before each data packet. With an interface MTU of 1500 and S4 = 20, the tunnel can use up to 1500 − 80 − 20 = 1400 bytes. The path to the server may limit it further."
  },
  H1: {
    ru: "Код запроса на рукопожатие. Скопируйте число или диапазон A-B из H1 сервера. Диапазоны H1–H4 не должны пересекаться.",
    en: "Message type for handshake initiation. Copy the number or A-B range from the server’s H1. The H1–H4 ranges must not overlap."
  },
  H2: {
    ru: "Код ответа на рукопожатие. Скопируйте число или диапазон A-B из H2 сервера. Диапазоны H1–H4 не должны пересекаться.",
    en: "Message type for handshake responses. Copy the number or A-B range from the server’s H2. The H1–H4 ranges must not overlap."
  },
  H3: {
    ru: "Код ответа с cookie при высокой нагрузке. Скопируйте число или диапазон A-B из H3 сервера. Диапазоны H1–H4 не должны пересекаться.",
    en: "Message type for cookie replies under load. Copy the number or A-B range from the server’s H3. The H1–H4 ranges must not overlap."
  },
  H4: {
    ru: "Код пакета данных. Скопируйте число или диапазон A-B из H4 сервера. Диапазоны H1–H4 не должны пересекаться.",
    en: "Message type for data packets. Copy the number or A-B range from the server’s H4. The H1–H4 ranges must not overlap."
  },
  HeaderProtectionKey: {
    ru: "Скрывает тип пакета. Для защиты заголовков нужны префиксы S1–S4 от 12 байт и общий ключ из 32 байт в Base64 или 64 шестнадцатеричных цифр.",
    en: "Hides the packet type. Each S1–S4 prefix must be at least 12 bytes. Use the same 32-byte key on both ends, encoded as Base64 or 64 hex digits."
  },
  ContentPaddingAddition: {
    ru: "Меняет размер пакетов данных, добавляя байты внутри них. Задайте число или диапазон, например 8-32. Дополнение ограничено MTU.",
    en: "Varies data packet sizes by adding bytes inside each packet. Set a count or range such as 8-32. Padding fits within the MTU."
  },
  RandomTrailers: {
    ru: "Добавляет случайные данные в конец пакетов, чтобы менять их размер. Включайте только при поддержке на сервере.",
    en: "Appends random data to vary packet sizes. Enable only if the server supports random trailers."
  },
  RekeyAfterTime: {
    ru: "Через сколько секунд клиент начнёт новое рукопожатие для смены ключей сеанса. По умолчанию 120 секунд.",
    en: "Seconds before the client starts a new handshake to refresh session keys. The default is 120 seconds."
  },
  RekeyTimeout: {
    ru: "Сколько секунд ждать ответа перед повтором рукопожатия. Укажите число или диапазон A-B. По умолчанию 5 секунд.",
    en: "Seconds to wait for a response before retrying a handshake. Enter a number or an A-B range. The default is 5 seconds."
  },
  RejectAfterTime: {
    ru: "Через сколько секунд истекает срок действия ключей сеанса. Укажите число или диапазон A-B. По умолчанию 180 секунд.",
    en: "Time in seconds until session keys expire. Enter a number or an A-B range. The default is 180 seconds."
  },
  KeepaliveTimeout: {
    ru: "После получения данных клиент ждёт обычного ответа и при его отсутствии отправляет пустой пакет. По умолчанию ожидание длится 10 секунд.",
    en: "After receiving data the client sends an empty packet if it has no other reply. By default it waits 10 seconds."
  },
  MaxHandshakeAttempts: {
    ru: "Ограничивает число повторов рукопожатия, если сервер не отвечает. Укажите число или диапазон A-B. При 0 действует стандартный лимит AmneziaWG.",
    en: "Limits handshake retries when the server does not respond. Enter a number or an A-B range. Set to 0 to use the AmneziaWG default."
  },
  DisableCookies: {
    ru: "При включении клиент перестаёт отправлять ответы с cookie под нагрузкой. Это ослабляет защиту от слишком частых запросов на рукопожатие.",
    en: "When enabled, the client stops sending cookie replies under load. This reduces protection against excessive handshake requests."
  },
  IPacket: {
    ru: "Шаблон пакета в формате CPS из настроек AmneziaWG. Перед рукопожатием клиент отправляет I1–I5 по порядку, пропуская пустые поля, затем мусорные пакеты.",
    en: "A packet template in AmneziaWG CPS format. Before a handshake the client sends I1–I5 in order, skipping empty entries, then sends the junk packets."
  },

  // Xray — https://xtls.github.io/en/config/outbounds/
  // https://xtls.github.io/en/config/transports/reality.html
  // https://xtls.github.io/en/config/transports/tls.html
  Protocol: {
    ru: "Протокол первого исходящего подключения Xray. Выберите тот же протокол, что и на сервере. В сохранённом профиле его можно изменить в текстовом режиме.",
    en: "Protocol for the first Xray outbound. Choose the protocol the server uses. To change it in a saved profile, open the text editor."
  },
  socksServer: {
    ru: "Укажите адрес прокси без порта. SOCKS5 сам по себе не шифрует трафик. Если прокси не требует авторизации, оставьте имя и пароль пустыми.",
    en: "Enter the proxy address without a port. SOCKS5 itself does not encrypt traffic. Leave the username and password blank if the proxy allows it."
  },
  shadowsocksPassword: {
    ru: "Пароль Shadowsocks. Для методов 2022 укажите ключ в Base64 из конфигурации сервера. Длина ключа зависит от метода шифрования.",
    en: "Shadowsocks password. For 2022 methods, use the Base64 key from the server configuration. The required key length depends on the cipher."
  },
  Method: {
    ru: "Метод шифрования Shadowsocks, например aes-256-gcm. Имя метода должно совпадать с параметром method на сервере.",
    en: "Shadowsocks cipher, for example aes-256-gcm. Use the exact method name configured on the server."
  },
  UUID: {
    ru: "Идентификатор пользователя из поля id в настройках сервера. Он даёт доступ к подключению. Храните его как пароль.",
    en: "User ID from the server’s id field. It grants access to the connection. Keep it as private as a password."
  },
  Flow: {
    ru: "Режим передачи VLESS для этого пользователя. Если на сервере включён Vision, укажите xtls-rprx-vision. Если flow не задан, оставьте поле пустым.",
    en: "VLESS flow for this user. Enter xtls-rprx-vision if the server uses Vision. Leave blank if no flow is configured."
  },
  Network: {
    ru: "Транспорт для связи с сервером. Выберите тот же вариант, что и на сервере. Например, для WebSocket нужен путь, а для gRPC — имя службы.",
    en: "Transport used to reach the server. Match the server configuration. For example, WebSocket uses an HTTP path and gRPC uses a service name."
  },
  Security: {
    ru: "Защита соединения с сервером. Выберите TLS или REALITY по настройкам сервера. При none транспорт не добавляет шифрования.",
    en: "Transport security for the connection to the server. Select TLS or REALITY to match the server. With none, the transport adds no encryption."
  },
  ServerName: {
    ru: "Имя сервера для TLS (SNI) и проверки сертификата. Если подключаетесь по IP, укажите доменное имя из сертификата.",
    en: "Server name for TLS (SNI) and certificate verification. When connecting by IP address, enter the domain name on the certificate."
  },
  realityServerName: {
    ru: "Имя, которое клиент передаёт при рукопожатии REALITY. Укажите одно из имён в serverNames на сервере. В ссылке это параметр sni.",
    en: "Server name sent during the REALITY handshake. Use one of the server’s serverNames entries. In a connection link this is the sni parameter."
  },
  Fingerprint: {
    ru: "Задаёт, как выглядит первое сообщение клиента при установке TLS. Примеры значений — chrome и firefox. В ссылке это параметр fp.",
    en: "Controls the format of the first TLS handshake message, for example chrome or firefox. Look for fp in the connection link."
  },
  ALPN: {
    ru: "Протоколы, которые клиент предлагает серверу при установке TLS. Перечислите их через запятую, например h2,http/1.1. Для gRPC поставьте h2 первым.",
    en: "Protocols offered during the TLS handshake. Separate them with commas, for example h2,http/1.1. For gRPC, list h2 first."
  },
  realityKey: {
    ru: "Ключ для проверки сервера REALITY. Возьмите pbk из ссылки или password из realitySettings клиента. В старых профилях это поле publicKey.",
    en: "Identifies the REALITY server. Use pbk from the connection link or password from the client’s realitySettings. Older profiles call it publicKey."
  },
  ShortID: {
    ru: "Короткий идентификатор клиента из shortIds сервера REALITY. Укажите чётное число шестнадцатеричных цифр, до 16. Пустое значение должен разрешить сервер.",
    en: "Client identifier from the REALITY server’s shortIds. Use an even number of hex digits up to 16. Leave blank only if the server allows it."
  },
  Path: {
    ru: "Путь HTTP-запроса, например /tunnel. Скопируйте его из настроек транспорта вместе с начальным слешем и параметрами запроса.",
    en: "HTTP request path, for example /tunnel. Copy the path from the transport settings, including the leading slash and any query parameters."
  },
  Host: {
    ru: "Имя узла в HTTP-запросе. По нему сервер или прокси выбирает сайт. Оно может отличаться от адреса, к которому подключается клиент.",
    en: "Host name in the HTTP request. The server or reverse proxy uses it to select a site. It can differ from the address the client connects to."
  },
  ServiceName: {
    ru: "Имя службы gRPC. Скопируйте serviceName из настроек сервера с учётом регистра. По этому имени сервер направляет запрос в нужную службу.",
    en: "The gRPC service name. Copy serviceName from the server settings, preserving case. The server uses it to route requests to the right service."
  },
  Encryption: {
    ru: "Шифрование данных VMess. Значение auto позволяет Xray выбрать алгоритм. Защита транспорта TLS настраивается отдельно.",
    en: "VMess data encryption. Set to auto to let Xray choose the cipher. TLS transport security is configured separately."
  },
  AlterID: {
    ru: "Параметр старых версий VMess. Оставьте поле пустым или укажите 0. Эта версия Xray не поддерживает другие значения.",
    en: "Legacy VMess setting. Leave blank or enter 0. This version of Xray does not support other values."
  },

  // Routing and connection loss follow Tungsten's per-profile policy.
  localRules: {
    ru: "Все четыре списка профиля заменяют глобальные, даже если они пусты. Снимите флажок, чтобы использовать глобальные правила, когда они включены.",
    en: "All four profile lists replace the global lists, even when empty. Clear this checkbox to use global rules when enabled."
  },
  globalRules: {
    ru: "Эти списки действуют только для профилей с выключенными собственными правилами. При отключении глобальных правил списки сохраняются.",
    en: "These lists apply only to profiles with their own rules turned off. Disabling global rules keeps the lists for later use."
  },
  allowedApps: {
    ru: "Имя программы с .exe или без него, полный путь к файлу или папка с подпапками. Пустой список подходит всем приложениям. Если указаны сети, адрес тоже должен подходить.",
    en: "Enter a name with or without .exe, a file path or a folder with subfolders. An empty list matches all apps. Any network rules must also match."
  },
  excludeApps: {
    ru: "Исключение важнее разрешения в этом профиле. Укажите имя программы, путь к файлу или папку. Другой профиль может принять этот трафик.",
    en: "An exclusion overrides an allow rule in this profile. Enter an app name, a file path or a folder. Another profile can still carry the traffic."
  },
  allowedNets: {
    ru: "Добавляйте по одному IP-адресу или сети, например 192.0.2.0/24. Пустой список подходит всем адресам. Если указаны приложения, они тоже должны подходить.",
    en: "Add one IP address or network at a time, for example 192.0.2.0/24. An empty list matches all destinations. Any app rules must also match."
  },
  wgNets: {
    ru: "Адреса назначения из AllowedIPs для этого узла. Чтобы охватить все адреса IPv4 и IPv6, добавьте 0.0.0.0/0 и ::/0 отдельными строками.",
    en: "This peer’s destinations (AllowedIPs). To cover all IPv4 and IPv6 destinations, add 0.0.0.0/0 and ::/0 as separate entries."
  },
  excludeNets: {
    ru: "Исключение для 192.0.2.5 выведет этот адрес из разрешённой сети 192.0.2.0/24. Другой профиль всё ещё может принять его трафик.",
    en: "Excluding 192.0.2.5 removes one address from the allowed network 192.0.2.0/24. Another profile may still handle that traffic."
  },
  bypass: {
    ru: "Локальные устройства, например принтер и сетевой диск, остаются доступны в обход туннеля. «По умолчанию» берёт настройку со страницы «Сеть».",
    en: "Lets you reach local devices such as printers and network drives outside the tunnel. Default uses the Network page setting."
  },
  globalBypass: {
    ru: "Исключает локальные адреса из профилей, у которых для обхода локальной сети выбрано «По умолчанию». В каждом профиле обход можно включить или выключить отдельно.",
    en: "Excludes local addresses from profiles set to Default for LAN bypass. You can turn bypass on or off separately in each profile."
  },
  globalFailure: {
    ru: "Действует сразу для профилей со значением «По умолчанию». Если другой профиль не подходит, трафик пойдёт напрямую. Блокировка требует работающего перехвата и снимается при ручном отключении.",
    en: "Applies immediately to profiles set to Default. If no other profile matches, fallback sends traffic directly. Blocking requires active interception and ends when you disconnect manually."
  },
  failure: {
    ru: "«По умолчанию» использует настройку из раздела «Сеть». При сбое можно направить трафик напрямую, выбрать другой подходящий профиль или заблокировать его. Блокировка требует работающего перехвата и снимается при ручном отключении.",
    en: "Default uses the Network setting. If the tunnel fails, you can route traffic directly, try another matching profile or block traffic. Blocking requires active interception and ends when you disconnect manually."
  },

  // Preferences
  multiConnect: {
    ru: "По умолчанию выбор другого профиля на панели переключает подключение. Включите эту опцию, чтобы управлять каждым профилем отдельно и подключать до пяти сразу.",
    en: "By default, selecting another profile on the panel switches the connection. Enable this to control profiles independently and connect up to five at once."
  },
  hideExternalIP: {
    ru: "Скрывает внешний IP, страну и город на панели и в трее. Служба прекращает запросы через туннель к FreeIPAPI и резервному сервису ipify.",
    en: "Hides the external IP, country and city on the panel and in the tray. Stops tunnel requests to FreeIPAPI and the backup service, ipify."
  },
  proxyChecks: {
    ru: "Проверяет время ответа speed.cloudflare.com через выбранный прокси, пока видно главное окно. Если выключить, на панели останется задержка до прокси по данным Windows.",
    en: "Checks the response time of speed.cloudflare.com through the selected proxy while the main window is visible. Turn this off to show Windows TCP latency to the proxy."
  },
  proxyCheckInterval: {
    ru: "От 1 до 3600 секунд. По умолчанию проверка идёт раз в 30 секунд на главной панели и раз в 5 секунд в подробной статистике.",
    en: "Choose 1 to 3600 seconds. The defaults are 30 seconds on the main panel and 5 seconds in detailed statistics."
  },
  startup: {
    ru: "Служба Windows может подключить профиль ещё до входа в систему. Чтобы подключить несколько профилей, разрешите одновременные подключения.",
    en: "The Windows service can connect before sign-in. Turn on multiple connections to start more than one profile."
  },
  confirmExit: {
    ru: "При выходе можно оставить подключения работающей службе или отключить их. Ваш ответ имеет приоритет над настройкой отключения при выходе.",
    en: "When you quit, you can leave connections running in the service or disconnect them. Your choice overrides Disconnect on exit."
  },
  confirmReconnect: {
    ru: "При сохранении можно выбрать, когда применить изменения к работающему профилю. Без запроса Tungsten сразу переподключит его.",
    en: "When you save an active profile, choose when to apply changes. With this prompt off, Tungsten reconnects immediately."
  },
  disconnectOnExit: {
    ru: "Если снять флажок, служба сохранит подключения после выхода из приложения. Сворачивание в трей на подключения не влияет.",
    en: "Clear this to keep connections running in the service after you quit. Minimizing to the tray leaves them running."
  },

  // Control window and saved profile details
  handshakeRTT: {
    ru: "Время до ответа на последний запрос клиента при установке связи WireGuard. Если обмен начал сервер, измерения нет.",
    en: "Time for the server to answer the client’s last successful WireGuard handshake. Server-initiated handshakes give no measurement."
  },
  rxLoss: {
    ru: "Доля пропущенных номеров входящих пакетов за сеанс. Если пакет приходит с опозданием, оценка потерь уменьшается.",
    en: "Estimated share of missing incoming packets this session, based on gaps in packet numbers. Late arrivals lower the estimate."
  },
  tcpRTT: {
    ru: "Задержка до прокси по данным Windows. Если за время опроса появились замеры для нескольких TCP-соединений, показано среднее.",
    en: "Round-trip time to the proxy as measured by Windows. If several TCP connections have new samples, their average is shown."
  },
  viaProxy: {
    ru: "Время до получения заголовков HTTPS-ответа от speed.cloudflare.com через выбранный прокси после установки соединения. Интервалы задаются в разделе «Параметры → Сеть». В трее проверки приостанавливаются.",
    en: "Time to receive HTTPS response headers from speed.cloudflare.com via the selected proxy after connection setup. Set intervals under Preferences → Network. Checks pause in the tray."
  },
  tcpTimeouts: {
    ru: "Число эпизодов, когда TCP на пути до прокси не дождался подтверждения и сработал основной таймер повторной передачи. Ранние повторы сюда не входят.",
    en: "Number of times TCP entered retransmission timeout recovery while waiting for the proxy to acknowledge data. Excludes early probes."
  },
  tcpProbes: {
    ru: "Сколько раз Windows запустила раннюю проверку доставки TCP до основного таймаута. Подтверждение могло просто задержаться.",
    en: "How often Windows probed for TCP delivery before the main retransmission timeout. An acknowledgment may simply have been delayed."
  },
  tcpRetries: {
    ru: "Доля повторно отправленных байтов TCP. Причиной может быть задержка подтверждения, поэтому это не точная мера потерь пакетов.",
    en: "Share of TCP bytes sent again. Delayed acknowledgments can also cause retries, so this figure cannot give an exact packet loss rate."
  },
  junk: {
    ru: "Случайные пакеты перед началом соединения меняют привычный вид обмена WireGuard. Jc задаёт количество, Jmin и Jmax — размер в байтах.",
    en: "Random packets change the traffic pattern at the start of a WireGuard connection. Jc sets their count. Jmin and Jmax set the size range in bytes."
  },
  headers: {
    ru: "Чтобы сервер распознал пакет, он должен знать длину случайного префикса (S1–S4) и код типа пакета (H1–H4). Скопируйте значения с сервера.",
    en: "To recognize a packet, the server needs its random prefix length (S1–S4) and type code (H1–H4). Copy these settings from the server."
  },
  awgAdvanced: {
    ru: "Версия 3.x позволяет скрыть тип пакета и менять его размер. Включайте эти параметры только при поддержке на сервере.",
    en: "Version 3.x can hide the packet type and vary packet sizes. Only enable these features if the server supports them."
  },
  ruleStatus: {
    ru: "Правила определяют, какие приложения и адреса используют туннель. Собственные списки профиля целиком заменяют глобальные, даже если они пусты.",
    en: "Rules decide which apps and destinations use the tunnel. Profile lists replace all global lists, even when empty."
  },
  applications: {
    ru: "Профиль учитывает имя программы, путь к файлу или папку. Если приложение есть в обоих списках, действует исключение.",
    en: "Profiles match an app by name, file path or folder. If an app appears in both lists, the exclusion wins."
  },
  networks: {
    ru: "Правила проверяют IP-адрес назначения. Если рядом с сетью указано исключение для отдельного адреса, трафик к нему обходит этот профиль.",
    en: "Network rules check the destination IP address. An excluded address inside an allowed network bypasses this profile."
  },
  scripts: {
    ru: "Служба запускает одобренные команды от имени SYSTEM. Изменение команды или тайм-аута требует нового разрешения администратора на этом компьютере.",
    en: "The service runs approved commands as SYSTEM. Changing a command or its timeout requires new administrator approval on this computer."
  },
};
