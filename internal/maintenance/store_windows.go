package maintenance

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"

	"golang.org/x/sys/windows"
	"tungsten/internal/instance"
	"tungsten/internal/storage"
)

const ownerFile = "install-owner.json"

type ownerRecord struct {
	Schema int    `json:"schema"`
	Owner  string `json:"owner"`
}

func offlineACL(sid string) string {
	return "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;" + sid + ")"
}

func DataDir() (string, error) {
	d, e := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if e != nil {
		return "", e
	}
	return filepath.Join(d, instance.Name), nil
}

// ServiceStore rejects a user-writable store even if startup follows an
// interrupted removal. The private directory prevents subsequent replacement.
func ServiceStore(dir string) bool {
	if protected(dir, "", privateMask) != nil {
		return false
	}
	files, e := os.ReadDir(dir)
	if e != nil {
		return false
	}
	for _, item := range files {
		if !storeFile.MatchString(item.Name()) || item.IsDir() {
			return false
		}
		f, e := pin(filepath.Join(dir, item.Name()), false)
		if e != nil {
			return false
		}
		e = checkACL(f, "", privateMask)
		f.Close()
		if e != nil {
			return false
		}
	}
	return true
}

func createRecord(path, sid string) error {
	b, _ := json.Marshal(ownerRecord{1, sid})
	return writeNew(filepath.Join(path, ownerFile), b)
}

func verifyOwner(dir, sid string) error {
	b, e := readSmall(filepath.Join(dir, ownerFile))
	var r ownerRecord
	if e != nil || json.Unmarshal(b, &r) != nil || r.Schema != 1 || r.Owner != sid {
		return ErrOwner
	}
	return nil
}

// OpenOffline is for the unprivileged editor only. Keep the directory
// pinned while using it. The installer cannot swap out a live workspace.
func OpenOffline() (string, *os.File, error) {
	name, _ := windows.UTF16PtrFromString(instance.InstallerMutex)
	mutex, e := windows.OpenMutex(windows.SYNCHRONIZE, false, name)
	if mutex != 0 {
		windows.CloseHandle(mutex)
	}
	if !errors.Is(e, windows.ERROR_FILE_NOT_FOUND) {
		return "", nil, ErrUnsafe
	}
	dir, e := DataDir()
	if e != nil {
		return "", nil, e
	}
	sid, e := SID()
	if e != nil || !validOwner(sid) {
		return "", nil, ErrOwner
	}
	if e = privateDir(dir, offlineACL(sid)); e == nil {
		if e = createRecord(dir, sid); e != nil {
			return "", nil, e
		}
	} else if !errors.Is(e, windows.ERROR_ALREADY_EXISTS) && !errors.Is(e, windows.ERROR_ACCESS_DENIED) {
		return "", nil, e
	}
	lock, e := pin(dir, true)
	if e != nil {
		return "", nil, e
	}
	if e = checkACL(lock, sid, privateMask); e == nil {
		e = verifyOwner(dir, sid)
	}
	if e != nil {
		lock.Close()
		return "", nil, e
	}
	return dir, lock, nil
}

var storeFile = regexp.MustCompile(`^(?:index\.json|install-owner\.json|p-[0-9a-f]{32}\.(?:conf|yaml|dapi)|i-[0-9a-f]{32}\.tmp)$`)

// Never grant SYSTEM's trust to an editor's files by changing their ACL in
// place. Recreate only recognized files with fresh handles in private staging,
// validate the copy, and discard script approvals at the privilege boundary.
func stageStore(dir, stage, sid string, offline bool) error {
	if e := privateDir(stage, dataACL); e != nil {
		return e
	}
	lock, e := pin(dir, true)
	if errors.Is(e, os.ErrNotExist) && !offline {
		if e = createRecord(stage, sid); e != nil {
			return e
		}
		return sealFiles(stage)
	}
	if e != nil {
		return e
	}
	defer lock.Close()
	user := sid
	if offline {
		user = ""
	}
	if e = checkACL(lock, user, privateMask); e != nil {
		return e
	}
	if e = verifyOwner(dir, sid); e != nil {
		return e
	}
	list, e := os.ReadDir(dir)
	if e != nil {
		return e
	}
	if len(list) > 4096 {
		return ErrUnsafe
	}
	for _, f := range list {
		name := f.Name()
		if !storeFile.MatchString(name) || f.IsDir() {
			return ErrUnsafe
		}
		if name == ownerFile || filepath.Ext(name) == ".tmp" {
			continue
		}
		limit := int64(512 << 10)
		if name == "index.json" {
			limit = 4 << 20
		}
		if e = copyFile(filepath.Join(dir, name), filepath.Join(stage, name), limit, sid); e != nil {
			return e
		}
	}
	if e = validateStore(stage); e != nil {
		return e
	}
	if e = createRecord(stage, sid); e != nil {
		return e
	}
	if e = sealFiles(stage); e != nil {
		return e
	}
	if offline {
		return grantOffline(stage, sid)
	}
	return nil
}

func validateStore(stage string) error {
	d, e := storage.Load(stage)
	if e != nil {
		return errors.New("profile verification failed")
	}
	d.Approvals = nil
	if e = storage.Save(stage, d); e != nil {
		return errors.New("cannot protect profiles")
	}
	return nil
}

func grantOffline(stage, sid string) error {
	// Apply the owner ACL only to freshly-created objects, under the private
	// directory. The directory itself is the last object made accessible.
	files, e := os.ReadDir(stage)
	if e != nil {
		return e
	}
	sd, e := windows.SecurityDescriptorFromString(offlineACL(sid))
	if e != nil {
		return e
	}
	acl, _, e := sd.DACL()
	if e != nil {
		return e
	}
	for _, f := range files {
		if e = windows.SetNamedSecurityInfo(filepath.Join(stage, f.Name()), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); e != nil {
			return e
		}
	}
	return windows.SetNamedSecurityInfo(stage, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
}
