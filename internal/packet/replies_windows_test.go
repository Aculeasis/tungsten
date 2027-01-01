//go:build windows && amd64

package packet

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"slices"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip/checksum"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
)

func installReplyFlow(t testing.TB, c *Capture, b []byte) *flowState {
	t.Helper()
	p, err := parsePacket(b)
	if err != nil {
		t.Fatal(err)
	}
	f := Flow{Network: p.flow.Network, Source: p.flow.Destination, Destination: p.flow.Source, PID: 123, App: "synthetic.exe"}
	ctx, cancel := context.WithCancel(c.ctx)
	s := &flowState{flow: f, ctx: ctx, cancel: cancel, route: Route{Profile: "one"}}
	c.flows[keyFor(f)] = s
	return s
}

// Exercise the real readOutput input, including a partially used header
// reservation and a payload backed by a second gVisor view.
func replyPacket(b []byte) *stack.PacketBuffer {
	h := 20
	if b[0]>>4 == 6 {
		h = 40
	}
	p := stack.NewPacketBuffer(stack.PacketBufferOptions{ReserveHeaderBytes: 64, Payload: buffer.MakeWithData(b[h:])})
	copy(p.NetworkHeader().Push(h), b[:h])
	return p
}

func feedReply(c *Capture, b []byte) {
	p := replyPacket(b)
	c.deliverPacket(p)
	p.DecRef()
}

// Excludes gVisor packet creation and the OS call. The UDP fixture leaves
// the checksum unset to exercise the driver fallback.
func BenchmarkReplyBatch(b *testing.B) {
	for _, protocol := range []byte{6, 17} {
		name := "TCP"
		if protocol == 17 {
			name = "UDP"
		}
		b.Run(name, func(b *testing.B) {
			c, _ := testCapture(nil)
			defer c.cancel()
			c.stack = &userStack{link: channel.New(1, 1500, "")}
			defer c.stack.link.Close()
			data := syntheticPacket(4, protocol, 0x18)
			installReplyFlow(b, c, data)
			p := replyPacket(data)
			defer p.DecRef()
			p.TransportProtocolNumber = header.TCPProtocolNumber
			if protocol == 17 {
				p.TransportProtocolNumber = header.UDPProtocolNumber
			}
			p.EgressRoute.Loop = stack.PacketOut
			delivered := 0
			c.replies = newReplyBatch(func(_ []byte, addrs []divertAddress) error {
				delivered += len(addrs)
				return nil
			})
			b.ReportAllocs()
			for b.Loop() {
				c.deliverPacket(p)
			}
			c.finishReplies(false)
			if delivered != b.N {
				b.Fatalf("delivered %d of %d", delivered, b.N)
			}
		})
	}
}

type replyChecksumWire struct {
	fakeWire
	calls int
}

func (w *replyChecksumWire) fixChecksums([]byte, *divertAddress) bool {
	w.calls++
	return false // Any fallback must honor a failed helper.
}

