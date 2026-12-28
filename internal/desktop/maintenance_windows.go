package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"tungsten/internal/maintenance"
	"tungsten/internal/model"
	"tungsten/internal/release"
	"tungsten/internal/storage"
)

type maintenanceView struct {
	Service maintenance.Status `json:"service"`
	Updates updateView         `json:"updates"`
}

func (a *Application) serviceNotice() {
	b, _ := json.Marshal(maintenance.Inspect())
	a.post(func() {
		a.serviceEvent = b
		if a.main.ready {
			a.main.event("service", b)
		}
	})
}

func (w *window) maintenance(p params) (json.RawMessage, error) {
	a := w.app
	u := a.updates
	if p.Method == "maintenance" {
		if a.cfg.Check != nil {
			return json.Marshal(maintenanceView{
				Service: maintenance.Status{Client: model.Version, Mode: maintenance.Portable, Status: "running", Service: model.Version, Action: "restart", Removable: true},
				Updates: updateView{updateOptions: defaultUpdateOptions()},
			})
		}
		if u == nil {
			return nil, errCommand
		}
		return json.Marshal(maintenanceView{Service: maintenance.Inspect(), Updates: u.view()})
	}
	if w.kind != "settings" || u == nil || a.cfg.Check != nil {
		return nil, errCommand
	}
	switch p.Method {
	case "updateOptions":
		return okValue, u.options(p.updateOptions)
	case "checkUpdate":
		u.check(true)
		return okValue, nil
	case "skipUpdate":
		return okValue, u.skip()
	case "openRelease":
		return okValue, u.open(w.hwnd)
	case "cancelUpdate":
		u.cancelDownload()
		return okValue, nil
	}
	if !a.maintenance.TryLock() {
		return nil, errCommand
	}
	defer a.maintenance.Unlock()
	status := maintenance.Inspect()
	switch p.Method {
	case "installUpdate":
		if status.Mode != maintenance.Setup {
			return nil, errCommand
		}
		return okValue, u.download()
	case "manageService":
		if a.cfg.Transition == nil || !status.Allows(p.Action) {
			return nil, errCommand
		}
		defer a.changed()
		err := a.cfg.Transition(func() error { return runMaintenance(w.hwnd, p.Action) })
		a.serviceNotice()
		return okValue, err
	}
	return nil, errCommand
}

func openPage(hwnd uintptr, url string) error {
	return windows.ShellExecute(windows.Handle(hwnd), wide("open"), wide(url), nil, nil, windows.SW_SHOWNORMAL)
}
func runMaintenance(hwnd uintptr, action string) error {
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	sid, e := maintenance.SID()
	if e != nil {
		return e
	}
	path := filepath.Join(filepath.Dir(exe), maintenance.Helper)
	unlock, e := maintenance.LockExecutable(path, maintenance.HelperDigest)
	if e != nil {
		return errors.New("package")
	}
	defer unlock()
	info := executeInfo{Mask: 0x40 | 0x100, Owner: hwnd, Verb: wide("runas"), File: wide(path), Parameters: wide(action + " " + sid), Directory: wide(filepath.Dir(path)), Show: 1}
	info.Size = uint32(unsafe.Sizeof(info))
	ok, _, _ := windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW").Call(uintptr(unsafe.Pointer(&info)))
	runtime.KeepAlive(&info)
	if ok == 0 || info.Process == 0 {
		return errors.New("cancelled")
	}
	proc := windows.Handle(info.Process)
	defer windows.CloseHandle(proc)
	if _, e = windows.WaitForSingleObject(proc, windows.INFINITE); e != nil {
		return e
	}
	var code uint32
	if e = windows.GetExitCodeProcess(proc, &code); e != nil {
		return e
	}
	if code == 0 {
		return nil
	}
	codes := []string{"", "maintenanceFailed", "ownerMismatch", "managedBySetup", "olderVersion", "recoveryRequired", "setupBusy", "package"}
	if int(code) >= len(codes) {
		code = 1
	}
	return errors.New(codes[code])
}

// Setup signals only after elevation. If UAC is cancelled the original
// client remains open. Setup waits for the client mutex before replacing it.
func (a *Application) launchSetup(ctx context.Context, file release.Download) error {
	unlock, e := maintenance.LockExecutable(file.Path, file.Digest)
	if e != nil {
		return errors.New("untrusted")
	}
	defer unlock()
	name := "Tungsten.Update." + storage.NewID()
	sid, e := maintenance.SID()
	if e != nil {
		return e
	}
	sd, e := windows.SecurityDescriptorFromString("D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;GA;;;" + sid + ")")
	if e != nil {
		return e
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	event, e := windows.CreateEvent(&sa, 1, 0, wide(name))
	if e != nil {
		return e
	}
	defer windows.CloseHandle(event)
	cmd := exec.Command(file.Path, "/SILENT", "/NORESTART", "/UPDATE="+name)
	cmd.Dir = filepath.Dir(file.Path)
	if e = cmd.Start(); e != nil {
		return errors.New("setupFailed")
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait(); os.Remove(file.Path); os.Remove(filepath.Dir(file.Path)) }()
	for {
		select {
		case <-done:
			return errors.New("setupFailed")
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
			outcome, e := windows.WaitForSingleObject(event, 0)
			if e != nil {
				return e
			}
			if outcome == windows.WAIT_OBJECT_0 {
				return nil
			}
		}
	}
}
