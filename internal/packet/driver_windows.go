//go:build windows && amd64

package packet

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"tungsten/internal/instance"
	"tungsten/internal/udpport"
)

// WinDivert 2.2 WINDIVERT_ADDRESS, including the reserved union.
// The native structure has 8-byte alignment and is 80 bytes on amd64.
type divertAddress struct {
	Timestamp int64
	Flags     uint32
	Reserved  uint32
	Data      [64]byte
}

func (a divertAddress) event() byte { return byte(a.Flags >> 8) }
func (a divertAddress) inbound() divertAddress {
	a.Flags &^= 1 << 17 // Outbound
	return a
}

type divertDriver struct {
	library                                      *windows.DLL
	open, recv, send, shutdown, close, checksums *windows.Proc
	recvEx, sendEx                               *windows.Proc
	network, sockets                             windows.Handle
	transport                                    *udpport.Reservation
}

const (
	socketEvents  = "(tcp or udp) and (event == CONNECT or event == CLOSE)"
	clientPackets = "outbound and !loopback and (tcp or udp or (fragment and (protocol == 6 or protocol == 17)))"
)

func loadDivert(path string, plan udpport.Plan) (*divertDriver, error) {
	if err := verifyDriver(path); err != nil {
		return nil, err
	}
	h, err := windows.LoadLibraryEx(path, 0, windows.LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR|windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
	if err != nil {
		return nil, errors.New("cannot load WinDivert library")
	}
	d := &divertDriver{library: &windows.DLL{Handle: h}}
	for name, target := range map[string]**windows.Proc{
		"WinDivertOpen": &d.open, "WinDivertRecv": &d.recv,
		"WinDivertSend": &d.send, "WinDivertShutdown": &d.shutdown,
		"WinDivertRecvEx": &d.recvEx, "WinDivertSendEx": &d.sendEx,
		"WinDivertClose": &d.close, "WinDivertHelperCalcChecksums": &d.checksums,
	} {
		p, e := d.library.FindProc(name)
		if e != nil {
			d.library.Release()
			return nil, errors.New("incompatible WinDivert library")
		}
		*target = p
	}
	// Socket events are copied, never blocked. The network handle diverts
	// only outbound local TCP/UDP, leaving inbound and loopback untouched.
	d.sockets, err = d.openHandle(socketEvents, 3, 0x0001|0x0004)
	if err != nil {
		d.library.Release()
		return nil, fmt.Errorf("open WinDivert socket events: %w", err)
	}
	// Non-initial fragments lack a TCP/UDP header. Include them so they cannot
	// bypass the decision made for the first fragment.
	d.network, d.transport, err = openNetwork(plan, d.openHandle)
	if err != nil {
		d.close.Call(uintptr(d.sockets))
		d.library.Release()
		return nil, fmt.Errorf("open WinDivert network capture: %w", err)
	}
	return d, nil
}

// The data-path calls are synchronous (no OVERLAPPED). SyscallN keeps the
// arguments live through the call without moving count and address fields
// to the heap on every packet. Keep pointer conversions in the argument list.
func (d *divertDriver) receiveBatch(data []byte, addresses []divertAddress) (int, int, error) {
	var n uint32
	addrLen := uint32(len(addresses) * int(unsafe.Sizeof(divertAddress{})))
	ok, _, err := syscall.SyscallN(d.recvEx.Addr(), uintptr(d.network), uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)), uintptr(unsafe.Pointer(&n)), 0,
		uintptr(unsafe.Pointer(&addresses[0])), uintptr(unsafe.Pointer(&addrLen)), 0)
	runtime.KeepAlive(data)
	runtime.KeepAlive(addresses)
	if ok == 0 {
		return 0, 0, err
	}
	size := uint32(unsafe.Sizeof(divertAddress{}))
	if n > uint32(len(data)) || addrLen%size != 0 || addrLen/size > uint32(len(addresses)) {
		return 0, 0, errPacket
	}
	return int(n), int(addrLen / size), nil
}

