package packet

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"testing"
	"testing/synctest"
	"time"

	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

func testAddress(a netip.Addr) tcpip.Address {
	if a.Is4() {
		return tcpip.AddrFrom4(a.As4())
	}
	return tcpip.AddrFrom16(a.As16())
}

func injectTestPacket(link *channel.Endpoint, b []byte) {
	if len(b) == 0 {
		return
	}
	proto := ipv4.ProtocolNumber
	if b[0]>>4 == 6 {
		proto = ipv6.ProtocolNumber
	}
	p := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(b)})
	link.InjectInbound(proto, p)
	p.DecRef()
}

func newIPv4TestClient(tb testing.TB, local netip.Addr) (*stack.Stack, *channel.Endpoint) {
	tb.Helper()
	client := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
	})
	link := channel.New(1024, 1500, "")
	if err := client.CreateNIC(1, link); err != nil {
		tb.Fatal(err)
	}
	if err := client.AddProtocolAddress(1, tcpip.ProtocolAddress{
		Protocol:          ipv4.ProtocolNumber,
		AddressWithPrefix: tcpip.AddressWithPrefix{Address: testAddress(local), PrefixLen: 32},
	}, stack.AddressProperties{}); err != nil {
		tb.Fatal(err)
	}
	client.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: 1}})
	return client, link
}

func pumpTestPackets(ctx context.Context, link *channel.Endpoint, u *userStack, proto tcpip.NetworkProtocolNumber) <-chan struct{} {
	version := byte(4)
	if proto == ipv6.ProtocolNumber {
		version = 6
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			p := link.ReadContext(ctx)
			if p == nil {
				return
			}
			v := p.ToView()
			b := append([]byte(nil), v.AsSlice()...)
			v.Release()
			p.DecRef()
			u.inject(b, version)
		}
	}()
	return done
}

// Two independent in-memory stacks stand in for the Windows application and
// the transparent bridge. No sockets, driver, routes or services are created.
func TestUserStackExchange(t *testing.T) {
	for _, family := range []struct {
		name, local, remote string
		proto               tcpip.NetworkProtocolNumber
	}{
		{"IPv4", "192.0.2.10", "198.51.100.20", ipv4.ProtocolNumber},
		{"IPv6", "2001:db8::10", "2001:db8:1::20", ipv6.ProtocolNumber},
	} {
		for _, network := range []string{"tcp", "udp"} {
			t.Run(family.name+"/"+network, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				local, remote := netip.MustParseAddr(family.local), netip.MustParseAddr(family.remote)
				client := stack.New(stack.Options{
					NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, ipv6.NewProtocol},
					TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
				})
				link := channel.New(1024, 1500, "")
				if err := client.CreateNIC(1, link); err != nil {
					t.Fatal(err)
				}
				if err := client.AddProtocolAddress(1, tcpip.ProtocolAddress{
					Protocol:          family.proto,
					AddressWithPrefix: tcpip.AddressWithPrefix{Address: testAddress(local), PrefixLen: local.BitLen()},
				}, stack.AddressProperties{}); err != nil {
					t.Fatal(err)
				}
				client.SetRouteTable([]tcpip.Route{
					{Destination: header.IPv4EmptySubnet, NIC: 1},
					{Destination: header.IPv6EmptySubnet, NIC: 1},
				})
				defer func() { client.Close(); link.Close(); client.Wait() }()

				dialed := make(chan string, 1)
				route := Route{Profile: "test", Dial: func(dialCtx context.Context, n, dst string) (net.Conn, error) {
					if dialCtx.Err() != nil {
						return nil, errors.New("cancelled dial")
					}
					select {
					case dialed <- n + " " + dst:
					default:
					}
					a, b := net.Pipe()
					go func() { defer b.Close(); _, _ = io.Copy(b, b) }()
					return a, nil
				}}
				u, err := newUserStack(ctx, func(key flowKey) (context.Context, Route, bool) {
					return ctx, route, key.network == network && key.source.Addr() == local && key.destination == netip.AddrPortFrom(remote, 4321)
				}, func(b []byte) { injectTestPacket(link, b) })
				if err != nil {
					t.Fatal(err)
				}
				defer u.close()
				pumpDone := pumpTestPackets(ctx, link, u, family.proto)
				defer func() { cancel(); <-pumpDone }()
				dst := tcpip.FullAddress{NIC: 1, Addr: testAddress(remote), Port: 4321}
				var conn net.Conn
				if network == "tcp" {
					conn, err = gonet.DialContextTCP(ctx, client, dst, family.proto)
				} else {
					conn, err = gonet.DialUDP(client, nil, &dst, family.proto)
				}
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
				payload := []byte("synthetic traffic")
				if _, err := conn.Write(payload); err != nil {
					t.Fatal(err)
				}
				reply := make([]byte, len(payload))
				if _, err := io.ReadFull(conn, reply); err != nil {
					t.Fatal(err)
				}
				if string(reply) != string(payload) {
					t.Fatal("payload mismatch")
				}
				select {
				case got := <-dialed:
					if got != network+" "+netip.AddrPortFrom(remote, 4321).String() {
						t.Fatal("wrong dial destination")
					}
				default:
					t.Fatal("no upstream dial")
				}
			})
		}
	}
}

