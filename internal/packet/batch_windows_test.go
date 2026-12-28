//go:build windows && amd64

package packet

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"testing"
	"time"
)

func TestBatchBorrowsDirectRunsAndPreservesMetadata(t *testing.T) {
	c, _ := testCapture(func(f Flow) Route { return Route{Block: f.Source.Port() == 12346} })
	defer c.cancel()
	var addr [3]divertAddress
	var data []byte
	var expected []byte
	for i := 0; i < 3; i++ {
		p := syntheticPacket(4, 6, 2)
		binary.BigEndian.PutUint16(p[20:22], uint16(12345+i))
		addr[i].Flags = uint32(i + 1)
		data = append(data, p...)
		if i != 1 {
			expected = append(expected, p...)
		}
	}
	calls := 0
	var got []byte
	var flags []uint32
	err := c.processBatch(data, addr[:], func(p []byte, a []divertAddress) error {
		i := 2 * calls
		if len(a) != 1 || len(p) == 0 || i >= len(addr) || &a[0] != &addr[i] || &p[0] != &data[i*len(data)/len(addr)] {
			t.Fatal("copied or reordered direct packet")
		}
		calls++
		got = append(got, p...)
		for _, address := range a {
			flags = append(flags, address.Flags)
		}
		return nil
	})
	if err != nil || calls != 2 || !bytes.Equal(got, expected) || len(flags) != 2 || flags[0] != 1 || flags[1] != 3 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

// Five live in-memory UDP mappings exercise policy lookup and the user stack.
// The transport is a pipe and does not create external sockets.
func BenchmarkFiveProfilesMemory(b *testing.B) {
	dialed := make(chan struct{}, 5)
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		a, peer := net.Pipe()
		context.AfterFunc(ctx, func() { peer.Close() })
		go func() { defer peer.Close(); _, _ = io.Copy(io.Discard, peer) }()
		dialed <- struct{}{}
		return a, nil
	}
	c, _ := testCapture(func(f Flow) Route {
		return Route{Profile: fmt.Sprint(f.Source.Port()), Dial: dial}
	})
	defer c.cancel()
	u, err := newUserStack(c.ctx, c.lookup, func([]byte) {})
	if err != nil {
		b.Fatal(err)
	}
	c.stack = u
	defer u.close()
	var packets [5][]byte
	var addr divertAddress
	for i := range packets {
		p := syntheticPacket(4, 17, 0)
		binary.BigEndian.PutUint16(p[20:22], uint16(12000+i))
		var sum uint32
		for j := 0; j < 20; j += 2 {
			sum += uint32(binary.BigEndian.Uint16(p[j : j+2]))
		}
		for sum>>16 != 0 {
			sum = (sum & 0xffff) + (sum >> 16)
		}
		binary.BigEndian.PutUint16(p[10:12], ^uint16(sum))
		packets[i] = p
		c.handlePacket(p, &addr)
	}
	for range packets {
		select {
		case <-dialed:
		case <-time.After(3 * time.Second):
			b.Fatal("UDP mapping not established")
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.handlePacket(packets[i%len(packets)], &addr)
	}
}

func TestBatchRejectsInvalidLengths(t *testing.T) {
	c, _ := testCapture(func(Flow) Route { return Route{} })
	defer c.cancel()
	p := syntheticPacket(4, 6, 2)
	p[2], p[3] = 0, 1
	var addr [1]divertAddress
	if err := c.processBatch(p, addr[:], func([]byte, []divertAddress) error { t.Fatal("sent invalid batch"); return nil }); err == nil {
		t.Fatal("invalid packet accepted")
	}
}

func BenchmarkDirectBatch(b *testing.B) {
	for _, batch := range []bool{false, true} {
		name := "single"
		if batch {
			name = "batch32"
		}
		b.Run(name, func(b *testing.B) {
			c, w := testCapture(func(Flow) Route { return Route{} })
			defer c.cancel()
			var addr [batchSize]divertAddress
			var packet []byte
			for i := 0; i < batchSize; i++ {
				packet = append(packet, syntheticPacket(4, 6, 0x10)...)
			}
			c.handlePacket(packet[:len(packet)/batchSize], &addr[0])
			data := make([]byte, len(packet))
			send := func(_ []byte, a []divertAddress) error { w.count += len(a); return nil }
			b.ReportAllocs()
			b.SetBytes(int64(len(packet)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				copy(data, packet)
				if batch {
					if err := c.processBatch(data, addr[:], send); err != nil {
						b.Fatal(err)
					}
				} else {
					step := len(data) / batchSize
					for j := 0; j < batchSize; j++ {
						c.handlePacket(data[j*step:(j+1)*step], &addr[j])
					}
				}
			}
		})
	}
}
