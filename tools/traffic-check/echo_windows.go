//go:build windows && amd64

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"time"

	"tungsten/internal/release"
)

// All destinations terminate here, either as TEST-NET echoes or in the
// local HTTPS fixture. There is no forwarding to a requested address.
type echoServer struct {
	listener net.Listener
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	hits     chan hit
	https    func(net.Conn)
}

func startEcho(parent context.Context, hits chan hit, https func(net.Conn)) (*echoServer, error) {
	return startEchoPort(parent, "0", hits, https)
}

func startEchoPort(parent context.Context, port string, hits chan hit, https func(net.Conn)) (*echoServer, error) {
	l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	s := &echoServer{listener: l, cancel: cancel, hits: hits, https: https}
	serveTCP(ctx, l, &s.wg, func(c net.Conn) { s.serve(ctx, c) })
	return s, nil
}

// Closing the listener alone would leave workers blocked on idle streams.
func serveTCP(ctx context.Context, l net.Listener, workers *sync.WaitGroup, handler func(net.Conn)) {
	workers.Go(func() {
		stop := context.AfterFunc(ctx, func() { _ = l.Close() })
		defer stop()
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			workers.Go(func() {
				defer c.Close()
				stop := context.AfterFunc(ctx, func() { _ = c.Close() })
				defer stop()
				handler(c)
			})
		}
	})
}

func (s *echoServer) address() string { return s.listener.Addr().String() }
func (s *echoServer) close()          { s.cancel(); _ = s.listener.Close(); s.wg.Wait() }

func allowed(dst netip.AddrPort) bool {
	if dst.Port() != probePort {
		return false
	}
	for _, ip := range destinations {
		if dst.Addr() == ip {
			return true
		}
	}
	return false
}

func readIP(r io.Reader, atyp byte) (netip.AddrPort, error) {
	var n int
	switch atyp {
	case 1:
		n = 4
	case 4:
		n = 16
	default:
		return netip.AddrPort{}, errors.New("unsupported SOCKS address")
	}
	var data [18]byte
	if _, err := io.ReadFull(r, data[:n+2]); err != nil {
		return netip.AddrPort{}, err
	}
	ip, _ := netip.AddrFromSlice(data[:n])
	return netip.AddrPortFrom(ip.Unmap(), binary.BigEndian.Uint16(data[n:n+2])), nil
}

func (s *echoServer) report(ctx context.Context, h hit) bool {
	select {
	case s.hits <- h:
		return true
	case <-ctx.Done():
		return false
	}
}

func (s *echoServer) serve(ctx context.Context, c net.Conn) {
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	var hello [2]byte
	if _, err := io.ReadFull(c, hello[:]); err != nil || hello[0] != 5 {
		return
	}
	methods := make([]byte, int(hello[1]))
	if _, err := io.ReadFull(c, methods); err != nil {
		return
	}
	if !bytes.Contains(methods, []byte{0}) {
		// Reject unsupported methods explicitly, before any credentials.
		_, _ = c.Write([]byte{5, 0xff})
		return
	}
	if _, err := c.Write([]byte{5, 0}); err != nil {
		return
	}
	var req [4]byte
	if _, err := io.ReadFull(c, req[:]); err != nil || req[0] != 5 || req[2] != 0 {
		return
	}
	// A proxy must preserve the update hostname. Answer locally, without
	// consulting the system resolver or forwarding the CONNECT anywhere.
	if req[3] == 3 && req[1] == 1 && s.https != nil {
		var n [1]byte
		if _, err := io.ReadFull(c, n[:]); err != nil {
			return
		}
		addr := make([]byte, int(n[0])+2)
		if _, err := io.ReadFull(c, addr); err != nil || !release.UpdateHost(string(addr[:n[0]])) || binary.BigEndian.Uint16(addr[n[0]:]) != 443 {
			return
		}
		if _, err := c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0}); err == nil {
			s.https(c)
		}
		return
	}
	dst, err := readIP(c, req[3])
	if err != nil {
		return
	}
	switch req[1] {
	case 1:
		if !allowed(dst) || !s.report(ctx, hit{"tcp", dst}) {
			return
		}
		if _, err := c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0}); err != nil {
			return
		}
		_ = c.SetDeadline(time.Time{})
		_, _ = io.Copy(c, c)
	case 3:
		u, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			return
		}
		defer u.Close()
		stop := context.AfterFunc(ctx, func() { _ = u.Close() })
		defer stop()
		port := u.LocalAddr().(*net.UDPAddr).Port
		reply := []byte{5, 0, 0, 1, 127, 0, 0, 1, byte(port >> 8), byte(port)}
		if _, err := c.Write(reply); err != nil {
			return
		}
		_ = c.SetDeadline(time.Time{})
		// The association ends when the TCP control connection closes.
		done := make(chan struct{})
		go func() { _, _ = io.Copy(io.Discard, c); _ = u.Close(); close(done) }()
		defer func() { _ = c.Close(); _ = u.Close(); <-done }()
		buf := make([]byte, 65535)
		for {
			n, peer, err := u.ReadFromUDP(buf)
			if err != nil {
				return
			}
			if !peer.IP.IsLoopback() || n < 4 || buf[0] != 0 || buf[1] != 0 || buf[2] != 0 {
				continue
			}
			dst, err := readIP(bytes.NewReader(buf[4:n]), buf[3])
			if err != nil || !allowed(dst) {
				continue
			}
			if !s.report(ctx, hit{"udp", dst}) {
				return
			}
			_, _ = u.WriteToUDP(buf[:n], peer)
		}
	}
}
