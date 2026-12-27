//go:build windows && amd64

package packet

import (
	"context"
	"encoding/binary"
	"net"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip/checksum"
	"gvisor.dev/gvisor/pkg/tcpip/header"
)

func testStackCapture(t *testing.T, decide Decide) (*Capture, *fakeWire) {
	t.Helper()
	c, w := testCapture(decide)
	stack, err := newUserStack(c.ctx, c.lookup, func([]byte) {})
	if err != nil {
		c.cancel()
		t.Fatal(err)
	}
	c.stack = stack
	t.Cleanup(func() { c.cancel(); stack.close() })
	return c, w
}

// The real stack rejects a SYN with invalid checksums.
func testSYN(seq uint32, data []byte) []byte {
	syn := append(syntheticPacket(4, 6, 2)[:40], data...)
	ip := header.IPv4(syn)
	ip.SetTotalLength(uint16(len(syn)))
	ip.SetTTL(64)
	ip.SetChecksum(^ip.CalculateChecksum())
	tcp := header.TCP(syn[20:])
	tcp.SetWindowSize(4096)
	tcp.SetSequenceNumber(seq)
	sum := header.PseudoHeaderChecksum(header.TCPProtocolNumber, ip.SourceAddress(), ip.DestinationAddress(), uint16(len(tcp)))
	tcp.SetChecksum(^tcp.CalculateChecksum(checksum.Checksum(data, sum)))
	return syn
}

func TestBlockedSYNRecheckedWhenRouteBecomesReady(t *testing.T) {
	ready := false
	dialed := make(chan struct{}, 1)
	c, w := testStackCapture(t, func(Flow) Route {
		return Route{Profile: "starting", Block: !ready, Dial: func(context.Context, string, string) (net.Conn, error) {
			dialed <- struct{}{}
			return nil, net.ErrClosed
		}}
	})
	var addr divertAddress
	syn := testSYN(0, nil)
	parsed, _ := parsePacket(syn)
	key := keyFor(parsed.flow)
	c.handlePacket(syn, &addr)
	first := c.flows[key]
	if first == nil || !first.route.Block || len(dialed) != 0 {
		t.Fatal("starting route allowed traffic")
	}
	ready = true
	c.Invalidate()
	c.handlePacket(syn, &addr)
	if _, route, ok := c.lookup(key); !ok || route.Block || route.Profile != "starting" || w.count != 0 {
		t.Fatal("the retransmitted SYN did not reach the ready profile")
	}
	select {
	case <-dialed:
	case <-time.After(2 * time.Second):
		t.Fatal("ready profile did not dial after retransmission")
	}
}

func TestLateDialResetCannotCloseReusedTuple(t *testing.T) {
	dialed, release := make(chan struct{}, 2), make(chan struct{})
	c, w := testCapture(func(Flow) Route {
		return Route{Profile: "one", Dial: func(context.Context, string, string) (net.Conn, error) {
			dialed <- struct{}{}
			select {
			case <-release:
			case <-t.Context().Done():
			}
			return nil, net.ErrClosed
		}}
	})
	output := make(chan []byte, 2)
	stack, err := newUserStack(c.ctx, c.lookup, func(b []byte) { output <- append([]byte(nil), b...) })
	if err != nil {
		c.cancel()
		t.Fatal(err)
	}
	c.stack = stack
	t.Cleanup(func() { c.cancel(); stack.close() })
	deliverReset := func(ack uint32) {
		t.Helper()
		select {
		case b := <-output:
			p, err := parsePacket(b)
			if err != nil || p.tcpFlags&0x14 != 0x14 || p.tcpAck != ack {
				t.Fatal("expected a reset acknowledging the SYN", ack)
			}
			c.deliver(b)
		case <-time.After(2 * time.Second):
			t.Fatal("missing dial reset", ack)
		}
	}
	var addr divertAddress
	c.handlePacket(testSYN(100, nil), &addr)
	select {
	case <-dialed:
	case <-time.After(2 * time.Second):
		t.Fatal("first dial did not start")
	}
	// Reuse the tuple while the old dial is still unwinding. Exercise a
	// SYN with data whose acknowledgment wraps through zero.
	next := testSYN(^uint32(0)-1, []byte("data"))
	c.handlePacket(next, &addr)
	p, _ := parsePacket(next)
	ctx, _, ok := c.lookup(keyFor(p.flow))
	if !ok {
		t.Fatal("missing replacement flow")
	}
	close(release)
	deliverReset(101)
	if ctx.Err() != nil || w.count != 0 {
		t.Fatal("old dial reset reached the replacement flow")
	}
	// gVisor ignored the second SYN while the first request was pending.
	c.handlePacket(next, &addr)
	deliverReset(3)
	if ctx.Err() == nil || w.count != 1 {
		t.Fatal("the current dial's reset was lost")
	}
}

