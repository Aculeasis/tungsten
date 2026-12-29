//go:build windows && amd64

package main

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn"
	"github.com/amnezia-vpn/amneziawg-go/v3/device"
	"github.com/amnezia-vpn/amneziawg-go/v3/tun/netstack"
	"golang.org/x/net/dns/dnsmessage"
	"tungsten/internal/release"
)

// loopBind confines the test peer's encrypted packets to IPv4 loopback.
type loopBind struct {
	mu  sync.Mutex
	udp *net.UDPConn
}

type loopEndpoint struct{ addr netip.AddrPort }

func (*loopEndpoint) ClearSrc()             {}
func (*loopEndpoint) SrcToString() string   { return "" }
func (*loopEndpoint) SrcIP() netip.Addr     { return netip.Addr{} }
func (e *loopEndpoint) DstIP() netip.Addr   { return e.addr.Addr() }
func (e *loopEndpoint) DstToString() string { return e.addr.String() }
func (e *loopEndpoint) DstToBytes() []byte  { b, _ := e.addr.MarshalBinary(); return b }

func (*loopBind) BatchSize() int { return 1 }
func (*loopBind) SetMark(mark uint32) error {
	if mark != 0 {
		return errors.New("unexpected packet mark")
	}
	return nil
}
func (*loopBind) ParseEndpoint(s string) (conn.Endpoint, error) {
	a, err := netip.ParseAddrPort(s)
	if err != nil || !a.Addr().Is4() || !a.Addr().IsLoopback() {
		return nil, errors.New("expected IPv4 loopback endpoint")
	}
	return &loopEndpoint{a}, nil
}
func (b *loopBind) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.udp != nil {
		return nil, 0, conn.ErrBindAlreadyOpen
	}
	u, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(port)})
	if err != nil {
		return nil, 0, err
	}
	b.udp = u
	recv := func(bufs [][]byte, sizes []int, eps []conn.Endpoint) (int, error) {
		for {
			n, addr, err := u.ReadFromUDPAddrPort(bufs[0])
			if err != nil {
				return 0, err
			}
			if !addr.Addr().IsLoopback() {
				continue
			}
			sizes[0], eps[0] = n, &loopEndpoint{addr}
			return 1, nil
		}
	}
	return []conn.ReceiveFunc{recv}, uint16(u.LocalAddr().(*net.UDPAddr).Port), nil
}
func (b *loopBind) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.udp == nil {
		return nil
	}
	err := b.udp.Close()
	b.udp = nil
	return err
}
func (b *loopBind) Send(bufs [][]byte, ep conn.Endpoint) error {
	e, ok := ep.(*loopEndpoint)
	if !ok || !e.addr.Addr().IsLoopback() {
		return conn.ErrWrongEndpointType
	}
	b.mu.Lock()
	u := b.udp
	b.mu.Unlock()
	if u == nil {
		return net.ErrClosed
	}
	for _, buf := range bufs {
		if _, err := u.WriteToUDPAddrPort(buf, e.addr); err != nil {
			return err
		}
	}
	return nil
}

