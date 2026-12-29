package packetbuf

import (
	"bytes"
	"io"
	"testing"
	"testing/synctest"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/waiter"
)

type udpReader struct {
	tcpip.Endpoint
	refused bool
}

func (u *udpReader) Read(io.Writer, tcpip.ReadOptions) (tcpip.ReadResult, tcpip.Error) {
	if u.refused {
		return tcpip.ReadResult{}, &tcpip.ErrConnectionRefused{}
	}
	return tcpip.ReadResult{}, &tcpip.ErrWouldBlock{}
}

func TestUDPAsyncError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var ep udpReader
		var q waiter.Queue
		done := make(chan error, 1)
		go func() { done <- CopyEndpoint(io.Discard, &ep, &q, true, nil) }()
		synctest.Wait()
		if q.IsEmpty() {
			t.Fatal("reader not waiting")
		}
		ep.refused = true
		q.Notify(waiter.EventErr) // ICMP port unreachable on a connected UDP endpoint.
		if err := <-done; err == nil || !q.IsEmpty() {
			t.Fatal("missed UDP error or left a registered waiter")
		}
	})
}

type shortDatagramWriter struct{}

func (shortDatagramWriter) Write([]byte) (int, error) { return 1, nil }

func TestCopyDatagramsShortWrite(t *testing.T) {
	if err := CopyDatagrams(shortDatagramWriter{}, bytes.NewReader([]byte("udp"))); err != io.ErrShortWrite {
		t.Fatalf("short write returned %v", err)
	}
}
