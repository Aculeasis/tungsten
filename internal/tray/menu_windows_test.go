package tray

import (
	"fmt"
	"runtime"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
	"tungsten/internal/model"
)

func TestTrayThemeAndStates(t *testing.T) {
	st := model.State{Online: true, Settings: model.DefaultSettings(), Profiles: []model.Summary{
		{ID: "one", Name: "A & B", State: "connected", Kind: "awg", Active: true},
	}}
	s := summarize(st, 0x409)
	if !darkMenu(s.theme) {
		t.Fatal("expected dark default")
	}
	st.Settings.Theme = "light"
	if s.matches(st, 0x409) || darkMenu(summarize(st, 0x409).theme) {
		t.Fatal("theme change ignored")
	}
	st.Settings.Theme = "system"
	if summarize(st, 0x409).theme != "system" {
		t.Fatal("system theme lost")
	}
	row := menuItems(s)[4]
	if row.state != "connected" || row.kind != "awg" || row.label != "Disconnect · A & B" || row.nativeLabel() != "Disconnect · A && B · AWG" {
		t.Fatalf("profile row: %+v", row)
	}
	for _, dark := range []bool{false, true} {
		c := palette(dark)
		seen := map[uint32]bool{c.bg: true, c.selected: true}
		for _, state := range []string{"off", "ready", "connected", "starting", "error"} {
			if seen[c.dot(state)] {
				t.Errorf("missing distinct dot for %s", state)
			}
			seen[c.dot(state)] = true
		}
	}
}

func sampleMenu(language string) []menuItem {
	return menuItems(snapshot{language: language, online: true, multi: true, profiles: []profile{
		{id: "one", name: "North", kind: "awg", state: "connected", active: true},
		{id: "two", name: "A & B", kind: "wg", state: "off"},
		{id: "three", name: "Office", kind: "socks5", state: "ready", active: true},
		{id: "four", name: "West", kind: "xray", state: "starting", active: true},
		{id: "five", name: "Home", kind: "awg", state: "error"},
	}})
}

// Exercise USER32 menu creation and both owner-draw messages on an in-memory
// bitmap. No desktop interaction, taskbar registration or service is required.
func TestTrayMenuDrawing(t *testing.T) {
	for _, dpi := range []int32{96, 120, 144} {
		for _, language := range []string{"ru", "en"} {
			for _, theme := range []string{"light", "dark"} {
				t.Run(fmt.Sprintf("%s/%s/%d", language, theme, dpi), func(t *testing.T) {
					checkMenuDrawing(t, language, theme, dpi)
				})
			}
		}
	}
}

func checkMenuDrawing(t *testing.T, language, theme string, dpi int32) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	p := newPopup(sampleMenu(language), dpi, theme, false)
	if p == nil || p.width == 0 || p.width > p.px(480) {
		t.Fatal("popup creation or sizing")
	}
	defer p.close()
	tr := &Tray{popup: p}
	height := p.px(30)
	dc, _, _ := createDC.Call(0)
	if dc == 0 {
		t.Fatal("memory DC")
	}
	defer deleteDC.Call(dc)
	bmp, _, _ := createBitmap.Call(uintptr(p.width), uintptr(height), 1, 32, 0)
	if bmp == 0 {
		t.Fatal("bitmap")
	}
	defer deleteObject.Call(bmp)
	old, _, _ := selectObject.Call(dc, bmp)
	defer selectObject.Call(dc, old)
	getPixel := gdi32.NewProc("GetPixel")
	check := func(x, y int32, color uint32) {
		t.Helper()
		got, _, _ := getPixel.Call(dc, uintptr(x), uintptr(y))
		if got != colorRef(color) {
			t.Fatalf("pixel (%d,%d) = %x, want %x", x, y, got, colorRef(color))
		}
	}
	for i, item := range p.items {
		m := measureItem{control: 1, data: uintptr(i + 1)}
		if !tr.MeasureItem(uintptr(unsafe.Pointer(&m))) || int32(m.width) != p.width {
			t.Fatal("missing menu measurement")
		}
		h := int32(m.height)
		if item.separator && h != p.px(9) || !item.separator && h != height {
			t.Fatal("wrong row height")
		}
		d := drawItem{control: 1, menu: p.handle, dc: dc, data: m.data, rect: menuRect{0, 0, p.width, h}, state: 1}
		if !tr.DrawItem(uintptr(unsafe.Pointer(&d))) {
			t.Fatal("missing menu drawing")
		}
		check(0, 0, p.colors.bg)
		if item.separator {
			check(p.px(15), h/2, p.colors.line)
		} else {
			check(p.px(8), h/2, p.colors.selected)
			if item.id != "" {
				check(p.px(17), h/2, p.colors.dot(item.state))
			}
		}
	}
}

func TestHighContrastUsesNativeMenu(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	p := newPopup(sampleMenu("ru"), 120, "dark", true)
	if p == nil {
		t.Fatal("native menu creation failed")
	}
	defer p.close()
	if p.background != 0 || p.font != 0 || p.tagFont != 0 {
		t.Fatal("applied custom colors in high contrast")
	}
}

func TestMenuNativeLayout(t *testing.T) {
	if unsafe.Sizeof(menuInfo{}) != 40 || unsafe.Sizeof(menuItemInfo{}) != 80 || unsafe.Sizeof(measureItem{}) != 32 || unsafe.Sizeof(drawItem{}) != 64 {
		t.Fatal("unexpected Win32 menu structure size")
	}
	for _, proc := range []*windows.LazyProc{setMenuInfo, monitorFromPoint, getMonitorDPI, systemParameters} {
		if err := proc.Find(); err != nil {
			t.Fatal(err)
		}
	}
}