func TestReplyTCPChecksums(t *testing.T) {
	for _, v := range []byte{4, 6} {
		c, _ := testCapture(nil)
		defer c.cancel()
		wire := &replyChecksumWire{}
		c.wire = wire
		c.stack = &userStack{link: channel.New(1, 1500, "")}
		defer c.stack.link.Close()
		b := syntheticPacket(v, 6, 0x18)
		h, want := 20, uint32(1<<21|1<<22)
		if v == 4 {
			b[8] = 64
			ip := header.IPv4(b)
			ip.SetChecksum(^ip.CalculateChecksum())
		} else {
			b[7] = 64
			h, want = 40, 1<<20|1<<22
		}
		s := installReplyFlow(t, c, b)
		s.addr.Flags = 1<<17 | 1<<23
		if v == 6 {
			s.addr.Flags |= 1<<20 | 1<<21
		}
		sum := header.PseudoHeaderChecksum(header.TCPProtocolNumber, testAddress(s.flow.Destination.Addr()),
			testAddress(s.flow.Source.Addr()), uint16(len(b)-h))
		header.TCP(b[h:]).SetChecksum(^checksum.Checksum(b[h:], sum))
		sent := 0
		c.replies = newReplyBatch(func(data []byte, addrs []divertAddress) error {
			if !bytes.Equal(data, b) || len(addrs) != 1 || addrs[0].Flags != want {
				t.Fatalf("IPv%d changed TCP data or flags: %+v", v, addrs)
			}
			sent++
			return nil
		})
		p := replyPacket(b)
		defer p.DecRef()
		p.TransportProtocolNumber = header.TCPProtocolNumber
		p.EgressRoute.Loop = stack.PacketOut
		c.deliverPacket(p)
		c.finishReplies(false)
		if sent != 1 || wire.calls != 0 {
			t.Fatalf("IPv%d reply recalculated or lost", v)
		}

		c.deliver(b)
		p.GSOOptions.NeedsCsum = true
		c.deliverPacket(p)
		p.GSOOptions = stack.GSO{Type: stack.GSOGvisor}
		c.deliverPacket(p)
		p.GSOOptions = stack.GSO{}
		c.stack.link.LinkEPCapabilities = stack.CapabilityTXChecksumOffload
		c.deliverPacket(p)
		c.stack.link.LinkEPCapabilities = 0
		p.EgressRoute.Loop = stack.PacketLoop
		c.deliverPacket(p)
		p.EgressRoute.Loop = stack.PacketOut
		p.TransportProtocolNumber = 0
		c.deliverPacket(p)
		fin := replyPacket(syntheticPacket(v, 6, 0x11))
		fin.TransportProtocolNumber = header.TCPProtocolNumber
		fin.EgressRoute.Loop = stack.PacketOut
		c.deliverPacket(fin)
		fin.DecRef()
		c.finishReplies(false)
		if wire.calls != 7 || sent != 1 || wire.count != 0 {
			t.Fatalf("IPv%d skipped checksum fallback or ignored failure", v)
		}
	}
}

func TestReplyUDPChecksumFallback(t *testing.T) {
	for _, v := range []byte{4, 6} {
		b := syntheticPacket(v, 17, 0)
		p, err := parsePacket(b)
		if err != nil {
			t.Fatal(err)
		}
		u := header.UDP(b[len(b)-p.payload-header.UDPMinimumSize:])
		if p.canReuseChecksum(b, 17) {
			t.Fatal("accepted omitted UDP checksum")
		}
		u.SetChecksum(0xffff)
		if !p.canReuseChecksum(b, 17) || p.canReuseChecksum(b, 6) || p.canReuseChecksum(b, 0) {
			t.Fatal("incorrect transport protocol check")
		}
		u.SetLength(uint16(len(u) - 1))
		if p.canReuseChecksum(b, 17) {
			t.Fatal("accepted mismatched UDP length")
		}
	}
}

func TestReplyBatchBoundaries(t *testing.T) {
	c, wire := testCapture(nil)
	defer c.cancel()
	var sizes []int
	c.replies = newReplyBatch(func(data []byte, addrs []divertAddress) error {
		if !c.mu.TryLock() {
			t.Fatal("flow lock held on send")
		}
		c.mu.Unlock()
		if len(data) > maxReplyBytes || len(addrs) > maxRepliesPerBatch || len(addrs) == 0 {
			t.Fatal("invalid send")
		}
		sizes = append(sizes, len(addrs))
		return nil
	})
	data := syntheticPacket(4, 6, 0x18)
	installReplyFlow(t, c, data)
	for range maxRepliesPerBatch + 1 {
		c.deliver(data)
	}
	other := syntheticPacket(6, 6, 0x10)
	installReplyFlow(t, c, other)
	c.deliver(other)
	c.deliver(other)
	c.finishReplies(false)
	if !slices.Equal(sizes, []int{32, 3}) {
		t.Fatalf("unexpected batch sizes: %v", sizes)
	}
	sizes = nil
	large := make([]byte, maxReplyBytes/2+1)
	copy(large, data)
	binary.BigEndian.PutUint16(large[2:], uint16(len(large)))
	feedReply(c, large)
	feedReply(c, large)
	huge := make([]byte, maxReplyBytes+1)
	copy(huge, data)
	binary.BigEndian.PutUint16(huge[2:], uint16(len(huge)))
	feedReply(c, huge)
	if !slices.Equal(sizes, []int{1, 1}) || wire.count != 1 {
		t.Fatalf("byte limit: %v, direct=%d", sizes, wire.count)
	}
}

