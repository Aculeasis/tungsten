package packet

import (
	"bytes"
	"context"
	"io"
	"net"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip/header"
)

func uploadPacket(payload []byte) []byte {
	p := append(syntheticPacket(4, 17, 0)[:28], payload...)
	ip := header.IPv4(p)
	ip.SetTTL(64)
	ip.SetTotalLength(uint16(len(p)))
	ip.SetChecksum(^ip.CalculateChecksum())
	header.UDP(p[20:]).SetLength(uint16(len(p) - 20))
	return p
}

func uploadStack(tb testing.TB, upstream net.Conn) (*userStack, context.CancelFunc) {
	tb.Helper()
	ctx, cancel := context.WithCancel(tb.Context())
	tb.Cleanup(func() { cancel(); upstream.Close() })
	route := Route{Profile: "test", Dial: func(context.Context, string, string) (net.Conn, error) {
		return upstream, nil
	}}
	u, err := newUserStack(ctx, func(flowKey) (context.Context, Route, bool) {
		return ctx, route, true
	}, func([]byte) {})
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { cancel(); u.close() })
	return u, cancel
}

func TestUDPUploadQueue(t *testing.T) {
	upstream, peer := net.Pipe()
	defer peer.Close()
	u, cancel := uploadStack(t, upstream)
	_ = peer.SetReadDeadline(time.Now().Add(3 * time.Second))
	// The first pipe write blocks until we read, leaving a burst queued.
	burst := [][]byte{[]byte("one"), {}, []byte("three"), bytes.Repeat([]byte{0xab}, 1200)}
	for _, msg := range burst {
		u.inject(uploadPacket(msg), 4)
	}
	buf := make([]byte, 65535)
	check := func(want []byte) {
		t.Helper()
		if n, err := peer.Read(buf); err != nil || !bytes.Equal(buf[:n], want) {
			t.Fatalf("got %d bytes, want one %d-byte datagram: %v", n, len(want), err)
		}
	}
	for _, msg := range burst {
		check(msg)
	}

	// Deliver the tail first. Reassembly presents multiple views to Read.
	payload := bytes.Repeat([]byte("fragmented"), 200)
	p := uploadPacket(payload)
	const split = 1200
	for _, part := range []struct {
		data   []byte
		flags  uint8
		offset uint16
	}{
		{p[20+split:], 0, split},
		{p[20 : 20+split], header.IPv4FlagMoreFragments, 0},
	} {
		f := append(p[:20:20], part.data...)
		ip := header.IPv4(f)
		ip.SetID(1)
		ip.SetFlagsFragmentOffset(part.flags, part.offset)
		ip.SetTotalLength(uint16(len(f)))
		ip.SetChecksum(0)
		ip.SetChecksum(^ip.CalculateChecksum())
		u.inject(f, 4)
	}
	check(payload)
	u.inject(uploadPacket([]byte("last")), 4)
	check([]byte("last"))
	cancel()
	if _, err := peer.Read(buf); err != io.EOF {
		t.Fatalf("expected relay shutdown: %v", err)
	}
}

type uploadSink struct {
	net.Conn
	ack chan int
}

func (s *uploadSink) Write(data []byte) (int, error) {
	s.ack <- len(data)
	return len(data), nil
}

// Keep one datagram in flight. A buffered acknowledgement lets the relay
// return from Write and go back to waiting while the sender wakes up.
func BenchmarkUDPUpload(b *testing.B) {
	for _, tc := range []struct {
		name string
		size int
	}{{"64", 64}, {"1200", 1200}} {
		b.Run(tc.name, func(b *testing.B) {
			upstream, peer := net.Pipe()
			defer peer.Close()
			sink := &uploadSink{upstream, make(chan int, 1)}
			u, _ := uploadStack(b, sink)
			p := uploadPacket(make([]byte, tc.size))
			timeout := time.NewTimer(30 * time.Second)
			defer timeout.Stop()
			packets := 0
			b.ReportAllocs()
			for b.Loop() {
				u.inject(p, 4)
				select {
				case n := <-sink.ack:
					if n != tc.size {
						b.Fatalf("got %d bytes, want %d", n, tc.size)
					}
				case <-timeout.C:
					b.Fatal("upload stalled")
				}
				// Reset between groups so long benchmarks retain a stall check
				// without measuring a timer operation on every datagram.
				packets++
				if packets%4096 == 0 {
					timeout.Reset(30 * time.Second)
				}
			}
		})
	}
}
