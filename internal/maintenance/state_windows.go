package maintenance

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"tungsten/internal/instance"
	"tungsten/internal/ipc"
	"tungsten/internal/model"
	"tungsten/internal/release"
)

const (
	ServiceDir = instance.ServiceDir
	Helper     = "TungstenMaintenance.exe"
	stateFile  = "install-state.json"
	Portable   = "portable"
	Setup      = "setup"
)

var (
	HelperDigest  string // embedded in the client after building the helper
	ServiceDigest string // embedded in the helper after building the service
	DllDigest     string
	DriverDigest  string
)

func payload() map[string]string {
	return map[string]string{
		instance.ServiceExe: ServiceDigest, "WinDivert.dll": DllDigest, "WinDivert64.sys": DriverDigest,
	}
}

type state struct {
	Owner      string            `json:"ownerSid"`
	Mode       string            `json:"mode"`
	Version    string            `json:"version"`
	Client     string            `json:"client,omitempty"`
	ClientHash string            `json:"clientSHA256"`
	Hashes     map[string]string `json:"hashes"`
}
type Status struct {
	Mode          string `json:"mode"`
	Managed       bool   `json:"managed"`
	Status        string `json:"status"`
	Client        string `json:"client"`
	Service       string `json:"service,omitempty"`
	ClientHash    string `json:"clientHash,omitempty"`
	InstalledHash string `json:"installedHash,omitempty"`
	Mismatch      bool   `json:"mismatch,omitempty"`
	Action        string `json:"action,omitempty"`
	Removable     bool   `json:"removable"`
	Repairable    bool   `json:"repairable"`
}

func appDir() (string, error) {
	dir, e := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if e != nil {
		return "", e
	}
	return filepath.Join(dir, ServiceDir), nil
}
func readSmall(path string) ([]byte, error) {
	f, e := pin(path, false)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 4097))
	if len(b) > 4096 {
		return nil, ErrUnsafe
	}
	return b, e
}
func writeNew(path string, b []byte) error {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	return ce
}
func loadState(path string) (state, error) {
	if e := protected(path, "", writeMask); e != nil {
		return state{}, e
	}
	b, e := readSmall(filepath.Join(path, stateFile))
	var s state
	if e != nil || json.Unmarshal(b, &s) != nil || !validOwner(s.Owner) || s.Mode != Setup && s.Mode != Portable || (s.Mode == Setup) != filepath.IsAbs(s.Client) {
		return state{}, ErrUnsafe
	}
	if _, e = release.Parse(s.Version); e != nil {
		return state{}, ErrUnsafe
	}
	return s, nil
}

func installedClient(dir string) bool {
	if instance.Dev {
		return false
	}
	b, e := readSmall(filepath.Join(dir, "setup.marker"))
	return e == nil && strings.TrimSpace(string(b)) == "Tungsten Setup"
}

// LoginClient follows the active Portable directory. An extra Portable copy
// must never redirect an installation managed by Setup to its own directory.
func LoginClient() (string, error) {
	dir, e := appDir()
	if e != nil {
		return "", e
	}
	cfg, e := loadState(dir)
	if e != nil {
		return "", e
	}
	exe, e := os.Executable()
	if e != nil {
		return "", e
	}
	return loginClient(cfg, exe), nil
}

func loginClient(cfg state, exe string) string {
	if cfg.Mode == Setup {
		return filepath.Join(cfg.Client, "Tungsten.exe")
	}
	return exe
}

