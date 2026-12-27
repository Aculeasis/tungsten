package desktop

import (
	"fmt"

	"tungsten/internal/model"
)

var errorMessages = map[string]struct{ ru, en string }{
	"conflictApp":            {"Конфликт профилей «%s» и «%s» (одно приложение: %s)", "“%s” and “%s” both route traffic for “%s”."},
	"conflictNetwork":        {"Конфликт профилей «%s» и «%s» (одна сеть: %s)", "“%s” and “%s” both route traffic to %s."},
	"conflictAppNetwork":     {"Конфликт профилей «%s» и «%s» (совпадают приложение и сеть: %s, %s)", "“%s” and “%s” both route traffic for “%s” to %s."},
	"conflictDefault":        {"Конфликт профилей «%s» и «%s» (два маршрута по умолчанию)", "“%s” and “%s” both define a default route."},
	"conflictPort":           {"Конфликт профилей «%s» и «%s» (совпадает UDP-порт ListenPort %s)", "“%s” and “%s” both listen on UDP port %s."},
	"profileActive":          {"Профиль «%s» уже запущен", "“%s” is already connected."},
	"profileLimit":           {"Одновременно можно запустить не более пяти профилей", "You can connect up to five profiles at once."},
	"profileMissing":         {"Профиль не найден", "Profile not found."},
	"profileChanged":         {"Профиль уже изменился. Скопируйте нужные правки и перечитайте профиль.", "The profile has changed. Copy any edits you want to keep, then reload the profile."},
	"profileNameTaken":       {"Профиль этого типа с таким именем уже существует", "A profile of this type already has that name."},
	"invalidResponse":        {"Ошибка ответа службы", "Invalid service response."},
	"invalidSettings":        {"Недопустимые параметры приложения", "Invalid application settings."},
	"networksRequired":       {"Укажите хотя бы один IP-адрес или сеть в AllowedIPs. Для всех адресов укажите 0.0.0.0/0 и ::/0.", "Add at least one IP address or network to AllowedIPs. For all destinations, use 0.0.0.0/0 and ::/0."},
	"importLinkSeparately":   {"В ссылке нет правил туннелирования. Импортируйте её как новый профиль через «Из буфера обмена».", "A share link has no split tunneling rules. Import it as a new profile using From clipboard."},
	"settingsChanged":        {"Настройки уже изменились. Проверьте текущие значения и повторите попытку.", "Settings have changed. Check the current values and try again."},
	"invalidArchiveProfiles": {"В резервной копии неверно указан список профилей для автоподключения", "The backup has an invalid list of profiles for automatic connection."},
	"importLimit":            {"Выберите до 1000 файлов общим размером до 16 МБ. Размер одного профиля — до 256 КБ.", "Choose up to 1,000 files totaling at most 16 MB. Each profile can be up to 256 KB."},
	"importRead":             {"Не удалось прочитать выбранный файл. %s", "Could not read the selected file. %s"},
	"importNotFile":          {"Выберите обычный файл.", "Select a regular file."},
	"exportWrite":            {"Не удалось сохранить файл. %s", "Could not save the file. %s"},
	"importEncoding":         {"Сохраните профиль в кодировке UTF-8.", "Save the profile as UTF-8."},
	"storeLimit":             {"Можно хранить до 1000 профилей. Удалите ненужные профили или выберите меньше файлов.", "You can store up to 1,000 profiles. Remove unwanted profiles or select fewer files."},
	"invalidProfileName":     {"Проверьте имя профиля. Используйте допустимое имя файла Windows длиной до 120 символов", "Choose a valid Windows filename up to 120 characters long."},
	"reservedProfileName":    {"Это имя зарезервировано Windows", "Windows reserves this filename."},
	"captureStopped":         {"Перехват остановлен. Защита трафика недоступна", "Traffic capture stopped. Traffic protection is unavailable."},
}

func errorText(err error, language string) string {
	if err == nil {
		return ""
	}
	e, ok := err.(*model.UserError)
	if !ok || e.Code == "" {
		return err.Error()
	}
	msg, ok := errorMessages[e.Code]
	if !ok {
		return e.Error()
	}
	args := make([]any, len(e.Args))
	for i, v := range e.Args {
		args[i] = v
	}
	return fmt.Sprintf(localized(language, msg.ru, msg.en), args...)
}
