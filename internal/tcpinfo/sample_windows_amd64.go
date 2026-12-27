package tcpinfo

import (
	"fmt"
	"net"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// SIO_TCP_INFO is _WSAIORW(IOC_VENDOR, 39) from the Windows SDK.
const sioTCPInfo = 0xD8000027

// TCP_INFO_v2 from mstcpip.h (Windows 11). BOOLEAN is one byte, ULONG is four bytes.
// Explicit padding preserves the Windows amd64 ABI.
type nativeInfo struct {
	State, MSS                                                            uint32
	ConnectionTimeMs                                                      uint64
	TimestampsEnabled                                                     uint8
	_                                                                     [3]byte
	RTTUs, MinRTTUs, BytesInFlight, Cwnd, SndWnd, RcvWnd, RcvBuf          uint32
	BytesOut, BytesIn                                                     uint64
	BytesReordered, BytesRetrans, FastRetrans, DupAcksIn, TimeoutEpisodes uint32
	SynRetrans                                                            uint8
	_                                                                     [3]byte
	_                                                                     [48]byte // v1 send limitation statistics
	OutOfOrderPktsIn                                                      uint32
	EcnNegotiated                                                         uint8
	_                                                                     [3]byte
	EceAcksIn, PtoEpisodes                                                uint32
}

func sample(conn net.Conn) (Info, error) {
	if conn == nil || conn.RemoteAddr() == nil {
		return Info{}, ErrUnsupported
	}
	network := conn.RemoteAddr().Network()
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return Info{}, ErrUnsupported
	}
	sc, ok := conn.(syscall.Conn)
	if !ok {
		return Info{}, ErrUnsupported
	}
	raw, err := sc.SyscallConn()
	if err != nil {
		return Info{}, fmt.Errorf("access TCP socket: %w", err)
	}
	var n uint32
	var data nativeInfo
	version := uint32(2)
	var ioctlErr error
	// Control pins the socket while WSAIoctl executes, including against Close.
	err = raw.Control(func(fd uintptr) {
		ioctlErr = windows.WSAIoctl(windows.Handle(fd), sioTCPInfo,
			(*byte)(unsafe.Pointer(&version)), uint32(unsafe.Sizeof(version)),
			(*byte)(unsafe.Pointer(&data)), uint32(unsafe.Sizeof(data)), &n, nil, 0)
	})
	if err != nil {
		return Info{}, fmt.Errorf("access TCP socket: %w", err)
	}
	if ioctlErr != nil {
		return Info{}, fmt.Errorf("query TCP statistics: %w", ioctlErr)
	}
	if n < uint32(unsafe.Sizeof(data)) {
		return Info{}, fmt.Errorf("query TCP statistics: incomplete response")
	}
	return Info{
		State: data.State, MSS: data.MSS, ConnectionTime: time.Duration(data.ConnectionTimeMs) * time.Millisecond,
		RTT:      time.Duration(data.RTTUs) * time.Microsecond,
		BytesOut: data.BytesOut, BytesIn: data.BytesIn,
		BytesRetransmitted: data.BytesRetrans,
		TimeoutEpisodes:    data.TimeoutEpisodes, SynRetransmits: data.SynRetrans,
		ProbeEpisodes: data.PtoEpisodes,
	}, nil
}
