package packetbuf

import (
	"bytes"
	"io"
	"testing"
	"testing/synctest"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/waiter"
)

type writeEndpoint struct {
	tcpip.Endpoint
	write func(tcpip.Payloader) (int64, tcpip.Error)
}

func (e *writeEndpoint) Write(p tcpip.Payloader, _ tcpip.WriteOptions) (int64, tcpip.Error) {
	return e.write(p)
}

func TestTCPWriterPartialWrite(t *testing.T) {
	var q waiter.Queue
	var got bytes.Buffer
	calls := 0
	ep := &writeEndpoint{write: func(p tcpip.Payloader) (int64, tcpip.Error) {
		calls++
		// The endpoint may read more data than it ultimately accepts.
		data, err := io.ReadAll(p)
		if err != nil {
			t.Fatal(err)
		}
		switch calls {
		case 1:
			data = data[:3]
		case 2:
			return 0, &tcpip.ErrWouldBlock{}
		case 3:
			q.Notify(waiter.WritableEvents)
			return 0, &tcpip.ErrWouldBlock{}
		}
		got.Write(data)
		return int64(len(data)), nil
	}}
	sent := 0
	dst := NewEndpointWriter(ep, &q, false, func(n int) { sent += n })
	input := []byte("partial window")
	n, err := dst.Write(input)
	if err != nil || n != len(input) || sent != n || !bytes.Equal(got.Bytes(), input) || !q.IsEmpty() || dst.payload.Size() != 0 {
		t.Fatalf("wrote %d bytes in %d calls, error %v", n, calls, err)
	}
}

func TestUDPWriterEarlyNotification(t *testing.T) {
	for _, closed := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			var q waiter.Queue
			calls := 0
			ep := &writeEndpoint{write: func(p tcpip.Payloader) (int64, tcpip.Error) {
				calls++
				if calls == 1 {
					// The only notification can precede writer registration.
					q.Notify(waiter.WritableEvents | waiter.EventHUp)
					return 0, &tcpip.ErrWouldBlock{}
				}
				if closed {
					return 0, &tcpip.ErrClosedForSend{}
				}
				return int64(p.Len()), nil
			}}
			sent := 0
			w := NewEndpointWriter(ep, &q, true, func(n int) { sent += n })
			n, err := w.Write([]byte("udp"))
			if (err != nil) != closed || calls != 2 || !q.IsEmpty() || sent != n || (closed && n != 0) || (!closed && n != 3) {
				t.Fatalf("closed=%t accepted=%d counted=%d calls=%d err=%v", closed, n, sent, calls, err)
			}
		})
	}
}

func TestTCPWriterCloseWhileBlocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var q waiter.Queue
		closed := false
		ep := &writeEndpoint{write: func(p tcpip.Payloader) (int64, tcpip.Error) {
			if closed {
				return 0, &tcpip.ErrClosedForSend{}
			}
			return 0, &tcpip.ErrWouldBlock{}
		}}
		dst := NewEndpointWriter(ep, &q, false, nil)
		done := make(chan error, 1)
		go func() {
			_, err := dst.Write([]byte("pending reply"))
			done <- err
		}()
		synctest.Wait()
		if q.IsEmpty() || dst.payload.Size() != 0 {
			t.Fatal("blocked writer holds the reply or cannot wake")
		}
		closed = true
		q.Notify(waiter.EventHUp)
		if err := <-done; err == nil || !q.IsEmpty() || dst.payload.Size() != 0 {
			t.Fatal("writer did not release on close")
		}
	})
}

func TestTCPWriterErrorAfterPrefix(t *testing.T) {
	var q waiter.Queue
	sent := 0
	ep := &writeEndpoint{write: func(p tcpip.Payloader) (int64, tcpip.Error) {
		if p.Len() == 5 {
			return 2, nil
		}
		return 0, &tcpip.ErrClosedForSend{}
	}}
	w := NewEndpointWriter(ep, &q, false, func(n int) { sent += n })
	if n, err := w.Write([]byte("start")); n != 2 || sent != 2 || err == nil || !q.IsEmpty() {
		t.Fatalf("partial upload n=%d counted=%d err=%v", n, sent, err)
	}
}

func TestUDPWriterBoundaries(t *testing.T) {
	var q waiter.Queue
	var offered []string
	ep := &writeEndpoint{write: func(p tcpip.Payloader) (int64, tcpip.Error) {
		data, err := io.ReadAll(p)
		if err != nil {
			t.Fatal(err)
		}
		offered = append(offered, string(data))
		switch len(offered) {
		case 1, 2:
			q.Notify(waiter.WritableEvents)
			return 0, &tcpip.ErrWouldBlock{}
		case 5:
			return 1, nil
		}
		return int64(len(data)), nil
	}}
	dst := NewEndpointWriter(ep, &q, true, nil)
	if n, err := dst.Write([]byte("first")); err != nil || n != 5 || !q.IsEmpty() {
		t.Fatal("UDP retry", n, err)
	}
	if n, err := dst.Write(nil); err != nil || n != 0 {
		t.Fatal("empty UDP", n, err)
	}
	if n, err := dst.Write([]byte("partial")); n != 1 || err != io.ErrShortWrite {
		t.Fatal("UDP short write", n, err)
	}
	if len(offered) != 5 || offered[0] != "first" || offered[1] != "first" || offered[2] != "first" || offered[3] != "" || offered[4] != "partial" || dst.payload.Size() != 0 {
		t.Fatal("datagram split or retained")
	}
}