func TestReplyBatchInterleavedFlows(t *testing.T) {
	for _, action := range []string{"keep", "stop", "replace", "cancel", "invalidate", "shutdown"} {
		t.Run(action, func(t *testing.T) {
			c, _ := testCapture(func(f Flow) Route {
				if f.Source.Addr().Is4() {
					return Route{Profile: "one", Dial: func(context.Context, string, string) (net.Conn, error) {
						return nil, errors.ErrUnsupported
					}}
				}
				return Route{Block: true}
			})
			defer c.cancel()
			a, b := syntheticPacket(4, 6, 0x18), syntheticPacket(6, 6, 0x18)
			sa := installReplyFlow(t, c, a)
			sb := installReplyFlow(t, c, b)
			sb.route.Profile = "two"
			sa.iface.Store(41)
			sb.iface.Store(61)
			var data []byte
			var addrs []divertAddress
			c.replies = newReplyBatch(func(p []byte, a []divertAddress) error {
				if data != nil || !c.mu.TryLock() {
					t.Fatal("split batch or flow lock held on send")
				}
				c.mu.Unlock()
				data, addrs = bytes.Clone(p), slices.Clone(a)
				return nil
			})
			a2, b2 := bytes.Clone(a), bytes.Clone(b)
			a2[len(a2)-1], b2[len(b2)-1] = 2, 3
			for _, p := range [][]byte{a, b, a2, b2} {
				feedReply(c, p)
			}
			if data != nil {
				t.Fatal("flow change prematurely flushed the batch")
			}
			want := [][]byte{a, b, a2, b2}
			ids := []uint64{41, 61, 41, 61}
			switch action {
			case "stop":
				c.StopProfile("one")
				want, ids = [][]byte{b, b2}, []uint64{61, 61}
			case "replace":
				replacement := installReplyFlow(t, c, b)
				replacement.iface.Store(62)
				next := bytes.Clone(b)
				next[len(next)-1] = 4
				feedReply(c, next)
				want, ids = [][]byte{a, a2, next}, []uint64{41, 41, 62}
			case "cancel", "invalidate":
				if action == "cancel" {
					sb.cancel()
				} else {
					c.Invalidate()
				}
				want, ids = [][]byte{a, a2}, []uint64{41, 41}
			case "shutdown":
				c.cancel()
				want, ids = nil, nil
			}
			c.finishReplies(false)
			if !bytes.Equal(data, bytes.Join(want, nil)) || len(addrs) != len(ids) {
				t.Fatalf("wrong packet order or metadata count: %x %d", data, len(addrs))
			}
			for i, addr := range addrs {
				if binary.LittleEndian.Uint64(addr.Data[:8]) != ids[i] {
					t.Fatalf("packet %d sent on wrong interface", i)
				}
			}
			if c.replies.parts != ([maxRepliesPerBatch]replyPart{}) {
				t.Fatal("batch retained flow references")
			}
		})
	}
}

func TestReplyBatchControlPacketsStayInOrder(t *testing.T) {
	empty := syntheticPacket(4, 17, 0)[:28]
	binary.BigEndian.PutUint16(empty[2:], uint16(len(empty)))
	binary.BigEndian.PutUint16(empty[24:], 8)
	frag := syntheticPacket(4, 6, 0x18)
	binary.BigEndian.PutUint16(frag[6:], 0x2000)
	for _, control := range [][]byte{
		syntheticPacket(4, 6, 0x11), syntheticPacket(4, 6, 0x12),
		syntheticPacket(4, 6, 0x14), empty, frag,
	} {
		c, wire := testCapture(nil)
		data := syntheticPacket(4, 6, 0x18)
		installReplyFlow(t, c, data)
		if control[9] == 17 {
			installReplyFlow(t, c, control)
		}
		sends := 0
		c.replies = newReplyBatch(func(b []byte, addrs []divertAddress) error {
			if wire.count != 0 || len(addrs) != 1 || !bytes.Equal(b, data) {
				t.Fatal("reply reordered")
			}
			sends++
			return nil
		})
		feedReply(c, data)
		feedReply(c, control)
		if sends != 1 || wire.count != 1 || len(c.replies.addrs) != 0 {
			t.Fatalf("missing barrier for %x", control)
		}
		c.cancel()
	}
}

