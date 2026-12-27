package packet

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"time"
)

const dnsTimeout = 1500 * time.Millisecond

// DNSRoute is built once per address family when publishing the routes.
// The intercepted address stays intact on the application side of gVisor.
func DNSRoute(route Route, servers []netip.Addr, ipv6 bool) *Route {
	if route.Block || route.Profile == "" || len(servers) == 0 {
		return &route
	}
	for _, family := range []bool{ipv6, !ipv6} {
		for _, ip := range servers {
			if ip.Is6() == family {
				route.resolvers = append(route.resolvers, netip.AddrPortFrom(ip, 53))
			}
		}
	}
	route.Destination = route.resolvers[0]
	return &route
}

// Read one datagram or one length-prefixed TCP message.
func readDNS(conn net.Conn, buf []byte, tcp bool) ([]byte, error) {
	var n int
	var err error
	if tcp {
		if _, err = io.ReadFull(conn, buf[:2]); err != nil {
			return nil, err
		}
		n = int(binary.BigEndian.Uint16(buf))
		_, err = io.ReadFull(conn, buf[2:2+n])
	} else {
		n, err = conn.Read(buf[2:])
	}
	if err != nil {
		return nil, err
	}
	if n < 12 {
		return nil, io.ErrUnexpectedEOF
	}
	return buf[2 : 2+n], nil
}

func writeDNS(conn net.Conn, msg []byte, tcp bool) error {
	if tcp {
		frame := make([]byte, len(msg)+2)
		binary.BigEndian.PutUint16(frame, uint16(len(msg)))
		copy(frame[2:], msg)
		msg = frame
	}
	_, err := conn.Write(msg)
	return err
}

// A successful dial (especially UDP or an asynchronous Xray dispatch)
// doesn't imply the resolver is reachable. Bound the entire exchange and
// close on expiry, including transports without working read deadlines.
func exchangeDNS(ctx context.Context, route Route, server netip.AddrPort, network string, query, buf []byte, timeout time.Duration) []byte {
	attempt, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := route.Dial(attempt, network, server.String())
	if err != nil || conn == nil {
		return nil
	}
	stop := context.AfterFunc(attempt, func() { conn.Close() })
	defer func() {
		if stop() {
			conn.Close()
		}
	}()
	tcp := network == "tcp"
	if writeDNS(conn, query, tcp) != nil {
		return nil
	}
	reply, err := readDNS(conn, buf, tcp)
	if err != nil || attempt.Err() != nil || binary.BigEndian.Uint16(reply) != binary.BigEndian.Uint16(query) || reply[2]&0x80 == 0 {
		return nil
	}
	return reply
}

// Retry only standard queries, never DNS updates. A TCP-only proxy can
// still answer a UDP lookup. Every attempt stays in the same session.
func resolveDNS(ctx context.Context, route Route, network string, query, buf []byte, timeout time.Duration) []byte {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	for _, transport := range []string{"udp", "tcp"} {
		if network == "tcp" && transport == "udp" {
			continue
		}
		for _, server := range route.resolvers {
			if ctx.Err() != nil {
				return nil
			}
			reply := exchangeDNS(ctx, route, server, transport, query, buf, timeout)
			if reply != nil || query[2]&0xf8 != 0 {
				return reply
			}
		}
	}
	return nil
}

func relayDNS(ctx context.Context, local net.Conn, route Route, network string, timeout time.Duration) {
	defer local.Close()
	stop := context.AfterFunc(ctx, func() { local.Close() })
	defer stop()
	buf := make([]byte, 65537)
	tcp := network == "tcp"
	idle := 10 * time.Second
	if tcp {
		idle = 2 * time.Minute
	}
	for ctx.Err() == nil {
		_ = local.SetDeadline(time.Now().Add(idle))
		msg, err := readDNS(local, buf, tcp)
		if err != nil {
			return
		}
		query := append([]byte(nil), msg...)
		reply := resolveDNS(ctx, route, network, query, buf, timeout)
		if ctx.Err() != nil {
			return
		}
		if reply == nil {
			if tcp {
				return
			}
			continue
		}
		if writeDNS(local, reply, tcp) != nil {
			return
		}
	}
}
