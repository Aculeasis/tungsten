//go:build windows && amd64

package packet

import (
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/stack"

	"tungsten/internal/packetbuf"
)

const maxReplyBytes = 1500 * maxRepliesPerBatch

type replyPart struct {
	flow *flowState
	end  int
}

// Each datagram or TCP segment retains its flow identity, boundary and address.
// Only readOutput accesses the queue. Packets never change relative order.
type replyBatch struct {
	data  []byte
	addrs []divertAddress
	parts [maxRepliesPerBatch]replyPart
	send  func([]byte, []divertAddress) error
}

func newReplyBatch(send func([]byte, []divertAddress) error) *replyBatch {
	return &replyBatch{send: send, data: make([]byte, 0, maxReplyBytes),
		addrs: make([]divertAddress, 0, maxRepliesPerBatch)}
}

// deliverPacket copies the borrowed gVisor views straight into the unused
// tail. A control packet can flush the prefix without overwriting this tail.
func (c *Capture) deliverPacket(p *stack.PacketBuffer) {
	q := c.replies
	n := p.Size()
	if n > cap(q.data)-len(q.data) {
		// Copy the rare overflow separately. The flow must be identified
		// before we can block on flushing the preceding replies.
		v := p.ToView()
		c.deliverReply(v.AsSlice(), 0, &p.Mark)
		v.Release()
		return
	}
	b := q.data[len(q.data) : len(q.data)+n]
	if _, err := packetbuf.Copy(b, p); err != nil {
		c.fail("copy returned packet", err)
		return
	}
	// Only reuse complete checksums for unchanged, non-local packets.
	// Keep the protocol so a mismatched header always takes the fallback.
	var checksummed byte
	if p.EgressRoute.Loop == stack.PacketOut && p.GSOOptions.Type == stack.GSONone &&
		!p.GSOOptions.NeedsCsum && c.stack != nil && c.stack.link != nil &&
		c.stack.link.Capabilities()&(stack.CapabilityTXChecksumOffload|stack.CapabilityLoopback) == 0 {
		switch p.TransportProtocolNumber {
		case header.TCPProtocolNumber, header.UDPProtocolNumber:
			checksummed = byte(p.TransportProtocolNumber)
		}
	}
	c.deliverReply(b, checksummed, &p.Mark)
}

// WinDivert 2.2 WINDIVERT_ADDRESS. Replace the original request's checksum
// flags with those for this reply. IPv6 has no IP header checksum.
func (a *divertAddress) markChecksums(version, protocol byte) {
	const ipSum, tcpSum, udpSum = 1 << 21, 1 << 22, 1 << 23
	a.Flags &^= ipSum | tcpSum | udpSum
	if protocol == 6 {
		a.Flags |= tcpSum
	} else {
		a.Flags |= udpSum
	}
	if version == 4 {
		a.Flags |= ipSum
	}
}

// Only called for parsed, unfragmented replies with the exact wire length.
// UDP may omit its checksum on IPv4. Keep the helper for that case and for
// a UDP length that does not cover the complete IP payload.
func (p packetInfo) canReuseChecksum(b []byte, checksummed byte) bool {
	if p.protocol != checksummed {
		return false
	}
	if p.protocol == 6 {
		return true
	}
	if p.protocol != 17 || len(b) < header.UDPMinimumSize+p.payload {
		return false
	}
	u := header.UDP(b[len(b)-header.UDPMinimumSize-p.payload:])
	return int(u.Length()) == len(u) && u.Checksum() != 0
}

func (q *replyBatch) add(b []byte, addr divertAddress, s *flowState, checksums packetWire) {
	// Pass the helper a pointer into the existing batch. A pointer to a
	// local address passed through an interface escapes on every packet.
	i := len(q.addrs)
	addrs := q.addrs[:i+1]
	addrs[i] = addr
	if checksums != nil && !checksums.fixChecksums(b, &addrs[i]) {
		return
	}
	end := len(q.data) + len(b)
	dst := q.data[len(q.data):end]
	// deliver also accepts standalone byte slices from simulated capture.
	if &dst[0] != &b[0] {
		copy(dst, b)
	}
	q.parts[i] = replyPart{flow: s, end: end}
	q.data = q.data[:end]
	q.addrs = addrs
}

func (q *replyBatch) release() {
	*q = replyBatch{}
}

func (q *replyBatch) flush(c *Capture) error {
	if c.ctx.Err() != nil {
		q.release()
		return nil
	}
	if len(q.addrs) == 0 {
		return nil
	}
	data, addrs := q.data, q.addrs
	parts := q.parts[:len(addrs)]
	// Invalidation, StopProfile, a reset or tuple reuse can occur while
	// collecting packets. Check each consecutive run once, holding the
	// flow lock only for validation, never for copying or WinDivertSendEx.
	var prev *flowState
	var current, stale bool
	c.mu.RLock()
	for i, part := range parts {
		s := part.flow
		if s != prev {
			current = c.flows[keyFor(s.flow)] == s && !s.closed && !s.checking && !s.route.Block && s.route.Profile != "" && s.ctx.Err() == nil
			prev = s
		}
		if !current {
			parts[i].flow = nil
			stale = true
		}
	}
	c.mu.RUnlock()
	if stale {
		start, written, count := 0, 0, 0
		for i, part := range parts {
			if part.flow != nil {
				if count != i {
					copy(data[written:], data[start:part.end])
					addrs[count] = addrs[i]
				}
				written += part.end - start
				count++
			}
			start = part.end
		}
		data, addrs = data[:written], addrs[:count]
	}
	clear(parts)
	q.data, q.addrs = q.data[:0], q.addrs[:0]
	if len(addrs) == 0 || c.ctx.Err() != nil {
		return nil
	}
	if err := q.send(data, addrs); err != nil {
		q.release()
		return err
	}
	return nil
}

func (c *Capture) finishReplies(discard bool) {
	if discard {
		c.replies.release()
		return
	}
	if err := c.replies.flush(c); err != nil {
		c.fail("inject returned batch", err)
	}
}
