package tray

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"tungsten/internal/model"
)

var (
	monitorFromPoint = user32.NewProc("MonitorFromPoint")
	getMonitorDPI    = windows.NewLazySystemDLL("shcore.dll").NewProc("GetDpiForMonitor")
	systemParameters = user32.NewProc("SystemParametersInfoW")
	setMenuInfo      = user32.NewProc("SetMenuInfo")
	createBrush      = gdi32.NewProc("CreateSolidBrush")
	createFont       = gdi32.NewProc("CreateFontW")
	createDC         = gdi32.NewProc("CreateCompatibleDC")
	deleteDC         = gdi32.NewProc("DeleteDC")
	selectObject     = gdi32.NewProc("SelectObject")
	textExtent       = gdi32.NewProc("GetTextExtentPoint32W")
	saveDC           = gdi32.NewProc("SaveDC")
	restoreDC        = gdi32.NewProc("RestoreDC")
	stockObject      = gdi32.NewProc("GetStockObject")
	setBrushColor    = gdi32.NewProc("SetDCBrushColor")
	setTextColor     = gdi32.NewProc("SetTextColor")
	setBkMode        = gdi32.NewProc("SetBkMode")
	roundRect        = gdi32.NewProc("RoundRect")
	fillRect         = user32.NewProc("FillRect")
	drawText         = user32.NewProc("DrawTextW")
)

// The tray can be on a different monitor from the hidden owner window.
func menuDPI(x, y int32) int32 {
	point := uintptr(uint32(x)) | uintptr(uint32(y))<<32
	monitor, _, _ := monitorFromPoint.Call(point, 2) // MONITOR_DEFAULTTONEAREST
	var dx, dy uint32
	hr, _, _ := getMonitorDPI.Call(monitor, 0, uintptr(unsafe.Pointer(&dx)), uintptr(unsafe.Pointer(&dy)))
	if hr != 0 || dx == 0 {
		return 96
	}
	return int32(dx)
}

func highContrast() bool {
	var hc struct {
		size, flags uint32
		scheme      uintptr
	}
	hc.size = uint32(unsafe.Sizeof(hc))
	ok, _, _ := systemParameters.Call(0x42, uintptr(hc.size), uintptr(unsafe.Pointer(&hc)), 0) // SPI_GETHIGHCONTRAST
	return ok != 0 && hc.flags&1 != 0
}

func darkMenu(theme string) bool {
	if theme != "system" {
		return theme != "light"
	}
	// Resolve the current user's app preference at each opening.
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer key.Close()
	light, _, err := key.GetIntegerValue("AppsUseLightTheme")
	return err == nil && light == 0
}

// RGB colors follow the panel, including the profile list's status dots.
type menuColors struct {
	bg, text, muted, dim, selected, line uint32
	connected, ready, pending, failed    uint32
}

func palette(dark bool) menuColors {
	if dark {
		return menuColors{
			bg: 0x292a2a, text: 0xf1f1f1, muted: 0xc2c3c3, dim: 0x9c9e9e, selected: 0x105788, line: 0x515353,
			connected: 0x64cf69, ready: 0x56c5ff, pending: 0xffd35a, failed: 0xff7777,
		}
	}
	return menuColors{
		bg: 0xffffff, text: 0x202424, muted: 0x4a5151, dim: 0x636b6b, selected: 0xc6e7fa, line: 0xd7dada,
		connected: 0x208b33, ready: 0x0077b8, pending: 0x8a5700, failed: 0xb82020,
	}
}

func (c menuColors) dot(state string) uint32 {
	switch state {
	case "connected":
		return c.connected
	case "ready":
		return c.ready
	case "starting", "stopping":
		return c.pending
	case "error":
		return c.failed
	default:
		return c.dim
	}
}

func colorRef(rgb uint32) uintptr {
	return uintptr((rgb&255)<<16 | rgb&0xff00 | rgb>>16)
}

type menuInfo struct {
	size, mask, style, maxHeight uint32
	background                   uintptr
	helpID                       uint32
	data                         uintptr
}

