package packetbuf

import (
	"errors"
	"io"
	"sync"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/waiter"
)

var (
	tcpBuffers = relayBuffers(32 * 1024) // same chunk size as io.Copy
	udpBuffers = relayBuffers(65535)
)

func relayBuffers(n int) *sync.Pool {
	return &sync.Pool{New: func() any {
		b := make([]byte, n)
		return &b
	}}
}

// CopyEndpoint drains a single reader with no deadline. Closing ep wakes a
// blocked read. Count bytes on receipt, even if the subsequent write fails.
func CopyEndpoint(dst io.Writer, ep tcpip.Endpoint, q *waiter.Queue, datagram bool, received func(int)) error {
	// Register before the first read, then drain even if several packets
	// shared one notification. The first datagram may already be queued.
	// A connected UDP socket can signal a remote error without readable data.
	entry, ready := waiter.NewChannelEntry(waiter.ReadableEvents | waiter.EventErr | waiter.EventHUp)
	q.EventRegister(&entry)
	defer q.EventUnregister(&entry)

	pool := tcpBuffers
	if datagram {
		pool = udpBuffers
	}
	var data tcpip.SliceWriter
	for {
		// Browser keep-alive connections can be idle for minutes. Do not
		// keep a copy buffer per connection while waiting for input.
		buf := pool.Get().(*[]byte)
		data = *buf
		res, err := ep.Read(&data, tcpip.ReadOptions{})
		data = nil
		if err != nil {
			pool.Put(buf)
			switch err.(type) {
			case *tcpip.ErrWouldBlock:
				<-ready
				continue
			case *tcpip.ErrClosedForReceive:
				return nil
			default:
				return errors.New(err.String())
			}
		}
		if !datagram && res.Count > 0 {
			// Match gonet.TCPConn.Read's receive window autotuning.
			ep.ModerateRecvBuf(res.Count)
		}
		// A reassembled datagram may span several writes into data.
		b := (*buf)[:res.Count:res.Count]
		if received != nil {
			received(res.Count)
		}
		n, writeErr := dst.Write(b)
		clear(b)
		pool.Put(buf)
		if writeErr != nil {
			return writeErr
		}
		if n != res.Count {
			return io.ErrShortWrite
		}
	}
}

// CopyDatagrams relays sockets that do not expose an endpoint or a packet queue.
func CopyDatagrams(dst io.Writer, src io.Reader) error {
	buf := udpBuffers.Get().(*[]byte)
	defer func() {
		clear(*buf)
		udpBuffers.Put(buf)
	}()
	for {
		n, err := src.Read(*buf)
		if err != nil {
			return err
		}
		written, err := dst.Write((*buf)[:n])
		if err != nil {
			return err
		}
		if written != n {
			return io.ErrShortWrite
		}
	}
}