// A request can end in a FIN before the server starts sending its response.
// Signal the half-close out of band so the upstream pipe remains writable.
type requestConn struct {
	net.Conn
	ended chan struct{}
}

func (c *requestConn) CloseWrite() error {
	close(c.ended)
	return nil
}

func TestTCPUploadAndFinalResponse(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, link := newIPv4TestClient(t, netip.MustParseAddr("192.0.2.10"))
	defer func() { client.Close(); link.Close(); client.Wait() }()
	a, server := net.Pipe()
	defer server.Close()
	upstream := &requestConn{a, make(chan struct{})}
	route := Route{Profile: "test", Dial: func(context.Context, string, string) (net.Conn, error) {
		return upstream, nil
	}}
	u, err := newUserStack(ctx, func(flowKey) (context.Context, Route, bool) {
		return ctx, route, true
	}, func(b []byte) { injectTestPacket(link, b) })
	if err != nil {
		t.Fatal(err)
	}
	defer u.close()
	pump := pumpTestPackets(ctx, link, u, ipv4.ProtocolNumber)
	defer func() { cancel(); <-pump }()
	dst := tcpip.FullAddress{NIC: 1, Addr: testAddress(netip.MustParseAddr("198.51.100.20")), Port: 4321}
	app, err := gonet.DialContextTCP(ctx, client, dst, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	deadline, _ := ctx.Deadline()
	_ = app.SetDeadline(deadline)
	_ = server.SetDeadline(deadline)

	// Send the request in two parts with a body larger than the relay buffer.
	for _, part := range [][]byte{[]byte("header"), bytes.Repeat([]byte("body"), 22000)} {
		if _, err := app.Write(part); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, len(part))
		if _, err := io.ReadFull(server, buf); err != nil || !bytes.Equal(buf, part) {
			t.Fatalf("upload mismatch: %v", err)
		}
	}
	if err := app.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-upstream.ended:
	case <-ctx.Done():
		t.Fatal("request FIN not forwarded")
	}
	if _, err := server.Write([]byte("response")); err != nil {
		t.Fatal(err)
	}
	server.Close()
	if b, err := io.ReadAll(app); err != nil || string(b) != "response" {
		t.Fatalf("final response: %q, %v", b, err)
	}
}

type wakingEndpoint struct {
	tcpip.Endpoint
	chunk     string
	eof       bool
	moderated int
}

func (e *wakingEndpoint) Read(dst io.Writer, _ tcpip.ReadOptions) (tcpip.ReadResult, tcpip.Error) {
	if e.eof {
		return tcpip.ReadResult{}, &tcpip.ErrClosedForReceive{}
	}
	if e.chunk == "" {
		return tcpip.ReadResult{}, &tcpip.ErrWouldBlock{}
	}
	n, _ := io.WriteString(dst, e.chunk)
	e.chunk = ""
	return tcpip.ReadResult{Count: n}, nil
}

func (e *wakingEndpoint) ModerateRecvBuf(n int) { e.moderated += n }

func TestLocalEndpointReadNotifications(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ep := &wakingEndpoint{}
		var q waiter.Queue
		c := &localEndpoint{ep: ep, wq: &q}
		var got bytes.Buffer
		done := make(chan error, 1)
		go func() { done <- c.copyTo(&got, false) }()
		// Wait for the upload to release its buffer and block on the
		// notification channel before each new write.
		want := ""
		for _, data := range []string{"head", "body", "end"} {
			synctest.Wait()
			if got.String() != want || ep.moderated != len(want) || q.IsEmpty() {
				t.Fatalf("reader stalled or lost the receive-window update at %d bytes", len(want))
			}
			ep.chunk = data
			want += data
			q.Notify(waiter.EventIn)
		}
		synctest.Wait()
		ep.eof = true
		q.Notify(waiter.ReadableEvents) // FIN is readable even without a payload.
		if err := <-done; err != nil || got.String() != want || ep.moderated != len(want) || !q.IsEmpty() {
			t.Fatalf("reader did not drain before EOF: %v", err)
		}
	})
}
