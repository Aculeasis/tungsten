package engine

import (
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The Windows interrupt clock used by time.Now can return the same
// timestamp for both halves of a fast LAN or in-memory handshake. Read
// QPC on handshake events only. There is no timer-resolution change.
var (
	performance  = windows.NewLazySystemDLL("kernel32.dll")
	qpc          = performance.NewProc("QueryPerformanceCounter")
	qpf          = performance.NewProc("QueryPerformanceFrequency")
	qpcFrequency = sync.OnceValue(func() int64 {
		var n int64
		if ok, _, _ := qpf.Call(uintptr(unsafe.Pointer(&n))); ok == 0 {
			return 0
		}
		return n
	})
)

func handshakeClock() int64 {
	var n int64
	if ok, _, _ := qpc.Call(uintptr(unsafe.Pointer(&n))); ok == 0 {
		return 0
	}
	return n
}

func handshakeElapsed(start, end int64) int64 {
	if start == 0 || end <= start {
		return 0
	}
	hz := qpcFrequency()
	if hz <= 0 {
		return 0
	}
	return int64(float64(end-start) * float64(time.Second) / float64(hz))
}
