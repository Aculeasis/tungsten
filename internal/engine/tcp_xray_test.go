//go:build windows && amd64

package engine

import (
	"context"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"tungsten/internal/model"
	"tungsten/internal/tcpinfo"
)

func TestPassiveTCPSessionTotals(t *testing.T) {
	var totals tcpTotals
	if v := totals.result(); v.Loss != nil || v.RTT != nil || v.Quality != "" {
		t.Fatal("data invented before any measurements")
	}
	a, b := new(trackedTCP), new(trackedTCP)
	totals.add(a, tcpinfo.Info{})
	if v := totals.result(); v.Loss != nil {
		t.Fatal("no transmitted bytes cannot establish zero retries")
	}
	totals.add(a, tcpinfo.Info{BytesOut: 1000, BytesRetransmitted: 20, ProbeEpisodes: 1})
	totals.rttMS = 17
	first := totals.result()
	if first.Loss == nil || *first.Loss != 2 || first.RTT == nil || *first.RTT != 17 {
		t.Fatal("missed first sample")
	}
	totals.add(a, tcpinfo.Info{BytesOut: 1500, BytesRetransmitted: 20, ProbeEpisodes: 2})
	other := tcpinfo.Info{BytesOut: 500, BytesRetransmitted: 40, TimeoutEpisodes: 1, ProbeEpisodes: 3}
	totals.add(b, other)
	totals.add(b, other)
	totals.rttMS = 22
	current := totals.result()
	if first.TCPTimeouts != 0 || first.TCPProbes != 1 || current.TCPTimeouts != 1 || current.TCPProbes != 5 {
		t.Fatal("duplicate count or conflated early probes with retransmission timeouts")
	}
	if current.Loss == nil || *current.Loss != 3 || current.LossCount != 60 || current.SampleCount != 2000 || *first.Loss != 2 || *first.RTT != 17 {
		t.Fatal("double-counted retransmissions or mutated earlier snapshot")
	}
	// All registered sockets have closed. No more bytes to sample.
	tracker := tcpTracker{totals: totals}
	if idle := tracker.measure(); idle.Loss == nil || *idle.Loss != 3 || idle.RTT == nil || *idle.RTT != 22 {
		t.Fatal("idle must preserve last valid measurements")
	}
}

func TestTCPMeasurementWhileBusy(t *testing.T) {
	tracker := tcpTracker{totals: tcpTotals{sent: 100, retrans: 2, rttMS: 31, measured: true}}
	first := tracker.measure()
	if first.Loss == nil || *first.Loss != 2 {
		t.Fatal("expected baseline")
	}
	// A new socket invalidates the freshness of the baseline. A concurrent
	// close is sampling it already and must not blank the previous reading.
	tracker.add(new(net.TCPConn))
	tracker.sampleMu.Lock()
	busy := tracker.measure()
	tracker.sampleMu.Unlock()
	if busy.Loss == nil || *busy.Loss != 2 || busy.RTT == nil || *busy.RTT != 31 {
		t.Fatal("busy sampler lost the last published measurement")
	}
	tracker.totals.sent = 200
	if next := tracker.measure(); next.Loss == nil || *next.Loss != 1 {
		t.Fatal("the new socket did not invalidate the cache")
	}
	tracker.close()
	if tracker.measure().Loss != nil {
		t.Fatal("closed tracker returned live statistics")
	}
}

