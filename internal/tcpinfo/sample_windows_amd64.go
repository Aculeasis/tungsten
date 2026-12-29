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

// Sampler reuses scratch space for sequential queries. Its zero value is
// ready for use. Do not copy it after first use or call it concurrently.
type Sampler struct {
	n, version uint32
	data       nativeInfo
	ioctlErr   error
	control    func(uintptr)
}

func (s *Sampler) query(fd uintptr) {
	s.ioctlErr = windows.WSAIoctl(windows.Handle(fd), sioTCPInfo,
		(*byte)(unsafe.Pointer(&s.version)), uint32(unsafe.Sizeof(s.version)),
		(*byte)(unsafe.Pointer(&s.data)), uint32(unsafe.Sizeof(s.data)), &s.n, nil, 0)
}

// Sample reads a fresh response from the supplied transport socket.
func (s *Sampler) Sample(conn net.Conn) (Info, error) {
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
	// Retain the callback only. Control pins this socket for the duration
	// of WSAIoctl and may fail before it invokes the callback.
	if s.control == nil {
		s.control = s.query
	}
	s.n, s.version, s.data, s.ioctlErr = 0, 2, nativeInfo{}, nil
	err = raw.Control(s.control)
	ioctlErr := s.ioctlErr
	s.ioctlErr = nil
	if err != nil {
		return Info{}, fmt.Errorf("access TCP socket: %w", err)
	}
	if ioctlErr != nil {
		return Info{}, fmt.Errorf("query TCP statistics: %w", ioctlErr)
	}
	if s.n < uint32(unsafe.Sizeof(s.data)) {
		return Info{}, fmt.Errorf("query TCP statistics: incomplete response")
	}
	data := &s.data
	return Info{
		State: data.State, MSS: data.MSS, ConnectionTime: time.Duration(data.ConnectionTimeMs) * time.Millisecond,
		RTT:      time.Duration(data.RTTUs) * time.Microsecond,
		BytesOut: data.BytesOut, BytesIn: data.BytesIn,
		TimeoutEpisodes: data.TimeoutEpisodes,
	}, nil
}