func TestSYNACKWaitsForMatchingClientACK(t *testing.T) {
	c, w := testStackCapture(t, func(Flow) Route { return Route{Block: true} })
	ack := syntheticPacket(4, 6, 0x10)
	p, _ := parsePacket(ack)
	ctx, cancel := context.WithCancel(c.ctx)
	s := &flowState{flow: p.flow, ctx: ctx, cancel: cancel, route: Route{Profile: "one"},
		hasSYN: true, initialSeq: 200, created: nowNanos()}
	c.flows[keyFor(p.flow)] = s
	reply := syntheticPacket(4, 6, 0x12)[:40]
	ip := header.IPv4(reply)
	ip.SetTotalLength(uint16(len(reply)))
	ip.SetSourceAddress(testAddress(p.flow.Destination.Addr()))
	ip.SetDestinationAddress(testAddress(p.flow.Source.Addr()))
	server := header.TCP(reply[20:])
	server.SetSourcePort(p.flow.Destination.Port())
	server.SetDestinationPort(p.flow.Source.Port())
	server.SetSequenceNumber(^uint32(0))
	server.SetAckNumber(201)
	c.deliver(reply)

	client := header.TCP(ack[20:])
	client.SetSequenceNumber(101)
	c.handlePacket(ack, &divertAddress{})
	client.SetSequenceNumber(201)
	client.SetAckNumber(42)
	c.handlePacket(ack, &divertAddress{})
	reply[33] = 0x14
	server.SetAckNumber(101)
	c.deliver(reply)
	if ctx.Err() != nil || w.count != 1 || !s.expired(s.created+int64(time.Minute)+1) {
		t.Fatal("a stale ACK confirmed the handshake or a late reset reached the client")
	}
	client.SetAckNumber(0) // The server's initial sequence wrapped.
	c.handlePacket(ack, &divertAddress{})
	if !s.established.Load() {
		t.Fatal("the client's matching ACK did not confirm the handshake")
	}
	// Once established, a reset can also acknowledge application data.
	server.SetSequenceNumber(0)
	server.SetAckNumber(205)
	c.deliver(reply)
	if ctx.Err() == nil || w.count != 2 {
		t.Fatal("the established stream's reset was lost")
	}
}

func TestTCPResetCancelsPendingWork(t *testing.T) {
	c, _ := testStackCapture(t, func(Flow) Route { return Route{Block: true} })
	var addr divertAddress
	rst := syntheticPacket(4, 6, 0x04)
	p, _ := parsePacket(rst)
	for _, outgoing := range []bool{true, false} {
		flow := p.flow
		if !outgoing {
			flow.Source, flow.Destination = flow.Destination, flow.Source
		}
		ctx, cancel := context.WithCancel(c.ctx)
		c.flows[keyFor(flow)] = &flowState{flow: flow, route: Route{Profile: "one"}, ctx: ctx, cancel: cancel}
		if outgoing {
			c.handlePacket(rst, &addr)
		} else {
			c.deliver(rst)
		}
		if ctx.Err() == nil {
			t.Errorf("reset left the dial running (outgoing=%v)", outgoing)
		}
	}
}