// startWGPeer creates a local encrypted peer and an in-memory echo endpoint.
// The server private key stays in this peer.
func startWGPeer(parent context.Context, dst netip.AddrPort, hits chan<- hit, amnezia bool, handler func(net.Conn)) (map[string]string, func(), error) {
	if !dst.IsValid() || !dst.Addr().Is4() {
		return nil, nil, errors.New("expected IPv4 destination")
	}
	client, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	server, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	dnsIP := netip.MustParseAddr("192.0.2.253")
	tun, stack, err := netstack.CreateNetTUN([]netip.Addr{dst.Addr(), dnsIP}, nil, 1420)
	if err != nil {
		return nil, nil, err
	}
	bind := new(loopBind)
	dev := device.NewDevice(tun, bind, device.NewLogger(device.LogLevelSilent, ""))
	ctx, cancel := context.WithCancel(parent)
	var workers sync.WaitGroup
	var once sync.Once
	closePeer := func() {
		once.Do(func() {
			// A loss probe deliberately stops a peer with traffic in flight.
			// Quiesce its receiver before closing netstack's reply channel.
			_ = dev.Down()
			cancel()
			dev.Close()
			workers.Wait()
		})
	}
	extra := ""
	fields := map[string]string{
		"PrivateKey": base64.StdEncoding.EncodeToString(client.Bytes()),
		"PublicKey":  base64.StdEncoding.EncodeToString(server.PublicKey().Bytes()),
		"Address":    "192.0.2.254/32",
		"DNS":        dnsIP.String(),
	}
	if amnezia {
		extra = "s4=20\nh1=101\nh2=102\nh3=103\nh4=104\ncontent_padding_addition=12\nrandom_trailers=1\n"
		for k, v := range map[string]string{"S4": "20", "H1": "101", "H2": "102", "H3": "103", "H4": "104", "ContentPaddingAddition": "12", "RandomTrailers": "true"} {
			fields[k] = v
		}
	}
	if err = dev.IpcSet(fmt.Sprintf("private_key=%x\n%spublic_key=%x\nallowed_ip=192.0.2.254/32\n", server.Bytes(), extra, client.PublicKey().Bytes())); err != nil {
		closePeer()
		return nil, nil, err
	}
	if err = dev.Up(); err != nil {
		closePeer()
		return nil, nil, err
	}
	bind.mu.Lock()
	port := bind.udp.LocalAddr().(*net.UDPAddr).Port
	bind.mu.Unlock()
	fields["Endpoint"] = fmt.Sprintf("127.0.0.1:%d", port)
	tcp, err := stack.ListenTCPAddrPort(dst)
	if err != nil {
		closePeer()
		return nil, nil, err
	}
	udp, err := stack.ListenUDPAddrPort(dst)
	if err != nil {
		_ = tcp.Close()
		closePeer()
		return nil, nil, err
	}
	dns, err := stack.ListenUDPAddrPort(netip.AddrPortFrom(dnsIP, 53))
	if err != nil {
		_ = tcp.Close()
		_ = udp.Close()
		closePeer()
		return nil, nil, err
	}
	var https net.Listener
	if handler != nil {
		https, err = stack.ListenTCPAddrPort(netip.AddrPortFrom(dst.Addr(), 443))
		if err != nil {
			_ = tcp.Close()
			_ = udp.Close()
			_ = dns.Close()
			closePeer()
			return nil, nil, err
		}
	}
	context.AfterFunc(ctx, func() {
		_ = udp.Close()
		_ = dns.Close()
	})
	report := func(network string) {
		select {
		case hits <- hit{network, dst}:
		case <-ctx.Done():
		}
	}
	workers.Go(func() {
		buf := make([]byte, 4096)
		for {
			n, addr, err := dns.ReadFrom(buf)
			if err != nil {
				return
			}
			var q dnsmessage.Message
			if q.Unpack(buf[:n]) != nil || q.Response || len(q.Questions) != 1 {
				continue
			}
			reply := dnsmessage.Message{Header: dnsmessage.Header{ID: q.ID, Response: true, RecursionDesired: q.RecursionDesired, RecursionAvailable: true}, Questions: q.Questions}
			question := q.Questions[0]
			host := strings.ToLower(strings.TrimSuffix(question.Name.String(), "."))
			if release.UpdateHost(host) && question.Type == dnsmessage.TypeA && question.Class == dnsmessage.ClassINET {
				reply.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: question.Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 30}, Body: &dnsmessage.AResource{A: dst.Addr().As4()}}}
			}
			data, err := reply.Pack()
			if err == nil {
				_, _ = dns.WriteTo(data, addr)
			}
		}
	})
	if https != nil {
		serveTCP(ctx, https, &workers, handler)
	}
	serveTCP(ctx, tcp, &workers, func(c net.Conn) {
		report("tcp")
		_, _ = io.Copy(c, c)
	})
	workers.Go(func() {
		buf := make([]byte, 65535)
		for {
			n, addr, err := udp.ReadFrom(buf)
			if err != nil {
				return
			}
			report("udp")
			_, _ = udp.WriteTo(buf[:n], addr)
		}
	})
	return fields, closePeer, nil
}
