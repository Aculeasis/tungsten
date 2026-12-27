//go:build windows && amd64

package packet

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"

	"tungsten/internal/engine"
	"tungsten/internal/model"
)

// memoryWire substitutes only for driver reinjection. No OS interception is
// started. Packets returned by the real user stack enter the application stack.
type memoryWire struct {
	link *channel.Endpoint
	rx   atomic.Uint64
}

func (w *memoryWire) inject(b []byte, _ *divertAddress) error {
	w.rx.Add(1)
	injectTestPacket(w.link, b)
	return nil
}
func (*memoryWire) fixChecksums([]byte, *divertAddress) bool { return true }

// localSocksEcho implements a minimal SOCKS CONNECT server. The connected
// stream echoes locally and never opens a destination socket.
func localSocksEcho(t *testing.T) (string, <-chan netip.AddrPort) {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	destinations := make(chan netip.AddrPort, 4)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(10 * time.Second))
				var greeting [2]byte
				if _, err := io.ReadFull(c, greeting[:]); err != nil || greeting[0] != 5 {
					return
				}
				if _, err := io.CopyN(io.Discard, c, int64(greeting[1])); err != nil {
					return
				}
				if _, err := c.Write([]byte{5, 0}); err != nil {
					return
				}
				var request [10]byte
				if _, err := io.ReadFull(c, request[:]); err != nil || request[0] != 5 || request[1] != 1 || request[3] != 1 {
					return
				}
				dst := netip.AddrPortFrom(netip.AddrFrom4([4]byte(request[4:8])), uint16(request[8])<<8|uint16(request[9]))
				select {
				case destinations <- dst:
				default:
					return
				}
				if _, err := c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0}); err != nil {
					return
				}
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	return l.Addr().String(), destinations
}

func TestTransparentProfilesThroughSocks(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	type profile struct {
		session *engine.Session
		dst     netip.AddrPort
		seen    <-chan netip.AddrPort
	}
	profiles := make(map[string]profile)
	for id, dst := range map[string]string{"one": "198.51.100.20:4321", "two": "198.51.100.21:4321"} {
		addr, seen := localSocksEcho(t)
		_, port, err := net.SplitHostPort(addr)
		if err != nil {
			t.Fatal(err)
		}
		cfg := fmt.Sprintf(`{"outbounds":[{"protocol":"socks","settings":{"address":"127.0.0.1","port":%s}}]}`, port)
		s, err := engine.Open(ctx, model.Profile{Kind: "socks5", Native: cfg})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		profiles[id] = profile{s, netip.MustParseAddrPort(dst), seen}
	}
	local := netip.MustParseAddr("192.0.2.10")
	client, link := newIPv4TestClient(t, local)
	defer func() { client.Close(); link.Close(); client.Wait() }()
	c, _ := testCapture(func(f Flow) Route {
		for id, p := range profiles {
			if f.Destination == p.dst {
				return Route{Profile: id, Dial: p.session.Dial}
			}
		}
		return Route{Block: true}
	})
	defer c.cancel()
	w := &memoryWire{link: link}
	c.wire = w
	u, err := newUserStack(c.ctx, c.lookup, c.deliver)
	if err != nil {
		t.Fatal(err)
	}
	c.stack = u
	u.finished = c.finish
	defer func() { c.cancel(); u.close() }()
	pumpCtx, stopPump := context.WithCancel(ctx)
	pumpDone := make(chan struct{})
	var tx atomic.Uint64
	go func() {
		defer close(pumpDone)
		var addr, out [1]divertAddress
		for {
			p := link.ReadContext(pumpCtx)
			if p == nil {
				return
			}
			v := p.ToView()
			tx.Add(1)
			err := c.processBatch(v.AsSlice(), addr[:], out[:], func([]byte, []divertAddress) error {
				// No direct route is expected in this test.
				return fmt.Errorf("unexpected direct packet")
			})
			v.Release()
			p.DecRef()
			if err != nil {
				return
			}
		}
	}()
	defer func() { stopPump(); <-pumpDone }()
	dial := func(id string) net.Conn {
		t.Helper()
		p := profiles[id]
		dst := tcpip.FullAddress{NIC: 1, Addr: testAddress(p.dst.Addr()), Port: p.dst.Port()}
		conn, err := gonet.DialContextTCP(ctx, client, dst, ipv4.ProtocolNumber)
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		select {
		case got := <-p.seen:
			if got != p.dst {
				t.Fatal("wrong SOCKS destination")
			}
		case <-ctx.Done():
			conn.Close()
			t.Fatal("SOCKS connection timed out")
		}
		return conn
	}
	exchange := func(conn net.Conn, payload string) {
		t.Helper()
		if _, err := conn.Write([]byte(payload)); err != nil {
			t.Fatal(err)
		}
		reply := make([]byte, len(payload))
		if _, err := io.ReadFull(conn, reply); err != nil || string(reply) != payload {
			t.Fatalf("echo failed: %v", err)
		}
	}
	one := dial("one")
	defer one.Close()
	two := dial("two")
	defer two.Close()
	exchange(one, "first")
	exchange(two, "second")
	if tx.Load() == 0 || w.rx.Load() == 0 {
		t.Fatal("missing captured or returned packets")
	}
	for _, p := range profiles {
		s := p.session.Snapshot()
		if s.Tx == 0 || s.Rx == 0 {
			t.Fatal("missing session traffic counters")
		}
	}
	// Confirmed streams survive an arbitrarily long idle period.
	c.expireAt(nowNanos() + int64(24*time.Hour))
	c.StopProfile("one")
	exchange(two, "still connected")
	_ = one.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := one.Read(make([]byte, 1)); err == nil {
		t.Fatal("stopped profile still readable")
	} else if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
		t.Fatal("stopped profile did not close the application stream")
	}
}
