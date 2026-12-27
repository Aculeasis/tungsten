package maintenance

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
	"tungsten/internal/instance"
	"tungsten/internal/ipc"
	"tungsten/internal/model"
	"tungsten/internal/release"
	"tungsten/internal/storage"
)

var ErrManaged = errors.New("installation is managed by Setup")
var ErrVersion = errors.New("refusing to downgrade the service")
var ErrRecovery = errors.New("rollback incomplete, previous files retained")
var ErrPurgeBlocked = errors.New("cannot move the profile store for deletion")

// PurgeIncompleteError reports a committed uninstall. Only the generated
// directory name is needed for Setup to tell the owner where to look.
type PurgeIncompleteError struct {
	BackupName string
}

func (*PurgeIncompleteError) Error() string { return "profile cleanup incomplete" }

// LoginCommandPath recognizes the sign-in command written by Tungsten.
// Callers still decide which client paths belong to their installation.
func LoginCommandPath(value string) string {
	if !strings.HasPrefix(value, `"`) || !strings.HasSuffix(value, `" --login`) {
		return ""
	}
	exe := strings.TrimSuffix(value[1:], `" --login`)
	if strings.Contains(exe, `"`) || !filepath.IsAbs(exe) || !strings.EqualFold(filepath.Base(exe), "Tungsten.exe") {
		return ""
	}
	return exe
}

func ownsLogin(s state, value string) bool {
	exe := LoginCommandPath(value)
	return exe != "" && strings.EqualFold(exe, loginClient(s, exe))
}

// Use the original owner's hive, even if a different account approved UAC.
// The next installation restores an enabled preference from the shared store.
func removeLogin(s state) {
	key, e := registry.OpenKey(registry.USERS, s.Owner+`\Software\Microsoft\Windows\CurrentVersion\Run`, registry.QUERY_VALUE|registry.SET_VALUE)
	if e != nil {
		return
	}
	defer key.Close()
	value, _, e := key.GetStringValue(instance.Name)
	if e == nil && ownsLogin(s, value) {
		_ = key.DeleteValue(instance.Name)
	}
}

// A swap is confined to siblings on the same volume. Never recursively
// delete a supplied path. A partial rollback keeps the backup for recovery.
type swap struct {
	dir, stage, backup string
	saved, applied     bool
}

func newSwap(path string) *swap {
	id := storage.NewID()
	return &swap{dir: path, stage: path + ".stage." + id, backup: path + ".backup." + id}
}
func (s *swap) apply(previous, replace bool) error {
	if previous {
		if e := os.Rename(s.dir, s.backup); e != nil {
			return e
		}
		s.saved = true
	}
	if replace {
		if e := os.Rename(s.stage, s.dir); e != nil {
			return e
		}
		s.applied = true
	}
	return nil
}
func (s *swap) rollback() error {
	if s.applied {
		if e := os.Rename(s.dir, s.stage); e != nil {
			return e
		}
		s.applied = false
	}
	if s.saved {
		if e := os.Rename(s.backup, s.dir); e != nil {
			return e
		}
		s.saved = false
	}
	return nil
}

func serviceFile(name string) bool {
	_, ok := payload()[name]
	return ok || name == stateFile
}

func cleanFlat(path string, allowed func(string) bool) error {
	lock, e := pin(path, true)
	if errors.Is(e, os.ErrNotExist) {
		return nil
	}
	if e != nil {
		return e
	}
	defer lock.Close()
	items, e := os.ReadDir(path)
	if e != nil {
		return e
	}
	for _, item := range items {
		if !item.Type().IsRegular() || !allowed(item.Name()) {
			return ErrUnsafe
		}
	}
	for _, item := range items {
		if e = os.Remove(filepath.Join(path, item.Name())); e != nil {
			return e
		}
	}
	lock.Close()
	return os.Remove(path)
}

