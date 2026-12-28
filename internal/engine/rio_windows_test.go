//go:build windows && amd64 && tungstenriotest

package engine

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn"
	"github.com/amnezia-vpn/amneziawg-go/v3/device"
)

// Run only in the isolated test VM. WinRingBind listens on wildcard addresses
// even for loopback traffic. Never open these sockets during a local build.
func TestRIOBatches(t *testing.T) {
	if os.Getenv("TUNGSTEN_TEST_RIO_VM") != "1" || os.Getenv("TUNGSTEN_REQUIRE_OBSERVER") != "1" {
		t.Skip("requires an isolated Windows VM and the packaged module")
	}
	bind, ok := conn.NewWinRingBind().(*conn.WinRingBind)
	if !ok {
		t.Skip("registered I/O unavailable")
	}
	size := bind.BatchSize()
	if size < 2 || size > 128 {
		t.Fatal("invalid Windows batch size", size)
	}
	for family, ip := range []string{"127.0.0.1", "::1"} {
		t.Run(ip, func(t *testing.T) {
			receive, port, err := bind.Open(0)
			if err != nil {
				t.Fatal(err)
			}
			defer bind.Close()
			// A missing packet or a blocked receive must fail the test, not
			// hold the test process forever.
			timer := time.AfterFunc(15*time.Second, func() { bind.Close() })
			defer timer.Stop()
			addr := net.UDPAddr{IP: net.ParseIP(ip), Port: int(port)}
			peer, err := net.DialUDP("udp", nil, &addr)
			if err != nil {
				t.Fatal(err)
			}
			defer peer.Close()
			bufs, sizes, endpoints := make([][]byte, size), make([]int, size), make([]conn.Endpoint, size)
			for i := range bufs {
				bufs[i] = make([]byte, 1500)
			}
			expected := make(map[uint32][]byte)
			maxBatch := 0
			for base := 0; base < 2200; base += size {
				for i := range size {
					id := uint32(base + i)
					payload := bytes.Repeat([]byte{byte(id)}, 64+i)
					binary.BigEndian.PutUint32(payload, id)
					expected[id] = payload
					if _, err := peer.Write(payload); err != nil {
						t.Fatal(err)
					}
				}
				for len(expected) != 0 {
					n, err := receive[family](bufs, sizes, endpoints)
					if err != nil || n <= 0 || n > size {
						t.Fatal(n, err)
					}
					maxBatch = max(maxBatch, n)
					for i := range n {
						data := bufs[i][:sizes[i]]
						if len(data) < 4 || endpoints[i].DstToString() != peer.LocalAddr().String() {
							t.Fatal("bad datagram or endpoint")
						}
						id := binary.BigEndian.Uint32(data)
						if !bytes.Equal(expected[id], data) {
							t.Fatalf("unexpected datagram %d", id)
						}
						delete(expected, id)
					}
				}
			}
			if maxBatch == 1 {
				t.Error("receiver never returned multiple queued packets")
			}
			// A datagram larger than the RIO slot is skipped. A valid datagram
			// larger than the caller's buffer is reported separately, without
			// discarding either good neighbor in the same completion batch.
			for _, payload := range [][]byte{{1}, make([]byte, 4096), {0, 0}, {2}} {
				if _, err := peer.Write(payload); err != nil {
					t.Fatal(err)
				}
			}
			small := [][]byte{{0}, {0}, {0}, {0}}
			var received [3]bool
			short := false
			for !short || !received[1] || !received[2] {
				n, err := receive[family](small, sizes, endpoints)
				if errors.Is(err, io.ErrShortBuffer) && n == 0 && !short {
					short = true
					continue
				}
				if err != nil || n <= 0 || n > len(small) {
					t.Fatal("unexpected receive result near oversize", n, err)
				}
				for i := range n {
					id := small[i][0]
					if sizes[i] != 1 || id < 1 || id > 2 || received[id] {
						t.Fatal("duplicate or corrupted datagram near oversize", sizes[i], id)
					}
					received[id] = true
				}
			}
			target, err := bind.ParseEndpoint(peer.LocalAddr().String())
			if err != nil {
				t.Fatal(err)
			}
			if err := peer.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			var data [256]byte
			// A single oversized datagram must not suppress the next one.
			large := make([]byte, device.MaxMessageSize+1)
			if err := bind.Send([][]byte{{1}, large, {2}}, target); !errors.Is(err, io.ErrShortBuffer) {
				t.Fatal("expected oversize error", err)
			}
			seen := [3]bool{}
			for range 2 {
				n, err := peer.Read(data[:])
				if err != nil || n != 1 || data[0] < 1 || data[0] > 2 || seen[data[0]] {
					t.Fatal("lost, duplicate or corrupted datagram next to oversize", n, err)
				}
				seen[data[0]] = true
			}
			for base := 0; base < 2200; base += size {
				for i := range bufs {
					id := uint32(base + i)
					payload := bytes.Repeat([]byte{byte(id)}, 64+i)
					binary.BigEndian.PutUint32(payload, id)
					expected[id] = payload
					bufs[i] = payload
				}
				if err := bind.Send(bufs, target); err != nil {
					t.Fatal(err)
				}
				for len(expected) != 0 {
					n, err := peer.Read(data[:])
					if err != nil || n < 4 {
						t.Fatal(n, err)
					}
					id := binary.BigEndian.Uint32(data[:])
					if !bytes.Equal(expected[id], data[:n]) {
						t.Fatalf("unexpected outbound datagram %d", id)
					}
					delete(expected, id)
				}
			}
			done := make(chan error, 1)
			go func() {
				_, err := receive[family](bufs, sizes, endpoints)
				done <- err
			}()
			closed := make(chan error, 1)
			go func() { closed <- bind.Close() }()
			select {
			case err := <-closed:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("close did not finish")
			}
			if err := bind.Send(bufs, target); !errors.Is(err, net.ErrClosed) {
				t.Fatal("send after close", err)
			}
			select {
			case err := <-done:
				if !errors.Is(err, net.ErrClosed) {
					t.Fatal("unexpected close result", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("close did not release the reader")
			}
		})
	}
	// Both families post the full ring before the very first receive.
	// Closing an idle bind must drain those cancellations before reuse.
	for i := range 12 {
		if _, _, err := bind.Open(0); err != nil {
			t.Fatal("open after close", i, err)
		}
		if _, _, err := bind.Open(0); !errors.Is(err, conn.ErrBindAlreadyOpen) {
			t.Fatal("duplicate open", err)
		}
		if err := bind.Close(); err != nil {
			t.Fatal("idle close", i, err)
		}
	}
}
