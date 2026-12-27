package engine

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"tungsten/internal/model"
)

// Terminate SOCKS locally, then serve TLS on that same stream. Even a bad
// destination must never be resolved or forwarded by the synthetic proxy.
type probeListener struct {
	net.Listener
	dials atomic.Int32
}

func (l *probeListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	l.dials.Add(1)
	_ = c.SetDeadline(time.Now().Add(4 * time.Second))
	read := func(n int) string {
		buf := make([]byte, n)
		if _, err := io.ReadFull(c, buf); err != nil {
			return ""
		}
		return string(buf)
	}
	invalid := func() (net.Conn, error) {
		c.Close()
		return nil, errors.New("invalid loopback SOCKS request")
	}
	hello := read(2)
	if len(hello) != 2 || hello[0] != 5 || read(int(hello[1])) == "" {
		return invalid()
	}
	if _, err := c.Write([]byte{5, 0}); err != nil {
		return invalid()
	}
	if read(5) != "\x05\x01\x00\x03"+string(byte(len(latencyHost))) || read(len(latencyHost)) != latencyHost || read(2) != "\x01\xbb" {
		return invalid()
	}
	if _, err := c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0}); err != nil {
		return invalid()
	}
	return c, c.SetDeadline(time.Time{})
}

func TestLatencyReusesConnectionAndRejectsBadReplies(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != latencyHost || r.URL.RequestURI() != "/__down?bytes=1" || r.Method != "GET" {
			t.Error("unexpected probe target")
		}
		switch calls.Add(1) {
		case 1, 2:
			io.WriteString(w, "x")
		case 3:
			http.Redirect(w, r, "/other", http.StatusFound)
		case 4:
			io.WriteString(w, "too much")
		case 5:
			w.WriteHeader(http.StatusBadGateway)
		default:
			t.Error("unexpected follow-up request")
		}
	}))
	listener := &probeListener{Listener: server.Listener}
	server.Listener = listener
	server.StartTLS()
	defer server.Close()
	ctx := t.Context()
	cfg := fmt.Sprintf(`{"outbounds":[{"protocol":"socks","settings":{"address":"127.0.0.1","port":%d}}]}`, listener.Addr().(*net.TCPAddr).Port)
	s, err := Open(ctx, model.Profile{Kind: "socks5", Native: cfg})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tr := s.latency
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	tr.TLSClientConfig = &tls.Config{RootCAs: roots, ServerName: "example.com"}
	if _, err := tr.DialContext(ctx, "tcp", "other.example:443"); err == nil || listener.dials.Load() != 0 {
		t.Fatal("unexpected target was dialed")
	}
	for i := range 5 {
		elapsed := s.ProbeLatency(ctx)
		if (elapsed > 0) != (i < 2) || calls.Load() != int32(i+1) {
			t.Fatalf("check %d returned %s after %d requests", i, elapsed, calls.Load())
		}
		if i == 1 && listener.dials.Load() != 1 {
			t.Fatal("second check did not reuse TLS")
		}
	}
	if snap := s.Snapshot(); snap.State != "ready" || snap.Tx != 0 || snap.Rx != 0 || s.measure().Quality != "" {
		t.Fatal("checks affected user traffic, TCP counters or session state")
	}
	s.Close()
	if s.ProbeLatency(t.Context()) != 0 || calls.Load() != 5 {
		t.Fatal("probe after shutdown")
	}
}
