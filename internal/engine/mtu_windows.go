package engine

import (
	"encoding/binary"
	"net"
	"net/netip"
	"strconv"
	"unsafe"

	"golang.org/x/sys/windows"
)

// MIB_IPPATH_ROW (netioapi.h). The Windows destination cache can have a
// smaller path MTU than either local interface. Source AF_UNSPEC lets
// Windows select the source on the specified interface.
type ipPathRow struct {
	source, destination windows.RawSockaddrInet
	luid                uint64
	index               uint32
	nextHop             windows.RawSockaddrInet
	mtu                 uint32
	rtt, deviation      uint32
	lastReachable       uint32
	reachable           uint8
	txSpeed, rxSpeed    uint64
}

var (
	ipHelper        = windows.NewLazySystemDLL("iphlpapi.dll")
	getIPPathEntry  = ipHelper.NewProc("GetIpPathEntry")
	icmpCreateFile  = ipHelper.NewProc("IcmpCreateFile")
	icmp6CreateFile = ipHelper.NewProc("Icmp6CreateFile")
	icmpCloseHandle = ipHelper.NewProc("IcmpCloseHandle")
	icmpSendEcho    = ipHelper.NewProc("IcmpSendEcho")
	icmp6SendEcho   = ipHelper.NewProc("Icmp6SendEcho2")
)

func pathMTU(dst windows.Sockaddr, index uint32) uint32 {
	path := ipPathRow{index: index}
	switch a := dst.(type) {
	case *windows.SockaddrInet4:
		*(*windows.RawSockaddrInet4)(unsafe.Pointer(&path.destination)) = windows.RawSockaddrInet4{Family: windows.AF_INET, Addr: a.Addr}
	case *windows.SockaddrInet6:
		*(*windows.RawSockaddrInet6)(unsafe.Pointer(&path.destination)) = windows.RawSockaddrInet6{Family: windows.AF_INET6, Addr: a.Addr, Scope_id: a.ZoneId}
	default:
		return 0
	}
	if status, _, _ := getIPPathEntry.Call(uintptr(unsafe.Pointer(&path))); status != 0 {
		return 0
	}
	return path.mtu
}

func smallestMTU(sizes ...int) int {
	var mtu int
	for _, size := range sizes {
		if size > 0 && size <= 65535 && (mtu == 0 || size < mtu) {
			mtu = size
		}
	}
	return mtu
}

type routeLimits struct{ link, path int }

func udpOverhead(addr netip.Addr) int {
	if addr.Unmap().Is6() {
		return 40 + 8
	}
	return 20 + 8
}

// A missing cache entry is normal. The interface MTU alone cannot prove
// end-to-end delivery. Only the authenticated WG peer check sends an echo.
func readRouteLimits(addr netip.Addr) routeLimits {
	addr = addr.Unmap()
	var dst windows.Sockaddr
	var row windows.MibIpInterfaceRow
	switch {
	case addr.Is4():
		row.Family = windows.AF_INET
		dst = &windows.SockaddrInet4{Addr: addr.As4()}
	case addr.Is6():
		row.Family = windows.AF_INET6
		scope, _ := strconv.ParseUint(addr.Zone(), 10, 32)
		dst = &windows.SockaddrInet6{Addr: addr.As16(), ZoneId: uint32(scope)}
	default:
		return routeLimits{}
	}
	if windows.GetBestInterfaceEx(dst, &row.InterfaceIndex) != nil || row.InterfaceIndex == 0 {
		return routeLimits{}
	}
	index := row.InterfaceIndex
	nic := windows.MibIfRow2{InterfaceIndex: index}
	if windows.GetIpInterfaceEntry(&row) != nil {
		row.NlMtu = 0
	}
	if windows.GetIfEntry2Ex(windows.MibIfTableNormalWithoutStatistics, &nic) != nil {
		nic.Mtu = 0
	}
	return routeLimits{
		link: smallestMTU(int(nic.Mtu), int(row.NlMtu)),
		path: smallestMTU(int(pathMTU(dst, index))),
	}
}

func routeMTU(addr netip.Addr) int {
	r := readRouteLimits(addr)
	return smallestMTU(r.link, r.path)
}

// Send one empty-content echo at the proposed outer IP size to let
// Windows learn a smaller path MTU from an ICMP error. No reply is
// required. The caller only uses the IP stack's updated path entry.
func checkPathMTU(addr netip.Addr, size int) {
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || size > maxWGOuterMTU || size <= 48 {
		return
	}
	// IP_OPTION_INFORMATION from ipexport.h. IPv6 routers never fragment.
	opt := struct {
		ttl, tos, flags, length byte
		data                    uintptr
	}{ttl: 64}
	open, header := icmpCreateFile, 20+8
	if addr.Is6() {
		open, header = icmp6CreateFile, 40+8
	} else {
		opt.flags = 2 // IP_FLAG_DF
	}
	h, _, _ := open.Call()
	if windows.Handle(h) == windows.InvalidHandle {
		return
	}
	defer icmpCloseHandle.Call(h)
	var data [maxWGOuterMTU]byte
	var reply [maxWGOuterMTU + 128]byte // ICMP_ECHO_REPLY plus data and error details
	const timeoutMS = 350
	if addr.Is4() {
		ip := addr.As4()
		icmpSendEcho.Call(h, uintptr(binary.LittleEndian.Uint32(ip[:])),
			uintptr(unsafe.Pointer(&data)), uintptr(size-header), uintptr(unsafe.Pointer(&opt)),
			uintptr(unsafe.Pointer(&reply)), uintptr(len(reply)), timeoutMS)
		return
	}
	source := windows.RawSockaddrInet6{Family: windows.AF_INET6}
	dst := windows.RawSockaddrInet6{Family: windows.AF_INET6, Addr: addr.As16()}
	icmp6SendEcho.Call(h, 0, 0, 0, uintptr(unsafe.Pointer(&source)), uintptr(unsafe.Pointer(&dst)),
		uintptr(unsafe.Pointer(&data)), uintptr(size-header), uintptr(unsafe.Pointer(&opt)),
		uintptr(unsafe.Pointer(&reply)), uintptr(len(reply)), timeoutMS)
}

// The external socket carries the already framed (and possibly encrypted)
// datagram. Cap the IP packet, not its payload. Winsock can still use a lower
// path MTU and handles fragmentation according to the socket's existing policy.
// ws2ipdef.h defines both IP_USER_MTU and IPV6_USER_MTU as 76.
func setUDPMTU(conn *net.UDPConn, dst netip.Addr, mtu int) error {
	const userMTU = 76
	level := windows.IPPROTO_IP
	if dst.Unmap().Is6() {
		level = windows.IPPROTO_IPV6
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var result error
	if err = raw.Control(func(fd uintptr) {
		result = windows.SetsockoptInt(windows.Handle(fd), level, userMTU, mtu)
	}); err != nil {
		return err
	}
	return result
}