func (d *divertDriver) injectBatch(data []byte, addresses []divertAddress) error {
	if len(data) == 0 || len(addresses) == 0 {
		return errPacket
	}
	if len(addresses) == 1 {
		return d.inject(data, &addresses[0])
	}
	var n uint32
	addrLen := len(addresses) * int(unsafe.Sizeof(divertAddress{}))
	ok, _, err := syscall.SyscallN(d.sendEx.Addr(), uintptr(d.network), uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)), uintptr(unsafe.Pointer(&n)), 0,
		uintptr(unsafe.Pointer(&addresses[0])), uintptr(addrLen), 0)
	runtime.KeepAlive(data)
	runtime.KeepAlive(addresses)
	if ok == 0 {
		return err
	}
	if int(n) != len(data) {
		return errors.New("short WinDivert batch injection")
	}
	return nil
}

// Equal-priority WinDivert handles can split one flow unpredictably.
// The installed release gets first choice, including for DNS.
func divertPriority() int16 {
	if instance.Dev {
		return -1
	}
	return 0
}

func (d *divertDriver) openHandle(filter string, layer, flags uintptr) (windows.Handle, error) {
	p, _ := syscall.BytePtrFromString(filter)
	h, _, err := d.open.Call(uintptr(unsafe.Pointer(p)), layer, uintptr(uint16(divertPriority())), flags)
	runtime.KeepAlive(p)
	if h == ^uintptr(0) || h == 0 {
		return 0, err
	}
	return windows.Handle(h), nil
}

func (d *divertDriver) receive(handle windows.Handle, data []byte, addr *divertAddress) (int, error) {
	var n uint32
	var ptr uintptr
	if len(data) != 0 {
		ptr = uintptr(unsafe.Pointer(&data[0]))
	}
	ok, _, err := d.recv.Call(uintptr(handle), ptr, uintptr(len(data)), uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(addr)))
	runtime.KeepAlive(data)
	if ok == 0 {
		return 0, err
	}
	if int(n) > len(data) {
		return 0, errPacket
	}
	return int(n), nil
}

func (d *divertDriver) inject(data []byte, addr *divertAddress) error {
	if len(data) == 0 {
		return errPacket
	}
	var n uint32
	ok, _, err := syscall.SyscallN(d.send.Addr(), uintptr(d.network), uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(addr)))
	runtime.KeepAlive(data)
	runtime.KeepAlive(addr)
	if ok == 0 {
		return err
	}
	if int(n) != len(data) {
		return errors.New("short WinDivert injection")
	}
	return nil
}

func (d *divertDriver) fixChecksums(data []byte, addr *divertAddress) bool {
	if completeIPv4(data, addr) {
		return true
	}
	if len(data) == 0 {
		return false
	}
	ok, _, _ := syscall.SyscallN(d.checksums.Addr(), uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), uintptr(unsafe.Pointer(addr)), 0)
	runtime.KeepAlive(data)
	runtime.KeepAlive(addr)
	return ok != 0
}

func (d *divertDriver) interrupt() {
	d.shutdown.Call(uintptr(d.network), 1)
	d.shutdown.Call(uintptr(d.sockets), 1)
}

func (d *divertDriver) release() {
	ok, _, _ := d.close.Call(uintptr(d.network))
	d.transport.Retire(ok != 0)
	d.close.Call(uintptr(d.sockets))
	d.library.Release()
}

// WinDivert stores IPv6 as four host-order words, least significant first.
func divertIP(b []byte) netip.Addr {
	var raw [16]byte
	for i := 0; i < 4; i++ {
		binary.BigEndian.PutUint32(raw[12-i*4:16-i*4], binary.LittleEndian.Uint32(b[i*4:i*4+4]))
	}
	return netip.AddrFrom16(raw).Unmap()
}