// Windows can report access denied when an open child prevents a directory
// rename. Never retry a rejected directory entry or a failed safety check.
func retryPurge(op func() error) error {
	err := op()
	for _, delay := range []time.Duration{100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond} {
		if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_LOCK_VIOLATION) &&
			!errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			break
		}
		time.Sleep(delay)
		err = op()
	}
	return err
}

func (s *swap) beginPurge() error {
	if retryPurge(func() error { return s.apply(true, false) }) != nil {
		return ErrPurgeBlocked
	}
	return nil
}

// The service change has committed. A purge can already have removed part
// of the store, so a cleanup failure must never trigger rollback.
func (s *swap) finishStore(purge bool) error {
	if !s.saved {
		return nil
	}
	clean := func() error { return cleanFlat(s.backup, storeFile.MatchString) }
	if !purge {
		_ = clean()
	} else if retryPurge(clean) != nil {
		return &PurgeIncompleteError{BackupName: filepath.Base(s.backup)}
	}
	return nil
}

func policy(old state, exists bool, action, owner, client, version string) error {
	if !validOwner(owner) {
		return ErrOwner
	}
	setup := action == "setup" || action == "uninstall" || action == "purge"
	if setup != (client != "") {
		return ErrUnsafe
	}
	if !exists {
		if action == "install" || action == "setup" {
			return nil
		}
		return ErrUnsafe
	}
	if old.Owner != owner {
		return ErrOwner
	}
	if old.Mode == Setup && (!setup || !strings.EqualFold(old.Client, client)) || old.Mode == Portable && setup && action != "setup" {
		return ErrManaged
	}
	switch action {
	case "upgrade", "repair", "setup":
		current, e := release.Parse(version)
		previous, p := release.Parse(old.Version)
		if e != nil || p != nil || previous.Newer(current) {
			return ErrVersion
		}
	case "remove", "uninstall", "purge", "start", "restart":
	default:
		return ErrUnsafe
	}
	return nil
}

