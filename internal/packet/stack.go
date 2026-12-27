package packet

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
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

// userStack terminates intercepted TCP/UDP in memory. Its addresses are
// spoofed only inside gVisor. No Windows interface is created.
type userStack struct {
	stack    *stack.Stack
	link     *channel.Endpoint
	ctx      context.Context
	cancel   context.CancelFunc
	lookup   func(flowKey) (context.Context, Route, bool)
	output   func([]byte)
	finished func(flowKey, context.Context)
	wg       sync.WaitGroup
	gate     sync.Mutex
}

func newUserStack(ctx context.Context, lookup func(flowKey) (context.Context, Route, bool), output func([]byte)) (*userStack, error) {
	ctx, cancel := context.WithCancel(ctx)
	u := &userStack{
		stack: stack.New(stack.Options{
			NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, ipv6.NewProtocol},
			TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
		}),
		link: channel.New(1024, 1500, ""),
		ctx:  ctx, cancel: cancel, lookup: lookup, output: output,
	}
	fail := func() (*userStack, error) {
		cancel()
		u.stack.Close()
		u.link.Close()
		return nil, errors.New("cannot initialize in-memory network stack")
	}
	if err := u.stack.CreateNIC(1, u.link); err != nil {
		return fail()
	}
	if err := u.stack.SetPromiscuousMode(1, true); err != nil {
		return fail()
	}
	if err := u.stack.SetSpoofing(1, true); err != nil {
		return fail()
	}
	u.stack.SetRouteTable([]tcpip.Route{
		{Destination: header.IPv4EmptySubnet, NIC: 1},
		{Destination: header.IPv6EmptySubnet, NIC: 1},
	})
	tcpForwarder := tcp.NewForwarder(u.stack, 0, 1024, u.handleTCP)
	u.stack.SetTransportProtocolHandler(tcp.ProtocolNumber, tcpForwarder.HandlePacket)
	// Create the endpoint synchronously while the incoming buffer is valid.
	// The stock forwarder clones the packet without exposing a release method.
	u.stack.SetTransportProtocolHandler(udp.ProtocolNumber, func(id stack.TransportEndpointID, pkt *stack.PacketBuffer) bool {
		return u.handleUDP(udp.NewForwarderRequest(u.stack, id, pkt))
	})
	u.wg.Add(1)
	go u.readOutput()
	return u, nil
}

func (u *userStack) inject(b []byte, version byte) {
	var protocol tcpip.NetworkProtocolNumber
	switch version {
	case 4:
		protocol = ipv4.ProtocolNumber
	case 6:
		protocol = ipv6.ProtocolNumber
	default:
		return
	}
	// MakeWithData copies into a gVisor-owned chunk. The capture buffer is
	// reused immediately after this call.
	p := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(b)})
	u.link.InjectInbound(protocol, p)
	p.DecRef()
}

func (u *userStack) readOutput() {
	defer u.wg.Done()
	for {
		p := u.link.ReadContext(u.ctx)
		if p == nil {
			return
		}
		v := p.ToView()
		// ToView owns a contiguous copy. The output callback consumes it
		// synchronously, so a second copy is unnecessary.
		u.output(v.AsSlice())
		v.Release()
		p.DecRef()
	}
}

func endpointKey(network string, id stack.TransportEndpointID) (flowKey, bool) {
	src, ok := netip.AddrFromSlice(id.RemoteAddress.AsSlice())
	if !ok {
		return flowKey{}, false
	}
	dst, ok := netip.AddrFromSlice(id.LocalAddress.AsSlice())
	if !ok {
		return flowKey{}, false
	}
	return flowKey{network, netip.AddrPortFrom(src.Unmap(), id.RemotePort), netip.AddrPortFrom(dst.Unmap(), id.LocalPort)}, true
}

func (u *userStack) upstream(key flowKey) (context.Context, Route, bool) {
	ctx, route, ok := u.lookup(key)
	return ctx, route, ok && !route.Block && route.Profile != "" && route.Dial != nil
}

func dial(ctx context.Context, route Route, key flowKey) (context.Context, *cancelConn, bool) {
	dst := key.destination
	if route.Destination.IsValid() {
		dst = route.Destination
	}
	// Some dispatchers use the dial context throughout the connection's
	// lifetime. Stop the timeout on success and cancel only on connection
	// close or when the profile stops.
	dialCtx, cancel := context.WithCancel(ctx)
	timer := time.AfterFunc(30*time.Second, cancel)
	conn, err := route.Dial(dialCtx, key.network, dst.String())
	stopped := timer.Stop()
	if err != nil || conn == nil || !stopped || dialCtx.Err() != nil {
		cancel()
		if conn != nil {
			conn.Close()
		}
		return nil, nil, false
	}
	return dialCtx, &cancelConn{Conn: conn, cancel: cancel}, true
}

type cancelConn struct {
	net.Conn
	cancel context.CancelFunc
}

