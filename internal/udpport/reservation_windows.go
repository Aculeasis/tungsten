//go:build windows && amd64

// Package udpport coordinates one temporary Winsock port reservation between
// an outbound packet filter and the WireGuard transport using that filter.
package udpport

import (
	"errors"
	"math/bits"
	"net/netip"
	"slices"
	"sync"
	"unsafe"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn"
	"golang.org/x/sys/windows"
)

type Plan struct {
	Peer  netip.AddrPort
	Avoid []uint16 // explicit ListenPorts, including those of inactive profiles
}

type Reservation struct {
	peer    netip.AddrPort
	port    uint16
	control func(uintptr) error

	mu      sync.Mutex
	owner   *reservedBind
	retired bool
	release func()
}

const (
	sioAcquirePortReservation   = 0x98000064
	sioAssociatePortReservation = 0x98000066
	soExclusiveAddrUse          = ^int(windows.SO_REUSEADDR)
)

// StdNetBind treats certain socket errors as a missing address family or
// a reason to retry the same port. Association failures must abort this
// Open immediately so the caller can retry without the hook.
var errAssociate = errors.New("cannot associate UDP port reservation")

// Reserve only for a numeric IPv4 peer and only in a build where both
// backends support the pre-bind hook. A zero Plan disables the optimization.
func (p Plan) Reserve() *Reservation {
	_, std := any((*conn.StdNetBind)(nil)).(controlledBind)
	_, rio := any((*conn.WinRingBind)(nil)).(controlledBind)
	if !std || !rio || !p.Peer.Addr().Is4() || !p.Peer.Addr().IsGlobalUnicast() || p.Peer.Port() == 0 {
		return nil
	}
	// This socket is never bound or passed to the transport. Its lifetime
	// protects the port even between Close and Open of the two UDP sockets.
	fd, err := windows.WSASocket(windows.AF_INET, windows.SOCK_DGRAM, windows.IPPROTO_UDP, nil, 0, windows.WSA_FLAG_NO_HANDLE_INHERIT)
	if err != nil {
		return nil
	}
	req := [2]uint16{0, 1}
	var ret struct { // INET_PORT_RESERVATION_INSTANCE on Windows x64
		start, count uint16
		_            uint32
		token        uint64
	}
	var n uint32
	err = windows.WSAIoctl(fd, sioAcquirePortReservation,
		(*byte)(unsafe.Pointer(&req)), uint32(unsafe.Sizeof(req)),
		(*byte)(unsafe.Pointer(&ret)), uint32(unsafe.Sizeof(ret)), &n, nil, 0)
	port := bits.ReverseBytes16(ret.start)
	if err != nil || n != uint32(unsafe.Sizeof(ret)) || ret.count != 1 || ret.token == 0 || port == 0 || slices.Contains(p.Avoid, port) {
		windows.Closesocket(fd)
		return nil
	}
	return &Reservation{
		peer: p.Peer, port: port,
		release: func() { windows.Closesocket(fd) },
		control: func(socket uintptr) error {
			h := windows.Handle(socket)
			if err := windows.SetsockoptInt(h, windows.SOL_SOCKET, soExclusiveAddrUse, 1); err != nil {
				return errAssociate
			}
			var written uint32
			if err := windows.WSAIoctl(h, sioAssociatePortReservation,
				(*byte)(unsafe.Pointer(&ret.token)), uint32(unsafe.Sizeof(ret.token)), nil, 0, &written, nil, 0); err != nil {
				return errAssociate
			}
			return nil
		},
	}
}

func (r *Reservation) Port() uint16 { return r.port }

// Retire ends admission of new binds. The kernel must retain ownership until
// BOTH the network filter and any current bind are gone. If filter removal
// could not be confirmed, deliberately leave the holder open until exit.
func (r *Reservation) Retire(filterClosed bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.retired {
		return
	}
	r.retired = true
	if !filterClosed {
		r.release = nil
	}
	r.releaseIfIdle()
}

func (r *Reservation) releaseIfIdle() {
	if r.retired && r.owner == nil && r.release != nil {
		r.release()
		r.release = nil
	}
}
