package packet

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"testing"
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
