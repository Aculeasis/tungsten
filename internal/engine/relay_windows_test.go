package engine

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/waiter"

	"tungsten/internal/model"
)

type relayDialProbe struct {
	tcpip.Endpoint
	queue   *waiter.Queue
	connect func() tcpip.Error
	result  tcpip.Error
	closed  int
}

func (p *relayDialProbe) NewRelayEndpoint(dst netip.AddrPort, _ tcpip.TransportProtocolNumber, q *waiter.Queue) (tcpip.Endpoint, tcpip.FullAddress, tcpip.Error) {
	p.queue = q
	return p, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFromSlice(dst.Addr().AsSlice()), Port: dst.Port()}, nil
}

func (p *relayDialProbe) Connect(tcpip.FullAddress) tcpip.Error { return p.connect() }
func (p *relayDialProbe) LastError() tcpip.Error                { return p.result }
func (p *relayDialProbe) Close()                                { p.closed++ }

func TestRelayConnectFailure(t *testing.T) {
	dst := netip.MustParseAddrPort("192.0.2.2:7000")
	for _, network := range []string{"tcp", "udp"} {
		p := &relayDialProbe{result: &tcpip.ErrConnectionRefused{}}
		p.connect = func() tcpip.Error {
			if network == "udp" {
				return p.result
			}
			// The notification may arrive before Connect returns.
			p.queue.Notify(waiter.WritableEvents)
			return &tcpip.ErrConnectStarted{}
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		c, err := dialRelay(ctx, p, dst, network == "udp")
		cancel()
		var op *net.OpError
		if c != nil || !errors.As(err, &op) || op.Op != "connect" || op.Net != network || op.Addr.String() != dst.String() || op.Err.Error() != p.result.String() {
			t.Fatalf("%s dial: %v", network, err)
		}
		if p.closed != 1 || !p.queue.IsEmpty() {
			t.Fatal("failed dial retained endpoint or waiter")
		}
	}
}

func TestRelayCancel(t *testing.T) {
	for _, when := range []string{"before", "pending", "ready"} {
		t.Run(when, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				p := &relayDialProbe{}
				if when == "before" {
					cancel()
				}
				p.connect = func() tcpip.Error {
					if when == "before" {
						t.Error("canceled dial reached Connect")
						return nil
					}
					if when == "ready" {
						cancel()
						p.queue.Notify(waiter.WritableEvents)
					}
					return &tcpip.ErrConnectStarted{}
				}
				done := make(chan error, 1)
				go func() {
					c, err := dialRelay(ctx, p, netip.MustParseAddrPort("192.0.2.2:7000"), false)
					if c != nil {
						t.Error("canceled dial returned a connection")
					}
					done <- err
				}()
				if when == "pending" {
					synctest.Wait()
					if p.queue.Events()&waiter.WritableEvents == 0 || p.closed != 0 {
						t.Fatal("expected pending connect")
					}
					cancel()
				}
				if err := <-done; err != context.Canceled || p.closed != 1 || !p.queue.IsEmpty() {
					t.Fatal("cancellation did not release endpoint and waiter", err)
				}
			})
		})
	}
}

