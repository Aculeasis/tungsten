package packet

import (
	"encoding/binary"
	"net/netip"
	"testing"
)

func syntheticPacket(v byte, proto byte, flags byte) []byte {
	h := 20
	if v == 6 {
		h = 40
	}
	th := 8
	if proto == 6 {
		th = 20
	}
	b := make([]byte, h+th+4)
	if v == 4 {
		b[0] = 0x45
		binary.BigEndian.PutUint16(b[2:4], uint16(len(b)))
		b[9] = proto
		copy(b[12:16], []byte{192, 0, 2, 10})
		copy(b[16:20], []byte{198, 51, 100, 20})
	} else {
		b[0] = 0x60
		binary.BigEndian.PutUint16(b[4:6], uint16(len(b)-40))
		b[6] = proto
		src := netip.MustParseAddr("2001:db8::10").As16()
		dst := netip.MustParseAddr("2001:db8:1::20").As16()
		copy(b[8:24], src[:])
		copy(b[24:40], dst[:])
	}
	binary.BigEndian.PutUint16(b[h:h+2], 12345)
	binary.BigEndian.PutUint16(b[h+2:h+4], 443)
	if proto == 6 {
		b[h+12] = 0x50
		b[h+13] = flags
	} else {
		binary.BigEndian.PutUint16(b[h+4:h+6], uint16(th+4))
	}
	return b
}

func TestParsePacket(t *testing.T) {
	for _, v := range []byte{4, 6} {
		for _, proto := range []byte{6, 17} {
			b := syntheticPacket(v, proto, 2)
			p, err := parsePacket(b)
			if err != nil || p.version != v || p.protocol != proto || p.flow.Source.Port() != 12345 || p.flow.Destination.Port() != 443 {
				t.Fatalf("v%d proto%d: %+v %v", v, proto, p, err)
			}
			if proto == 6 && p.tcpFlags != 2 {
				t.Fatal("wrong flags")
			}
			for i := 0; i < len(b); i++ {
				if _, err := parsePacket(b[:i]); err == nil {
					t.Fatalf("accepted truncated packet at %d", i)
				}
			}
		}
	}
}

func TestIPv4Fragments(t *testing.T) {
	b := syntheticPacket(4, 17, 0)
	binary.BigEndian.PutUint16(b[4:6], 42)
	binary.BigEndian.PutUint16(b[6:8], 0x2000)
	p, err := parsePacket(b)
	if err != nil || !p.fragment || !p.first {
		t.Fatalf("first: %+v %v", p, err)
	}
	binary.BigEndian.PutUint16(b[6:8], 1)
	q, err := parsePacket(b)
	if err != nil || !q.fragment || q.first || p.fragmentKey() != q.fragmentKey() {
		t.Fatalf("later: %+v %v", q, err)
	}
}

func TestIPv6Fragment(t *testing.T) {
	b := syntheticPacket(6, 17, 0)
	expanded := make([]byte, len(b)+8)
	copy(expanded[:40], b[:40])
	copy(expanded[48:], b[40:])
	expanded[6] = 44
	expanded[40] = 17
	binary.BigEndian.PutUint16(expanded[4:6], uint16(len(expanded)-40))
	binary.BigEndian.PutUint32(expanded[44:48], 42)
	p, err := parsePacket(expanded)
	if err != nil || !p.fragment || !p.first {
		t.Fatalf("first: %+v %v", p, err)
	}
	expanded[43] = 8
	q, err := parsePacket(expanded)
	if err != nil || q.first || p.fragmentKey() != q.fragmentKey() {
		t.Fatalf("later: %+v %v", q, err)
	}
}

func TestIPv6FragmentWithDestinationOptions(t *testing.T) {
	b := syntheticPacket(6, 17, 0)
	first := make([]byte, len(b)+16)
	copy(first, b[:40])
	first[6], first[40], first[48] = 44, 60, 17 // Fragment, Destination Options, UDP.
	first[43] = 1                               // More fragments.
	binary.BigEndian.PutUint16(first[4:6], uint16(len(first)-40))
	copy(first[56:], b[40:])
	p, err := parsePacket(first)
	if err != nil || !p.first || p.flow.Network != "udp" {
		t.Fatal("invalid first fragment", err)
	}
	first[43] = 16
	q, err := parsePacket(first)
	if err != nil || q.first || p.fragmentKey() != q.fragmentKey() {
		t.Fatal("later fragment lost the decision following Destination Options")
	}
}

func FuzzParsePacket(f *testing.F) {
	f.Add(syntheticPacket(4, 6, 2))
	f.Add(syntheticPacket(6, 17, 0))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) { _, _ = parsePacket(b) })
}

func BenchmarkParsePacket(b *testing.B) {
	p := syntheticPacket(6, 6, 0x10)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = parsePacket(p)
	}
}
