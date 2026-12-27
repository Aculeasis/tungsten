Tungsten for Windows 11 x64
English / Русский ниже

The kill switch is off by default. If a tunnel fails, Windows sends
matching traffic directly. Blocking requires a running service and driver.

Installation

Both packages require the WebView2 Runtime. Setup installs the client
and service together. For Portable, extract the entire ZIP, run
Tungsten.exe as a regular user, choose Configure service > Install service
and approve the Windows prompt.

Connecting

Choose Add profile for your first profile or Import to add another.
To enter a server and port manually, choose Create SOCKS5.
Select the profile on the main panel and turn it on. Only approve
trusted scripts. The service runs approved commands as SYSTEM.

Selecting another profile switches an active connection by default.
For up to five independent profiles, enable Preferences > General >
Allow multiple connections. The panel then controls one profile at a time.
Closing the UI can leave the service and its sessions running.

Tungsten checks latency to speed.cloudflare.com through the selected
SOCKS5 or Xray connection. The defaults are 30 seconds on the panel and
5 seconds in detailed statistics. Checks pause when the window is hidden
or minimized. Change both intervals or disable checks for all profiles
under Preferences > Network > Connection statistics.

Exported files and backup ZIPs contain plaintext keys and passwords
even with DPAPI enabled.

Updates and removal

Before maintenance, pause sensitive traffic. The tunnels will disconnect.
Choose About > Check for updates. For Portable, extract the new ZIP
separately, exit the old client and run the new one. Update the service
under Preferences > Service.

To uninstall Portable, remove the service under Preferences > Service
before deleting the client folder. For Setup, use Windows Settings > Apps.

Licenses

The original Tungsten code and documentation use the MIT License
(licenses\Tungsten.txt). Third-party components retain their own licenses.
The package uses WinDivert under LGPLv3 and juju/ratelimit under LGPLv3
with a linking exception. See licenses\THIRD-PARTY.txt for versions,
source locations and license files.


Tungsten для Windows 11 x64

Kill Switch по умолчанию выключен. При обрыве туннеля Windows отправляет
трафик, попадающий под его правила, напрямую. Для блокировки нужны
работающие служба и драйвер.

Установка

Обеим сборкам нужен WebView2 Runtime. Setup устанавливает клиент вместе
со службой. Для Portable распакуйте весь ZIP, запустите Tungsten.exe
от обычного пользователя, выберите «Настроить службу» > «Установить службу»
и подтвердите запрос Windows.

Подключение

Для первого профиля нажмите «Добавить профиль», для следующих —
«Импортировать». Чтобы ввести адрес сервера и порт вручную, нажмите
«Создать SOCKS5». Выберите профиль на пульте и включите его.
Одобряйте только проверенные скрипты. Служба выполняет одобренные
команды от имени SYSTEM.

По умолчанию выбор другого профиля переключает активное подключение.
Чтобы подключить до пяти профилей сразу, включите «Параметры» >
«Общие» > «Разрешить одновременные подключения». Переключатель
на пульте будет управлять только выбранным профилем.
После выхода из интерфейса служба и подключения могут остаться активными.

Tungsten проверяет задержку до speed.cloudflare.com через выбранное
подключение SOCKS5 или Xray. По умолчанию проверки идут раз в 30 секунд
на панели и раз в 5 секунд в подробной статистике. Когда окно свёрнуто
или скрыто, проверки прекращаются. Изменить интервалы или отключить
проверки для всех профилей можно в разделе «Параметры» > «Сеть» >
«Статистика соединения».

Файлы экспорта и резервные ZIP-архивы содержат ключи и пароли в открытом
виде даже при включённом DPAPI.

Обновление и удаление

Перед обслуживанием приостановите передачу конфиденциальных данных.
Туннели отключатся. Выберите «О программе» > «Проверить обновления».
Для обновления Portable распакуйте новый ZIP в отдельную папку, закройте
старый клиент и запустите новый. Обновите службу в разделе
«Параметры» > «Служба».

Чтобы удалить Portable, сначала удалите службу в разделе «Параметры» >
«Служба», затем удалите папку клиента.
Для удаления версии Setup откройте «Параметры Windows» > «Приложения».

Лицензии

Собственный код и документация Tungsten распространяются по лицензии MIT
(licenses\Tungsten.txt). У сторонних компонентов свои лицензии.
В комплекте используются WinDivert по LGPLv3 и juju/ratelimit по LGPLv3
с исключением для компоновки. Версии, ссылки на исходники и сведения
о лицензиях указаны в licenses\THIRD-PARTY.txt.
