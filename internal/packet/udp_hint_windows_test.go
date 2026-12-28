//go:build windows && amd64

package packet

import (
	"context"
	"net"
	"net/netip"
	"os"
	"testing"
)

func TestUDPSystemHintChecksSocketOwner(t *testing.T) {
	sock, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()
	f := Flow{Network: "udp", Source: sock.LocalAddr().(*net.UDPAddr).AddrPort(), Destination: netip.MustParseAddrPort("192.0.2.1:51820")}
	o := newOwners()
	self := uint32(os.Getpid())
	for _, tc := range []struct {
		network    string
		hint, want uint32
	}{
		{"udp", 4, self}, {"udp", 0, self}, {"udp", 123, 123}, {"tcp", 4, 4},
	} {
		f.Network = tc.network
		o.hints[keyFor(f)] = socketHint{pid: tc.hint, at: nowNanos()}
		if got := o.identify(f).PID; got != tc.want {
			t.Fatalf("%s hint %d returned %d, want %d", tc.network, tc.hint, got, tc.want)
		}
	}
	c, _ := testCapture(nil)
	defer c.cancel()
	f.Network, f.PID = "udp", self
	key := keyFor(f)
	ctx, cancel := context.WithCancel(c.ctx)
	defer cancel()
	current := &flowState{flow: f, ctx: ctx, cancel: cancel}
	c.flows[key] = current
	c.retireOtherOwner(key, 4)
	if c.flows[key] != current || ctx.Err() != nil {
		t.Fatal("late System hint retired the current UDP owner")
	}
	current.flow.PID = 4
	c.retireOtherOwner(key, 4)
	if c.flows[key] != nil || ctx.Err() == nil {
		t.Fatal("stale System owner survived a confirmed ownership change")
	}
}
