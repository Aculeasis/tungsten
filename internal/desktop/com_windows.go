package desktop

import (
	"golang.org/x/sys/windows"
	"runtime"
	"syscall"
	"unsafe"
)

// A small subset of the stable WebView2 COM ABI (IUnknown first). The
// edge wrapper does not implement these callbacks. Importing the complete
// generated webview2 package registers unrelated callbacks with Go strings
// by value, which syscall.NewCallback cannot represent on Windows amd64.
type webCOM struct{ table *[64]uintptr }

const (
	createController       = 3 // ICoreWebView2Environment
	addNavigationStarting  = 7 // ICoreWebView2
	addPermissionRequested = 23
	addProcessFailed       = 25
	addWebMessageReceived  = 34
	addNewWindowRequested  = 44
	capturePreview         = 30
	putBounds              = 6  // ICoreWebView2Controller
	closeController        = 24 // ICoreWebView2Controller
	putPermissionState     = 7  // ICoreWebView2PermissionRequestedEventArgs
	getURI                 = 3  // ICoreWebView2NavigationStartingEventArgs
	cancelNavigation       = 8
	handleNewWindow        = 6 // ICoreWebView2NewWindowRequestedEventArgs
)

//go:uintptrescapes
func (c *webCOM) call(slot int, args ...uintptr) error {
	hr, _, _ := syscall.SyscallN(c.table[slot], append([]uintptr{uintptr(unsafe.Pointer(c))}, args...)...)
	runtime.KeepAlive(c)
	if int32(hr) < 0 {
		return syscall.Errno(hr)
	}
	return nil
}
func (c *webCOM) Release() { syscall.SyscallN(c.table[2], uintptr(unsafe.Pointer(c))) }
func (c *webCOM) uri() (string, error) {
	var address *uint16
	if e := c.call(getURI, uintptr(unsafe.Pointer(&address))); e != nil {
		return "", e
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(address))
	return windows.UTF16PtrToString(address), nil
}

type webEvent struct {
	table    *[4]uintptr
	start    func(*webCOM)
	complete func(uintptr) uintptr
	created  func(uintptr, *webCOM)
	token    int64
}

func queryEvent(self *webEvent, iid *windows.GUID, dst *uintptr) uintptr {
	if dst == nil || iid == nil {
		return 0x80004003
	}
	*dst = 0
	if *iid != (windows.GUID{Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}) {
		return 0x80004002
	}
	*dst = uintptr(unsafe.Pointer(self))
	return 0
}

// The parent window owns both handlers until the controller is closed.
var eventTable = [4]uintptr{
	syscall.NewCallback(queryEvent),
	syscall.NewCallback(func(*webEvent) uintptr { return 1 }),
	syscall.NewCallback(func(*webEvent) uintptr { return 1 }),
	syscall.NewCallback(func(self *webEvent, _ uintptr, args *webCOM) uintptr { self.start(args); return 0 }),
}
var resultTable = [4]uintptr{
	eventTable[0], eventTable[1], eventTable[2],
	syscall.NewCallback(func(self *webEvent, code uintptr) uintptr { return self.complete(code) }),
}
var controllerTable = [4]uintptr{
	eventTable[0], eventTable[1], eventTable[2],
	syscall.NewCallback(func(self *webEvent, code uintptr, c *webCOM) uintptr { self.created(code, c); return 0 }),
}

func (c *webCOM) on(slot int, fn func(*webCOM)) (*webEvent, error) {
	h := &webEvent{table: &eventTable, start: fn}
	return h, c.call(slot, uintptr(unsafe.Pointer(h)), uintptr(unsafe.Pointer(&h.token)))
}