// The SOCKS server handles the request locally and keeps the physical TCP
// connection open so SIO_TCP_INFO can sample it during the exchange.
func holdSocks(t *testing.T) (string, <-chan error) {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	done := make(chan error, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			done <- err
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		read := func(n int) ([]byte, error) { p := make([]byte, n); _, e := io.ReadFull(c, p); return p, e }
		hello, err := read(2)
		if err != nil {
			done <- err
			return
		}
		if _, err = read(int(hello[1])); err != nil {
			done <- err
			return
		}
		if _, err = c.Write([]byte{5, 0}); err != nil {
			done <- err
			return
		}
		req, err := read(4)
		if err != nil {
			done <- err
			return
		}
		n := 6
		if req[3] == 4 {
			n = 18
		}
		if req[1] != 1 {
			done <- fmt.Errorf("unexpected SOCKS command")
			return
		}
		if _, err = read(n); err != nil {
			done <- err
			return
		}
		if _, err = c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0}); err != nil {
			done <- err
			return
		}
		p, err := read(4)
		if err != nil {
			done <- err
			return
		}
		if string(p) != "ping" {
			done <- fmt.Errorf("unexpected payload")
			return
		}
		if _, err = c.Write([]byte("pong")); err != nil {
			done <- err
			return
		}
		_, err = io.Copy(io.Discard, c)
		done <- err
	}()
	return fmt.Sprintf(`{"outbounds":[{"protocol":"socks","settings":{"address":"127.0.0.1","port":%d}}]}`, l.Addr().(*net.TCPAddr).Port), done
}

func TestTCPObserverProfiles(t *testing.T) {
	config1, done1 := holdSocks(t)
	config2, done2 := holdSocks(t)
	open := func(config string) *Session {
		s, err := Open(context.Background(), model.Profile{Kind: "socks5", Native: config})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		return s
	}
	s1, s2 := open(config1), open(config2)
	exchange := func(s *Session) net.Conn {
		c, err := s.Dial(context.Background(), "tcp", "192.0.2.1:443")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		result := make(chan error, 1)
		go func() {
			if _, err := c.Write([]byte("ping")); err != nil {
				result <- err
				return
			}
			p := make([]byte, 4)
			_, err := io.ReadFull(c, p)
			if err == nil && string(p) != "pong" {
				err = fmt.Errorf("unexpected reply")
			}
			result <- err
		}()
		select {
		case err := <-result:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("exchange timed out")
		}
		return c
	}
	c1 := exchange(s1)
	if half, ok := c1.(interface{ CloseWrite() error }); !ok || half.CloseWrite() == nil {
		t.Fatal("Xray reported unsupported half-close as successful")
	}
	if got := s1.Snapshot(); got.Quality != "tcp" || got.Loss == nil || got.TCPMSS <= 0 {
		t.Fatal("first profile did not register its TCP socket")
	}
	if got := s2.measure(); got.Quality != "" || got.TCPMSS != 0 {
		t.Fatal("second profile saw first profile's socket")
	}
	c2 := exchange(s2)
	if s2.Snapshot().Quality != "tcp" {
		t.Fatal("second profile did not register its TCP socket")
	}
	c1.Close()
	s1.Close()
	if s2.Snapshot().Quality != "tcp" {
		t.Fatal("closing first profile affected second")
	}
	c2.Close()
	for _, done := range []<-chan error{done1, done2} {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("SOCKS server did not close")
		}
	}
}

// The entire request and close happen before the first service tick.
// The proxy sends no more bytes while waiting for the client to close.
func TestShortTCPBeforeFirstPoll(t *testing.T) {
	cfg, done := holdSocks(t)
	s, err := Open(context.Background(), model.Profile{Kind: "socks5", Native: cfg})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c, err := s.Dial(context.Background(), "tcp", "192.0.2.1:443")
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() {
		if _, e := c.Write([]byte("ping")); e != nil {
			closed <- e
			return
		}
		var reply [4]byte
		if _, e := io.ReadFull(c, reply[:]); e != nil {
			closed <- e
			return
		}
		if string(reply[:]) != "pong" {
			closed <- fmt.Errorf("unexpected response")
			return
		}
		closed <- c.Close()
	}()
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("request timeout")
	}
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("proxy timeout")
	}
	first := s.Snapshot()
	if first.State != "connected" || first.Quality != "tcp" || first.SampleCount == 0 || first.Loss == nil {
		t.Fatal("short-lived transport was missed")
	}
	if next := s.Snapshot(); next.SampleCount != first.SampleCount || next.LossCount != first.LossCount {
		t.Fatal("transport counted twice")
	}
}
