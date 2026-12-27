// Package maintenance owns the Windows installation boundary. Only Run,
// called by the elevated maintenance executable, changes the service.
package maintenance

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	appACL    = "O:BAG:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU)"
	dataACL   = "O:BAG:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	system    = "S-1-5-18"
	admins    = "S-1-5-32-544"
	installer = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"
)

var ErrUnsafe = errors.New("unsafe path, permissions or package")
var ErrOwner = errors.New("profile store belongs to another Windows account")

func SID() (string, error) {
	u, e := windows.GetCurrentProcessToken().GetTokenUser()
	if e != nil {
		return "", e
	}
	return u.User.Sid.String(), nil
}
func validOwner(s string) bool {
	id, e := windows.StringToSid(s)
	return e == nil && id.IsValid() && id.String() == s && (strings.HasPrefix(s, "S-1-5-21-") || strings.HasPrefix(s, "S-1-12-1-"))
}
func privateDir(path, sddl string) error {
	sd, e := windows.SecurityDescriptorFromString(sddl)
	if e != nil {
		return e
	}
	name, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return e
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	return windows.CreateDirectory(name, &sa)
}

// UAC may have used credentials other than the profile owner's. Normalize
// the owner of freshly created staging files before allowing any user access.
func sealFiles(dir string) error {
	admin, e := windows.StringToSid(admins)
	if e != nil {
		return e
	}
	entries, e := os.ReadDir(dir)
	if e != nil {
		return e
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			return ErrUnsafe
		}
		if e = windows.SetNamedSecurityInfo(filepath.Join(dir, entry.Name()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, admin, nil, nil, nil); e != nil {
			return e
		}
	}
	return nil
}

// Pin the object itself without allowing deletion or following a junction.
// A file is opened without sharing for write, including during UAC.
func pin(path string, dir bool) (*os.File, error) {
	name, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return nil, e
	}
	flags := uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT)
	share := uint32(windows.FILE_SHARE_READ)
	if dir {
		flags |= windows.FILE_FLAG_BACKUP_SEMANTICS
		share |= windows.FILE_SHARE_WRITE
	}
	h, e := windows.CreateFile(name, windows.GENERIC_READ, share, nil, windows.OPEN_EXISTING, flags, 0)
	if e != nil {
		return nil, e
	}
	var i windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &i) != nil || i.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		(i.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != dir || !dir && i.NumberOfLinks != 1 {
		windows.CloseHandle(h)
		return nil, ErrUnsafe
	}
	return os.NewFile(uintptr(h), path), nil
}

func checkACL(f *os.File, user string, mask uint32) error {
	sd, e := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if e != nil {
		return e
	}
	owner, _, e := sd.Owner()
	if e != nil || owner == nil {
		return ErrUnsafe
	}
	trusted := func(s string) bool { return s == system || s == admins || s == installer || user != "" && s == user }
	if !trusted(owner.String()) {
		return ErrOwner
	}
	acl, _, e := sd.DACL()
	if e != nil || acl == nil {
		return ErrUnsafe
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var a *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &a) != nil {
			return ErrUnsafe
		}
		if a.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		if a.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return ErrUnsafe
		}
		if mask == parentMask && a.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			continue
		}
		if uint32(a.Mask)&mask != 0 && !trusted((*windows.SID)(unsafe.Pointer(&a.SidStart)).String()) {
			return ErrUnsafe
		}
	}
	return nil
}

const (
	parentMask  = 0xd0040 // delete child, delete, change ACL/owner
	writeMask   = 0xd0156
	privateMask = 0xffffffff
)

func protected(path, user string, mask uint32) error {
	f, e := pin(path, true)
	if e != nil {
		return e
	}
	defer f.Close()
	return checkACL(f, user, mask)
}
func ancestors(path string) error {
	if !filepath.IsAbs(path) || strings.HasPrefix(path, `\\`) {
		return ErrUnsafe
	}
	drive, _ := windows.UTF16PtrFromString(filepath.VolumeName(path) + `\`)
	if windows.GetDriveType(drive) != windows.DRIVE_FIXED {
		return ErrUnsafe
	}
	for p := path; ; p = filepath.Dir(p) {
		if e := protected(p, "", parentMask); e != nil {
			return e
		}
		if p == filepath.Dir(p) {
			return nil
		}
	}
}

// VerifyFile returns a read lock. The caller must keep it until the process
// has opened this exact file.
func VerifyFile(path, digest string) (*os.File, error) {
	f, e := pin(path, false)
	if e != nil {
		return nil, e
	}
	h := sha256.New()
	if _, e = io.Copy(h, io.LimitReader(f, 513<<20)); e != nil || hex.EncodeToString(h.Sum(nil)) != digest {
		f.Close()
		return nil, ErrUnsafe
	}
	return f, nil
}

// Hold every directory component until Windows has opened the verified
// executable. A file lock by itself cannot prevent replacing a parent.
func LockExecutable(path, digest string) (func(), error) {
	if !filepath.IsAbs(path) || strings.HasPrefix(path, `\\`) || path != filepath.Clean(path) {
		return nil, ErrUnsafe
	}
	var chain []string
	for p := filepath.Dir(path); ; p = filepath.Dir(p) {
		chain = append(chain, p)
		if filepath.Dir(p) == p {
			break
		}
	}
	var locks []*os.File
	unlock := func() {
		for _, f := range locks {
			f.Close()
		}
	}
	for i := len(chain) - 1; i >= 0; i-- {
		f, e := pin(chain[i], true)
		if e != nil {
			unlock()
			return nil, e
		}
		locks = append(locks, f)
	}
	f, e := VerifyFile(path, digest)
	if e != nil {
		unlock()
		return nil, e
	}
	locks = append(locks, f)
	return unlock, nil
}

func copyFile(src, dest string, limit int64, requireOwner string) error {
	f, e := pin(src, false)
	if e != nil {
		return e
	}
	defer f.Close()
	if requireOwner != "" {
		if e = checkACL(f, requireOwner, privateMask); e != nil {
			return e
		}
	}
	out, e := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	n, e := io.Copy(out, io.LimitReader(f, limit+1))
	if e == nil {
		e = out.Sync()
	}
	closeErr := out.Close()
	if n > limit {
		return ErrUnsafe
	}
	if e != nil {
		return e
	}
	return closeErr
}
