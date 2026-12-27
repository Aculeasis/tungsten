package desktop

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"tungsten/internal/instance"
	"tungsten/internal/ipc"
	"tungsten/internal/maintenance"
	"tungsten/internal/model"
	"tungsten/internal/service"
)

const runPath = `Software\Microsoft\Windows\CurrentVersion\Run`

// A moved Portable client may update its old command. Only the expected
// client can be removed. Report a mismatch instead of claiming it was removed.
func launchChange(on bool, expected, current string, kind uint32, err error) (bool, error) {
	if errors.Is(err, registry.ErrNotExist) {
		return on, nil
	}
	if err != nil {
		return false, err
	}
	if kind != registry.SZ {
		return false, errCommand
	}
	recognized := maintenance.LoginCommandPath(current) != ""
	if current == expected || (recognized && strings.EqualFold(current, expected)) {
		return !on, nil
	}
	if on && recognized {
		return true, nil
	}
	return false, errCommand
}

func setLaunch(on bool) error {
	exe, e := maintenance.LoginClient()
	if e != nil {
		return e
	}
	const access = registry.SET_VALUE | registry.QUERY_VALUE
	key, e := registry.OpenKey(registry.CURRENT_USER, runPath, access)
	if errors.Is(e, registry.ErrNotExist) {
		if !on {
			return nil
		}
		key, _, e = registry.CreateKey(registry.CURRENT_USER, runPath, access)
	}
	if e != nil {
		return e
	}
	defer key.Close()
	expected := `"` + exe + `" --login`
	current, kind, e := key.GetStringValue(instance.Name)
	change, e := launchChange(on, expected, current, kind, e)
	if !change {
		return e
	}
	if on {
		return key.SetStringValue(instance.Name, expected)
	}
	e = key.DeleteValue(instance.Name)
	if errors.Is(e, registry.ErrNotExist) {
		return nil
	}
	return e
}

func syncLaunch(previous, next *model.State) bool {
	return next.Online && (!previous.Online || previous.Settings.Launch != next.Settings.Launch)
}

func launchAfterError(st *model.State, previous bool) bool {
	if st.Online {
		return st.Settings.Launch
	}
	return previous
}

func (a *Application) settings(s model.Settings, base *model.Settings) error {
	if base == nil {
		return errCommand
	}
	_, e := a.getState(false)
	if e != nil {
		return e
	}
	a.snapshot.Lock()
	old := a.snapshot.st.Settings
	online := a.snapshot.st.Online
	a.snapshot.Unlock()
	if old.Launch != base.Launch {
		return model.Problem("settingsChanged")
	}
	changed := old.Launch != s.Launch
	if changed {
		if !online {
			return errors.New("Автозапуск доступен после установки")
		}
		if e = setLaunch(s.Launch); e != nil {
			return errors.New("Не удалось изменить запуск при входе в Windows")
		}
	}
	_, e = a.cfg.Call(model.Request{Method: "settings", Settings: s, SettingsBase: base})
	if e != nil && changed {
		// A poll may have observed a committed change before the pipe failed.
		// Serialize the repair with snapshotFor, which handles later commits.
		a.snapshot.Lock()
		_ = setLaunch(launchAfterError(&a.snapshot.st, old.Launch))
		a.snapshot.Unlock()
	}
	return e
}

type executeInfo struct {
	Size, Mask                        uint32
	Owner                             uintptr
	Verb, File, Parameters, Directory *uint16
	Show                              int32
	Instance, IDList, Class, ClassKey uintptr
	Hotkey                            uint32
	Icon, Process                     uintptr
}

func validID(s string) bool { _, e := hex.DecodeString(s); return e == nil && len(s) == 32 }
func requestApproval(hwnd uintptr, id string) error {
	if !validID(id) {
		return errCommand
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	// Only an ID is supplied by the normal process. The elevated helper
	// retrieves the exact commands and their digest from the trusted service.
	info := executeInfo{Mask: 0x40 | 0x100, Owner: hwnd, Verb: wide("runas"), File: wide(exe), Parameters: wide("--approve " + id), Directory: wide(filepath.Dir(exe)), Show: 1}
	info.Size = uint32(unsafe.Sizeof(info))
	ok, _, _ := windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW").Call(uintptr(unsafe.Pointer(&info)))
	runtime.KeepAlive(&info)
	if ok == 0 || info.Process == 0 {
		return errors.New("Подтверждение администратора отменено")
	}
	process := windows.Handle(info.Process)
	defer windows.CloseHandle(process)
	if _, err = windows.WaitForSingleObject(process, windows.INFINITE); err != nil {
		return err
	}
	var code uint32
	if windows.GetExitCodeProcess(process, &code) != nil || code != 0 {
		return errors.New("Разрешение не выдано")
	}
	return nil
}

// Approve is the only supported elevated GUI operation. It never uses a
// browser, the user's clipboard, working directory, or supplied script text.
func Approve(id string) error {
	if !validID(id) || !windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("Требуются права администратора")
	}
	call := ipc.Remote(context.Background(), true)
	data, e := call(model.Request{Method: "approvePreview", ID: id})
	if e != nil {
		return e
	}
	var p service.Approval
	if json.Unmarshal(data, &p) != nil || p.ID != id || len(p.Commands) == 0 || p.Digest == "" {
		return errCommand
	}
	text := "Служба Tungsten сможет выполнять эти команды с правами SYSTEM, в том числе до входа в Windows. Убедитесь, что все указанные файлы и каталоги доступны для записи только администраторам.\n\n" + strings.Join(p.Commands, "\n\n") + "\n\nРазрешить выполнение этих команд для профиля «" + p.Name + "»?"
	if nativeDialog(0, text, 0x134) != 6 {
		return errors.New("Отменено")
	}
	_, e = call(model.Request{Method: "approve", ID: id, Digest: p.Digest})
	return e
}
