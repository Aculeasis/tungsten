// Package desktop hosts two independent Win32 windows on a single STA.
// No embedded HTTP listener or runtime server is required.
package desktop

import (
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"tungsten/internal/instance"
)

var (
	user          = windows.NewLazySystemDLL("user32.dll")
	kernel        = windows.NewLazySystemDLL("kernel32.dll")
	gdi           = windows.NewLazySystemDLL("gdi32.dll")
	dwm           = windows.NewLazySystemDLL("dwmapi.dll")
	getMessage    = user.NewProc("GetMessageW")
	dispatch      = user.NewProc("DispatchMessageW")
	translate     = user.NewProc("TranslateMessage")
	post          = user.NewProc("PostMessageW")
	send          = user.NewProc("SendMessageW")
	defProc       = user.NewProc("DefWindowProcW")
	getRect       = user.NewProc("GetWindowRect")
	setPos        = user.NewProc("SetWindowPos")
	getDPI        = user.NewProc("GetDpiForWindow")
	getDesktopDPI = user.NewProc("GetDpiForSystem")
	getMonitor    = user.NewProc("MonitorFromWindow")
	monitorInfo   = user.NewProc("GetMonitorInfoW")
	showWindow    = user.NewProc("ShowWindow")
	setForeground = user.NewProc("SetForegroundWindow")
	isZoomed      = user.NewProc("IsZoomed")
	isIconic      = user.NewProc("IsIconic")
	isVisible     = user.NewProc("IsWindowVisible")
	moveMemory    = kernel.NewProc("RtlMoveMemory")
	proc          = syscall.NewCallback(windowProc)
)

const (
	wmMove           = 0x0003
	wmSize           = 0x0005
	wmSetFocus       = 0x0007
	wmClose          = 0x0010
	wmGetMinMaxInfo  = 0x0024
	wmDrawItem       = 0x002b
	wmMeasureItem    = 0x002c
	wmNCCalcSize     = 0x0083
	wmNCHitTest      = 0x0084
	wmDPIChanged     = 0x02e0
	wmDispatch       = 0x8001
	wmTray           = 0x8002
	wmActivateClient = 0x8003
	swHide           = 0
	swShow           = 5
	swMinimize       = 6
	swRestore        = 9
	swMaximize       = 3
)

type point struct{ X, Y int32 }
type rect struct{ Left, Top, Right, Bottom int32 }
type minMax struct{ Reserved, MaxSize, MaxPos, MinTrack, MaxTrack point }
type monitor struct {
	Size         uint32
	Bounds, Work rect
	Flags        uint32
}
type winMessage struct {
	Hwnd           uintptr
	Msg            uint32
	WParam, LParam uintptr
	Time           uint32
	Pos            point
	Private        uint32
}
type windowClass struct {
	Size, Style                   uint32
	Proc                          uintptr
	ClassExtra, WindowExtra       int32
	Instance, Icon, Cursor, Brush uintptr
	Menu, Name                    *uint16
	SmallIcon                     uintptr
}

func wide(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }
func readWin[T any](addr uintptr) (value T) {
	moveMemory.Call(uintptr(unsafe.Pointer(&value)), addr, unsafe.Sizeof(value))
	runtime.KeepAlive(&value)
	return
}
func writeWin[T any](addr uintptr, value T) {
	moveMemory.Call(addr, uintptr(unsafe.Pointer(&value)), unsafe.Sizeof(value))
	runtime.KeepAlive(&value)
}
func nativeDialog(hwnd uintptr, text string, flags uint32) int32 {
	result, _ := windows.MessageBox(windows.HWND(hwnd), wide(text), wide(instance.Name), flags)
	return result
}
func Alert(text string) { nativeDialog(0, text, 0x10) }