func TestSYNReuseAndPreexistingTCP(t *testing.T) {
	decisions, blocked := 0, false
	c, w := testCapture(func(Flow) Route { decisions++; return Route{Block: blocked} })
	defer c.cancel()
	var addr divertAddress
	syn := syntheticPacket(4, 6, 2)
	binary.BigEndian.PutUint32(syn[24:28], 100)
	c.handlePacket(syn, &addr)
	p, _ := parsePacket(syn)
	key := keyFor(p.flow)
	old := c.flows[key]
	c.handlePacket(syn, &addr)
	if decisions != 1 || w.count != 2 || c.flows[key] != old {
		t.Fatal("retransmission did not retain the flow")
	}
	blocked = true
	binary.BigEndian.PutUint32(syn[24:28], 200)
	c.handlePacket(syn, &addr)
	if decisions != 2 || w.count != 2 || c.flows[key] == old || old.ctx.Err() == nil {
		t.Fatal("new SYN retained the old decision")
	}

	// A TCP connection already open when capture starts cannot be spliced
	// into a proxy midstream. Direct remains direct, a proxy route is blocked.
	for _, profile := range []bool{false, true} {
		c, w := testCapture(func(Flow) Route {
			if profile {
				return Route{Profile: "one", Dial: func(context.Context, string, string) (net.Conn, error) { return nil, nil }}
			}
			return Route{}
		})
		ack := syntheticPacket(4, 6, 0x10)
		c.handlePacket(ack, &addr)
		if (w.count == 0) != profile {
			t.Fatal("preexisting TCP policy was not enforced")
		}
		c.cancel()
	}
}

func fragmentPair() ([]byte, []byte) {
	first := syntheticPacket(4, 17, 0)
	binary.BigEndian.PutUint16(first[4:6], 42)
	binary.BigEndian.PutUint16(first[6:8], 0x2000)
	tail := append([]byte(nil), first...)
	binary.BigEndian.PutUint16(tail[6:8], 1)
	return first, tail
}

func TestFragmentsCannotFollowReplacedFlow(t *testing.T) {
	c, _ := testCapture(func(Flow) Route { return Route{} })
	defer c.cancel()
	var addr divertAddress
	first, tail := fragmentPair()
	if !c.classifyPacket(first, &addr) || !c.classifyPacket(tail, &addr) {
		t.Fatal("direct fragments rejected")
	}
	p, _ := parsePacket(first)
	key := keyFor(p.flow)
	c.retireOtherOwner(key, 456)
	// Recreate the same tuple without replacing the old fragment mapping.
	if !c.classifyPacket(syntheticPacket(4, 17, 0), &addr) {
		t.Fatal("replacement flow rejected")
	}
	if c.classifyPacket(tail, &addr) {
		t.Fatal("stale fragment followed replacement")
	}
}

func TestFragmentIDReuseReplacesPreviousDecision(t *testing.T) {
	c, _ := testCapture(func(f Flow) Route { return Route{Block: f.Source.Port() != 12345} })
	defer c.cancel()
	var addr divertAddress
	first, tail := fragmentPair()
	if !c.classifyPacket(first, &addr) || !c.classifyPacket(tail, &addr) {
		t.Fatal("original fragments were rejected")
	}
	broken := append([]byte(nil), first[:24]...)
	binary.BigEndian.PutUint16(broken[2:4], uint16(len(broken)))
	if c.classifyPacket(broken, &addr) || c.classifyPacket(tail, &addr) {
		t.Fatal("a truncated first header kept the old decision")
	}
	if !c.classifyPacket(first, &addr) {
		t.Fatal("valid fragment after malformed input was rejected")
	}
	binary.BigEndian.PutUint16(first[20:22], 12346)
	if c.classifyPacket(first, &addr) || c.classifyPacket(tail, &addr) {
		t.Fatal("a new datagram reused the previous flow's decision")
	}
}

func TestUDPIdleExpiryCancelsRelay(t *testing.T) {
	c, _ := testCapture(func(Flow) Route { return Route{} })
	defer c.cancel()
	b := syntheticPacket(4, 17, 0)
	p, _ := parsePacket(b)
	c.handlePacket(b, &divertAddress{})
	key := keyFor(p.flow)
	s := c.flows[key]
	last := s.last.Load() + int64(time.Minute)
	touch(&s.last, last)
	c.expireAt(last + int64(90*time.Second))
	if s.ctx.Err() != nil {
		t.Fatal("recent UDP activity was ignored")
	}
	c.expireAt(last + int64(2*time.Minute) + 1)
	if s.ctx.Err() == nil || c.flows[key] != nil {
		t.Fatal("an idle UDP flow kept its relay")
	}
}

