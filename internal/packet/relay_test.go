package packet

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"
)

type eofReaderConn struct {
	net.Conn
	reader *bytes.Reader
}

func (c *eofReaderConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

type noHalfConn struct{ net.Conn }

func (*noHalfConn) CloseWrite() error { return errors.ErrUnsupported }

func TestRelayOneWayUDPStaysActiveUntilCanceled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		local, app := net.Pipe()
		upstream, server := net.Pipe()
		defer app.Close()
		defer server.Close()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() { defer close(done); relay(ctx, local, upstream, true) }()
		for i := range 4 {
			time.Sleep(45 * time.Second)
			go func() { _, _ = app.Write([]byte{byte(i)}) }()
			var data [1]byte
			if _, err := io.ReadFull(server, data[:]); err != nil || data[0] != byte(i) {
				t.Fatalf("active one-way UDP stopped after %d datagrams: %v", i, err)
			}
		}
		cancel()
		<-done
	})
}

func BenchmarkUDPRelayLifecycle(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		local, app := net.Pipe()
		upstream, server := net.Pipe()
		app.Close()
		server.Close()
		relay(b.Context(), local, upstream, true)
	}
}

func TestRelayKeepsResponseAfterUnsupportedHalfClose(t *testing.T) {
	local, app := net.Pipe()
	upstream, server := net.Pipe()
	defer app.Close()
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		relay(ctx, &eofReaderConn{local, bytes.NewReader([]byte("ping"))}, &noHalfConn{upstream}, false)
		close(done)
	}()
	result := make(chan error, 1)
	go func() {
		p := make([]byte, 4)
		_, err := io.ReadFull(server, p)
		if err == nil && string(p) != "ping" {
			err = errors.New("bad upload")
		}
		if err == nil {
			_, err = server.Write([]byte("pong"))
		}
		server.Close()
		result <- err
	}()
	_ = app.SetDeadline(time.Now().Add(2 * time.Second))
	p := make([]byte, 4)
	if _, err := io.ReadFull(app, p); err != nil || string(p) != "pong" {
		t.Fatalf("response: %q, %v", p, err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("relay failed to finish")
	}
}