func (a *Application) register() error {
	var instance windows.Handle
	if err := windows.GetModuleHandleEx(2, nil, &instance); err != nil {
		return err
	}
	a.instance = uintptr(instance)
	cursor, _, _ := user.NewProc("LoadCursorW").Call(0, 32512)
	a.brush, _, _ = gdi.NewProc("CreateSolidBrush").Call(0x232322)
	wc := windowClass{Proc: proc, Instance: a.instance, Icon: a.icon, SmallIcon: a.icon, Cursor: cursor, Brush: a.brush, Name: wide(a.class)}
	wc.Size = uint32(unsafe.Sizeof(wc))
	atom, _, e := user.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&wc)))
	runtime.KeepAlive(wc)
	if atom == 0 {
		return e
	}
	name := wide("TaskbarCreated")
	a.taskbarMsg, _, _ = user.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(name)))
	runtime.KeepAlive(name)
	return nil
}
func workArea(hwnd uintptr) monitor {
	var info monitor
	info.Size = uint32(unsafe.Sizeof(info))
	h, _, _ := getMonitor.Call(hwnd, 2)
	ok, _, _ := monitorInfo.Call(h, uintptr(unsafe.Pointer(&info)))
	if ok == 0 {
		info.Work = rect{0, 0, 1280, 720}
		info.Bounds = info.Work
	}
	return info
}
func px(n int32, dpi uintptr) int32 { return (n*int32(dpi) + 48) / 96 }
func sizeFor(kind string, dpi uintptr, work rect) point {
	width := int32(390)
	if kind == "settings" {
		width = 800
	}
	return point{min(px(width, dpi), work.Right-work.Left), min(px(610, dpi), work.Bottom-work.Top)}
}

// Use the panel's actual pixel height. Keep it in place if either side fits,
// otherwise move it just enough to make room on the wider side.
func adjacentWindows(panel, work rect, dpi uintptr) (rect, rect) {
	pw := min(panel.Right-panel.Left, work.Right-work.Left)
	ph := min(panel.Bottom-panel.Top, work.Bottom-work.Top)
	y := max(work.Top, min(panel.Top, work.Bottom-ph))
	room := work.Right - work.Left - pw
	width := sizeFor("settings", dpi, work).X
	if room > 0 {
		width = min(width, room)
	}
	gap := min(px(8, dpi), max(0, room-width))
	left, right := panel.Left-work.Left, work.Right-panel.Right
	var x, sx int32
	if right >= width+gap || right >= left {
		x = max(work.Left, min(panel.Left, work.Right-pw-width-gap))
		sx = min(x+pw+gap, work.Right-width)
	} else {
		x = min(work.Right-pw, max(panel.Left, work.Left+width+gap))
		sx = max(work.Left, x-width-gap)
	}
	return rect{x, y, x + pw, y + ph}, rect{sx, y, sx + width, y + ph}
}

func (w *window) bounds() rect {
	var r rect
	getRect.Call(w.hwnd, uintptr(unsafe.Pointer(&r)))
	return r
}

func (w *window) setBounds(r rect) {
	setPos.Call(w.hwnd, 0, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top), 0x14)
}

func (a *Application) showSettings() {
	w := a.preferences
	if a.main.visible && !a.main.minimized {
		// Restoring a minimized window can leave it maximized.
		if iconic, _, _ := isIconic.Call(w.hwnd); iconic != 0 {
			showWindow.Call(w.hwnd, swRestore)
		}
		if zoomed, _, _ := isZoomed.Call(w.hwnd); zoomed != 0 {
			showWindow.Call(w.hwnd, swRestore)
		}
		dpi, _, _ := getDPI.Call(a.main.hwnd)
		current := a.main.bounds()
		if dpi != 0 && current.Right > current.Left && current.Bottom > current.Top {
			panel, prefs := adjacentWindows(current, workArea(a.main.hwnd).Work, dpi)
			if current != panel {
				a.main.setBounds(panel)
			}
			w.setBounds(prefs)
			// A move from another monitor can first apply WM_DPICHANGED's
			// suggested bounds and the previous monitor's tracking limits.
			if w.bounds() != prefs {
				w.setBounds(prefs)
			}
		}
	}
	w.show()
}

