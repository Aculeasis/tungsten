// This file is compiled in the pinned AmneziaWG conn package by tools/observer.
package conn

import (
	"io"
	"net"
	"os"
	"sync/atomic"
	"unsafe"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn/winrio"
	"golang.org/x/sys/windows"
)

const receiveBatchSize = 32

// Protected by rx.mu. Windows endpoints have no mutable source routing
// state. Give queued packets an immutable copy, shared until the peer changes.
type receiveQueue struct {
	outstanding int
	completed   [receiveBatchSize]winrio.Result
	peer        *WinRingEndpoint
	pending     error
	retry       [receiveBatchSize]uint16
	retryN      int
}

func (af *afWinRingBind) queueReceive(packet *ringPacket) error {
	if err := af.submitReceive(packet); err != nil {
		return err
	}
	af.incoming.outstanding++
	return nil
}

func (q *receiveQueue) endpoint(addr WinRingEndpoint) Endpoint {
	if q.peer == nil || *q.peer != addr {
		p := addr
		q.peer = &p
	}
	return q.peer
}

// Poll once, then let IOCP wake the reader. Close posts a completion before
// waiting for the bind's lifecycle lock. Never wait for a batch to fill.
func waitCompletion(r *ringBuffer, open *atomic.Uint32) error {
	if open.Load() != 1 {
		return net.ErrClosed
	}
	if err := winrio.Notify(r.cq); err != nil {
		return os.NewSyscallError("RIONotify", err)
	}
	var n uint32
	var key uintptr
	var overlapped *windows.Overlapped
	// Arm the notification only once. Even if the wakeup posted by Close
	// fails, a sleeping reader must eventually release the lifecycle lock.
	for open.Load() == 1 {
		err := windows.GetQueuedCompletionStatus(r.iocp, &n, &key, &overlapped, 1000)
		if err == windows.WAIT_TIMEOUT {
			continue
		}
		if open.Load() != 1 {
			return net.ErrClosed
		}
		if err != nil {
			return os.NewSyscallError("GetQueuedCompletionStatus", err)
		}
		return nil
	}
	return net.ErrClosed
}

// Open posts all receive slots once. Each completion identifies the exact
// slot to return, even if requests finish out of order. Never repost a buffer
// before both the address and the payload have been copied out of it.
func (af *afWinRingBind) receiveBatch(bufs [][]byte, sizes []int, eps []Endpoint, open *atomic.Uint32) (int, error) {
	const stride = unsafe.Sizeof(ringPacket{})
	q := &af.incoming
	limit := min(len(bufs), len(sizes), len(eps), len(q.completed))
	if limit == 0 {
		return 0, io.ErrShortBuffer
	}
	af.rx.mu.Lock()
	defer af.rx.mu.Unlock()
	for open.Load() == 1 {
		if q.pending != nil {
			err := q.pending
			q.pending = nil
			return 0, err
		}
		// Never lose a slot on a transient repost failure. Finish the last
		// batch first, so at most one batch can need retries.
		for q.retryN > 0 {
			offset := uintptr(q.retry[q.retryN-1]) * stride
			if err := af.queueReceive((*ringPacket)(unsafe.Pointer(af.rx.packets + offset))); err != nil {
				return 0, os.NewSyscallError("RIOReceiveEx", err)
			}
			q.retryN--
		}
		n := winrio.DequeueCompletion(af.rx.cq, q.completed[:limit])
		q.outstanding -= int(n)
		if n == 0 {
			if err := waitCompletion(&af.rx, open); err != nil {
				return 0, err
			}
			continue
		}
		var recvErr error
		used := 0
		for _, result := range q.completed[:n] {
			offset := uintptr(result.RequestContext) - af.rx.packets
			if offset >= packetsPerRing*stride || offset%stride != 0 {
				recvErr = io.ErrNoProgress
				continue
			}
			packet := (*ringPacket)(unsafe.Pointer(af.rx.packets + offset))
			switch err := windows.Errno(result.Status); err {
			case 0:
				if result.BytesTransferred > uint32(min(len(packet.data), len(bufs[used]))) {
					recvErr = io.ErrShortBuffer
					break
				}
				eps[used] = q.endpoint(packet.addr)
				sizes[used] = copy(bufs[used], packet.data[:result.BytesTransferred])
				used++
			case windows.WSAEMSGSIZE:
				// Skip a single oversized datagram, as in the upstream reader.
			case windows.WSAECONNRESET, windows.WSAENETRESET:
				// Ignore UDP ICMP errors as Go's net package does on Windows.
			default:
				// A bare Errno may terminate the device reader on the first
				// failure. Let its bounded retry policy handle other errors.
				recvErr = os.NewSyscallError("RIOReceiveEx completion", err)
			}
			if err := af.queueReceive(packet); err != nil {
				q.retry[q.retryN] = uint16(offset / stride)
				q.retryN++
			}
		}
		// The device discards the entire batch on a non-nil error. Keep good
		// datagrams when another request in the same batch failed.
		if used != 0 {
			q.pending = recvErr
			return used, nil
		}
		if recvErr != nil {
			return 0, recvErr
		}
	}
	return 0, net.ErrClosed
}
