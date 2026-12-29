//go:build windows && amd64

package packet

import (
	"encoding/binary"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var clockOrigin = time.Now()

func nowNanos() int64 { return time.Since(clockOrigin).Nanoseconds() }

var (
	ipHelper    = windows.NewLazySystemDLL("iphlpapi.dll")
	getTCPTable = ipHelper.NewProc("GetExtendedTcpTable")
	getUDPTable = ipHelper.NewProc("GetExtendedUdpTable")
)

type socketHint struct {
	pid       uint32
	endpoint  uint64
	at        int64
	connected int64 // WinDivert timestamp, independent of the hint's local TTL
}

type owners struct {
	mu        sync.Mutex
	hints     map[flowKey]socketHint
	endpoints map[uint64]flowKey
	names     map[uint32]processInfo
	// Only readNetwork performs lookups. Keep scratch space away from
	// the socket hint lock and never retain the identity decision here.
	table ownerBuffer
	image []uint16
}

type processInfo struct {
	created windows.Filetime
	name    string
}

func newOwners() *owners {
	return &owners{hints: make(map[flowKey]socketHint), endpoints: make(map[uint64]flowKey), names: make(map[uint32]processInfo)}
}

const (
	eventConnect = 4
	eventClose   = 7
)

// Return the owner for a CONNECT or a paired UDP CLOSE. The driver may
// omit the remote address on CLOSE, so recover the tuple from its endpoint.
func (o *owners) observe(a divertAddress) (key flowKey, pid uint32) {
	d := a.Data[:]
	endpoint := binary.LittleEndian.Uint64(d[:8])
	if endpoint == 0 {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if old, known := o.endpoints[endpoint]; known {
		h := o.hints[old]
		if h.endpoint != endpoint || a.Timestamp < h.connected {
			return
		}
		// A new CONNECT replaces this binding even when its address is
		// unspecified and cannot be used for a new hint.
		delete(o.hints, old)
		delete(o.endpoints, endpoint)
		if a.event() == eventClose {
			// A System CONNECT alone cannot confirm socket ownership.
			if old.network == "udp" && h.connected > 0 && a.Timestamp > h.connected && h.pid != 4 {
				return old, h.pid
			}
			return
		}
	}
	if a.event() != eventConnect {
		return
	}
	protocol := ""
	switch d[56] {
	case 6:
		protocol = "tcp"
	case 17:
		protocol = "udp"
	default:
		return
	}
	src, dst := divertIP(d[20:36]), divertIP(d[36:52])
	if !src.IsValid() || !dst.IsValid() || src.IsUnspecified() || dst.IsUnspecified() {
		return
	}
	key = flowKey{protocol, netip.AddrPortFrom(src, binary.LittleEndian.Uint16(d[52:54])), netip.AddrPortFrom(dst, binary.LittleEndian.Uint16(d[54:56]))}
	if previous, ok := o.hints[key]; ok {
		if a.Timestamp < previous.connected {
			return flowKey{}, 0
		}
		delete(o.endpoints, previous.endpoint)
	}
	pid = binary.LittleEndian.Uint32(d[16:20])
	if len(o.hints) >= 8192 {
		clear(o.hints)
		clear(o.endpoints)
	}
	o.hints[key] = socketHint{pid: pid, endpoint: endpoint, at: nowNanos(), connected: a.Timestamp}
	o.endpoints[endpoint] = key
	return
}

func (o *owners) hint(f Flow) uint32 {
	o.mu.Lock()
	defer o.mu.Unlock()
	key := keyFor(f)
	h, ok := o.hints[key]
	if !ok {
		return 0
	}
	// Socket events can arrive late or be lost. Only use fresh hints as a
	// fallback while the authoritative IP Helper table catches up.
	if nowNanos()-h.at > 250_000_000 {
		// Expired UDP hints can still pair a later CLOSE with its CONNECT.
		if key.network != "udp" {
			delete(o.hints, key)
			delete(o.endpoints, h.endpoint)
		}
		return 0
	}
	return h.pid
}

type ownerBuffer struct {
	data []byte
	size uint32
}

func (b *ownerBuffer) lookup(f Flow, read func([]byte, *uint32) uintptr) uint32 {
	// The first attempt already contains space for a typical table. The
	// Windows API returns the required size when the table grows.
	const maxTable = 16 << 20
	if b.data == nil {
		b.data = make([]byte, 16<<10)
	}
	for range 4 {
		b.size = uint32(len(b.data))
		status := read(b.data, &b.size)
		if status == 0 {
			if int(b.size) > len(b.data) {
				return 0
			}
			return tableOwner(b.data[:b.size], f)
		}
		if status != uintptr(windows.ERROR_INSUFFICIENT_BUFFER) || b.size < 4 || b.size > maxTable {
			return 0
		}
		b.data = make([]byte, min(maxTable, max(int(b.size), 2*len(b.data))))
	}
	return 0
}

func (b *ownerBuffer) ownerTable(f Flow) uint32 {
	family := uintptr(windows.AF_INET6)
	if f.Source.Addr().Is4() {
		family = windows.AF_INET
	}
	proc := getTCPTable
	tableClass := uintptr(5) // TCP_TABLE_OWNER_PID_ALL
	if f.Network == "udp" {
		proc = getUDPTable
		tableClass = 1 // UDP_TABLE_OWNER_PID
	}
	if err := proc.Find(); err != nil {
		return 0
	}
	return b.lookup(f, func(data []byte, size *uint32) uintptr {
		status, _, _ := proc.Call(uintptr(unsafe.Pointer(&data[0])), uintptr(unsafe.Pointer(size)), 0, family, tableClass, 0)
		return status
	})
}

func (o *owners) processName(pid uint32) string {
	if pid == 0 {
		return ""
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	// A PID alone is not a stable identity. Check its creation time before
	// reusing a cached path, including after process termination and PID reuse.
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) != nil {
		return ""
	}
	o.mu.Lock()
	info, ok := o.names[pid]
	o.mu.Unlock()
	if ok && info.created == created {
		return info.name
	}
	if o.image == nil {
		o.image = make([]uint16, 32768)
	}
	buf := o.image
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil || size > uint32(len(buf)) {
		return ""
	}
	name := strings.ReplaceAll(windows.UTF16ToString(buf[:size]), "/", `\`)
	o.mu.Lock()
	if len(o.names) >= 8192 {
		clear(o.names)
	}
	o.names[pid] = processInfo{created, name}
	o.mu.Unlock()
	return name
}

func (o *owners) identify(f Flow) Flow {
	// Socket events often precede the first packet. The IP Helper table is
	// the fallback for sockets that predate capture and unconnected UDP.
	// Never sleep on the packet path when attribution is unavailable.
	f.PID = o.hint(f)
	// UDP CONNECT can report System even for our own transport socket.
	// Confirm with IP Helper. Keep ambiguous ownership unknown.
	if f.PID == 0 || f.Network == "udp" && f.PID == 4 {
		f.PID = o.table.ownerTable(f)
	}
	if f.PID != uint32(os.Getpid()) {
		f.App = o.processName(f.PID)
	}
	return f
}