func (a *Application) create(kind string) (*window, error) {
	w := &window{app: a, kind: kind}
	style := uintptr(0x80000000 | 0x00080000 | 0x00020000 | 0x02000000)
	title := a.title
	var near uintptr
	if kind == "settings" {
		style |= 0x00010000 | 0x00040000
		title += " — Preferences"
		near = a.main.hwnd
	}
	area := workArea(near).Work
	dpi, _, _ := getDesktopDPI.Call()
	if near != 0 {
		dpi, _, _ = getDPI.Call(near)
	}
	if dpi == 0 {
		dpi = 96
	}
	size := sizeFor(kind, dpi, area)
	x, y := (area.Left+area.Right-size.X)/2, (area.Top+area.Bottom-size.Y)/2
	classname, name := wide(a.class), wide(title)
	h, _, e := user.NewProc("CreateWindowExW").Call(0x40000, uintptr(unsafe.Pointer(classname)), uintptr(unsafe.Pointer(name)), style, uintptr(x), uintptr(y), uintptr(size.X), uintptr(size.Y), 0, 0, a.instance, 0)
	runtime.KeepAlive(classname)
	runtime.KeepAlive(name)
	if h == 0 {
		return nil, e
	}
	w.hwnd = h
	a.windows[h] = w
	// Use the entire client area and the Windows 11 corner treatment.
	corner := uint32(2)
	dwm.NewProc("DwmSetWindowAttribute").Call(h, 33, uintptr(unsafe.Pointer(&corner)), 4)
	setPos.Call(h, 0, 0, 0, 0, 0, 0x37)
	return w, nil
}
func (w *window) limits(addr uintptr) {
	if addr == 0 {
		return
	}
	dpi, _, _ := getDPI.Call(w.hwnd)
	mi := workArea(w.hwnd)
	mm := readWin[minMax](addr)
	mm.MinTrack = sizeFor(w.kind, dpi, mi.Work)
	mm.MaxPos = point{mi.Work.Left - mi.Bounds.Left, mi.Work.Top - mi.Bounds.Top}
	mm.MaxSize = point{mi.Work.Right - mi.Work.Left, mi.Work.Bottom - mi.Work.Top}
	if w.kind == "main" {
		mm.MaxTrack = mm.MinTrack
	} else if room := mm.MaxSize.X - sizeFor("main", dpi, mi.Work).X; room > 0 {
		mm.MinTrack.X = min(mm.MinTrack.X, room)
	}
	writeWin(addr, mm)
}
func (w *window) hitTest(lparam uintptr) uintptr {
	if w.kind != "settings" {
		return 1
	}
	if v, _, _ := isZoomed.Call(w.hwnd); v != 0 {
		return 1
	}
	r := w.bounds()
	x, y := int32(int16(lparam)), int32(int16(lparam>>16))
	const border = 5
	left, right := x-r.Left < border, r.Right-x <= border
	top, bottom := y-r.Top < border, r.Bottom-y <= border
	switch {
	case top && left:
		return 13
	case top && right:
		return 14
	case bottom && left:
		return 16
	case bottom && right:
		return 17
	case top:
		return 12
	case bottom:
		return 15
	case left:
		return 10
	case right:
		return 11
	}
	return 1
}
func (w *window) show() {
	w.visible = true
	if !w.ready {
		if w.token == "" {
			w.embed()
		}
		return
	}
	if w.app.cfg.Check != nil {
		if w.browser != nil {
			_ = w.browser.PutIsVisible(true)
		}
		return
	}
	iconic, _, _ := isIconic.Call(w.hwnd)
	mode := uintptr(swShow)
	if iconic != 0 {
		mode = swRestore
	}
	showWindow.Call(w.hwnd, mode)
	if w.browser != nil {
		_ = w.browser.PutIsVisible(true)
		_ = w.browser.MoveFocus(0)
	}
	setForeground.Call(w.hwnd)
}
func (w *window) hide() {
	// Exit can be waiting on a dialog in Preferences, including a report
	// that arrives after the user closes the main panel.
	if w == w.app.preferences && w.app.response != nil {
		return
	}
	if !w.visible {
		return
	}
	w.visible = false
	if w.browser != nil {
		_ = w.browser.PutIsVisible(false)
	}
	showWindow.Call(w.hwnd, swHide)
	if w.token != "" {
		w.hideID++
		w.event("release", []byte(strconv.FormatUint(w.hideID, 10)))
	}
}

// A close acknowledgement may arrive after a quick reopen, another hide,
// or the start of exit confirmation. Only retire the matching hidden page.
func (w *window) release(token string, id uint64) {
	a := w.app
	if w.visible || !w.ready || w.token != token || id != w.hideID {
		return
	}
	if w == a.preferences {
		if a.response != nil || a.exitApproved {
			return
		}
		a.preferences = nil
		delete(a.windows, w.hwnd)
		w.dispose()
	} else {
		w.unload()
	}
}