func TestReplyBatchDatagrams(t *testing.T) {
	c, wire := testCapture(nil)
	defer c.cancel()
	first, second := syntheticPacket(4, 17, 0), syntheticPacket(6, 17, 0)
	tcp := syntheticPacket(4, 6, 0x18)
	ack := syntheticPacket(4, 6, 0x10)[:40]
	binary.BigEndian.PutUint16(ack[2:], uint16(len(ack)))
	a, b := installReplyFlow(t, c, first), installReplyFlow(t, c, second)
	installReplyFlow(t, c, tcp)
	replies := 0
	last := bytes.Clone(first)
	last[len(last)-1] = 3
	c.replies = newReplyBatch(func(data []byte, addrs []divertAddress) error {
		replies++
		want := bytes.Join([][]byte{first, tcp, ack, last}, nil)
		if len(addrs) != 4 || !bytes.Equal(data, want) {
			t.Fatal("mixed reply order or datagram boundary changed")
		}
		return nil
	})
	for _, packet := range [][]byte{first, second, tcp, ack, last} {
		feedReply(c, packet)
	}
	if a.udpReply.Load() == 0 || b.udpReply.Load() == 0 {
		t.Fatal("UDP activity was not recorded")
	}
	c.retireOtherOwner(keyFor(b.flow), 456)
	installReplyFlow(t, c, second)
	c.finishReplies(false)
	if replies != 1 || wire.count != 0 {
		t.Fatal("expected a single batch")
	}
}

func TestReplyOwnerChangesDuringFlush(t *testing.T) {
	for _, kind := range []string{"fragment", "overflow", "reset"} {
		t.Run(kind, func(t *testing.T) {
			c, wire := testCapture(nil)
			defer c.cancel()
			prefix := syntheticPacket(6, 6, 0x18)
			installReplyFlow(t, c, prefix)
			first, tail := fragmentPair()
			switch kind {
			case "overflow":
				first = make([]byte, maxReplyBytes)
				copy(first, syntheticPacket(4, 17, 0))
				binary.BigEndian.PutUint16(first[2:], uint16(len(first)))
				binary.BigEndian.PutUint16(first[24:], uint16(len(first)-20))
			case "reset":
				first = syntheticPacket(4, 6, 0x14)
			}
			old := installReplyFlow(t, c, first)
			var next *flowState
			c.replies = newReplyBatch(func(data []byte, addrs []divertAddress) error {
				if next != nil || len(addrs) != 1 || !bytes.Equal(data, prefix) {
					t.Fatal("unexpected reply to new owner")
				}
				c.retireOtherOwner(keyFor(old.flow), 456)
				next = installReplyFlow(t, c, first)
				next.flow.PID = 456
				return nil
			})
			feedReply(c, prefix)
			feedReply(c, first)
			if kind == "fragment" {
				feedReply(c, tail)
			}
			c.finishReplies(false)
			if next == nil || next.closed || next.udpReply.Load() != 0 || wire.count != 0 || len(c.outputFragments) != 0 {
				t.Fatal("old reply affected the new flow")
			}
		})
	}
}

