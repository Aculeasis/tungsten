package packet

import (
	"encoding/binary"
	"net/netip"
)

// Windows IP Helper owner-PID tables use native little-endian DWORDs,
// except address and port bytes, which are in network order.
func tableOwner(data []byte, f Flow) uint32 {
	if len(data) < 4 || (f.Network != "tcp" && f.Network != "udp") {
		return 0
	}
	v4 := f.Source.Addr().Is4()
	var size, portOffset int
	switch {
	case v4 && f.Network == "tcp":
		size, portOffset = 24, 8
	case !v4 && f.Network == "tcp":
		size, portOffset = 56, 20
	case v4 && f.Network == "udp":
		size, portOffset = 12, 4
	default:
		size, portOffset = 28, 20
	}
	count := int(binary.LittleEndian.Uint32(data[:4]))
	if count > (len(data)-4)/size {
		return 0
	}
	var found uint32
	for i := 0; i < count; i++ {
		row := data[4+i*size : 4+(i+1)*size]
		// Almost every row belongs to another port. Decode addresses only
		// for candidates, especially on hosts with large TCP tables.
		if binary.BigEndian.Uint16(row[portOffset:]) != f.Source.Port() {
			continue
		}
		var local netip.Addr
		var remote netip.AddrPort
		var pid uint32
		switch {
		case v4 && f.Network == "tcp":
			local = netip.AddrFrom4([4]byte(row[4:8]))
			remote = netip.AddrPortFrom(netip.AddrFrom4([4]byte(row[12:16])), binary.BigEndian.Uint16(row[16:18]))
			pid = binary.LittleEndian.Uint32(row[20:24])
		case !v4 && f.Network == "tcp":
			local = netip.AddrFrom16([16]byte(row[:16])).Unmap()
			remote = netip.AddrPortFrom(netip.AddrFrom16([16]byte(row[24:40])).Unmap(), binary.BigEndian.Uint16(row[44:46]))
			pid = binary.LittleEndian.Uint32(row[52:56])
		case v4:
			local = netip.AddrFrom4([4]byte(row[:4]))
			pid = binary.LittleEndian.Uint32(row[8:12])
		default:
			local = netip.AddrFrom16([16]byte(row[:16])).Unmap()
			pid = binary.LittleEndian.Uint32(row[24:28])
		}
		if local != f.Source.Addr() && !(f.Network == "udp" && local.IsUnspecified()) {
			continue
		}
		if f.Network == "tcp" && remote != f.Destination {
			continue
		}
		// Shared UDP endpoints can have multiple owners. Do not guess.
		if pid == 0 || found != 0 && found != pid {
			return 0
		}
		found = pid
	}
	return found
}
