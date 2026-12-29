package engine

import (
	"context"
	"errors"
	"net"
	"net/netip"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

// The packaged netstack can create an endpoint with a caller-owned queue.
type relayEndpointFactory interface {
	NewRelayEndpoint(netip.AddrPort, tcpip.TransportProtocolNumber, *waiter.Queue) (tcpip.Endpoint, tcpip.FullAddress, tcpip.Error)
}

// gonet handles ordinary socket calls and close. Only a relay with a
// single reader, a single writer and no deadlines uses the endpoint directly.
type relayConn struct {
	net.Conn
	ep  tcpip.Endpoint
	wq  *waiter.Queue
	udp bool
}

func (c *relayConn) CloseWrite() error {
	if stream, ok := c.Conn.(*gonet.TCPConn); ok {
		return stream.CloseWrite()
	}
	return errors.ErrUnsupported
}

func dialRelay(ctx context.Context, factory relayEndpointFactory, dst netip.AddrPort, datagram bool) (conn net.Conn, err error) {
	proto := tcp.ProtocolNumber
	if datagram {
		proto = udp.ProtocolNumber
	}
	q := new(waiter.Queue)
	ep, addr, terr := factory.NewRelayEndpoint(dst, proto, q)
	if terr != nil {
		return nil, errors.New(terr.String())
	}
	defer func() {
		if err != nil {
			ep.Close()
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if datagram {
		terr = ep.Connect(addr)
	} else {
		// Register before Connect. A local peer can reply before it returns.
		entry, ready := waiter.NewChannelEntry(waiter.WritableEvents)
		q.EventRegister(&entry)
		defer q.EventUnregister(&entry)
		terr = ep.Connect(addr)
		if _, started := terr.(*tcpip.ErrConnectStarted); started {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-ready:
				terr = ep.LastError()
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if terr != nil {
		var remote net.Addr = &net.TCPAddr{IP: addr.Addr.AsSlice(), Port: int(addr.Port)}
		if datagram {
			remote = &net.UDPAddr{IP: addr.Addr.AsSlice(), Port: int(addr.Port)}
		}
		return nil, &net.OpError{Op: "connect", Net: remote.Network(), Addr: remote, Err: errors.New(terr.String())}
	}
	if datagram {
		conn = gonet.NewUDPConn(q, ep)
	} else {
		conn = gonet.NewTCPConn(q, ep)
	}
	return &relayConn{Conn: conn, ep: ep, wq: q, udp: datagram}, nil
}