func TestReplyBatchRejectsStaleFlow(t *testing.T) {
	for _, action := range []string{"stop", "reuse", "replace", "cancel", "capture"} {
		t.Run(action, func(t *testing.T) {
			c, _ := testCapture(nil)
			defer c.cancel()
			c.replies = newReplyBatch(func([]byte, []divertAddress) error { t.Fatal("stale reply sent"); return nil })
			b := syntheticPacket(4, 6, 0x18)
			s := installReplyFlow(t, c, b)
			c.deliver(b)
			if c.replies.parts[0].flow != s {
				t.Fatal("not queued")
			}
			switch action {
			case "stop":
				c.StopProfile("one")
			case "reuse":
				c.retireOtherOwner(keyFor(s.flow), 456)
				installReplyFlow(t, c, b)
			case "replace":
				installReplyFlow(t, c, b)
			case "cancel":
				s.cancel()
			case "capture":
				c.cancel()
			}
			c.finishReplies(false)
			if c.replies.parts[0].flow != nil || len(c.replies.data) != 0 {
				t.Fatal("stale reply retained")
			}
		})
	}
}

func TestReplyBatchNewOwnerKeepsOwnBytes(t *testing.T) {
	c, _ := testCapture(nil)
	defer c.cancel()
	b := syntheticPacket(4, 6, 0x18)
	first := installReplyFlow(t, c, b)
	var got []byte
	c.replies = newReplyBatch(func(data []byte, addrs []divertAddress) error {
		if len(addrs) != 1 || got != nil {
			t.Fatal("old tuple included")
		}
		got = bytes.Clone(data)
		return nil
	})
	c.deliver(b)
	c.retireOtherOwner(keyFor(first.flow), 456)
	installReplyFlow(t, c, b)
	b[len(b)-1] = 99
	expect := bytes.Clone(b)
	c.deliver(b)
	clear(b)
	c.finishReplies(false)
	if !bytes.Equal(got, expect) {
		t.Fatal("reply retained a borrowed view")
	}
}

func TestReplyBatchNeverReplaysFailure(t *testing.T) {
	c, _ := testCapture(nil)
	defer c.cancel()
	want := errors.New("send")
	n := 0
	c.replies = newReplyBatch(func([]byte, []divertAddress) error { n++; return want })
	b := syntheticPacket(4, 6, 0x18)
	installReplyFlow(t, c, b)
	c.deliver(b)
	if c.replies.flush(c) != want || c.replies.flush(c) != nil || n != 1 {
		t.Fatal("wrong send error or retry")
	}
	if c.replies.parts[0].flow != nil || c.replies.data != nil || c.replies.addrs != nil {
		t.Fatal("failed batch retained")
	}
}

func TestReplyReaderFlushesWithoutWaitingAndStopsOnCancel(t *testing.T) {
	for _, tc := range []struct {
		count int
		abort bool
	}{{1, false}, {2, false}, {2, true}} {
		c, _ := testCapture(nil)
		b := syntheticPacket(4, 6, 0x18)
		installReplyFlow(t, c, b)
		seen, sent := 0, 0
		ctx, cancel := context.WithTimeout(c.ctx, 2*time.Second)
		c.replies = newReplyBatch(func(_ []byte, addrs []divertAddress) error {
			sent += len(addrs)
			c.cancel()
			return nil
		})
		u := &userStack{ctx: ctx, link: channel.New(4, 1500, ""), finishReplies: c.finishReplies, output: func(packet *stack.PacketBuffer) {
			seen++
			c.deliverPacket(packet)
			if tc.abort {
				c.cancel()
			}
		}}
		var pkts stack.PacketBufferList
		for range tc.count {
			pkts.PushBack(replyPacket(b))
		}
		n, err := u.link.WritePackets(pkts)
		pkts.DecRef()
		if n != tc.count || err != nil {
			t.Fatal("queue")
		}
		u.wg.Add(1)
		u.readOutput()
		u.link.Close()
		cancel()
		c.cancel()
		if (tc.abort && (seen != 1 || sent != 0)) || (!tc.abort && (seen != tc.count || sent != tc.count)) {
			t.Fatalf("abort=%t seen=%d sent=%d", tc.abort, seen, sent)
		}
		if c.replies.parts[0].flow != nil || c.replies.data != nil || c.replies.addrs != nil {
			t.Fatal("reader retained batch")
		}
	}
}
