package tcpinfo

import (
	"errors"
	"io"
	"net"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func TestNativeLayout(t *testing.T) {
	var n nativeInfo
	if unsafe.Sizeof(n) != 152 || unsafe.Offsetof(n.RTTUs) != 20 || unsafe.Offsetof(n.BytesOut) != 48 ||
		unsafe.Offsetof(n.TimeoutEpisodes) != 80 || unsafe.Offsetof(n.PtoEpisodes) != 148 {
		t.Fatalf("unexpected TCP_INFO_v2 layout: size=%d rtt=%d bytes=%d rto=%d pto=%d", unsafe.Sizeof(n), unsafe.Offsetof(n.RTTUs), unsafe.Offsetof(n.BytesOut), unsafe.Offsetof(n.TimeoutEpisodes), unsafe.Offsetof(n.PtoEpisodes))
	}
}

func loopbackPair(t testing.TB) (net.Conn, net.Conn) {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	accepted := make(chan net.Conn, 1)
	acceptErr := make(chan error, 1)
	go func() {
		c, e := l.Accept()
		if e != nil {
			acceptErr <- e
			return
		}
		accepted <- c
	}()
	client, err := net.DialTimeout("tcp4", l.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	var server net.Conn
	select {
	case server = <-accepted:
	case err = <-acceptErr:
		t.Fatal(err)
	case <-time.After(3 * time.Second):
		t.Fatal("accept timed out")
	}
	t.Cleanup(func() { server.Close() })
	_ = client.SetDeadline(time.Now().Add(3 * time.Second))
	_ = server.SetDeadline(time.Now().Add(3 * time.Second))
	return client, server
}

func TestSampleLoopback(t *testing.T) {
	client, server := loopbackPair(t)
	first, err := Sample(client)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("loopback TCP statistics")
	if _, err = client.Write(payload); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len(payload))
	if _, err = io.ReadFull(server, buf); err != nil {
		t.Fatal(err)
	}
	if _, err = server.Write(buf); err != nil {
		t.Fatal(err)
	}
	if _, err = io.ReadFull(client, buf); err != nil {
		t.Fatal(err)
	}
	last, err := Sample(client)
	if err != nil {
		t.Fatal(err)
	}
	if last.BytesOut < uint64(len(payload)) || last.BytesIn < uint64(len(payload)) {
		t.Fatalf("missing byte counters: %+v", last)
	}
	if _, ok := TimeoutDelta(first, last); !ok {
		t.Fatal("invalid delta")
	}
	if err = client.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = Sample(client); err == nil {
		t.Fatal("sample of closed socket succeeded")
	}
}

type interruptedSocket struct {
	net.Conn
	raw syscall.RawConn
}

func (c interruptedSocket) SyscallConn() (syscall.RawConn, error) { return c.raw, nil }

type interruptedControl struct {
	syscall.RawConn
	err error
}

func (c interruptedControl) Control(func(uintptr)) error { return c.err }

func TestSamplerReusesStorageAcrossSockets(t *testing.T) {
	a, peer := loopbackPair(t)
	b, _ := loopbackPair(t)
	if _, err := a.Write([]byte("payload")); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(peer, make([]byte, 7)); err != nil {
		t.Fatal(err)
	}
	var sampler Sampler
	check := func(conn net.Conn, wantBytes bool) {
		t.Helper()
		got, err := sampler.Sample(conn)
		if err != nil || got.State != 4 || (got.BytesOut > 0) != wantBytes {
			t.Fatalf("unexpected counters %+v, error %v", got, err)
		}
	}
	check(a, true)
	// Even a wrapper that returns success without running its callback
	// must not make the sampler report a previous socket's counters.
	for _, cause := range []error{net.ErrClosed, nil} {
		c := interruptedSocket{a, interruptedControl{err: cause}}
		if got, err := sampler.Sample(c); got != (Info{}) || err == nil || cause != nil && !errors.Is(err, cause) {
			t.Fatalf("interrupted query returned %+v, error %v", got, err)
		}
		check(b, false)
		check(a, true)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := sampler.Sample(a); got != (Info{}) || err == nil {
		t.Fatal("returned stale counters after close")
	}
	check(b, false)
}

func TestUnsupportedConnection(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if _, err := Sample(a); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("got %v", err)
	}
	if _, err := Sample(nil); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("got %v", err)
	}
}

func BenchmarkSampleLoopback(b *testing.B) {
	client, _ := loopbackPair(b)
	var sampler Sampler
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := sampler.Sample(client); err != nil {
			b.Fatal(err)
		}
	}
}
