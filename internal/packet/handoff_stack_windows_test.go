//go:build windows && amd64

package packet

import (
	"context"
	"net"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip/header"
)

// No socket, network, driver or service. The old dial has registered a
// gVisor endpoint for this tuple but has not returned to the relay yet.
func TestUDPReopenWhileOldDialReturns(t *testing.T) {
	request := syntheticPacket(4, 17, 0)
	ip := header.IPv4(request)
	ip.SetTTL(64)
	ip.SetChecksum(^ip.CalculateChecksum()) // IPv4 permits a zero UDP checksum
	info, err := parsePacket(request)
	if err != nil {
		t.Fatal(err)
	}
	first, second := make(chan struct{}, 1), make(chan struct{}, 1)
	release, finish := context.WithCancel(t.Context())
	defer finish()
	c, _ := testStackCapture(t, func(f Flow) Route {
		return Route{Profile: "one", Dial: func(context.Context, string, string) (net.Conn, error) {
			if f.PID == 123 {
				first <- struct{}{}
				select {
				case <-release.Done():
				case <-time.After(3 * time.Second):
				}
			} else {
				second <- struct{}{}
			}
			return nil, net.ErrClosed
		}}
	})
	c.handlePacket(request, &divertAddress{})
	select {
	case <-first:
	case <-time.After(2 * time.Second):
		t.Fatal("first UDP relay did not start")
	}
	c.retireOtherOwner(keyFor(info.flow), 457)
	c.identify = func(f Flow, _ *udpBatch) Flow { f.PID, f.App = 457, "next.exe"; return f }
	c.handlePacket(request, &divertAddress{})
	finish()
	select {
	case <-second:
	case <-time.After(2 * time.Second):
		t.Fatal("first datagram of the new owner was left on the previous endpoint")
	}
}

// A data segment that was already queued before a fresh SYN cannot have
// come from the new connection. Check the injector, not any OS TCP result.
func TestQueuedTCPPayloadBeforeNewSYNACK(t *testing.T) {
	c, _ := testCapture(nil)
	defer c.cancel()
	b := syntheticPacket(4, 6, 0x18)
	old := installReplyFlow(t, c, b)
	p := replyPacket(b)
	defer p.DecRef()
	c.retireOtherOwner(keyFor(old.flow), 457)
	next := installReplyFlow(t, c, b)
	next.flow.PID, next.hasSYN, next.initialSeq = 457, true, 1000
	sent := 0
	c.replies = newReplyBatch(func(_ []byte, addrs []divertAddress) error {
		sent += len(addrs)
		return nil
	})
	c.deliverPacket(p)
	c.finishReplies(false)
	if sent != 0 || next.last.Load() != 0 {
		t.Fatal("stale TCP payload attributed to the next owner before SYN-ACK")
	}
}
