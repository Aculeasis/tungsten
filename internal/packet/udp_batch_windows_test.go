//go:build windows && amd64

package packet

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"testing"
)

// Two wildcard binds per family. The second port always belongs to an
// application that must be blocked, even in a batch with direct packets.
func udpRows(family int, pid uint32) []byte {
	size := [2]int{12, 28}[family]
	data := make([]byte, 4+2*size)
	binary.LittleEndian.PutUint32(data, 2)
	for i, owner := range []uint32{pid, 456} {
		row := data[4+i*size:]
		binary.BigEndian.PutUint16(row[size-8:], uint16(12345+i))
		binary.LittleEndian.PutUint32(row[size-4:], owner)
	}
	return data
}

func TestUDPBatchSourceIdentity(t *testing.T) {
	// Two specific binds on the same port may have different owners.
	rows := udpRows(0, 123)
	copy(rows[4:], []byte{192, 0, 2, 1})
	copy(rows[16:], []byte{192, 0, 2, 2})
	binary.BigEndian.PutUint16(rows[20:], 12345)
	var batch udpBatch
	reads := 0
	read := func(int, Flow) []byte {
		reads++
		if reads == 1 {
			return nil
		}
		return rows
	}
	f := Flow{Network: "udp", Source: netip.MustParseAddrPort("192.0.2.1:12345")}
	if batch.owner(f, read) != 0 || batch.owner(f, read) != 123 {
		t.Fatal("failed snapshot prevented retry")
	}
	f.Destination = netip.MustParseAddrPort("198.51.100.1:443")
	if batch.owner(f, read) != 123 {
		t.Fatal("destination changed the UDP owner")
	}
	f.Source = netip.MustParseAddrPort("192.0.2.2:12345")
	if batch.owner(f, read) != 456 || reads != 2 {
		t.Fatal("reused a different local address or reread a valid snapshot")
	}
}

func TestUDPBatchSnapshotLifetime(t *testing.T) {
	c, _ := testCapture(func(f Flow) Route { return Route{Block: f.PID != 123} })
	defer c.cancel()
	var reads [2]int
	pid := uint32(123)
	c.identify = func(f Flow, batch *udpBatch) Flow {
		f.PID = batch.owner(f, func(family int, _ Flow) []byte {
			reads[family]++
			if pid == 0 {
				return nil
			}
			return udpRows(family, pid)
		})
		if f.PID != 0 {
			f.App = "synthetic.exe"
		}
		return f
	}
	var data []byte
	var addresses [batchSize]divertAddress
	for i := range addresses {
		p := syntheticPacket([]byte{4, 6}[i%2], 17, 0)
		binary.BigEndian.PutUint16(p[len(p)-12:], uint16(12345+i/2%2))
		data = append(data, p...)
	}
	run := func(want int) {
		t.Helper()
		direct := 0
		err := c.processBatch(data, addresses[:], func(_ []byte, a []divertAddress) error {
			direct += len(a)
			return nil
		})
		if err != nil || direct != want {
			t.Fatalf("direct=%d want %d, err=%v", direct, want, err)
		}
	}
	run(batchSize / 2)
	if reads != [2]int{1, 1} {
		t.Fatalf("table reads per family: %v", reads)
	}
	pid = 457 // no socket event
	run(0)
	pid = 123
	run(batchSize / 2)
	pid = 0 // failed reads cannot reuse the previous buffers
	run(0)
}

func TestUDPBatchSocketEvent(t *testing.T) {
	c, _ := testCapture(func(f Flow) Route { return Route{Block: f.PID != 123} })
	defer c.cancel()
	p := syntheticPacket(4, 17, 0)
	info, _ := parsePacket(p)
	other := bytes.Clone(p)
	binary.BigEndian.PutUint16(other[20:], 12346)
	data := bytes.Join([][]byte{p, other, p}, nil)
	pid, reads, sent := uint32(123), 0, 0
	c.identify = func(f Flow, batch *udpBatch) Flow {
		f.PID = batch.owner(f, func(i int, _ Flow) []byte {
			reads++
			return udpRows(i, pid)
		})
		f.App = "synthetic.exe"
		return f
	}
	err := c.processBatch(data, make([]divertAddress, 3), func(_ []byte, a []divertAddress) error {
		sent += len(a)
		pid = 457
		c.retireOtherOwner(keyFor(info.flow), pid)
		return nil
	})
	if err != nil || reads != 2 || sent != 1 {
		t.Fatalf("reads=%d sent=%d err=%v", reads, sent, err)
	}
}

// Benchmark real IP Helper calls on our own socket. No traffic or driver.
func BenchmarkUDPBatchOwner(b *testing.B) {
	sock, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		b.Fatal(err)
	}
	defer sock.Close()
	p := syntheticPacket(4, 17, 0)
	copy(p[12:16], net.IPv4(127, 0, 0, 1).To4())
	binary.BigEndian.PutUint16(p[20:], sock.LocalAddr().(*net.UDPAddr).AddrPort().Port())
	for _, n := range []int{1, 4, 8, batchSize} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			c, _ := testCapture(func(Flow) Route { return Route{Block: true} })
			defer c.cancel()
			c.identify = newOwners().identify
			data, addresses := bytes.Repeat(p, n), make([]divertAddress, n)
			sent := 0
			send := func(_ []byte, a []divertAddress) error { sent += len(a); return nil }
			b.ReportAllocs()
			for b.Loop() {
				if err := c.processBatch(data, addresses, send); err != nil {
					b.Fatal(err)
				}
			}
			if sent != n*b.N {
				b.Fatal("loopback socket owner unavailable")
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(sent), "ns/datagram")
		})
	}
}
