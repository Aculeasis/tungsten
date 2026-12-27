//go:build windows && amd64

package engine

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"tungsten/internal/model"
)

func TestSocksUDPRejectsOversize(t *testing.T) {
	c := &xrayConn{udp: true, maxUDP: 8192 - 22}
	if n, err := c.Write(make([]byte, c.maxUDP+1)); n != 0 || err == nil {
		t.Fatal("oversized SOCKS datagram was accepted")
	}
}

func TestSocksTargetRefusedDoesNotMarkProfileUnavailable(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	done := make(chan error, 1)
	go func() {
		c, e := l.Accept()
		if e != nil {
			done <- e
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(4 * time.Second))
		read := func(n int) ([]byte, error) { p := make([]byte, n); _, e := io.ReadFull(c, p); return p, e }
		hello, e := read(2)
		if e != nil {
			done <- e
			return
		}
		if _, e = read(int(hello[1])); e != nil {
			done <- e
			return
		}
		if _, e = c.Write([]byte{5, 0}); e != nil {
			done <- e
			return
		}
		request, e := read(10)
		if e != nil {
			done <- e
			return
		}
		if !bytes.Equal(request, []byte{5, 1, 0, 1, 192, 0, 2, 1, 1, 187}) {
			done <- fmt.Errorf("expected a SOCKS CONNECT to the test target")
			return
		}
		_, e = c.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
		done <- e
	}()
	cfg := fmt.Sprintf(`{"outbounds":[{"protocol":"socks","settings":{"address":"127.0.0.1","port":%d}}]}`, l.Addr().(*net.TCPAddr).Port)
	s, err := Open(context.Background(), model.Profile{Kind: "socks5", Native: cfg})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c, err := s.Dial(context.Background(), "tcp", "192.0.2.1:443")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	readDone := make(chan error, 1)
	go func() {
		_, err := io.ReadFull(c, make([]byte, 1))
		readDone <- err
	}()
	select {
	case err := <-readDone:
		if err == nil {
			t.Fatal("read succeeded after SOCKS refusal")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("read timed out")
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if got := s.Snapshot(); got.State != "ready" {
		t.Fatalf("target refusal changed the profile state to %s", got.State)
	}
}
