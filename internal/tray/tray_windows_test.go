package tray

import (
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestNotifyLayout(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("Windows x64 layout")
	}
	if n := unsafe.Sizeof(notifyIconData{}); n != 976 {
		t.Fatalf("NOTIFYICONDATAW size = %d", n)
	}
	if n := unsafe.Sizeof(bitmapInfoHeader{}); n != 40 {
		t.Fatalf("BITMAPINFOHEADER size = %d", n)
	}
}

// Resolve system exports only. No shell icon is registered.
func TestTrayExports(t *testing.T) {
	for _, p := range []*windows.LazyProc{shellNotify, createMenu, insertMenuItem, destroyMenu, trackMenu, cursorPos,
		foregroundWindow, postMessage, destroyIcon, userLanguage, createDIB, createBitmap, deleteObject, createIcon, copyMemory} {
		if err := p.Find(); err != nil {
			t.Errorf("missing system export: %v", err)
		}
	}
}

// Create an in-memory icon without displaying a window or registering a tray.
func TestIconCreation(t *testing.T) {
	for _, size := range []int{16, 32, 64} {
		icon, err := NewIcon(size)
		if err != nil || icon == 0 {
			t.Fatalf("NewIcon(%d): %v", size, err)
		}
		DestroyIcon(icon)
	}
	if _, err := NewIcon(0); err == nil {
		t.Fatal("invalid size accepted")
	}
}