// Run only accepts fixed actions. Setup alone may set the managed flag.
// The owner comes from the original user, not the credentials used for UAC.
func Run(action, owner, client string) (result error) {
	// Local builds support only the portable client's service lifecycle.
	if instance.Dev && (action == "prepare" || action == "setup" || action == "uninstall" || action == "purge") {
		return ErrManaged
	}
	if !windows.GetCurrentProcessToken().IsElevated() || runtime.GOARCH != "amd64" || windows.RtlGetVersion().BuildNumber < 22000 {
		return ErrUnsafe
	}
	// Windows mutex ownership follows an OS thread, not a goroutine.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	name, _ := windows.UTF16PtrFromString(instance.InstallerMutex)
	h, e := windows.CreateMutex(nil, true, name)
	if h != 0 {
		defer windows.CloseHandle(h)
	}
	if e != nil {
		return e
	}
	defer windows.ReleaseMutex(h)
	app, e := appDir()
	if e != nil {
		return e
	}
	dir, e := DataDir()
	if e != nil {
		return e
	}
	for _, p := range []string{app, dir} {
		if e = ancestors(filepath.Dir(p)); e != nil {
			return e
		}
	}
	// Setup calls this path before replacing the client. Check the same
	// service, installation mode and profiles again at the actual install.
	preflight := action == "prepare"
	if preflight {
		action = "setup"
		for _, reserved := range []string{app, dir} {
			if strings.EqualFold(reserved, client) || strings.HasPrefix(strings.ToLower(client), strings.ToLower(reserved)+`\`) {
				return ErrUnsafe
			}
		}
	}
	old, e := loadState(app)
	exists := e == nil
	if !exists && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	if action == "uninstall" || action == "purge" || action == "setup" && exists {
		owner = old.Owner
	}
	if action == "uninstall" || action == "purge" {
		exe, err := os.Executable()
		if err != nil || !strings.EqualFold(filepath.Dir(exe), client) || !installedClient(client) {
			return ErrManaged
		}
	}
	if e = policy(old, exists, action, owner, client, model.Version); e != nil {
		return e
	}
	removing := action == "remove" || action == "uninstall" || action == "purge"
	if exists {
		if e = protected(dir, "", privateMask); e != nil {
			return e
		}
		if e = verifyOwner(dir, owner); e != nil {
			return e
		}
		if e = verifyTree(app, old, removing || action == "repair" || action == "setup" || action == "upgrade"); e != nil {
			return e
		}
	}
	scm, e := mgr.Connect()
	if e != nil {
		return e
	}
	defer scm.Disconnect()
	s, e := scm.OpenService(ipc.ServiceName)
	defer func() {
		if s != nil {
			s.Close()
		}
	}()
	running := false
	if e == nil {
		if !exists {
			return ErrUnsafe
		}
		if running, e = checkService(s, app, dir, owner); e != nil {
			return e
		}
	} else if !errors.Is(e, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return e
	}
	if preflight {
		if !exists {
			if e = protected(dir, owner, privateMask); e == nil {
				if e = verifyOwner(dir, owner); e != nil {
					return e
				}
			} else if !errors.Is(e, os.ErrNotExist) {
				return e
			}
		}
		if e = clientDir(client); e != nil {
			return ErrUnsafe
		}
		return nil
	}
	if action == "start" || action == "restart" {
		if s == nil {
			return ErrUnsafe
		}
		if action == "restart" && running {
			if e = stopForMaintenance(s); e != nil {
				return e
			}
		}
		return changeStatus(s, svc.Running)
	}
	a, d := newSwap(app), newSwap(dir)
	defer cleanFlat(d.stage, storeFile.MatchString)
	if !removing {
		exe, e := os.Executable()
		if e != nil {
			return e
		}
		next := state{Mode: Portable, Version: model.Version, Owner: owner, Hashes: payload()}
		clientDir := filepath.Dir(exe)
		if action == "setup" {
			if !installedClient(client) || protected(client, "", writeMask) != nil {
				return ErrUnsafe
			}
			next.Mode = Setup
			next.Client = client
			clientDir = client
		}
		next.ClientHash, e = verifyClient(filepath.Dir(exe), clientDir, ClientKey)
		if e != nil {
			return e
		}
		defer cleanFlat(a.stage, serviceFile)
		if e = stageApp(a.stage, filepath.Dir(exe), next); e != nil {
			return e
		}
	}
	if running {
		if e = stopForMaintenance(s); e != nil {
			return e
		}
	}
	created := false
	defer func() {
		if result == nil {
			if a.saved {
				_ = cleanFlat(a.backup, serviceFile)
			}
			result = d.finishStore(action == "purge")
			return
		}
		if created {
			if changeStatus(s, svc.Stopped) != nil || s.Delete() != nil {
				result = ErrRecovery
				return
			}
		}
		if !created && a.applied && s != nil && changeStatus(s, svc.Stopped) != nil {
			result = ErrRecovery
			return
		}
		if errors.Join(d.rollback(), a.rollback()) != nil {
			result = ErrRecovery
			return
		}
		if running && changeStatus(s, svc.Running) != nil {
			result = ErrRecovery
		}
	}()
	if action == "purge" {
		if e = d.beginPurge(); e != nil {
			return e
		}
	} else if !exists || removing {
		_, statErr := os.Lstat(dir)
		if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
			return statErr
		}
		if e = stageStore(dir, d.stage, owner, removing); e != nil {
			return e
		}
		if !removing && !ServiceStore(d.stage) {
			return ErrUnsafe
		}
		if e = d.apply(statErr == nil, true); e != nil {
			return e
		}
	}
	if e = a.apply(exists, !removing); e != nil {
		return e
	}
	if removing {
		if s != nil {
			if e = s.Delete(); e != nil {
				return e
			}
		}
		removeLogin(old)
		return nil
	}
	if s == nil {
		s, e = createService(scm, app, dir, owner)
		if e != nil {
			return e
		}
		created = true
		if e = setServiceACL(s, owner); e != nil {
			return e
		}
	}
	return changeStatus(s, svc.Running)
}
