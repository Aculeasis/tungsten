package engine

import (
	"context"
	"io"
	"os"
	"sync"
	"sync/atomic"

	"github.com/amnezia-vpn/amneziawg-go/v3/tun"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"tungsten/internal/packetbuf"
)

const wgReadBatch = 16

type wgQueueDevice interface {
	tun.Device
	SetLinkMTU(int)
	SetWriteNotify(channel.Notification) *channel.Endpoint
}

// Read directly from gVisor into the buffers supplied by the device. Stock
// netTun forwards each frame via a separate view and an unbuffered channel.
type wgBatchTUN struct {
	wgQueueDevice
	link    atomic.Pointer[channel.Endpoint]
	waiting atomic.Int32
	limit   int
	space   *sync.Cond
	closed  bool // guarded by space.L
}

func batchWGReads(dev tun.Device, bindLimit int) tun.Device {
	q, ok := dev.(wgQueueDevice)
	if !ok || bindLimit < 1 {
		return dev // standalone build without the observer
	}
	d := &wgBatchTUN{
		wgQueueDevice: q,
		limit:         min(wgReadBatch, bindLimit),
		space:         sync.NewCond(new(sync.Mutex)),
	}
	// SetWriteNotify can call back before it returns. At that point
	// the reader cannot have started and must not be waited on.
	d.link.Store(q.SetWriteNotify(d))
	return d
}

func (d *wgBatchTUN) BatchSize() int { return d.limit }

// gVisor calls this after enqueueing, outside the queue lock. Keep backpressure
// on busy senders long before the 1024-slot link would start dropping traffic.
func (d *wgBatchTUN) WriteNotify() {
	link := d.link.Load()
	if link == nil || link.NumQueued() < 2*wgReadBatch {
		return
	}
	d.space.L.Lock()
	// Register before checking queue depth again. A concurrent reader
	// either sees the waiter or has already made space.
	d.waiting.Add(1)
	for !d.closed && link.NumQueued() >= 2*wgReadBatch {
		d.space.Wait()
	}
	d.waiting.Add(-1)
	d.space.L.Unlock()
}

func (d *wgBatchTUN) Read(bufs [][]byte, sizes []int, offset int) (int, error) {
	if len(bufs) == 0 || len(sizes) < len(bufs) || offset < 0 {
		return 0, io.ErrShortBuffer
	}
	// Close on the underlying device closes the link and drains pending packets.
	link := d.link.Load()
	p := link.ReadContext(context.Background())
	if p == nil {
		return 0, os.ErrClosed
	}
	defer func() {
		if d.waiting.Load() == 0 {
			return
		}
		d.space.L.Lock()
		d.space.Broadcast()
		d.space.L.Unlock()
	}()
	// Only the first read blocks. Never wait for more data to fill the batch.
	for i := 0; ; i++ {
		if offset >= len(bufs[i]) {
			p.DecRef()
			return i, io.ErrShortBuffer
		}
		n, err := packetbuf.Copy(bufs[i][offset:], p)
		p.DecRef()
		// A manual MTU can exceed the Windows device buffer. Discard just
		// that packet. AWG skips zero-sized entries and keeps reading.
		if err != nil && err != io.ErrShortBuffer {
			return i, err
		}
		sizes[i] = n
		if i+1 == d.limit || i+1 == len(bufs) {
			return i + 1, nil
		}
		p = link.Read()
		if p == nil {
			return i + 1, nil
		}
	}
}

func (d *wgBatchTUN) Close() error {
	// Stack shutdown may itself wait for a send in WriteNotify.
	d.space.L.Lock()
	d.closed = true
	d.space.Broadcast()
	d.space.L.Unlock()
	return d.wgQueueDevice.Close()
}
