package dialogs

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	iconGDI      = windows.NewLazySystemDLL("gdi32.dll")
	classLong    = user.NewProc("GetClassLongPtrW")
	drawIcon     = user.NewProc("DrawIconEx")
	createDC     = iconGDI.NewProc("CreateCompatibleDC")
	deleteDC     = iconGDI.NewProc("DeleteDC")
	createDIB    = iconGDI.NewProc("CreateDIBSection")
	selectObject = iconGDI.NewProc("SelectObject")
	deleteObject = iconGDI.NewProc("DeleteObject")
	flushGDI     = iconGDI.NewProc("GdiFlush")
	collectIcon  = windows.NewCallback(collectWindowIcon)
)

// Use only class icons already loaded by visible windows. Never read an
// executable, follow a network path or send messages to another process.
func windowIcons() map[uint32]string {
	icons := make(map[uint32]string)
	_ = windows.EnumWindows(collectIcon, unsafe.Pointer(&icons))
	return icons
}

func collectWindowIcon(hwnd windows.HWND, icons *map[uint32]string) uintptr {
	if !windows.IsWindowVisible(hwnd) {
		return 1
	}
	var pid uint32
	_, _ = windows.GetWindowThreadProcessId(hwnd, &pid)
	if pid == 0 || (*icons)[pid] != "" {
		return 1
	}
	h, _, _ := classLong.Call(uintptr(hwnd), ^uintptr(13)) // GCLP_HICON
	if h == 0 {
		h, _, _ = classLong.Call(uintptr(hwnd), ^uintptr(33))
	} // GCLP_HICONSM
	if h != 0 {
		(*icons)[pid] = iconImage(h)
	}
	return 1
}

// Render a borrowed HICON into a transparent top-down 32-bit DIB.
func iconImage(h uintptr) string {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const size = 24
	dc, _, _ := createDC.Call(0)
	if dc == 0 {
		return ""
	}
	defer deleteDC.Call(dc)
	var bits *byte
	header := struct {
		Size          uint32
		Width, Height int32
		Planes, Depth uint16
		Rest          [6]uint32
	}{Size: 40, Width: size, Height: -size, Planes: 1, Depth: 32}
	bitmap, _, _ := createDIB.Call(dc, uintptr(unsafe.Pointer(&header)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bitmap == 0 {
		return ""
	}
	defer deleteObject.Call(bitmap)
	prev, _, _ := selectObject.Call(dc, bitmap)
	if prev == 0 || bits == nil {
		return ""
	}
	defer selectObject.Call(dc, prev)
	pixels := unsafe.Slice(bits, size*size*4)
	clear(pixels)
	if ok, _, _ := drawIcon.Call(dc, 0, 0, h, size, size, 0, 0, 3); ok == 0 {
		return ""
	}
	flushGDI.Call()
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	visible := false
	for i := 0; i < len(pixels); i += 4 {
		if pixels[i+3] == 0 {
			continue
		}
		visible = true
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = pixels[i+2], pixels[i+1], pixels[i], pixels[i+3]
	}
	if !visible {
		return ""
	}
	var buf bytes.Buffer
	if png.Encode(&buf, img) != nil {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}
