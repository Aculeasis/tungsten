//go:build windows && amd64

package packet

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"runtime"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/checksum"
	"gvisor.dev/gvisor/pkg/tcpip/header"
)

// Call the DLL directly so that adding the fast path inside fixChecksums
// cannot change the reference implementation used in these comparisons.
type sumfastReference uintptr

func (proc sumfastReference) calculate(b []byte, a *divertAddress) bool {
	ok, _, _ := syscall.SyscallN(uintptr(proc), uintptr(unsafe.Pointer(&b[0])),
		uintptr(len(b)), uintptr(unsafe.Pointer(a)), 0)
	runtime.KeepAlive(b)
	runtime.KeepAlive(a)
	return ok != 0
}

// Resolve only the user-mode checksum helper. Never open a divert handle.
func sumfastDLL(t testing.TB) sumfastReference {
	t.Helper()
	path := os.Getenv("TUNGSTEN_TEST_DLL")
	if path == "" {
		t.Skip("set TUNGSTEN_TEST_DLL to the packaged WinDivert.dll")
	}
	if err := verifyDriver(path); err != nil {
		t.Fatal(err)
	}
	h, err := windows.LoadLibraryEx(path, 0, windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
	if err != nil {
		t.Fatal(err)
	}
	dll := &windows.DLL{Handle: h}
	t.Cleanup(func() { dll.Release() })
	p, err := dll.FindProc("WinDivertHelperCalcChecksums")
	if err != nil {
		t.Fatal(err)
	}
	return sumfastReference(p.Addr())
}

func sumfastPacket(proto byte, size, tcpOptions int) []byte {
	b := make([]byte, size)
	copy(b, syntheticPacket(4, proto, 0x10))
	b[8] = 64
	header.IPv4(b).SetTotalLength(uint16(size))
	start := 28
	if proto == 6 {
		start = 40 + tcpOptions
		b[32] = byte((20 + tcpOptions) / 4 << 4)
		for i := 40; i < start; i++ {
			b[i] = 1 // TCP NOP
		}
	} else {
		header.UDP(b[20:]).SetLength(uint16(size - 20))
	}
	for i := start; i < size; i++ {
		b[i] = byte(31*i + i/7)
	}
	return b
}

func sumfastPseudo(b []byte) uint16 {
	ip := header.IPv4(b)
	return header.PseudoHeaderChecksum(tcpip.TransportProtocolNumber(ip.Protocol()),
		ip.SourceAddress(), ip.DestinationAddress(), uint16(len(b)-20))
}

func sumfastZero(proto byte) []byte {
	size := 30
	if proto == 6 {
		size = 42
	}
	b := sumfastPacket(proto, size, 0)
	// Choose the final payload word so the complemented sum is zero.
	checksum.Put(b[size-2:], ^checksum.Checksum(b[20:size-2], sumfastPseudo(b)))
	return b
}

func TestRecalcIPv4AgainstWinDivert(t *testing.T) {
	d := sumfastDLL(t)
	for _, proto := range []byte{6, 17} {
		minimum, offset, bit := 28, 26, uint32(1<<23)
		if proto == 6 {
			minimum, offset, bit = 40, 36, 1<<22
		}
		packets := [][]byte{sumfastZero(proto)}
		for _, size := range []int{minimum, minimum + 1, 63, 64, 65, 511, 1200, 1499, 1500, 9000, 65535} {
			packets = append(packets, sumfastPacket(proto, size, 0))
		}
		if proto == 6 {
			packets = append(packets, sumfastPacket(6, 52, 12), sumfastPacket(6, 83, 40))
		}
		for i, packet := range packets {
			for j, seed := range []uint16{0, sumfastPseudo(packet), 0x1234, 0xffff} {
				// Alternate unaligned and aligned packet starts as in a batch.
				pad := j & 1
				got := make([]byte, len(packet)+pad)[pad:]
				copy(got, packet)
				got[6] = byte(i&1) << 6
				checksum.Put(got[10:], ^seed)
				checksum.Put(got[offset:], seed)
				for _, other := range []uint32{0, (1<<22 | 1<<23) ^ bit} {
					copyOfPacket := bytes.Clone(got)
					want := bytes.Clone(got)
					flags := []uint32{0, 1 << 21, bit, 1<<21 | bit}[j] | other
					a := divertAddress{Timestamp: 123, Flags: 1<<17 | flags, Data: [64]byte{7, 9}}
					ref := a
					if !d.calculate(want, &ref) || !completeIPv4(got, &a) ||
						!bytes.Equal(got, want) || a != ref {
						t.Fatalf("proto=%d size=%d seed=%04x header=%x want=%x flags=%x want=%x",
							proto, len(got), seed, got[:minimum], want[:minimum], a.Flags, ref.Flags)
					}
					copy(got, copyOfPacket)
				}
			}
		}
	}
}

func TestRecalcIPv4ZeroAndAllocations(t *testing.T) {
	for _, proto := range []byte{6, 17} {
		b := sumfastZero(proto)
		var a divertAddress
		if !completeIPv4(b, &a) || header.IPv4(b).CalculateChecksum() != 0xffff ||
			checksum.Checksum(b[20:], sumfastPseudo(b)) != 0xffff {
			t.Fatalf("invalid IPv4 or transport checksum for %d", proto)
		}
		if proto == 6 && header.TCP(b[20:]).Checksum() != 0 ||
			proto == 17 && header.UDP(b[20:]).Checksum() != 0xffff {
			t.Fatalf("wrong encoding of zero for %d", proto)
		}
		if n := testing.AllocsPerRun(1000, func() {
			if !completeIPv4(b, &a) {
				t.Fatal("rejected valid packet")
			}
		}); n != 0 {
			t.Fatalf("proto=%d allocations=%v", proto, n)
		}
	}
}

func TestRecalcIPv4Fallback(t *testing.T) {
	check := func(b []byte, flags uint32) {
		t.Helper()
		copyOfB := bytes.Clone(b)
		a := divertAddress{Flags: 1<<17 | flags, Data: [64]byte{7}}
		before := a
		if completeIPv4(b, &a) || a != before || !bytes.Equal(b, copyOfB) {
			t.Fatalf("fallback accepted input or changed arguments: len=%d flags=%x", len(b), flags)
		}
	}
	for _, proto := range []byte{6, 17} {
		b := sumfastPacket(proto, 64, 0)
		for n := 0; n < len(b); n++ {
			p := bytes.Clone(b[:n])
			if n >= 20 && (n < 28 || proto == 6 && n < 40) {
				header.IPv4(p).SetTotalLength(uint16(n))
			}
			check(p, 0)
		}
		for _, edit := range [][2]byte{{0, 0x65}, {0, 0x44}, {0, 0x46}, {3, 0}, {3, 63},
			{6, 0x20}, {6, 0x80}, {7, 1}, {9, 1}} {
			p := bytes.Clone(b)
			p[edit[0]] = edit[1]
			check(p, 0)
		}
		check(append(bytes.Clone(b), make([]byte, 65536)...), 0)
		check(b, 1<<20)
		if completeIPv4(b, nil) {
			t.Fatal("missing address accepted")
		}
	}
	for _, offset := range []byte{0, 0x40, 0x60, 0xf0} {
		b := sumfastPacket(6, 40, 0)
		b[32] = offset
		check(b, 0)
	}
	for _, n := range []uint16{0, 7, 8, 11, 13, 65535} {
		b := sumfastPacket(17, 32, 0)
		binary.BigEndian.PutUint16(b[24:], n)
		check(b, 0)
	}
}

func BenchmarkRecalcIPv4(b *testing.B) {
	for _, tc := range []struct {
		proto byte
		size  int
	}{{6, 40}, {6, 1500}, {17, 64}, {17, 1420}} {
		name := fmt.Sprintf("proto%d/%d", tc.proto, tc.size)
		b.Run(name+"/Go", func(b *testing.B) {
			p := sumfastPacket(tc.proto, tc.size, 0)
			a := divertAddress{Flags: 1 << 17}
			b.ReportAllocs()
			b.SetBytes(int64(len(p)))
			for b.Loop() {
				if !completeIPv4(p, &a) {
					b.Fatal("Go rejected packet")
				}
			}
		})
		b.Run(name+"/WinDivert", func(b *testing.B) {
			d := sumfastDLL(b)
			p := sumfastPacket(tc.proto, tc.size, 0)
			a := divertAddress{Flags: 1 << 17}
			b.ReportAllocs()
			b.SetBytes(int64(len(p)))
			for b.Loop() {
				if !d.calculate(p, &a) {
					b.Fatal("WinDivert rejected packet")
				}
			}
		})
	}
}

func TestCapturedIPv4PartialOffload(t *testing.T) {
	// On a Windows VM we observed IPChecksum set while the captured
	// header checksum was zero. gVisor must receive valid bytes.
	for _, proto := range []byte{6, 17} {
		offset := 36
		if proto == 17 {
			offset = 26
		}
		for i := range uint32(8) {
			b := sumfastPacket(proto, 1471, 0)
			a := divertAddress{Flags: 1<<17 | i<<21}
			checksum.Put(b[10:], 0)
			checksum.Put(b[offset:], 0)
			if !completeIPv4(b, &a) || !header.IPv4(b).IsChecksumValid() ||
				checksum.Checksum(b[20:], sumfastPseudo(b)) != 0xffff {
				t.Fatalf("proto %d flags %x", proto, i<<21)
			}
		}
	}
}
