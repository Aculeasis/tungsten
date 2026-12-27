package tray

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	gdi32        = windows.NewLazySystemDLL("gdi32.dll")
	createDIB    = gdi32.NewProc("CreateDIBSection")
	createBitmap = gdi32.NewProc("CreateBitmap")
	deleteObject = gdi32.NewProc("DeleteObject")
	createIcon   = user32.NewProc("CreateIconIndirect")
	copyMemory   = windows.NewLazySystemDLL("kernel32.dll").NewProc("RtlMoveMemory")
)

type bitmapInfoHeader struct {
	Size                         uint32
	Width, Height                int32
	Planes, BitCount             uint16
	Compression, ImageSize       uint32
	XPelsPerMeter, YPelsPerMeter int32
	ColorsUsed, ColorsImportant  uint32
}
type bitmapInfo struct {
	Header bitmapInfoHeader
	Colors [1]uint32
}
type iconInfo struct {
	IsIcon             int32
	XHotspot, YHotspot uint32
	Mask, Color        uintptr
}

func iconError(op string, err error) error {
	if err == nil || errors.Is(err, windows.ERROR_SUCCESS) {
		return fmt.Errorf("%s: операция не выполнена", op)
	}
	return fmt.Errorf("%s: %w", op, err)
}

// NewIcon creates an HICON at the requested pixel size. The caller must
// release it with DestroyIcon after all windows and the tray stop using it.
func NewIcon(size int) (uintptr, error) {
	if size < 16 || size > 256 {
		return 0, errors.New("Размер значка должен быть от 16 до 256 пикселей")
	}
	pixels := IconPixels(size)
	info := bitmapInfo{Header: bitmapInfoHeader{Size: uint32(unsafe.Sizeof(bitmapInfoHeader{})), Width: int32(size),
		Height: -int32(size), Planes: 1, BitCount: 32, ImageSize: uint32(len(pixels))}}
	var bits uintptr
	color, _, err := createDIB.Call(0, uintptr(unsafe.Pointer(&info)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if color == 0 {
		return 0, iconError("CreateDIBSection", err)
	}
	defer deleteObject.Call(color)
	if bits == 0 {
		return 0, errors.New("CreateDIBSection не вернул буфер")
	}
	copyMemory.Call(bits, uintptr(unsafe.Pointer(&pixels[0])), uintptr(len(pixels)))
	runtime.KeepAlive(pixels)

	// A monochrome mask is required even for 32-bit alpha icons.
	stride := ((size + 15) / 16) * 2
	maskBits := make([]byte, stride*size)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if pixels[(y*size+x)*4+3] < 32 {
				maskBits[y*stride+x/8] |= 0x80 >> uint(x%8)
			}
		}
	}
	mask, _, err := createBitmap.Call(uintptr(size), uintptr(size), 1, 1, uintptr(unsafe.Pointer(&maskBits[0])))
	runtime.KeepAlive(maskBits)
	if mask == 0 {
		return 0, iconError("CreateBitmap", err)
	}
	defer deleteObject.Call(mask)
	ii := iconInfo{IsIcon: 1, Mask: mask, Color: color}
	icon, _, err := createIcon.Call(uintptr(unsafe.Pointer(&ii)))
	if icon == 0 {
		return 0, iconError("CreateIconIndirect", err)
	}
	return icon, nil
}
