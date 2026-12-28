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

// RIOSendEx owns the entire registration until its completion is dequeued.
// Pack two independent 2 KiB registrations per 4 KiB page. Keep the RIO_BUF
// pairs in a separate tail of the same VirtualAlloc, outside the Go heap.
type sendStorage struct {
	packets [packetsPerRing]ringPacket
	buffers [packetsPerRing]struct{ data, addr winrio.Buffer }
}

// Start with four batches per address family. Keep the full virtual address
// range stable so a busy socket can grow without moving any in-flight sends.
const sendChunk = 4 * receiveBatchSize

// Keep a fixed scratch area per socket. Do not clear an entire 1024-entry
// completion array on the stack and poll the CQ for every single datagram.
type sendQueue struct {
	storage    *sendStorage
	registered int
	results    [64]winrio.Result
	free       [packetsPerRing]uint16
	inUse      [packetsPerRing]bool
	count      int
	posted     int
	stalled    bool
	limited    bool
}

func (af *afWinRingBind) openSendQueue() error {
	if err := af.reserveSendStorage(); err != nil {
		return err
	}
	if err := af.outgoing.grow(winrio.RegisterPointer); err != nil {
		return err
	}
	return af.tx.openCompletionQueue()
}

func (af *afWinRingBind) reserveSendStorage() error {
	base, err := windows.VirtualAlloc(0, unsafe.Sizeof(sendStorage{}), windows.MEM_RESERVE, windows.PAGE_READWRITE)
	if err != nil {
		return err
	}
	// ringBuffer.CloseAndZero owns the allocation even on partial Open.
	af.tx.packets = base
	s := (*sendStorage)(unsafe.Pointer(base))
	af.outgoing = sendQueue{storage: s}
	_, err = windows.VirtualAlloc(base+unsafe.Offsetof(s.buffers), unsafe.Sizeof(s.buffers), windows.MEM_COMMIT, windows.PAGE_READWRITE)
	return err
}

func (q *sendQueue) grow(register func(unsafe.Pointer, uint32) (winrio.BufferId, error)) error {
	const stride = unsafe.Sizeof(ringPacket{})
	// Before the first commit even a compiler-generated nil check on the
	// storage's first page would fault. Compute the offset without a load.
	base := uintptr(unsafe.Pointer(q.storage)) + unsafe.Offsetof(sendStorage{}.packets)
	start := base + uintptr(q.registered)*stride
	n := min(sendChunk, packetsPerRing-q.registered)
	if _, err := windows.VirtualAlloc(start, uintptr(n)*stride, windows.MEM_COMMIT, windows.PAGE_READWRITE); err != nil {
		return err
	}
	return q.register(n, register)
}

func (q *sendQueue) register(n int, register func(unsafe.Pointer, uint32) (winrio.BufferId, error)) error {
	s := q.storage
	for range n {
		i := q.registered
		p := &s.packets[i]
		id, err := register(unsafe.Pointer(p), uint32(unsafe.Sizeof(*p)))
		if err != nil {
			return os.NewSyscallError("RIORegisterBuffer", err)
		}
		s.buffers[i].data = winrio.Buffer{Id: id, Offset: uint32(unsafe.Offsetof(p.data))}
		s.buffers[i].addr = winrio.Buffer{Id: id, Offset: uint32(unsafe.Offsetof(p.addr)), Length: uint32(unsafe.Sizeof(p.addr))}
		q.free[q.count] = uint16(i)
		q.count++
		q.registered++
	}
	return nil
}

// Called only after draining both queues, or before creating the RQ.
func (q *sendQueue) unregister(deregister func(winrio.BufferId)) {
	for i := range q.registered {
		deregister(q.storage.buffers[i].data.Id)
	}
	q.registered = 0
	q.storage = nil
}

// Each request carries the index of its registered buffer plus one. Only
// a completion for that index makes it safe to overwrite the buffer.
func (q *sendQueue) reclaim(r *ringBuffer) error {
	n := winrio.DequeueCompletion(r.cq, q.results[:])
	return q.complete(q.results[:n])
}

func (q *sendQueue) complete(results []winrio.Result) error {
	var err error
	for _, result := range results {
		tag := result.RequestContext
		if tag == 0 || tag > uint64(q.registered) || !q.inUse[tag-1] {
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
			if q.count == 0 && q.registered < packetsPerRing && !q.limited {
				// Only grow after a full ring survives a completion poll. A
				// partial allocation still leaves every successful slot usable.
				q.limited = q.grow(winrio.RegisterPointer) != nil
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
		p := &q.storage.packets[slot]
		p.addr = *dst
		copy(p.data[:], buf)
		desc := &q.storage.buffers[slot]
		desc.data.Length = uint32(len(buf))
		err := winrio.SendEx(af.rq, &desc.data, 1, nil, &desc.addr, nil, nil, 0, uintptr(slot)+1)
		if !q.submitted(slot, err) {
			sendErr = err
		}
	}
	return sendErr
}

// WSA_IO_PENDING, like immediate success, promises a completion. Only a
// synchronous rejection leaves the slot free for the next datagram.
func (q *sendQueue) submitted(slot uint16, err error) bool {
	if err != nil && err != windows.ERROR_IO_PENDING {
		return false
	}
	q.count--
	q.inUse[slot] = true
	q.posted++
	return true
}
