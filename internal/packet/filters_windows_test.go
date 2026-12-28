//go:build windows && amd64

package packet

import (
	"encoding/binary"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
	"tungsten/internal/instance"
)

func TestSideBySideCapture(t *testing.T) {
	var priority int16
	if instance.Dev {
		priority = -1
	}
	if divertPriority() != priority {
		t.Fatal("wrong WinDivert priority")
	}
	policy := capturePolicy(filepath.Join(`D:\Program Files`, instance.ServiceDir, "WinDivert.dll"),
		func(Flow) Route { return Route{Block: true} })
	for _, app := range []string{"", `D:\Other\TungstenService.exe`, `D:\Program Files\Tungsten Service\other.exe`} {
		if !policy(Flow{App: app}).Block {
			t.Fatal("unexpected capture exemption")
		}
	}
	if policy(Flow{App: `d:\program files\tungsten service\tungstenservice.exe`}).Block == instance.Dev {
		t.Fatal("release service exemption must apply only in the dev build")
	}
}

func TestDriverValidation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "WinDivert.dll")
	if verifyDriver(path) == nil || verifyDriver("WinDivert.dll") == nil {
		t.Fatal("missing or relative path accepted")
	}
	for _, name := range []string{"WinDivert.dll", "WinDivert64.sys"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("synthetic"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if verifyDriver(path) == nil {
		t.Fatal("unrecognized components accepted")
	}
}

// Exercise just the user-mode parser and checksum helpers shipped with
// the package. This never calls WinDivertOpen, opens a driver handle,
// attaches filters to Windows, or receives/sends any real packets.
func TestPackagedFilters(t *testing.T) {
	path := os.Getenv("TUNGSTEN_TEST_DLL")
	if path == "" {
		t.Skip("run tools/build.ps1 to check the packaged DLL")
	}
	if e := verifyDriver(path); e != nil {
		t.Fatal(e)
	}
	h, e := windows.LoadLibraryEx(path, 0, windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
	if e != nil {
		t.Fatal(e)
	}
	dll := &windows.DLL{Handle: h}
	defer dll.Release()
	find := func(name string) *windows.Proc {
		p, e := dll.FindProc(name)
		if e != nil {
			t.Fatal(e)
		}
		return p
	}
	compile := find("WinDivertHelperCompileFilter")
	eval := find("WinDivertHelperEvalFilter")
	driver := divertDriver{checksums: find("WinDivertHelperCalcChecksums")}
	compileFilter := func(layer uintptr, expr string) {
		t.Helper()
		src, _ := syscall.BytePtrFromString(expr)
		var pos uint32
		ok, _, _ := compile.Call(uintptr(unsafe.Pointer(src)), layer, 0, 0, 0, uintptr(unsafe.Pointer(&pos)))
		runtime.KeepAlive(src)
		if ok == 0 {
			t.Fatalf("invalid expression on layer %d at position %d: %s", layer, pos, expr)
		}
	}
	compileFilter(0, clientPackets)
	compileFilter(3, socketEvents)
	filter, _ := syscall.BytePtrFromString(clientPackets)
	const outbound = 1 << 17
	const loopback = 1 << 18
	const ipv6 = 1 << 20
	match := func(data []byte, flags uint32, want bool) {
		t.Helper()
		a := divertAddress{Flags: flags}
		ok, _, _ := eval.Call(uintptr(unsafe.Pointer(filter)), uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), uintptr(unsafe.Pointer(&a)))
		runtime.KeepAlive(filter)
		runtime.KeepAlive(data)
		if (ok != 0) != want {
			t.Fatalf("packet version %d flags %x: matched=%v, expected=%v", data[0]>>4, flags, ok != 0, want)
		}
	}
	for _, v := range []byte{4, 6} {
		var flags uint32
		if v == 6 {
			flags |= ipv6
		}
		for _, p := range []byte{6, 17} {
			b := syntheticPacket(v, p, 2)
			if v == 4 {
				b[8] = 64
			} else {
				b[7] = 64
			}
			addr := divertAddress{Flags: flags | outbound}
			if !driver.fixChecksums(b, &addr) {
				t.Fatal("checksum helper failed")
			}
			got := divertAddress{Flags: flags | outbound}
			got.markChecksums(v, p)
			if got.Flags != addr.Flags {
				t.Fatalf("IPv%d protocol %d flags = %x, DLL returned %x", v, p, got.Flags, addr.Flags)
			}
			match(b, flags|outbound, true)
			match(b, flags, false)
			match(b, flags|outbound|loopback, false)
		}
	}
	frag := syntheticPacket(4, 17, 0)
	binary.BigEndian.PutUint16(frag[6:], 1)
	match(frag, outbound, true)
	frag[9] = 1
	match(frag, outbound, false)

	// Match the exact ports and address emitted by syntheticPacket. A
	// matching peer alone must never exempt a second application's UDP.
	const impostor = 1 << 19
	expr := transportFilter(netip.MustParseAddrPort("198.51.100.20:443"), 12345)
	compileFilter(0, expr)
	filter, _ = syscall.BytePtrFromString(expr)
	p := syntheticPacket(4, 17, 0)
	match(p, outbound, false)
	match(p, outbound|impostor, true)
	match(syntheticPacket(4, 6, 2), outbound, true)
	match(syntheticPacket(6, 17, 0), outbound|ipv6, true)
	for _, field := range []int{19, 21, 23} { // peer IP, source port, peer port
		p[field] ^= 1
		match(p, outbound, true)
		p[field] ^= 1
	}
	binary.BigEndian.PutUint16(p[6:], 0x2000)
	match(p, outbound, true)
	binary.BigEndian.PutUint16(p[6:], 1)
	match(p, outbound, true)
}