func dragCode(kind, action string) uintptr {
	if action == "move" {
		return 2 // HTCAPTION
	}
	if kind == "settings" {
		if value, ok := strings.CutPrefix(action, "resize-"); ok {
			if code, err := strconv.Atoi(value); err == nil && code >= 10 && code <= 17 {
				return uintptr(code)
			}
		}
	}
	return 0
}
func (w *window) drag(hit uintptr) {
	// WebView2 owns the child HWND under the pointer. Forward only
	// caption/edge gestures, while the initiating button is still down.
	if down, _, _ := user.NewProc("GetAsyncKeyState").Call(1); down&0x8000 == 0 {
		return
	}
	if zoomed, _, _ := isZoomed.Call(w.hwnd); hit != 2 && zoomed != 0 {
		return
	}
	var cursor point
	if ok, _, _ := user.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&cursor))); ok == 0 {
		return
	}
	user.NewProc("ReleaseCapture").Call()
	pos := uintptr(uint16(cursor.X)) | uintptr(uint16(cursor.Y))<<16
	send.Call(w.hwnd, 0x00a1, hit, pos)
}

func (w *window) action(action string) error {
	switch action {
	case "close", "hide":
		w.hide()
		if w == w.app.main && w.app.preferences != nil {
			w.app.preferences.hide()
		}
	case "show":
		w.show()
	case "minimize":
		showWindow.Call(w.hwnd, swMinimize)
	case "maximize":
		if w.kind != "settings" {
			return nil
		}
		if z, _, _ := isZoomed.Call(w.hwnd); z != 0 {
			showWindow.Call(w.hwnd, swRestore)
		} else {
			showWindow.Call(w.hwnd, swMaximize)
		}
	default:
		if code := dragCode(w.kind, action); code != 0 {
			w.drag(code)
		} else {
			return errCommand
		}
	}
	return nil
}

func windowProc(hwnd, msg, wp, lp uintptr) uintptr {
	a := activeApp
	if a != nil {
		if w := a.windows[hwnd]; w != nil {
			switch msg {
			case wmDispatch:
				a.drain()
				return 0
			case wmActivateClient:
				a.launchDone.Store(true)
				w.show()
				return 0
			case wmMeasureItem:
				if w == a.main && a.tray != nil && wp == 0 && a.tray.MeasureItem(lp) {
					return 1
				}
			case wmDrawItem:
				if w == a.main && a.tray != nil && wp == 0 && a.tray.DrawItem(lp) {
					return 1
				}
			case wmTray:
				if lp == 0x0202 || lp == 0x0203 {
					a.launchDone.Store(true)
					w.show()
				}
				if lp == 0x0205 && a.tray != nil {
					a.trayAction(a.tray.Menu())
				}
				return 0
			case wmClose:
				if w.ready {
					w.event("close", nil)
				} else if w == a.main {
					a.trayAction("quit", "")
				} else {
					w.hide()
				}
				return 0
			case wmNCCalcSize:
				return 0
			case wmGetMinMaxInfo:
				w.limits(lp)
				return 0
			case wmNCHitTest:
				return w.hitTest(lp)
			case wmDPIChanged:
				if lp != 0 {
					w.setBounds(readWin[rect](lp))
				}
				return 0
			case wmMove:
				if w.browser != nil {
					_ = w.browser.NotifyParentWindowPositionChanged()
				}
			case wmSize:
				if w.browser != nil {
					if wp == 1 {
						_ = w.browser.PutIsVisible(false)
						w.minimized = true
					} else {
						if w.kind == "settings" && w.ready && w.zoomed != (wp == 2) {
							w.zoomed = wp == 2
							w.eval("document.getElementById('wt-edges').hidden=" + strconv.FormatBool(w.zoomed))
						}
						w.resize()
						if w.visible && w.minimized {
							_ = w.browser.PutIsVisible(true)
						}
						w.minimized = false
					}
				}
				return 0
			case wmSetFocus:
				if w.browser != nil && w.visible {
					_ = w.browser.MoveFocus(0)
				}
				return 0
			default:
				if msg != 0 && msg == a.taskbarMsg && w == a.main && a.tray != nil {
					_ = a.tray.Restore()
					return 0
				}
			}
		}
	}
	v, _, _ := defProc.Call(hwnd, msg, wp, lp)
	return v
}
func runMessages() error {
	var msg winMessage
	for {
		r, _, err := getMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) == -1 {
			return err
		}
		if r == 0 {
			return nil
		}
		translate.Call(uintptr(unsafe.Pointer(&msg)))
		dispatch.Call(uintptr(unsafe.Pointer(&msg)))
	}
}