// Exercise the actual in-memory session, including the unmodified standalone netstack.
func TestWGRelayConnection(t *testing.T) {
	client, stack, _ := testWGPair(t, "MTU = 1420\n", "", mtuDiscovery{})
	waitWGConnected(t, client)
	_, packaged := any(stack).(relayEndpointFactory)
	if !packaged && os.Getenv("TUNGSTEN_REQUIRE_OBSERVER") == "1" {
		t.Fatal("missing relay endpoint factory")
	}
	deadline, _ := client.ctx.Deadline()
	for _, network := range []string{"tcp", "udp"} {
		t.Run(network, func(t *testing.T) {
			dst := netip.MustParseAddrPort("192.0.2.2:7000")
			if network == "udp" {
				dst = netip.MustParseAddrPort("[2001:db8::2]:7000")
			}
			var listener net.Listener
			var packet net.PacketConn
			var err error
			if network == "tcp" {
				listener, err = stack.ListenTCPAddrPort(dst)
				if err != nil {
					t.Fatal(err)
				}
				defer listener.Close()
			} else {
				packet, err = stack.ListenUDPAddrPort(dst)
				if err != nil {
					t.Fatal(err)
				}
				defer packet.Close()
				packet.SetDeadline(deadline)
			}
			c, err := client.Dial(client.ctx, network, dst.String())
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if c != nil {
					c.Close()
				}
			}()
			relay, ok := c.(*counted).Conn.(*relayConn)
			if ok != packaged || ok && (relay.udp != (network == "udp") || !relay.wq.IsEmpty()) {
				t.Fatal("unexpected relay or stale connect waiter")
			}
			if c.RemoteAddr().String() != dst.String() || c.LocalAddr() == nil {
				t.Fatal("lost address")
			}
			var b [8]byte
			c.SetReadDeadline(time.Now().Add(-time.Second))
			var timeout net.Error
			if _, err := c.Read(b[:]); !errors.As(err, &timeout) || !timeout.Timeout() {
				t.Fatal("missing read timeout", err)
			}
			if err := c.SetDeadline(time.Time{}); err != nil {
				t.Fatal(err)
			}
			tx := client.tx.Load()
			if n, err := c.(*counted).RelayWriter().Write([]byte("request")); err != nil || n != 7 || client.tx.Load()-tx != 7 {
				t.Fatal("relay upload or counter", n, err)
			}
			half := c.(*counted).CloseWrite()
			if network == "tcp" {
				if half != nil {
					t.Fatal(half)
				}
				peer, err := listener.Accept()
				if err != nil {
					t.Fatal(err)
				}
				defer peer.Close()
				peer.SetDeadline(deadline)
				data, err := io.ReadAll(peer)
				if err != nil || string(data) != "request" {
					t.Fatal("missing TCP request or FIN", err)
				}
				_, err = peer.Write([]byte("R"))
				if err != nil {
					t.Fatal(err)
				}
			} else {
				if half != errors.ErrUnsupported {
					t.Fatal(half)
				}
				n, addr, err := packet.ReadFrom(b[:])
				if err != nil || string(b[:n]) != "request" {
					t.Fatal("missing UDP request", err)
				}
				if _, err := packet.WriteTo([]byte("R"), addr); err != nil {
					t.Fatal(err)
				}
			}
			if !ok {
				c.SetReadDeadline(deadline)
				if n, err := c.Read(b[:]); n != 1 || b[0] != 'R' || err != nil {
					t.Fatal("standalone reply", err)
				}
				return
			}
			// Exercise the same entry point as the ordinary non-DNS relay.
			response := make(chan string, 1)
			done := make(chan error, 1)
			countedConn := c.(*counted)
			rx := client.rx.Load()
			// A reply on an established tunnel must also reach the WG
			// timeout monitor when we bypass counted.Read.
			if network == "udp" {
				client.transition("error", model.Problem("wgTimeout"))
			}
			go func() {
				handled, err := countedConn.CopyProxyReplies(replyWriter(func(p []byte) (int, error) {
					select {
					case response <- string(p):
						return len(p), nil
					default:
						return 0, errors.New("unexpected extra response")
					}
				}), network == "udp")
				if !handled {
					err = errors.New("missing endpoint reader")
				}
				done <- err
			}()
			select {
			case got := <-response:
				if got != "R" || client.rx.Load()-rx != 1 {
					t.Fatal("relay bytes or counter")
				}
			case err := <-done:
				t.Fatal("reader exited before replying", err)
			case <-client.ctx.Done():
				t.Fatal("missing relay response")
			}
			if network == "udp" {
				waitWGConnected(t, client)
				if client.Snapshot().Problem != nil {
					t.Fatal("relay reply left the timeout active")
				}
			}
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
			c = nil
			select {
			case err := <-done:
				if err != nil || !relay.wq.IsEmpty() {
					t.Fatal("relay did not release its reader on close", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("close did not wake the reader")
			}
		})
	}
}
