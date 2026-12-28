package packet

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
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
	"tungsten/internal/model"
)

// userStack terminates intercepted TCP/UDP in memory. Its addresses are
// spoofed only inside gVisor. No Windows interface is created.
type userStack struct {
	stack         *stack.Stack
	link          *channel.Endpoint
	ip4, ip6      stack.NetworkEndpoint
	ctx           context.Context
	cancel        context.CancelFunc
	lookup        func(flowKey) (context.Context, Route, bool)
	output        func(*stack.PacketBuffer)
	finishReplies func(discard bool)
	finished      func(flowKey, context.Context)
	wg            sync.WaitGroup
	gate          sync.Mutex
}

func newUserStack(ctx context.Context, lookup func(flowKey) (context.Context, Route, bool), output func([]byte)) (*userStack, error) {
	return openUserStack(ctx, lookup, func(p *stack.PacketBuffer) {
		v := p.ToView()
		output(v.AsSlice())
		v.Release()
	}, nil)
}

func openUserStack(ctx context.Context, lookup func(flowKey) (context.Context, Route, bool), output func(*stack.PacketBuffer), finishReplies func(bool)) (*userStack, error) {
	ctx, cancel := context.WithCancel(ctx)
	u := &userStack{
		finishReplies: finishReplies,
		stack: stack.New(stack.Options{
			// RACK must allow for packets sent and acknowledged in one Windows clock tick.
			ClockResolution:    500 * time.Microsecond,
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
		return nil, model.Problem("driverStack")
	}
	if err := u.stack.CreateNIC(1, u.link); err != nil {
		return fail()
	}
	// Only the intercepting stack terminates packets from the local OS.
	// Keep its two network endpoints to set RX offload per packet, without
	// changing the channel NIC's checksum policy for fragments.
	var err tcpip.Error
	if u.ip4, err = u.stack.GetNetworkEndpoint(1, ipv4.ProtocolNumber); err != nil || u.ip4 == nil {
		return fail()
	}
	if u.ip6, err = u.stack.GetNetworkEndpoint(1, ipv6.ProtocolNumber); err != nil || u.ip6 == nil {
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
	u.injectPacket(b, version, false)
}

func (u *userStack) injectPacket(b []byte, version byte, localOffload bool) {
	var endpoint stack.NetworkEndpoint
	var protocol tcpip.NetworkProtocolNumber
	switch version {
	case 4:
		protocol, endpoint = ipv4.ProtocolNumber, u.ip4
	case 6:
		protocol, endpoint = ipv6.ProtocolNumber, u.ip6
	default:
		return
	}
	// MakeWithData copies into a gVisor-owned chunk. The capture buffer is
	// reused immediately after this call.
	p := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(b)})
	if localOffload {
		// NIC.DeliverNetworkPacket would replace the per-packet flag with
		// its link-wide capability. These endpoints still validate headers
		// and deliver to TCP/UDP. There is no forwarding or packet socket.
		p.RXChecksumValidated = true
		endpoint.HandlePacket(p)
	} else {
		u.link.InjectInbound(protocol, p)
	}
	p.DecRef()
}

const maxRepliesPerBatch = 32

func (u *userStack) readOutput() {
	defer u.wg.Done()
	if u.finishReplies != nil {
		defer u.finishReplies(true)
	}
	for u.ctx.Err() == nil {
		p := u.link.ReadContext(u.ctx)
		if p == nil {
			return
		}
		// Drain only replies already queued. Never wait for a second packet.
		for n := 1; p != nil; n++ {
			if u.ctx.Err() != nil {
				p.DecRef()
				return
			}
			// The callback borrows p only for this call.
			u.output(p)
			p.DecRef()
			if u.finishReplies == nil || n == maxRepliesPerBatch {
				break
			}
			p = u.link.Read()
		}
		if u.finishReplies != nil && u.ctx.Err() == nil {
			u.finishReplies(false)
		}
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

func (c *cancelConn) CloseWrite() error { return closeWrite(c.Conn) }

func closeWrite(c net.Conn) error {
	if w, ok := c.(interface{ CloseWrite() error }); ok {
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
		relay(ctx, &localEndpoint{local, ep, &wq}, upstream, false)
	}
	if u.finished != nil {
		u.finished(key, parent)
	}
}

// udpFlowContext carries a capture-local socket mark alongside the lifetime
// of the flow. Standalone stacks can continue to supply plain contexts.
type udpFlowContext struct {
	context.Context
	mark     uint32
	endpoint atomic.Pointer[gonet.UDPConn]
}

// Unregister the in-memory socket before the same tuple can be injected
// again. The old proxy dial can still be unwinding on a different goroutine.
func (flow *udpFlowContext) detach() {
	if local := flow.endpoint.Swap(nil); local != nil {
		local.Close()
	}
}

func udpReplyMark(ctx context.Context) uint32 {
	if flow, ok := ctx.(*udpFlowContext); ok {
		return flow.mark
	}
	return 0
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
	// gVisor copies this metadata to the reply and all its fragments. It
	// stays in the in-memory stack and is never part of the wire packet.
	ep.SocketOptions().SetMark(udpReplyMark(parent))
	local := gonet.NewUDPConn(&wq, ep)
	flow, _ := parent.(*udpFlowContext)
	if flow != nil {
		flow.endpoint.Store(local)
		if flow.Err() != nil {
			flow.detach()
			u.wg.Done()
			return true
		}
	}
	go func() {
		defer u.wg.Done()
		if flow != nil {
			defer flow.endpoint.CompareAndSwap(local, nil)
		}
		if len(route.resolvers) != 0 {
			relayDNS(parent, local, route, key.network, dnsTimeout)
			return
		}
		ctx, upstream, ok := dial(parent, route, key)
		if !ok {
			local.Close()
			return
		}
		relay(ctx, &localEndpoint{local, ep, &wq}, upstream, true)
	}()
	return true
}

var (
	tcpBuffers = relayBuffers(32 * 1024) // same chunk size as io.Copy
	udpBuffers = relayBuffers(65535)
)

func relayBuffers(n int) *sync.Pool {
	return &sync.Pool{New: func() any {
		b := make([]byte, n)
		return &b
	}}
}

// Only the non-DNS relay has a single reader with no read deadline.
// Keep gonet for replies and Close, which wakes the endpoint reader.
type localEndpoint struct {
	net.Conn
	ep tcpip.Endpoint
	wq *waiter.Queue
}

func (c *localEndpoint) CloseWrite() error { return closeWrite(c.Conn) }

func (c *localEndpoint) copyTo(dst io.Writer, datagram bool) error {
	// Register before the first read, then drain even if several packets
	// shared one notification. The first datagram may already be queued.
	entry, ready := waiter.NewChannelEntry(waiter.ReadableEvents)
	c.wq.EventRegister(&entry)
	defer c.wq.EventUnregister(&entry)

	pool := tcpBuffers
	if datagram {
		pool = udpBuffers
	}
	var data tcpip.SliceWriter
	for {
		// Browser keep-alive connections can be idle for minutes. Do not
		// keep a copy buffer per connection while waiting for input.
		buf := pool.Get().(*[]byte)
		data = *buf
		res, err := c.ep.Read(&data, tcpip.ReadOptions{})
		data = nil
		if err != nil {
			pool.Put(buf)
			switch err.(type) {
			case *tcpip.ErrWouldBlock:
				<-ready
				continue
			case *tcpip.ErrClosedForReceive:
				return nil
			default:
				return errors.New(err.String())
			}
		}
		if !datagram && res.Count > 0 {
			// Match gonet.TCPConn.Read's receive window autotuning.
			c.ep.ModerateRecvBuf(res.Count)
		}
		// A reassembled datagram may span several writes into data.
		b := (*buf)[:res.Count:res.Count]
		n, writeErr := dst.Write(b)
		clear(b)
		pool.Put(buf)
		if writeErr != nil {
			return writeErr
		}
		if n != res.Count {
			return io.ErrShortWrite
		}
	}
}

// The capture idle clock covers both directions. A separate read deadline
// on either socket would interrupt an active one-way stream.
func copyFlow(dst, src net.Conn, datagram bool) error {
	if local, ok := src.(*localEndpoint); ok {
		return local.copyTo(dst, datagram)
	}
	if !datagram {
		_, err := io.Copy(dst, src)
		return err
	}
	buf := udpBuffers.Get().(*[]byte)
	defer func() {
		clear(*buf)
		udpBuffers.Put(buf)
	}()
	for {
		n, err := src.Read(*buf)
		if err != nil {
			return err
		}
		if _, err := dst.Write((*buf)[:n]); err != nil {
			return err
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
		if err := copyFlow(dst, src, datagram); err == nil && !datagram {
			halfErr := closeWrite(dst)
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