func TestReceiveOnlyUDPRechecksSocketOwner(t *testing.T) {
	c, w := testCapture(func(Flow) Route { return Route{} })
	defer c.cancel()
	b := syntheticPacket(4, 17, 0)
	p, _ := parsePacket(b)
	f := Flow{Network: "udp", Source: p.flow.Destination, Destination: p.flow.Source, PID: 123}
	ctx, cancel := context.WithCancel(c.ctx)
	s := &flowState{flow: f, route: Route{Profile: "one"}, ctx: ctx, cancel: cancel}
	s.last.Store(nowNanos() - int64(3*time.Minute))
	c.flows[keyFor(f)] = s
	owner, checks := f.PID, 0
	c.udpOwner = func(check Flow) uint32 {
		checks++
		if check != f {
			t.Fatal("checked the wrong socket")
		}
		return owner
	}
	c.deliver(b)
	c.expireAt(nowNanos())
	c.expireAt(nowNanos())
	if w.count != 1 || checks != 1 || ctx.Err() != nil {
		t.Fatal("receive-only traffic with a live owner did not renew the relay")
	}
	owner++
	now := nowNanos() + int64(3*time.Minute)
	s.udpReply.Store(now)
	c.expireAt(now)
	if checks != 2 || ctx.Err() == nil || c.flows[keyFor(f)] != nil {
		t.Fatal("remote datagrams kept a relay after local port reuse")
	}
}

func TestReturnedFragmentsCannotOutliveProfile(t *testing.T) {
	c, w := testCapture(func(Flow) Route { return Route{} })
	defer c.cancel()
	first, tail := fragmentPair()
	// Swap direction and ports to emulate packets from the user stack.
	for _, b := range [][]byte{first, tail} {
		for i := 0; i < 4; i++ {
			b[12+i], b[16+i] = b[16+i], b[12+i]
		}
	}
	binary.BigEndian.PutUint16(first[20:22], 443)
	binary.BigEndian.PutUint16(first[22:24], 12345)
	p, _ := parsePacket(first)
	key := flowKey{p.flow.Network, p.flow.Destination, p.flow.Source}
	ctx, cancel := context.WithCancel(c.ctx)
	s := &flowState{flow: Flow{Network: key.network, Source: key.source, Destination: key.destination}, route: Route{Profile: "one"}, ctx: ctx, cancel: cancel}
	c.flows[key] = s
	c.deliver(first)
	c.deliver(tail)
	if w.count != 2 {
		t.Fatal("valid returned fragments rejected")
	}
	broken := append([]byte(nil), first[:24]...)
	binary.BigEndian.PutUint16(broken[2:4], uint16(len(broken)))
	c.deliver(broken)
	c.deliver(tail)
	if w.count != 2 {
		t.Fatal("return path survived a truncated first header")
	}
	c.deliver(first)
	unmatched := append([]byte(nil), first...)
	binary.BigEndian.PutUint16(unmatched[20:22], 444)
	c.deliver(unmatched)
	c.deliver(tail)
	if w.count != 3 {
		t.Fatal("an unmatched datagram reused the previous return path")
	}
	c.deliver(first)
	c.StopProfile("one")
	ctx2, cancel2 := context.WithCancel(c.ctx)
	defer cancel2()
	c.flows[key] = &flowState{flow: s.flow, route: Route{Profile: "two"}, ctx: ctx2, cancel: cancel2}
	c.deliver(tail)
	if w.count != 4 {
		t.Fatal("stale returned fragment escaped")
	}
}

func TestDirectInvalidationAndInterfaceChange(t *testing.T) {
	block := false
	c, w := testCapture(func(Flow) Route { return Route{Block: block} })
	defer c.cancel()
	var a divertAddress
	p := syntheticPacket(4, 6, 2)
	binary.LittleEndian.PutUint64(a.Data[:8], 11)
	c.handlePacket(p, &a)
	parsed, _ := parsePacket(p)
	s := c.flows[keyFor(parsed.flow)]
	binary.LittleEndian.PutUint64(a.Data[:8], 22)
	p[33] = 0x10
	c.handlePacket(p, &a)
	c.Invalidate()
	if s.ctx.Err() != nil {
		t.Fatal("unchanged direct flow canceled")
	}
	current := s.address()
	if binary.LittleEndian.Uint64(current.Data[:8]) != 22 || w.count != 2 {
		t.Fatal("interface not updated")
	}
	block = true
	c.Invalidate()
	c.handlePacket(p, &a)
	if s.ctx.Err() == nil || w.count != 2 {
		t.Fatal("changed direct flow not blocked")
	}
}
