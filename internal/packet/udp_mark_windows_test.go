//go:build windows && amd64

package packet

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip/checksum"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
)

func TestUDPReplyQueuedAcrossOwnerChange(t *testing.T) {
	t.Run("IPv4", func(t *testing.T) { checkQueuedUDPReply(t, 4) })
	t.Run("IPv6", func(t *testing.T) { checkQueuedUDPReply(t, 6) })
}

func checkQueuedUDPReply(t *testing.T, version byte) {
	request := syntheticPacket(version, 17, 0)
	info, err := parsePacket(request)
	if err != nil {
		t.Fatal(err)
	}
	key := keyFor(info.flow)
	h := 40
	if version == 4 {
		h = 20
		ip := header.IPv4(request)
		ip.SetTTL(64)
		ip.SetChecksum(^ip.CalculateChecksum())
	} else {
		request[7] = 64
	}
	sum := header.PseudoHeaderChecksum(header.UDPProtocolNumber, testAddress(key.source.Addr()),
		testAddress(key.destination.Addr()), uint16(len(request)-h))
	header.UDP(request[h:]).SetChecksum(^checksum.Checksum(request[h:], sum))

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c, wire := testCapture(nil)
	defer c.cancel()
	c.udpMark = ^uint32(0) - 1 // Also exercise wrap without assigning zero.
	sent := 0
	c.replies = newReplyBatch(func(data []byte, addrs []divertAddress) error {
		if sent == 1 { // The packet after the synthetic overflow is real gVisor output.
			if len(addrs) != 1 || len(data) != h+header.UDPMinimumSize+3 {
				t.Fatal("wrong UDP reply size")
			}
			want := uint32(1 << 23)
			if version == 4 {
				want |= 1 << 21
				if header.IPv4(data).CalculateChecksum() != 0xffff {
					t.Fatal("invalid IPv4 header checksum")
				}
			}
			u := header.UDP(data[h:])
			initial := header.PseudoHeaderChecksum(header.UDPProtocolNumber, testAddress(key.destination.Addr()),
				testAddress(key.source.Addr()), uint16(len(u)))
			if u.Checksum() == 0 || checksum.Checksum(u, initial) != 0xffff || addrs[0].Flags&(7<<21) != want {
				t.Fatal("unchanged UDP reply has incorrect checksum or injection flags")
			}
		}
		sent += len(addrs)
		return nil
	})
	// Stop the reader on the first reply. All subsequent packets stay in
	// the real gVisor queue until the new owner has established its relay.
	output := make(chan *stack.PacketBuffer)
	u, err := openUserStack(c.ctx, c.lookup, func(p *stack.PacketBuffer) {
		clone := p.Clone()
		select {
		case output <- clone:
		case <-ctx.Done():
			clone.DecRef()
		}
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.stack = u
	defer func() { cancel(); c.cancel(); u.close() }()
	notice := make(replyNotice, 3)
	u.link.AddNotify(notice)
	read := func(mark uint32) *stack.PacketBuffer {
		t.Helper()
		select {
		case p := <-output:
			t.Cleanup(p.DecRef)
			if p.Mark != mark {
				t.Fatalf("reply mark = %d, want %d", p.Mark, mark)
			}
			return p
		case <-ctx.Done():
			t.Fatal("no reply from the in-memory stack")
			return nil
		}
	}
	open := func(pid uint32) net.Conn {
		t.Helper()
		relay, peer := net.Pipe()
		t.Cleanup(func() { relay.Close(); peer.Close() })
		deadline, _ := ctx.Deadline()
		_ = peer.SetDeadline(deadline)
		c.identify = func(f Flow, _ *udpBatch) Flow { f.PID, f.App = pid, "synthetic.exe"; return f }
		c.decide = func(Flow) Route {
			return Route{Profile: "one", Dial: func(context.Context, string, string) (net.Conn, error) {
				return relay, nil
			}}
		}
		c.handlePacket(request, &divertAddress{})
		if _, err := io.ReadFull(peer, make([]byte, 4)); err != nil {
			t.Fatal(err)
		}
		return peer
	}
	old := open(123)
	for _, size := range []int{32, 2100} {
		if _, err := old.Write(make([]byte, size)); err != nil {
			t.Fatal(err)
		}
	}
	for range 3 {
		select {
		case <-notice:
		case <-ctx.Done():
			t.Fatal("expected a datagram and two fragments")
		}
	}
	c.retireOtherOwner(key, 457)
	// The relay closes its gVisor endpoint before the upstream pipe.
	if _, err := old.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("old relay did not close: %v", err)
	}
	current := open(457)
	next := c.flows[key]
	if next == nil || next.flow.PID != 457 || udpReplyMark(next.ctx) != 1 {
		t.Fatal("missing replacement or incorrect mark after wrap")
	}
	const oldMark = ^uint32(0)
	ordinary, first, tail := read(oldMark), read(oldMark), read(oldMark)
	for _, p := range []*stack.PacketBuffer{ordinary, first, tail} {
		c.deliverPacket(p)
	}
	ordinary.Mark = 0
	c.deliverPacket(ordinary)
	c.finishReplies(false)
	if sent != 0 || wire.count != 0 || next.udpReply.Load() != 0 || len(c.outputFragments) != 0 {
		t.Fatal("old or unmarked reply reached the new owner")
	}
	// Force the separate copy path used when the batch has no room left.
	c.replies.add(make([]byte, maxReplyBytes), divertAddress{}, next, nil)
	ordinary.Mark = oldMark
	c.deliverPacket(ordinary)
	c.finishReplies(false)
	if sent != 1 || next.udpReply.Load() != 0 {
		t.Fatal("batch overflow lost the UDP mark")
	}
	if _, err := current.Write([]byte("new")); err != nil {
		t.Fatal(err)
	}
	check := &replyChecksumWire{}
	c.wire = check
	c.deliverPacket(read(1))
	c.finishReplies(false)
	c.wire = wire
	if sent != 2 || next.udpReply.Load() == 0 || check.calls != 0 {
		t.Fatal("current datagram was lost")
	}
	// Simulate the new owner choosing exactly the same IP fragment ID.
	first.Mark = 1
	c.deliverPacket(first)
	first.Mark = oldMark
	c.deliverPacket(first)
	c.deliverPacket(tail)
	if wire.count != 1 || len(c.outputFragments) != 1 {
		t.Fatal("old fragments displaced or joined the new datagram")
	}
	tail.Mark = 1
	c.deliverPacket(tail)
	if wire.count != 2 {
		t.Fatal("new owner's final fragment was lost")
	}
}
