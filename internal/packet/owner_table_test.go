package packet

import (
	"encoding/binary"
	"net/netip"
	"testing"
)

func TestTableOwner(t *testing.T) {
	for _, v := range []byte{4, 6} {
		for _, proto := range []byte{6, 17} {
			p, err := parsePacket(syntheticPacket(v, proto, 2))
			if err != nil {
				t.Fatal(err)
			}
			f := p.flow
			size := 12
			if v == 6 {
				size = 28
			}
			if proto == 6 {
				size = 24
				if v == 6 {
					size = 56
				}
			}
			b := make([]byte, 4+size)
			binary.LittleEndian.PutUint32(b, 1)
			row := b[4:]
			src, dst := f.Source.Addr(), f.Destination.Addr()
			switch {
			case v == 4 && proto == 6:
				a, c := src.As4(), dst.As4()
				copy(row[4:8], a[:])
				copy(row[12:16], c[:])
				binary.BigEndian.PutUint16(row[8:10], f.Source.Port())
				binary.BigEndian.PutUint16(row[16:18], f.Destination.Port())
				binary.LittleEndian.PutUint32(row[20:], 123)
			case v == 6 && proto == 6:
				a, c := src.As16(), dst.As16()
				copy(row[:16], a[:])
				copy(row[24:40], c[:])
				binary.BigEndian.PutUint16(row[20:22], f.Source.Port())
				binary.BigEndian.PutUint16(row[44:46], f.Destination.Port())
				binary.LittleEndian.PutUint32(row[52:], 123)
			case v == 4:
				a := src.As4()
				copy(row[:4], a[:])
				binary.BigEndian.PutUint16(row[4:6], f.Source.Port())
				binary.LittleEndian.PutUint32(row[8:], 123)
			default:
				a := src.As16()
				copy(row[:16], a[:])
				binary.BigEndian.PutUint16(row[20:22], f.Source.Port())
				binary.LittleEndian.PutUint32(row[24:], 123)
			}
			if got := tableOwner(b, f); got != 123 {
				t.Fatalf("v%d proto%d got %d", v, proto, got)
			}
			if got := tableOwner(b[:len(b)-1], f); got != 0 {
				t.Fatal("accepted truncated table")
			}
			if proto == 17 {
				dup := append(append([]byte(nil), b...), row...)
				binary.LittleEndian.PutUint32(dup, 2)
				binary.LittleEndian.PutUint32(dup[len(dup)-4:], 456)
				if tableOwner(dup, f) != 0 {
					t.Fatal("ambiguous UDP owner")
				}
				binary.LittleEndian.PutUint32(dup[size:size+4], 0)
				if tableOwner(dup, f) != 0 {
					t.Fatal("an unknown first owner was overwritten by a later PID")
				}
			}
			f.Source = netip.AddrPortFrom(src, 1)
			if tableOwner(b, f) != 0 {
				t.Fatal("matched wrong port")
			}
		}
	}
}

func BenchmarkTableOwner256(b *testing.B) {
	p, _ := parsePacket(syntheticPacket(4, 6, 2))
	table := make([]byte, 4+256*24)
	binary.LittleEndian.PutUint32(table, 256)
	for i := 0; i < 256; i++ {
		row := table[4+i*24 : 4+(i+1)*24]
		src, dst := p.flow.Source.Addr().As4(), p.flow.Destination.Addr().As4()
		copy(row[4:8], src[:])
		copy(row[12:16], dst[:])
		binary.BigEndian.PutUint16(row[8:10], uint16(i))
		binary.BigEndian.PutUint16(row[16:18], p.flow.Destination.Port())
		binary.LittleEndian.PutUint32(row[20:24], 123)
	}
	last := table[len(table)-24:]
	binary.BigEndian.PutUint16(last[8:10], p.flow.Source.Port())
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if tableOwner(table, p.flow) != 123 {
			b.Fatal("missing owner")
		}
	}
}
