package packet

import (
	"encoding/binary"
	"errors"
	"net/netip"
)

var errPacket = errors.New("unsupported or malformed IP packet")

type packetInfo struct {
	flow                Flow
	version             byte
	tcpFlags            byte
	tcpSequence, tcpAck uint32
	fragment            bool
	first               bool
	fragmentID          uint32
	protocol            byte
	payload             int
	source, destination netip.Addr
}

// parsePacket only reads packet headers. It never retains the input buffer.
// Non-first fragments have no transport ports and need the first fragment's
// decision. Unsupported extension headers are rejected rather than guessed.
func parsePacket(b []byte) (packetInfo, error) {
	var p packetInfo
	if len(b) < 1 {
		return p, errPacket
	}
	p.version = b[0] >> 4
	offset := 0
	switch p.version {
	case 4:
		if len(b) < 20 {
			return p, errPacket
		}
		offset = int(b[0]&15) * 4
		total := int(binary.BigEndian.Uint16(b[2:4]))
		if offset < 20 || offset > len(b) || total < offset || total > len(b) {
			return p, errPacket
		}
		b = b[:total]
		p.source = netip.AddrFrom4([4]byte(b[12:16]))
		p.destination = netip.AddrFrom4([4]byte(b[16:20]))
		p.protocol = b[9]
		fr := binary.BigEndian.Uint16(b[6:8])
		p.fragment = fr&0x3fff != 0
		p.first = fr&0x1fff == 0
		p.fragmentID = uint32(binary.BigEndian.Uint16(b[4:6]))
	case 6:
		if len(b) < 40 {
			return p, errPacket
		}
		total := 40 + int(binary.BigEndian.Uint16(b[4:6]))
		if total > len(b) {
			return p, errPacket
		}
		b = b[:total]
		p.source = netip.AddrFrom16([16]byte(b[8:24])).Unmap()
		p.destination = netip.AddrFrom16([16]byte(b[24:40])).Unmap()
		p.protocol = b[6]
		p.first = true
		offset = 40
		for count := 0; count < 8; count++ {
			switch p.protocol {
			case 0, 43, 60:
				if offset+2 > len(b) {
					return p, errPacket
				}
				next, length := b[offset], (int(b[offset+1])+1)*8
				if offset+length > len(b) {
					return p, errPacket
				}
				offset += length
				p.protocol = next
			case 44:
				if offset+8 > len(b) || p.fragment {
					return p, errPacket
				}
				p.fragment = true
				p.first = binary.BigEndian.Uint16(b[offset+2:offset+4])&0xfff8 == 0
				p.fragmentID = binary.BigEndian.Uint32(b[offset+4 : offset+8])
				p.protocol = b[offset]
				offset += 8
				if !p.first {
					return p, nil
				}
			default:
				goto transport
			}
		}
		return p, errPacket
	default:
		return p, errPacket
	}
transport:
	if p.fragment && !p.first {
		return p, nil
	}
	switch p.protocol {
	case 6:
		if offset+20 > len(b) {
			return p, errPacket
		}
		headerLen := int(b[offset+12]>>4) * 4
		if headerLen < 20 || offset+headerLen > len(b) {
			return p, errPacket
		}
		p.flow.Network = "tcp"
		p.tcpFlags = b[offset+13]
		p.tcpSequence = binary.BigEndian.Uint32(b[offset+4 : offset+8])
		p.tcpAck = binary.BigEndian.Uint32(b[offset+8 : offset+12])
		p.payload = len(b) - offset - headerLen
	case 17:
		if offset+8 > len(b) {
			return p, errPacket
		}
		if binary.BigEndian.Uint16(b[offset+4:offset+6]) < 8 {
			return p, errPacket
		}
		p.flow.Network = "udp"
		p.payload = len(b) - offset - 8
	default:
		return p, errPacket
	}
	p.flow.Source = netip.AddrPortFrom(p.source, binary.BigEndian.Uint16(b[offset:offset+2]))
	p.flow.Destination = netip.AddrPortFrom(p.destination, binary.BigEndian.Uint16(b[offset+2:offset+4]))
	return p, nil
}

type flowKey struct {
	network             string
	source, destination netip.AddrPort
}

func keyFor(f Flow) flowKey {
	return flowKey{f.Network, f.Source, f.Destination}
}

type fragmentKey struct {
	source, destination netip.Addr
	id                  uint32
	protocol            byte
}

func (p packetInfo) fragmentKey() fragmentKey {
	protocol := p.protocol
	if p.version == 6 {
		// RFC 8200 §4.5 identifies IPv6 fragments by addresses and ID.
		// Only the first fragment contains any following extension headers.
		protocol = 0
	}
	return fragmentKey{p.source, p.destination, p.fragmentID, protocol}
}
