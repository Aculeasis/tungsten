//go:build windows && amd64

package packet

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"

	"tungsten/internal/engine"
	"tungsten/internal/model"
)

// The SOCKS server sends several UDP responses for one request in a burst.
// The application must receive each as a separate datagram.
func TestXrayUDPThroughMemoryStack(t *testing.T) {
	t.Run("datagrams", func(t *testing.T) { checkXrayUDP(t, false) })
	t.Run("redirected DNS", func(t *testing.T) { checkXrayUDP(t, true) })
}

func checkXrayUDP(t *testing.T, redirect bool) {
	resolver := netip.MustParseAddr("192.0.2.53")
	request := "request"
	responses := []string{"first", "second response", "third"}
	if redirect {
		request = dnsQuestion
		responses = []string{dnsAnswer}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	control, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer control.Close()
	udpSocket, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udpSocket.Close()
	serverDone := make(chan error, 1)
	go func() {
		c, e := control.Accept()
		if e != nil {
			serverDone <- e
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(6 * time.Second))
		read := func(n int) ([]byte, error) { p := make([]byte, n); _, e := io.ReadFull(c, p); return p, e }
		hello, e := read(2)
		if e != nil {
			serverDone <- e
			return
		}
		if _, e = read(int(hello[1])); e != nil {
			serverDone <- e
			return
		}
		if _, e = c.Write([]byte{5, 0}); e != nil {
			serverDone <- e
			return
		}
		req, e := read(4)
		if e != nil {
			serverDone <- e
			return
		}
		if req[1] != 3 {
			serverDone <- fmt.Errorf("expected UDP associate")
			return
		}
		size := 6
		if req[3] == 4 {
			size = 18
		}
		if _, e = read(size); e != nil {
			serverDone <- e
			return
		}
		port := udpSocket.LocalAddr().(*net.UDPAddr).Port
		reply := []byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0}
		binary.BigEndian.PutUint16(reply[8:], uint16(port))
		if _, e = c.Write(reply); e != nil {
			serverDone <- e
			return
		}
		_ = udpSocket.SetDeadline(time.Now().Add(5 * time.Second))
		buf := make([]byte, 65535)
		n, peer, e := udpSocket.ReadFrom(buf)
		if e != nil {
			serverDone <- e
			return
		}
		if n < 10 || buf[3] != 1 || string(buf[10:n]) != request {
			serverDone <- fmt.Errorf("unexpected UDP request")
			return
		}
		if redirect && (netip.AddrFrom4([4]byte(buf[4:8])) != resolver || binary.BigEndian.Uint16(buf[8:10]) != 53) {
			serverDone <- fmt.Errorf("SOCKS relay did not receive configured DNS target")
			return
		}
		header := append([]byte(nil), buf[:10]...)
		for _, payload := range responses {
			p := append(append([]byte(nil), header...), payload...)
			if _, e = udpSocket.WriteTo(p, peer); e != nil {
				serverDone <- e
				return
			}
		}
		serverDone <- nil
		_, _ = io.Copy(io.Discard, c)
	}()
	cfg := fmt.Sprintf(`{"outbounds":[{"protocol":"socks","settings":{"address":"127.0.0.1","port":%d}}]}`, control.Addr().(*net.TCPAddr).Port)
	session, err := engine.Open(ctx, model.Profile{Kind: "socks5", Native: cfg})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	local, remote := netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("198.51.100.20")
	client, link := newIPv4TestClient(t, local)
	defer func() { client.Close(); link.Close(); client.Wait() }()
	route := Route{Profile: "test", Dial: session.Dial}
	if redirect {
		route = *DNSRoute(route, []netip.Addr{resolver}, false)
	}
	u, err := newUserStack(ctx, func(k flowKey) (context.Context, Route, bool) {
		return ctx, route, k.network == "udp" && k.destination == netip.AddrPortFrom(remote, 53)
	}, func(b []byte) { injectTestPacket(link, b) })
	if err != nil {
		t.Fatal(err)
	}
	defer u.close()
	pumpDone := pumpTestPackets(ctx, link, u, ipv4.ProtocolNumber)
	defer func() { cancel(); <-pumpDone }()
	dst := tcpip.FullAddress{NIC: 1, Addr: testAddress(remote), Port: 53}
	app, err := gonet.DialUDP(client, nil, &dst, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	_ = app.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err = app.Write([]byte(request)); err != nil {
		t.Fatal(err)
	}
	for _, want := range responses {
		b := make([]byte, 65535)
		n, e := app.Read(b)
		if e != nil || string(b[:n]) != want {
			t.Fatalf("datagram %q: got %q, %v", want, b[:n], e)
		}
	}
	select {
	case e := <-serverDone:
		if e != nil {
			t.Fatal(e)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