func (c *cancelConn) Close() error {
	c.cancel()
	return c.Conn.Close()
}

func (c *cancelConn) CloseWrite() error {
	if w, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return w.CloseWrite()
	}
	return errors.ErrUnsupported
}

func (u *userStack) begin() bool {
	u.gate.Lock()
	defer u.gate.Unlock()
	if u.ctx.Err() != nil {
		return false
	}
	u.wg.Add(1)
	return true
}

func (u *userStack) handleTCP(req *tcp.ForwarderRequest) {
	if !u.begin() {
		req.Complete(true)
		return
	}
	defer u.wg.Done()
	key, ok := endpointKey("tcp", req.ID())
	if !ok {
		req.Complete(true)
		return
	}
	parent, route, ok := u.upstream(key)
	if !ok {
		req.Complete(true)
		return
	}
	var upstream *cancelConn
	var ctx context.Context
	if len(route.resolvers) == 0 {
		ctx, upstream, ok = dial(parent, route, key)
		if !ok {
			req.Complete(true)
			return
		}
	}
	var wq waiter.Queue
	ep, err := req.CreateEndpoint(&wq)
	if err != nil {
		req.Complete(true)
		if upstream != nil {
			upstream.Close()
		}
		return
	}
	req.Complete(false)
	local := gonet.NewTCPConn(&wq, ep)
	if upstream == nil {
		relayDNS(parent, local, route, key.network, dnsTimeout)
	} else {
		relay(ctx, local, upstream, false)
	}
	if u.finished != nil {
		u.finished(key, parent)
	}
}

func (u *userStack) handleUDP(req *udp.ForwarderRequest) bool {
	if !u.begin() {
		return false
	}
	key, ok := endpointKey("udp", req.ID())
	if !ok {
		u.wg.Done()
		return false
	}
	// Pin the first datagram to this flow before another process can reuse
	// the same UDP tuple while the relay goroutine is waiting to run.
	parent, route, ok := u.upstream(key)
	if !ok {
		u.wg.Done()
		return false
	}
	// Creating the endpoint before returning consumes the initial datagram.
	var wq waiter.Queue
	ep, err := req.CreateEndpoint(&wq)
	if err != nil {
		u.wg.Done()
		return false
	}
	local := gonet.NewUDPConn(&wq, ep)
	go func() {
		defer u.wg.Done()
		if len(route.resolvers) != 0 {
			relayDNS(parent, local, route, key.network, dnsTimeout)
			return
		}
		ctx, upstream, ok := dial(parent, route, key)
		if !ok {
			local.Close()
			return
		}
		relay(ctx, local, upstream, true)
	}()
	return true
}

var udpBuffers = sync.Pool{New: func() any { return new([65535]byte) }}

// The capture idle clock covers both directions. A separate read deadline
// on either socket would interrupt an active one-way stream.
func copyDatagrams(dst, src net.Conn) {
	buf := udpBuffers.Get().(*[65535]byte)
	defer func() {
		clear(buf[:])
		udpBuffers.Put(buf)
	}()
	for {
		n, err := src.Read(buf[:])
		if err != nil {
			return
		}
		if _, err := dst.Write(buf[:n]); err != nil {
			return
		}
	}
}

// relay preserves datagram boundaries for UDP. Closing either direction or
// cancelling the profile closes both connections and wakes the other copy.
func relay(ctx context.Context, local, upstream net.Conn, datagram bool) {
	var closeOnce sync.Once
	closeBoth := func() { closeOnce.Do(func() { local.Close(); upstream.Close() }) }
	defer closeBoth()
	stop := context.AfterFunc(ctx, closeBoth)
	defer stop()
	var linger *time.Timer // Written by the upload goroutine, read after done.
	copyOne := func(dst, src net.Conn, upload bool) {
		if datagram {
			copyDatagrams(dst, src)
			closeBoth()
			return
		}
		if _, err := io.Copy(dst, src); err == nil {
			var halfErr error = errors.ErrUnsupported
			if w, ok := dst.(interface{ CloseWrite() error }); ok {
				halfErr = w.CloseWrite()
			}
			if halfErr == nil {
				return
			}
			if upload && errors.Is(halfErr, errors.ErrUnsupported) {
				// Some proxy protocols cannot send a half-close. Keep the
				// reverse direction alive briefly for a pending response.
				linger = time.AfterFunc(30*time.Second, closeBoth)
				return
			}
		}
		closeBoth()
	}
	done := make(chan struct{})
	go func() { copyOne(upstream, local, true); close(done) }()
	copyOne(local, upstream, false)
	<-done
	if linger != nil {
		linger.Stop()
	}
}

func (u *userStack) close() {
	u.gate.Lock()
	u.cancel()
	u.gate.Unlock()
	u.stack.Close()
	u.link.Close()
	u.wg.Wait()
	u.stack.Wait()
}