type menuItemInfo struct {
	size, mask, kind, state, id       uint32
	submenu, checked, unchecked, data uintptr
	text                              *uint16
	length                            uint32
	bitmap                            uintptr
}

type menuRect struct{ left, top, right, bottom int32 }
type measureItem struct {
	control, controlID, id, width, height uint32
	data                                  uintptr
}
type drawItem struct {
	control, controlID, id, action, state uint32
	menu, dc                              uintptr
	rect                                  menuRect
	data                                  uintptr
}

// Owned by the UI thread for one invocation of the native modal menu loop.
// Only numeric indices cross the Win32 item-data boundary.
type popupMenu struct {
	handle, background, font, tagFont uintptr
	items                             []menuItem
	colors                            menuColors
	dpi, width, tagWidth              int32
}

func (p *popupMenu) px(n int32) int32 { return (n*p.dpi + 48) / 96 }

func (p *popupMenu) close() {
	destroyMenu.Call(p.handle)
	for _, h := range []uintptr{p.font, p.tagFont, p.background} {
		if h != 0 {
			deleteObject.Call(h)
		}
	}
}

func menuFont(height int32, weight uintptr) uintptr {
	face := windows.StringToUTF16Ptr("Segoe UI")
	h, _, _ := createFont.Call(uintptr(-height), 0, 0, 0, weight, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(face)))
	return h
}

func textWidth(dc uintptr, text string) int32 {
	u := windows.StringToUTF16(text)
	var sz struct{ x, y int32 }
	textExtent.Call(dc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&sz)))
	return sz.x
}

func (p *popupMenu) prepare() bool {
	p.background, _, _ = createBrush.Call(colorRef(p.colors.bg))
	p.font = menuFont(p.px(13), 400)
	p.tagFont = menuFont(p.px(11), 600)
	dc, _, _ := createDC.Call(0)
	if dc == 0 {
		return false
	}
	defer deleteDC.Call(dc)
	if p.background == 0 || p.font == 0 || p.tagFont == 0 {
		return false
	}
	// MIM_BACKGROUND | MIM_STYLE, MNS_NOCHECK
	info := menuInfo{mask: 2 | 16, style: 0x80000000, background: p.background}
	info.size = uint32(unsafe.Sizeof(info))
	ok, _, _ := setMenuInfo.Call(p.handle, uintptr(unsafe.Pointer(&info)))
	if ok == 0 {
		return false
	}
	selectObject.Call(dc, p.tagFont)
	p.tagWidth = textWidth(dc, "SOCKS5") + p.px(12)
	selectObject.Call(dc, p.font)
	p.width = p.px(194)
	for _, item := range p.items {
		if item.separator {
			continue
		}
		width := p.px(32) + textWidth(dc, item.label) + p.px(14)
		if item.kind != "" {
			width += p.tagWidth + p.px(20)
		}
		p.width = max(p.width, min(width, p.px(480)))
	}
	return true
}

func newPopup(items []menuItem, dpi int32, theme string, contrast bool) *popupMenu {
	h, _, _ := createMenu.Call()
	if h == 0 {
		return nil
	}
	p := &popupMenu{handle: h, items: items, dpi: dpi, colors: palette(darkMenu(theme))}
	// Leave accessibility colors and metrics to Windows in high contrast.
	custom := !contrast && p.prepare()
	for i, item := range items {
		// MIIM_FTYPE | MIIM_ID | MIIM_STATE | MIIM_DATA
		entry := menuItemInfo{mask: 0x100 | 2 | 1 | 0x20, id: uint32(i + 1), data: uintptr(i + 1)}
		entry.size = uint32(unsafe.Sizeof(entry))
		if custom {
			entry.kind = 0x100 // MFT_OWNERDRAW
		}
		if item.separator {
			entry.kind |= 0x800 // MFT_SEPARATOR
		} else {
			entry.mask |= 0x40 // MIIM_STRING
			entry.text = windows.StringToUTF16Ptr(item.nativeLabel())
		}
		if item.disabled {
			entry.state = 3
		}
		ok, _, _ := insertMenuItem.Call(h, uintptr(i), 1, uintptr(unsafe.Pointer(&entry)))
		runtime.KeepAlive(entry)
		if ok == 0 {
			p.close()
			return nil
		}
	}
	return p
}

