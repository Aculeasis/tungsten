//go:build windows && amd64

package main

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestLoopbackEchoServer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	server, err := startEcho(ctx, make(chan hit, 8), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer server.close()
	refused, err := net.DialTimeout("tcp4", server.address(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer refused.Close()
	_ = refused.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := refused.Write([]byte{5, 1, 2}); err != nil {
		t.Fatal(err)
	}
	var response [2]byte
	if _, err := io.ReadFull(refused, response[:]); err != nil || response != [2]byte{5, 0xff} {
		t.Fatal("SOCKS authentication method was not rejected explicitly")
	}
	connect := func() net.Conn {
		t.Helper()
		c, err := net.DialTimeout("tcp4", server.address(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := c.Write([]byte{5, 1, 0}); err != nil {
			t.Fatal(err)
		}
		var reply [2]byte
		if _, err := io.ReadFull(c, reply[:]); err != nil || reply != [2]byte{5, 0} {
			t.Fatal("SOCKS greeting")
		}
		return c
	}
	dst := destinations[0].As4()
	address := []byte{1, dst[0], dst[1], dst[2], dst[3], byte(probePort >> 8), byte(probePort & 255)}
	for _, command := range []byte{1, 3} {
		c := connect()
		req := append([]byte{5, command, 0}, address...)
		if command == 3 {
			req = []byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0}
		}
		if _, err := c.Write(req); err != nil {
			t.Fatal(err)
		}
		var reply [10]byte
		if _, err := io.ReadFull(c, reply[:]); err != nil || reply[1] != 0 {
			t.Fatal("SOCKS request")
		}
		var stream net.Conn = c
		if command == 3 {
			port := binary.BigEndian.Uint16(reply[8:])
			u, err := net.DialTimeout("udp4", netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), port).String(), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer u.Close()
			_ = u.SetDeadline(time.Now().Add(2 * time.Second))
			stream = u
		}
		payload := []byte("echo")
		if command == 3 {
			payload = append(append([]byte{0, 0, 0}, address...), payload...)
		}
		if _, err := stream.Write(payload); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, len(payload))
		if _, err := io.ReadFull(stream, buf); err != nil || string(buf) != string(payload) {
			t.Fatal("echo mismatch")
		}
		select {
		case h := <-server.hits:
			if h.dst != netip.AddrPortFrom(destinations[0], probePort) {
				t.Fatal("wrong destination")
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		_ = c.Close()
	}
}
