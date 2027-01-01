//go:build windows && amd64

package packet

import (
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"
)

type fakeWire struct{ count int }

func (w *fakeWire) inject(_ []byte, _ *divertAddress) error { w.count++; return nil }
func (*fakeWire) fixChecksums([]byte, *divertAddress) bool  { return true }

func (c *Capture) classifyPacket(b []byte, addr *divertAddress) bool {
	c.batch = udpBatch{}
	return c.classifyInBatch(b, addr)
}

func (c *Capture) handlePacket(b []byte, addr *divertAddress) {
	if c.classifyPacket(b, addr) {
		if err := c.wire.inject(b, addr); err != nil {
			panic(err)
		}
	}
}

func testCapture(decide Decide) (*Capture, *fakeWire) {
	ctx, cancel := context.WithCancel(context.Background())
	w := &fakeWire{}
	c := &Capture{ctx: ctx, cancel: cancel, wire: w, decide: decide, identify: func(f Flow, _ *udpBatch) Flow { f.PID = 123; f.App = "synthetic"; return f },
		flows: make(map[flowKey]*flowState), fragments: make(map[fragmentKey]fragmentState), outputFragments: make(map[fragmentKey]fragmentState)}
	return c, w
}

func TestCachedDirectAndSelectiveInvalidation(t *testing.T) {
	calls := 0
	block := false
	c, w := testCapture(func(f Flow) Route { calls++; return Route{Block: block && f.Source.Port() == 12345} })
	defer c.cancel()
	var addr divertAddress
	p := syntheticPacket(4, 6, 2)
	c.handlePacket(p, &addr)
	c.handlePacket(p, &addr)
	if calls != 1 || w.count != 2 {
		t.Fatalf("calls=%d injected=%d", calls, w.count)
	}
	parsed, _ := parsePacket(p)
	key := keyFor(parsed.flow)
	original := c.flows[key]
	c.Invalidate()
	if c.flows[key] != original || original.ctx.Err() != nil {
		t.Fatal("unchanged flow interrupted")
	}
	block = true
	c.Invalidate()
	if original.ctx.Err() == nil || !c.flows[key].route.Block {
		t.Fatal("changed flow not canceled")
	}
	// Retransmission cannot escape the block. A new SYN is re-evaluated.
	p[33] = 0x10
	c.handlePacket(p, &addr)
	if w.count != 2 {
		t.Fatal("blocked retransmission escaped")
	}
	p[33] = 2
	c.handlePacket(p, &addr)
	if w.count != 2 {
		t.Fatal("new flow escaped block")
	}
}

func TestStopProfileAndDestinationChange(t *testing.T) {
	r := Route{Profile: "one", Dial: func(context.Context, string, string) (net.Conn, error) { return nil, nil }}
	c, _ := testCapture(func(Flow) Route { return r })
	defer c.cancel()
	add := func(port uint16, profile string) (*flowState, flowKey) {
		f := Flow{PID: 123, App: "synthetic.exe", Network: "tcp", Source: netip.AddrPortFrom(netip.MustParseAddr("192.0.2.1"), port), Destination: netip.MustParseAddrPort("198.51.100.1:443")}
		k := keyFor(f)
		ctx, cancel := context.WithCancel(c.ctx)
		s := &flowState{flow: f, route: Route{Profile: profile, Dial: r.Dial}, ctx: ctx, cancel: cancel, created: nowNanos()}
		s.last.Store(nowNanos())
		s.established.Store(true)
		c.flows[k] = s
		return s, k
	}
	a, _ := add(1, "one")
	b, _ := add(2, "two")
	c.StopProfile("one")
	if a.ctx.Err() == nil || b.ctx.Err() != nil {
		t.Fatal("wrong profile stopped")
	}
	r.Profile = "two"
	r.Destination = netip.MustParseAddrPort("192.0.2.53:53")
	c.Invalidate()
	if b.ctx.Err() == nil {
		t.Fatal("destination change was not canceled")
	}
}

func TestUnknownOwnerAndOwnProcess(t *testing.T) {
	c, _ := testCapture(func(Flow) Route {
		return Route{Profile: "one", Dial: func(context.Context, string, string) (net.Conn, error) { return nil, nil }}
	})
	defer c.cancel()
	if !c.policy(Flow{}).Block {
		t.Fatal("unknown owner can recurse")
	}
	if r := c.policy(Flow{PID: uint32(os.Getpid())}); r.Block || r.Profile != "" {
		t.Fatal("own transport routed")
	}
	query := Flow{PID: 123, Network: "udp", Destination: netip.MustParseAddrPort("192.0.2.1:53")}
	if r := c.policy(query); r.Block || r.Profile != "one" {
		t.Fatal("lost shared DNS route for known PID")
	}
	c.decide = func(Flow) Route { return Route{} }
	if !c.policy(query).Block {
		t.Fatal("unattributed DNS went direct")
	}
}

func TestExpirationKeepsEstablishedTCP(t *testing.T) {
	c, _ := testCapture(func(Flow) Route { return Route{} })
	defer c.cancel()
	ctx, cancel := context.WithCancel(c.ctx)
	key := flowKey{network: "tcp"}
	s := &flowState{ctx: ctx, cancel: cancel, route: Route{Profile: "one"}, created: 1}
	s.established.Store(true)
	s.last.Store(1)
	c.flows[key] = s
	c.expireAt(int64(24 * time.Hour))
	if c.flows[key] != s || ctx.Err() != nil {
		t.Fatal("idle established stream expired")
	}
}

func BenchmarkCachedDirect(b *testing.B) {
	c, w := testCapture(func(Flow) Route { return Route{} })
	defer c.cancel()
	var addr divertAddress
	p := syntheticPacket(4, 6, 2)
	c.handlePacket(p, &addr)
	p[33] = 0x10
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.handlePacket(p, &addr)
	}
	if w.count == 0 {
		b.Fatal("no injections")
	}
}

func BenchmarkCachedBlock(b *testing.B) {
	c, _ := testCapture(func(Flow) Route { return Route{Block: true} })
	defer c.cancel()
	var addr divertAddress
	p := syntheticPacket(6, 17, 0)
	c.handlePacket(p, &addr)
	binary.BigEndian.PutUint16(p[40:42], 12345)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.handlePacket(p, &addr)
	}
}