func (t *Tray) MeasureItem(addr uintptr) bool {
	p := t.popup
	if p == nil || addr == 0 {
		return false
	}
	var m measureItem
	copyMemory.Call(uintptr(unsafe.Pointer(&m)), addr, unsafe.Sizeof(m))
	if m.control != 1 || m.data == 0 || m.data > uintptr(len(p.items)) {
		return false
	}
	m.width, m.height = uint32(p.width), uint32(p.px(30))
	if p.items[m.data-1].separator {
		m.height = uint32(p.px(9))
	}
	copyMemory.Call(addr, uintptr(unsafe.Pointer(&m)), unsafe.Sizeof(m))
	return true
}

func (t *Tray) DrawItem(addr uintptr) bool {
	p := t.popup
	if p == nil || addr == 0 {
		return false
	}
	var d drawItem
	copyMemory.Call(uintptr(unsafe.Pointer(&d)), addr, unsafe.Sizeof(d))
	if d.control != 1 || d.menu != p.handle || d.data == 0 || d.data > uintptr(len(p.items)) {
		return false
	}
	p.draw(d.dc, d.rect, p.items[d.data-1], d.state)
	return true
}

func menuText(dc, font uintptr, color uint32, bounds menuRect, text string, align uintptr) {
	selectObject.Call(dc, font)
	setTextColor.Call(dc, colorRef(color))
	u := windows.StringToUTF16(text)
	// DT_SINGLELINE | DT_VCENTER | DT_NOPREFIX | DT_END_ELLIPSIS
	drawText.Call(dc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&bounds)), 0x20|4|0x800|0x8000|align)
}

func (p *popupMenu) draw(dc uintptr, r menuRect, item menuItem, state uint32) {
	c, px := p.colors, p.px
	saved, _, _ := saveDC.Call(dc)
	if saved == 0 {
		return
	}
	defer restoreDC.Call(dc, saved)
	fillRect.Call(dc, uintptr(unsafe.Pointer(&r)), p.background)
	brush, _, _ := stockObject.Call(18) // DC_BRUSH
	pen, _, _ := stockObject.Call(8)    // NULL_PEN
	selectObject.Call(dc, brush)
	selectObject.Call(dc, pen)
	setBkMode.Call(dc, 1) // TRANSPARENT
	cy := (r.top + r.bottom) / 2
	if item.separator {
		setBrushColor.Call(dc, colorRef(c.line))
		line := menuRect{r.left + px(10), cy, r.right - px(10), cy + 1}
		fillRect.Call(dc, uintptr(unsafe.Pointer(&line)), brush)
		return
	}
	fg, secondary := c.text, c.muted
	if item.disabled || state&6 != 0 {
		fg, secondary = c.dim, c.dim
	} else if state&1 != 0 { // ODS_SELECTED, including keyboard navigation
		setBrushColor.Call(dc, colorRef(c.selected))
		roundRect.Call(dc, uintptr(r.left+px(4)), uintptr(r.top+px(1)), uintptr(r.right-px(4)), uintptr(r.bottom-px(1)), uintptr(px(8)), uintptr(px(8)))
		secondary = fg
	}
	bounds := menuRect{r.left + px(32), r.top, r.right - px(14), r.bottom}
	if item.id != "" {
		// The font rasterizer keeps small circles smooth at fractional scales.
		dot := menuRect{r.left + px(6), r.top, r.left + px(28), r.bottom}
		menuText(dc, p.font, c.dot(item.state), dot, "●", 1) // DT_CENTER
		if tag := model.ProfileKindLabel(item.kind); tag != "" {
			tagBounds := bounds
			tagBounds.left = tagBounds.right - p.tagWidth
			menuText(dc, p.tagFont, secondary, tagBounds, tag, 2) // DT_RIGHT
			bounds.right = tagBounds.left - px(20)
		}
	}
	menuText(dc, p.font, fg, bounds, item.label, 0)
}
