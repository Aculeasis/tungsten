//go:build windows && amd64

package packet

import (
	"context"
	"net/netip"
	"testing"
)

// Worst-case cache occupancy with no expired or re-routed flows. The
// packet reader should be able to make progress while maintenance runs.
func BenchmarkHousekeeping(b *testing.B) {
	c, _ := testCapture(func(Flow) Route { return Route{} })
	defer c.cancel()
	now := nowNanos()
	src := netip.MustParseAddr("192.0.2.10")
	dest := netip.MustParseAddrPort("198.51.100.1:443")
	for i := range maxFlows {
		flow := Flow{Network: "tcp", Source: netip.AddrPortFrom(src, uint16(i+1)), Destination: dest, PID: 42, App: "example.exe"}
		ctx, cancel := context.WithCancel(c.ctx)
		s := &flowState{flow: flow, ctx: ctx, cancel: cancel, created: now}
		s.established.Store(true)
		s.last.Store(now)
		c.flows[keyFor(flow)] = s
	}
	b.Run("expire", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			c.expireAt(now)
		}
	})
	b.Run("invalidate", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			c.Invalidate()
		}
	})
	if len(c.flows) != maxFlows {
		b.Fatal("unexpected retirement")
	}
}