// Missing SCM registration with existing protected files is a repair case.
// The editor must never become a concurrent writer of a live service store.
func HasServiceFiles() bool {
	dir, e := appDir()
	if e != nil {
		return true
	}
	_, e = os.Lstat(dir)
	return !errors.Is(e, os.ErrNotExist)
}
func Inspect() Status {
	st := Status{Client: model.Version, ClientHash: runningClientHash(), Mode: Portable, Status: "unknown"}
	path, e := appDir()
	if e != nil {
		return st
	}
	exe, e := os.Executable()
	if e != nil {
		return st
	}
	if installedClient(filepath.Dir(exe)) {
		st.Mode = Setup
		st.Managed = true
	}
	cfg, e := loadState(path)
	info, sc := ipc.ServiceStatus()
	if errors.Is(e, os.ErrNotExist) && errors.Is(sc, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		st.Status = "missing"
		if !st.Managed {
			st.Action = "install"
		}
		return st
	}
	if e != nil {
		return st
	}
	st.Managed = st.Managed || cfg.Mode == Setup
	if cfg.Mode == Setup && strings.EqualFold(cfg.Client, filepath.Dir(exe)) {
		st.Mode = Setup
	}
	st.Service = cfg.Version
	st.InstalledHash = cfg.ClientHash
	st.Mismatch = st.ClientHash == "" || st.ClientHash != st.InstalledHash
	st.Status = "broken"
	if sc == nil {
		switch info.CurrentState {
		case windows.SERVICE_RUNNING:
			st.Status = "running"
		case windows.SERVICE_STOPPED:
			st.Status = "stopped"
		default:
			st.Status = "pending"
			return st
		}
	} else if !errors.Is(sc, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		st.Status = "unknown"
		return st
	}
	if st.Managed {
		return st
	}
	sid, e := SID()
	if e != nil || sid != cfg.Owner {
		return st
	}
	st.Removable = true
	for name := range payload() {
		if info, e := os.Lstat(filepath.Join(path, name)); e != nil || !info.Mode().IsRegular() {
			st.Status = "broken"
		}
	}
	cur, _ := release.Parse(model.Version)
	old, _ := release.Parse(cfg.Version)
	st.Repairable = cur == old && st.Status == "stopped" && !st.Mismatch
	switch {
	case cur.Newer(old) || cur == old && st.Mismatch:
		st.Action = "upgrade"
	case st.Status == "broken" && !old.Newer(cur):
		st.Action = "repair"
	case st.Status == "stopped":
		st.Action = "start"
	case st.Status == "running":
		st.Action = "restart"
	}
	return st
}

func (s Status) Allows(action string) bool {
	return !s.Managed && s.Mode == Portable && action != "" &&
		(action == s.Action || action == "remove" && s.Removable || action == "repair" && s.Repairable)
}

func verifyTree(dir string, s state, repair bool) error {
	items, e := os.ReadDir(dir)
	if e != nil {
		return e
	}
	expected := payload()
	for _, item := range items {
		name := item.Name()
		if item.IsDir() || item.Type()&os.ModeSymlink != 0 {
			return ErrUnsafe
		}
		if name == stateFile {
			continue
		}
		if _, ok := expected[name]; !ok {
			return ErrUnsafe
		}
		delete(expected, name)
		if !repair {
			f, e := VerifyFile(filepath.Join(dir, name), s.Hashes[name])
			if e != nil {
				return e
			}
			f.Close()
		}
	}
	if !repair && len(expected) > 0 {
		return ErrUnsafe
	}
	return nil
}

func stageApp(dir, source string, s state) error {
	if e := privateDir(dir, appACL); e != nil {
		return e
	}
	for name, hash := range s.Hashes {
		if len(hash) != 64 {
			return ErrUnsafe
		}
		if e := copyFile(filepath.Join(source, name), filepath.Join(dir, name), 512<<20, ""); e != nil {
			return e
		}
	}
	b, e := json.Marshal(s)
	if e != nil {
		return e
	}
	if e = writeNew(filepath.Join(dir, stateFile), b); e != nil {
		return e
	}
	if e = sealFiles(dir); e != nil {
		return e
	}
	return verifyTree(dir, s, false)
}
func clientDir(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsAny(path[2:], ":\"") || strings.HasPrefix(path, `\\`) || filepath.Dir(path) == path || !filepath.IsLocal(path[3:]) {
		return ErrUnsafe
	}
	// A user may select several new path components in the folder picker.
	// Only create them below a protected local ancestor.
	base := filepath.Dir(path)
	var missing []string
	for {
		if _, e := os.Lstat(base); !errors.Is(e, os.ErrNotExist) || filepath.Dir(base) == base {
			break
		}
		missing = append(missing, base)
		base = filepath.Dir(base)
	}
	if e := ancestors(base); e != nil {
		return e
	}
	for i := len(missing) - 1; i >= 0; i-- {
		if e := privateDir(missing[i], appACL); e != nil {
			return e
		}
	}
	if e := privateDir(path, appACL); e != nil && !errors.Is(e, windows.ERROR_ALREADY_EXISTS) {
		return e
	}
	if e := protected(path, "", writeMask); e != nil {
		return e
	}
	files, e := os.ReadDir(path)
	if e != nil {
		return e
	}
	if len(files) > 0 && !installedClient(path) {
		return ErrUnsafe
	}
	return nil
}
