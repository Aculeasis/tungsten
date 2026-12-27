package tray

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
	"tungsten/internal/instance"
	"tungsten/internal/model"
)

var (
	shell32          = windows.NewLazySystemDLL("shell32.dll")
	shellNotify      = shell32.NewProc("Shell_NotifyIconW")
	user32           = windows.NewLazySystemDLL("user32.dll")
	createMenu       = user32.NewProc("CreatePopupMenu")
	insertMenuItem   = user32.NewProc("InsertMenuItemW")
	destroyMenu      = user32.NewProc("DestroyMenu")
	trackMenu        = user32.NewProc("TrackPopupMenuEx")
	cursorPos        = user32.NewProc("GetCursorPos")
	foregroundWindow = user32.NewProc("SetForegroundWindow")
	postMessage      = user32.NewProc("PostMessageW")
	destroyIcon      = user32.NewProc("DestroyIcon")
	userLanguage     = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetUserDefaultUILanguage")
)

const (
	nimAdd     = 0
	nimModify  = 1
	nimDelete  = 2
	nifMessage = 1
	nifIcon    = 2
	nifTip     = 4
	nifInfo    = 0x10
)

// notifyIconData is NOTIFYICONDATAW, including the modern Windows fields.
type notifyIconData struct {
	Size                uint32
	Window              uintptr
	ID, Flags, Callback uint32
	Icon                uintptr
	Tip                 [128]uint16
	State, StateMask    uint32
	Info                [256]uint16
	Timeout             uint32
	InfoTitle           [64]uint16
	InfoFlags           uint32
	GUID                windows.GUID
	BalloonIcon         uintptr
}

func putWide(dst []uint16, text string) {
	u := windows.StringToUTF16(text)
	if len(u) > len(dst) {
		u = u[:len(dst)]
		u[len(u)-1] = 0
		// Avoid leaving half of a surrogate pair at the end.
		if len(u) > 1 && u[len(u)-2] >= 0xd800 && u[len(u)-2] <= 0xdbff {
			u[len(u)-2] = 0
		}
	}
	copy(dst, u)
}

// Tray owns the notification icon registration. The caller owns the HICON.
type Tray struct {
	hwnd, icon     uintptr
	callback       uint32
	systemLang     uint16
	mu             sync.RWMutex
	current        snapshot
	popup          *popupMenu // UI thread only, for the duration of TrackPopupMenuEx
	nativeMu       sync.Mutex
	updates        chan struct{}
	done, finished chan struct{}
	closeOnce      sync.Once
}

func (t *Tray) data(s snapshot) notifyIconData {
	n := notifyIconData{Window: t.hwnd, ID: 1, Flags: nifMessage | nifIcon | nifTip, Callback: t.callback, Icon: t.icon}
	n.Size = uint32(unsafe.Sizeof(n))
	putWide(n.Tip[:], tooltip(s))
	return n
}

func notifyShell(op uintptr, n *notifyIconData) error {
	ok, _, err := shellNotify.Call(op, uintptr(unsafe.Pointer(n)))
	if ok == 0 {
		if err == nil || errors.Is(err, windows.ERROR_SUCCESS) {
			return errors.New("Shell_NotifyIconW: операция не выполнена")
		}
		return fmt.Errorf("Shell_NotifyIconW: %w", err)
	}
	return nil
}

// New registers a legacy notification icon. Its callback sends the raw
// WM_LBUTTONUP and WM_RBUTTONUP messages in LPARAM.
func New(hwnd, icon uintptr, callback uint32) (*Tray, error) {
	if hwnd == 0 || icon == 0 || callback < 0x400 {
		return nil, errors.New("Недопустимые параметры трея")
	}
	lang, _, _ := userLanguage.Call()
	t := &Tray{hwnd: hwnd, icon: icon, callback: callback, systemLang: uint16(lang),
		updates: make(chan struct{}, 1), done: make(chan struct{}), finished: make(chan struct{})}
	t.current.language = languageFor("auto", t.systemLang)
	t.current.theme = model.DefaultSettings().Theme
	n := t.data(t.current)
	if err := notifyShell(nimAdd, &n); err != nil {
		return nil, err
	}
	go t.run()
	return t, nil
}

