//go:build windows && amd64

package packet

import (
	"encoding/binary"

	"gvisor.dev/gvisor/pkg/tcpip/checksum"
	"gvisor.dev/gvisor/pkg/tcpip/header"
)

// Only after parsePacket and a tunnel decision. Windows may have left
// offload seeds instead of checksums. These locally generated packets end
// at our private TCP/UDP stack. No IP header or checksum is forwarded to
// the VPN. Avoid generating sums just to verify them immediately afterwards.
func (p packetInfo) localOffload(b []byte, a *divertAddress) bool {
	const outbound, loopback, impostor, ipv6 = 1 << 17, 1 << 18, 1 << 19, 1 << 20
	if p.fragment || a.Flags&(outbound|loopback|impostor) != outbound {
		return false
	}
	h := header.IPv4MinimumSize
	switch p.version {
	case 4:
		if a.Flags&ipv6 != 0 || b[0] != 0x45 || b[6]&0x80 != 0 || int(header.IPv4(b).TotalLength()) != len(b) {
			return false
		}
	case 6:
		h = header.IPv6MinimumSize
		if a.Flags&ipv6 == 0 || b[6] != p.protocol || int(header.IPv6(b).PayloadLength()) != len(b)-h {
			return false
		}
	default:
		return false
	}
	return p.protocol == 6 || (p.protocol == 17 && int(header.UDP(b[h:]).Length()) == len(b)-h)
}

// completeIPv4 handles one unfragmented IPv4 packet without IP options.
// On fallback both arguments are untouched, so the caller can use the DLL.
func completeIPv4(b []byte, a *divertAddress) bool {
	const (
		ipv6  = 1 << 20
		ipOK  = 1 << 21
		tcpOK = 1 << 22
		udpOK = 1 << 23
	)
	if len(b) < header.IPv4MinimumSize || b[0] != 0x45 || a == nil || a.Flags&ipv6 != 0 {
		return false
	}
	ip := header.IPv4(b)
	// Only DF may be set. Compare lengths as ints to reject trailing bytes
	// and oversized offload buffers even if they wrap in a uint16.
	if int(ip.TotalLength()) != len(b) || binary.BigEndian.Uint16(b[6:])&^0x4000 != 0 {
		return false
	}
	segment := b[header.IPv4MinimumSize:]
	var field []byte
	var valid uint32
	switch ip.Protocol() {
	case 6:
		if len(segment) < header.TCPMinimumSize {
			return false
		}
		n := int(header.TCP(segment).DataOffset())
		if n < header.TCPMinimumSize || n > len(segment) {
			return false
		}
		field, valid = segment[16:18], tcpOK
	case 17:
		if len(segment) < header.UDPMinimumSize ||
			int(header.UDP(segment).Length()) != len(segment) {
			return false
		}
		field, valid = segment[6:8], udpOK
	default:
		return false
	}

	// Do not infer checksum validity from WinDivert flags. An outgoing
	// IPv4 header can still have a zero checksum with IPChecksum set.
	// Share the address sum between the header and transport pseudo-header,
	// skipping the old IP checksum and discarding any transport offload seed.
	addresses := checksum.Checksum(b[12:20], 0)
	ip.SetChecksum(^checksum.Checksum(b[:10], addresses))
	// The largest possible sum of protocol and length is 17 + 65535 - 20.
	seed := checksum.Combine(addresses, uint16(len(segment))+uint16(ip.Protocol()))
	checksum.Put(field, 0)
	sum := ^checksum.Checksum(segment, seed)
	if sum == 0 && valid == udpOK {
		sum = 0xffff // RFC 768 reserves wire zero for an omitted checksum.
	}
	checksum.Put(field, sum)
	a.Flags |= ipOK | valid
	return true
}
