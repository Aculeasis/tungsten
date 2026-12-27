package dialogs

import (
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	coCreateInstance    = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")
	clsidFileOpenDialog = windows.GUID{Data1: 0xdc1c5a9c, Data2: 0xe88a, Data3: 0x4dde, Data4: [8]byte{0xa5, 0xa1, 0x60, 0xf8, 0x2a, 0x20, 0xae, 0xf7}}
	iidFileOpenDialog   = windows.GUID{Data1: 0xd57c7288, Data2: 0xd4ad, Data3: 0x4768, Data4: [8]byte{0xbe, 0x02, 0x9d, 0x96, 0x95, 0x32, 0xd9, 0x60}}
)

const (
	clsctxInprocServer = 1
	fosNoChangeDir     = 0x8
	fosPickFolders     = 0x20
	fosForceFileSystem = 0x40
	fosPathMustExist   = 0x800
	sigdnFileSysPath   = 0x80058000
	hrCancelled        = 0x80070000 | uint32(windows.ERROR_CANCELLED)
)

// IFileOpenDialog and IShellItem vtable slots from ShObjIdl_core.h.
type fileOpenDialog struct{ table *[29]uintptr }
type shellItem struct{ table *[8]uintptr }

const (
	release        = 2
	show           = 3
	setOptions     = 9
	getOptions     = 10
	setTitle       = 17
	getResult      = 20
	getDisplayName = 5 // IShellItem
)

//go:uintptrescapes
func (d *fileOpenDialog) call(slot int, arg uintptr) error {
	hr, _, _ := syscall.SyscallN(d.table[slot], uintptr(unsafe.Pointer(d)), arg)
	if int32(hr) < 0 {
		return syscall.Errno(uint32(hr))
	}
	return nil
}

func (d *fileOpenDialog) release() {
	syscall.SyscallN(d.table[release], uintptr(unsafe.Pointer(d)))
}

func newFolderDialog(title string) (*fileOpenDialog, error) {
	var d *fileOpenDialog
	hr, _, _ := coCreateInstance.Call(uintptr(unsafe.Pointer(&clsidFileOpenDialog)), 0, clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidFileOpenDialog)), uintptr(unsafe.Pointer(&d)))
	if int32(hr) < 0 {
		return nil, syscall.Errno(uint32(hr))
	}
	var flags uint32
	err := d.call(getOptions, uintptr(unsafe.Pointer(&flags)))
	if err == nil {
		flags |= fosPickFolders | fosForceFileSystem | fosPathMustExist | fosNoChangeDir
		err = d.call(setOptions, uintptr(flags))
	}
	if err == nil {
		err = d.call(setTitle, uintptr(unsafe.Pointer(&wide(title)[0])))
	}
	if err != nil {
		d.release()
		return nil, err
	}
	return d, nil
}

// The desktop bridge runs this on WebView2's COM-initialized STA.
func pickFolder(hwnd uintptr, title string) (string, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	d, err := newFolderDialog(title)
	if err != nil {
		return "", err
	}
	defer d.release()
	if err := d.call(show, hwnd); err != nil {
		if err == syscall.Errno(hrCancelled) {
			return "", nil
		}
		return "", err
	}
	var item *shellItem
	if err := d.call(getResult, uintptr(unsafe.Pointer(&item))); err != nil {
		return "", err
	}
	defer syscall.SyscallN(item.table[release], uintptr(unsafe.Pointer(item)))
	var path *uint16
	hr, _, _ := syscall.SyscallN(item.table[getDisplayName], uintptr(unsafe.Pointer(item)), sigdnFileSysPath, uintptr(unsafe.Pointer(&path)))
	if int32(hr) < 0 {
		return "", syscall.Errno(uint32(hr))
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(path))
	return windows.UTF16PtrToString(path), nil
}