func (t *Tray) snapshot() snapshot {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.current // immutable after publication
}

// Update coalesces snapshots and never waits for the shell or UI.
func (t *Tray) Update(st model.State) {
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.current.matches(st, t.systemLang) {
		t.mu.Unlock()
		return
	}
	t.current = summarize(st, t.systemLang)
	t.mu.Unlock()
	select {
	case <-t.done:
	case t.updates <- struct{}{}:
	default:
	}
}

func (t *Tray) run() {
	defer close(t.finished)
	var previous snapshot
	initialized := false
	for {
		select {
		case <-t.done:
			return
		case <-t.updates:
			s := t.snapshot()
			message := notification(previous, s, initialized)
			if !initialized || tooltip(previous) != tooltip(s) || message != "" {
				n := t.data(s)
				n.Flags = nifTip
				if message != "" {
					n.Flags |= nifInfo
					putWide(n.Info[:], message)
					putWide(n.InfoTitle[:], instance.Name)
					n.InfoFlags = 1 // NIIF_INFO
				}
				t.nativeMu.Lock()
				select {
				case <-t.done:
				default:
					_ = notifyShell(nimModify, &n)
				}
				t.nativeMu.Unlock()
			}
			previous, initialized = s, true
		}
	}
}

func (t *Tray) Notify(message string) {
	n := t.data(t.snapshot())
	n.Flags = nifInfo
	n.InfoFlags = 1
	putWide(n.InfoTitle[:], instance.Name)
	putWide(n.Info[:], message)
	t.nativeMu.Lock()
	defer t.nativeMu.Unlock()
	select {
	case <-t.done:
	default:
		_ = notifyShell(nimModify, &n)
	}
}

// Restore registers the icon again after the shell broadcasts TaskbarCreated.
func (t *Tray) Restore() error {
	if t == nil {
		return errors.New("Трей не создан")
	}
	t.nativeMu.Lock()
	defer t.nativeMu.Unlock()
	select {
	case <-t.done:
		return errors.New("Трей закрыт")
	default:
	}
	n := t.data(t.snapshot())
	return notifyShell(nimAdd, &n)
}

// Close removes the shell registration. It is safe to call more than once.
func (t *Tray) Close() {
	if t == nil {
		return
	}
	t.closeOnce.Do(func() {
		close(t.done)
		<-t.finished
		t.nativeMu.Lock()
		n := t.data(t.snapshot())
		_ = notifyShell(nimDelete, &n)
		t.nativeMu.Unlock()
	})
}

// Menu displays the native popup menu on the calling UI thread. It returns
// an empty action on cancellation or when the menu cannot be shown.
func (t *Tray) Menu() (action, id string) {
	if t == nil {
		return "", ""
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	select {
	case <-t.done:
		return "", ""
	default:
	}
	if t.popup != nil {
		return "", ""
	}
	var point struct{ X, Y int32 }
	ok, _, _ := cursorPos.Call(uintptr(unsafe.Pointer(&point)))
	if ok == 0 {
		return "", ""
	}
	s := t.snapshot()
	popup := newPopup(menuItems(s), menuDPI(point.X, point.Y), s.theme, highContrast())
	if popup == nil {
		return "", ""
	}
	t.popup = popup
	defer func() { t.popup = nil; popup.close() }()
	foregroundWindow.Call(t.hwnd)
	// TPM_RETURNCMD | TPM_NONOTIFY | TPM_RIGHTBUTTON
	cmd, _, _ := trackMenu.Call(popup.handle, 0x100|0x80|2, uintptr(point.X), uintptr(point.Y), t.hwnd, 0)
	postMessage.Call(t.hwnd, 0, 0, 0) // WM_NULL dismisses the shell menu cleanly
	if cmd == 0 || cmd > uintptr(len(popup.items)) {
		return "", ""
	}
	item := popup.items[cmd-1]
	if item.disabled || item.separator {
		return "", ""
	}
	return item.action, item.id
}

// DestroyIcon releases an icon returned by NewIcon.
func DestroyIcon(icon uintptr) {
	if icon != 0 {
		destroyIcon.Call(icon)
	}
}
