// This file is compiled in the pinned AmneziaWG conn package by tools/observer.
package conn

import (
	"io"
	"net"
	"os"
	"time"
	"unsafe"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn/winrio"
	"golang.org/x/sys/windows"
)

// Keep a fixed scratch area per socket. Do not clear an entire 1024-entry
// completion array on the stack and poll the CQ for every single datagram.
type sendQueue struct {
	results [64]winrio.Result
	free    [packetsPerRing]uint16
	inUse   [packetsPerRing]bool
	count   int
	posted  int
	stalled bool
}

func (q *sendQueue) reset() {
	*q = sendQueue{count: packetsPerRing}
	for i := range q.free {
		q.free[i] = uint16(packetsPerRing - 1 - i)
	}
}

// Each request carries the index of its registered buffer plus one. Only
// a completion for that index makes it safe to overwrite the buffer.
func (q *sendQueue) reclaim(r *ringBuffer) error {
	n := winrio.DequeueCompletion(r.cq, q.results[:])
	var err error
	for _, result := range q.results[:n] {
		tag := result.RequestContext
		if tag == 0 || tag > packetsPerRing || !q.inUse[tag-1] {
			err = io.ErrNoProgress
			continue
		}
		// Even a failed completion releases the slot. Its status belongs to
		// an earlier send, possibly to a different peer, not the next batch.
		q.inUse[tag-1] = false
		q.free[q.count] = uint16(tag - 1)
		q.count++
	}
	q.posted = 0
	if q.count != 0 {
		q.stalled = false
	}
	return err
}

func (b *WinRingBind) Send(bufs [][]byte, dst Endpoint) error {
	ep, ok := dst.(*WinRingEndpoint)
	if !ok {
		return ErrWrongEndpointType
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	var af *afWinRingBind
	switch ep.family {
	case windows.AF_INET:
		af = &b.v4
	case windows.AF_INET6:
		af = &b.v6
	default:
		return ErrWrongEndpointType
	}
	if af.blackhole {
		return nil
	}
	af.tx.mu.Lock()
	defer af.tx.mu.Unlock()
	q := &af.outgoing
	var sendErr error
	retries := 8
	for len(bufs) != 0 {
		if b.isOpen.Load() != 1 {
			return net.ErrClosed
		}
		if q.posted >= receiveBatchSize || q.count == 0 {
			if err := q.reclaim(&af.tx); err != nil {
				return err
			}
			if q.count == 0 {
				// Peer.SendBuffers holds the device lock needed to reach Close.
				// Only poll when the entire ring is busy. No TX notification
				// remains armed after timeout, and queued writers fail fast
				// until the first completion frees a slot.
				if q.stalled || retries == 0 {
					q.stalled = true
					return os.ErrDeadlineExceeded
				}
				retries--
				time.Sleep(time.Millisecond)
				continue
			}
		}
		// The RQ is shared with receive. Never wait for completions with
		// its mutex held. Submit every datagram immediately, including ACKs.
		n := min(len(bufs), q.count, receiveBatchSize-q.posted)
		af.mu.Lock()
		err := af.submit(bufs[:n], ep)
		af.mu.Unlock()
		if err != nil {
			sendErr = err
		}
		bufs = bufs[n:]
	}
	return sendErr
}

func (af *afWinRingBind) submit(bufs [][]byte, dst *WinRingEndpoint) error {
	q := &af.outgoing
	var sendErr error
	for _, buf := range bufs {
		if len(buf) > bytesPerPacket {
			// A user MTU or padding can make one datagram too large.
			// Do not consume a slot or discard the rest of the batch.
			sendErr = io.ErrShortBuffer
			continue
		}
		slot := q.free[q.count-1]
		off := uintptr(slot) * unsafe.Sizeof(ringPacket{})
		p := (*ringPacket)(unsafe.Pointer(af.tx.packets + off))
		p.addr = *dst
		copy(p.data[:], buf)
		payload := winrio.Buffer{Id: af.tx.id, Offset: uint32(off + unsafe.Offsetof(p.data)), Length: uint32(len(buf))}
		addr := winrio.Buffer{Id: af.tx.id, Offset: uint32(off + unsafe.Offsetof(p.addr)), Length: uint32(unsafe.Sizeof(p.addr))}
		if err := winrio.SendEx(af.rq, &payload, 1, nil, &addr, nil, nil, 0, uintptr(slot)+1); err != nil {
			// A rejected request leaves the slot free for the next datagram.
			sendErr = err
			continue
		}
		q.count--
		q.inUse[slot] = true
		q.posted++
	}
	return sendErr
}
