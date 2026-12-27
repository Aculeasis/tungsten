package desktop

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/amnezia-vpn/amneziawg-windows/v3/conf"
	"github.com/bowerbird-si/laravel-go-countries/flags"
	"tungsten/internal/dialogs"
	"tungsten/internal/model"
)

type envelope struct {
	Token  string          `json:"token"`
	ID     uint64          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}
type params struct {
	model.Request
	updateOptions
	Action     string `json:"action"`
	Kind       string `json:"kind"`
	PrivateKey string `json:"privateKey"`
	Text       string `json:"text"`
	Disconnect bool   `json:"disconnect"`
	Yes        bool   `json:"yes"`
}

var errCommand = errors.New("Недопустимая команда окна")
var okValue = json.RawMessage("true")

func (w *window) receive(msg string) {
	var v envelope
	if json.Unmarshal([]byte(msg), &v) != nil || v.Token != w.token || v.ID == 0 {
		return
	}
	var p params
	if json.Unmarshal(v.Params, &p) != nil {
		w.answer(v.ID, nil, errCommand)
		return
	}
	// Never forward the method, import policy, or admin fields from params.
	p.Method = v.Method
	p.Digest = ""
	p.Conflict = ""
	p.Restore = false
	value, err := w.perform(p, v.Params)
	w.answer(v.ID, value, err)
}
func keys(generate bool, private string) (json.RawMessage, error) {
	var key *conf.Key
	var err error
	if generate {
		key, err = conf.NewPrivateKey()
	} else {
		key, err = conf.NewPrivateKeyFromString(strings.TrimSpace(private))
	}
	if err != nil || key == nil || key.IsZero() {
		return nil, errors.New("Некорректный закрытый ключ WG")
	}
	data := map[string]string{"publicKey": key.Public().String()}
	if generate {
		data["privateKey"] = key.String()
	}
	return json.Marshal(data)
}
func (w *window) perform(p params, raw json.RawMessage) (json.RawMessage, error) {
	a := w.app
	// A user action supersedes any deferred launch settings.
	switch p.Method {
	case "window", "openSettings", "select", "start", "stop", "stopAll", "quit":
		a.launchDone.Store(true)
	}
	var result any = true
	var err error
	switch p.Method {
	case "_ready":
		a.post(w.loaded)
		return okValue, nil
	case "_confirm":
		if w.kind != "settings" {
			return nil, errCommand
		}
		a.post(func() {
			if a.response != nil {
				a.exitApproved = p.Yes
				a.response <- p.Yes
				a.response = nil
			}
		})
		return okValue, nil
	case "_check":
		if a.cfg.Check == nil {
			return nil, errCommand
		}
		a.post(func() { a.cfg.Check(w, raw) })
		return okValue, nil
	case "window":
		return okValue, a.ui(func() error { return w.action(p.Action) })
	case "openSettings":
		return okValue, a.ui(func() error { return a.openSettings(raw) })
	case "maintenance", "manageService", "updateOptions", "checkUpdate", "skipUpdate", "openRelease", "installUpdate", "cancelUpdate":
		return w.maintenance(p)
	case "state":
		req := model.Request{Method: "state", Logs: p.Logs, Revision: p.Revision, LogRevision: p.LogRevision}
		// WebView visibility can lag the native window on minimize or hide.
		if w.kind == "main" {
			visible, _, _ := isVisible.Call(w.hwnd)
			minimized, _, _ := isIconic.Call(w.hwnd)
			req.PanelVisible = visible != 0 && minimized == 0
			if req.PanelVisible && (p.Mode == "latencyPanel" || p.Mode == "latencyDetails") {
				req.Mode, req.ID = p.Mode, p.ID
			}
		}
		return a.snapshotFor(req)
	case "countryFlag":
		if w.kind != "main" || len(p.Text) != 2 {
			return nil, errCommand
		}
		// Static local image only. Never insert SVG markup into the page.
		svg, e := flags.SVG(p.Text)
		if e != nil {
			return json.Marshal("")
		}
		return json.Marshal("data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg)))
	case "derive", "generate":
		return keys(p.Method == "generate", p.PrivateKey)
	case "generateHeaderKey":
		if w.kind != "settings" {
			return nil, errCommand
		}
		// HeaderProtectionKey uses 32 random bytes, not a WG private key.
		key, e := conf.NewPresharedKey()
		if e != nil || key == nil || key.IsZero() {
			return nil, errors.New("Не удалось создать ключ защиты заголовков")
		}
		return json.Marshal(key.String())
	case "processes":
		if w.kind != "settings" {
			return nil, errCommand
		}
		result, err = dialogs.ListProcesses()
	case "pick":
		if p.Kind != "file" && p.Kind != "folder" {
			return nil, errCommand
		}
		err = a.ui(func() error { path, e := dialogs.Pick(w.hwnd, p.Kind, a.lang); result = path; return e })
	case "clipboard":
		if len(p.Text) > model.MaxArchiveBytes {
			return nil, errCommand
		}
		err = a.ui(func() error { return dialogs.Clipboard(w.hwnd, p.Text) })
	case "quit":
		if w.kind != "main" {
			return nil, errCommand
		}
		return okValue, a.requestExit(p.Disconnect)
	case "approve":
		if !a.cfg.Installed && a.cfg.Transition == nil {
			return nil, errors.New("Требуется установленная служба Tungsten")
		}
		defer a.changed()
		return okValue, requestApproval(w.hwnd, p.ID)
	case "importLink", "importDrop", "importFiles":
		defer a.changed()
		return w.importSources(p)
	case "export", "exportAll":
		data, e := a.cfg.Call(p.Request)
		if e != nil {
			return nil, e
		}
		var file model.ImportFile
		if json.Unmarshal(data, &file) != nil {
			return nil, errCommand
		}
		var written chan error
		if err := a.ui(func() error {
			path, err := dialogs.ChooseExport(w.hwnd, file, a.lang)
			if err != nil || path == "" {
				return err
			}
			// Register on the UI thread so shutdown cannot race this write.
			written = make(chan error, 1)
			a.exports.Go(func() { written <- dialogs.WriteExport(path, file.Data) })
			return nil
		}); err != nil {
			return nil, err
		}
		result = written != nil
		if written != nil {
			if e := <-written; e != nil {
				return nil, e
			}
		}
	case "settings":
		defer a.changed()
		return okValue, a.settings(p.Settings, p.SettingsBase)
	case "read", "preview":
		return a.cfg.Call(p.Request)
	case "select":
		result, err := a.cfg.Call(p.Request)
		a.changed()
		if err == nil {
			a.post(func() { a.refreshVisible(w) })
		}
		return result, err
	case "save", "duplicate", "rename", "delete", "moveProfile", "clearLogs", "start", "stop", "stopAll", "revoke":
		defer a.changed()
		return a.cfg.Call(p.Request)
	default:
		return nil, errCommand
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(result)
}

func (w *window) importSources(p params) (json.RawMessage, error) {
	a := w.app
	var files []model.ImportFile
	var err error
	switch p.Method {
	case "importFiles":
		var paths []string
		err = a.ui(func() error {
			var e error
			paths, e = dialogs.ChooseProfiles(w.hwnd, a.lang)
			return e
		})
		if err == nil && len(paths) != 0 {
			files, err = dialogs.ReadProfiles(paths)
		}
	case "importLink":
		var link string
		err = a.ui(func() error { var e error; link, e = dialogs.ReadClipboard(w.hwnd); return e })
		if err == nil {
			link = strings.TrimSpace(link)
			scheme, _, ok := strings.Cut(link, "://")
			switch strings.ToLower(scheme) {
			case "vless", "vmess", "trojan", "ss":
			default:
				ok = false
			}
			if !ok || len(link) > model.MaxProfileBytes || strings.ContainsAny(link, "\r\n\x00") {
				return nil, errors.New("Скопируйте одну ссылку VLESS, VMess, Trojan или Shadowsocks")
			}
			files = []model.ImportFile{{Data: []byte(link)}}
		}
	case "importDrop":
		files = p.Files
	}
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return json.Marshal(model.ImportResult{})
	}
	request := model.Request{Method: "import", Files: files}
	data, e := a.cfg.Call(request)
	if e != nil {
		return nil, e
	}
	var c model.Conflict
	if json.Unmarshal(data, &c) != nil {
		return nil, errCommand
	}
	if !c.Settings && len(c.Names) == 0 {
		return data, nil
	}
	var cancel bool
	e = a.ui(func() error {
		request.Conflict = "keep"
		if len(c.Names) > 0 {
			names := c.Names
			if len(names) > 10 {
				names = append(append([]string{}, names[:10]...), "…")
			}
			prompt := fmt.Sprintf(a.lang("Совпадений имён — %d.\n%s\n\nДа — оставить обе версии.\nНет — выбрать замену или пропуск.\nОтмена — прервать импорт.", "%d duplicate names.\n%s\n\nYes keeps both versions.\nNo lets you replace or skip.\nCancel stops the import."), len(c.Names), strings.Join(names, "\n"))
			switch nativeDialog(w.hwnd, prompt, 0x23) {
			case 6:
			case 7:
				msg := a.lang("Заменить существующие профили с такими именами?\nНет — пропустить их.", "Replace existing profiles with these names?\nNo skips them.")
				switch nativeDialog(w.hwnd, msg, 0x133) {
				case 6:
					request.Conflict = "replace"
				case 7:
					request.Conflict = "skip"
				default:
					cancel = true
				}
			default:
				cancel = true
			}
		}
		if !cancel && c.Settings {
			msg := a.lang("Восстановить общие настройки из архива? Автоподключение будет выключено. Разрешения на скрипты не переносятся.", "Restore settings from the archive? Auto-connect will be disabled. Script approvals are never imported.")
			switch nativeDialog(w.hwnd, msg, 0x123) {
			case 6:
				request.Restore = true
			case 7:
			default:
				cancel = true
			}
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	if cancel {
		return json.Marshal(model.ImportResult{})
	}
	return a.cfg.Call(request)
}
