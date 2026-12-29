package packetbuf

import (
	"bytes"
	"errors"
	"io"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/waiter"
)

// EndpointWriter belongs to one relay goroutine with no write deadline.
// Closing the connection wakes a blocked writer.
type EndpointWriter struct {
	ep       tcpip.Endpoint
	q        *waiter.Queue
	payload  *bytes.Reader
	sent     func(int)
	datagram bool
}

// NewEndpointWriter creates a writer that optionally counts accepted bytes.
func NewEndpointWriter(ep tcpip.Endpoint, q *waiter.Queue, datagram bool, sent func(int)) *EndpointWriter {
	// gVisor can retain the reader after a write. Keep it separate so the
	// endpoint cannot keep the session alive through the sent callback.
	return &EndpointWriter{ep: ep, q: q, payload: new(bytes.Reader), datagram: datagram, sent: sent}
}

func (w *EndpointWriter) Write(data []byte) (int, error) {
	if len(data) == 0 && !w.datagram {
		return 0, nil
	}
	var ready <-chan struct{}
	written := 0
	for {
		w.payload.Reset(data[written:])
		n, err := w.ep.Write(w.payload, tcpip.WriteOptions{})
		// The endpoint can keep the reader in its limiter after copying.
		// Keep no reference to the borrowed block while idle or blocked.
		w.payload.Reset(nil)
		written += int(n)
		if w.sent != nil && n > 0 {
			w.sent(int(n))
		}
		switch err.(type) {
		case nil:
			if written == len(data) {
				return written, nil
			}
			if w.datagram || n == 0 {
				return written, io.ErrShortWrite
			}
		case *tcpip.ErrWouldBlock:
			if w.datagram && n != 0 {
				return written, io.ErrShortWrite
			}
			if n > 0 && written == len(data) {
				return written, nil
			}
			if ready == nil {
				entry, ch := waiter.NewChannelEntry(waiter.WritableEvents | waiter.EventHUp | waiter.EventErr)
				w.q.EventRegister(&entry)
				defer w.q.EventUnregister(&entry)
				ready = ch
				// Retry after registering in case the window already opened.
			} else {
				<-ready
			}
		default:
			return written, errors.New(err.String())
		}
	}
}
