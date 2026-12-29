package engine

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn"
	"github.com/amnezia-vpn/amneziawg-go/v3/conn/bindtest"
	"github.com/amnezia-vpn/amneziawg-go/v3/device"
	"github.com/amnezia-vpn/amneziawg-go/v3/tun"
	"github.com/amnezia-vpn/amneziawg-go/v3/tun/netstack"
	"github.com/amnezia-vpn/amneziawg-windows/v3/conf"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"tungsten/internal/model"
)

func TestWGResolverRoutes(t *testing.T) {
	prefix := conf.IPCidr{IP: netip.MustParseAddr("192.0.2.0").AsSlice(), Cidr: 24}
	c := conf.Config{Peers: []conf.Peer{{AllowedIPs: []conf.IPCidr{prefix}}}}
	servers := []netip.Addr{
		netip.MustParseAddr("192.0.2.53"), netip.MustParseAddr("198.51.100.53"), netip.MustParseAddr("2001:db8::53"),
	}
	includeWGResolvers(&c, servers)
	routes := c.Peers[0].AllowedIPs
	if len(routes) != 3 || routes[0].String() != "192.0.2.0/24" || routes[1].String() != "198.51.100.53/32" || routes[2].String() != "2001:db8::53/128" {
		t.Fatal("expected only missing resolver host routes")
	}
	c.Peers = []conf.Peer{{AllowedIPs: []conf.IPCidr{prefix}}, {}}
	includeWGResolvers(&c, servers)
	if len(c.Peers[0].AllowedIPs) != 1 || len(c.Peers[1].AllowedIPs) != 0 {
		t.Fatal("multi-peer ownership changed")
	}
}

func TestPeerResolutionIsBounded(t *testing.T) {
	cfg := conf.Config{Peers: []conf.Peer{
		{Endpoint: conf.Endpoint{Host: "192.0.2.1"}}, {Endpoint: conf.Endpoint{Host: "2001:db8::1"}},
		{Endpoint: conf.Endpoint{Host: "peer.example"}},
	}}
	calls := 0
	resolve := func(ctx context.Context, network, host string) ([]netip.Addr, error) {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 8*time.Second || host != "peer.example" || network != "ip" {
			t.Fatal("unexpected lookup")
		}
		calls++
		return []netip.Addr{netip.MustParseAddr("2001:db8::2"), netip.MustParseAddr("192.0.2.2")}, nil
	}
	if e := resolvePeers(context.Background(), &cfg, resolve); e != nil || calls != 1 || cfg.Peers[2].Endpoint.Host != "192.0.2.2" {
		t.Fatal("address preference or literal lookup")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if e := resolvePeers(ctx, &cfg, resolve); e == nil || calls != 1 {
		t.Fatal("ignored cancellation")
	}
	cfg.Peers[2].Endpoint.Host = "peer.example"
	failed := func(_ context.Context, _, host string) ([]netip.Addr, error) {
		return nil, fmt.Errorf("synthetic: %s", host)
	}
	if e := resolvePeers(context.Background(), &cfg, failed); e == nil || strings.Contains(e.Error(), "peer.example") {
		t.Fatal("endpoint leaked into failure")
	}
	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	late := func(context.Context, string, string) ([]netip.Addr, error) {
		cancel()
		return []netip.Addr{netip.MustParseAddr("192.0.2.2")}, nil
	}
	if e := resolvePeers(ctx, &cfg, late); e == nil || cfg.Peers[2].Endpoint.Host != "peer.example" {
		t.Fatal("canceled lookup proceeded to transport setup")
	}
}

// Simulate an incidental loss or a path that drops large datagrams.
// Neither side creates OS network interfaces.
type testLoss struct {
	conn.Bind
	drop                      atomic.Bool
	limit, largest, discarded atomic.Int32
	mss                       atomic.Uint32
}

func (d *testLoss) Send(b [][]byte, ep conn.Endpoint) error {
	if d.drop.Swap(false) {
		b = b[1:]
		if len(b) == 0 {
			return nil
		}
	}
	for _, datagram := range b {
		n := int32(len(datagram))
		if limit := d.limit.Load(); limit > 0 && n > limit {
			d.discarded.Add(1)
			continue
		}
		if n > d.largest.Load() {
			d.largest.Store(n)
		}
		if err := d.Bind.Send([][]byte{datagram}, ep); err != nil {
			return err
		}
	}
	return nil
}

// Read the MSS advertised to the synthetic peer after WG decapsulation.
type testServerTUN struct {
	tun.Device
	path *testLoss
}

func (s *testServerTUN) Write(bufs [][]byte, offset int) (int, error) {
	for _, buf := range bufs {
		ip := header.IPv4(buf[offset:])
		if ip.IsValid(len(ip)) && ip.TransportProtocol() == header.TCPProtocolNumber {
			segment := header.TCP(ip.Payload())
			if segment.Flags()&header.TCPFlagSyn != 0 {
				s.path.mss.Store(uint32(header.ParseSynOptions(segment.Options(), false).MSS))
			}
		}
	}
	return s.Device.Write(bufs, offset)
}

func testWGPair(t *testing.T, extra, serverExtra string, discovery mtuDiscovery) (*Session, *netstack.Net, *testLoss) {
	t.Helper()
	key := func() *ecdh.PrivateKey {
		k, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	a, b := key(), key()
	binds := bindtest.NewChannelBinds()
	loss := &testLoss{Bind: binds[1]}
	ips := []netip.Addr{netip.MustParseAddr("192.0.2.2"), netip.MustParseAddr("2001:db8::2")}
	tunnel, stack, e := netstack.CreateNetTUN(ips, nil, 1420)
	if e != nil {
		t.Fatal(e)
	}
	server := device.NewDevice(&testServerTUN{tunnel, loss}, loss, device.NewLogger(device.LogLevelSilent, ""))
	t.Cleanup(func() { closeWGDevice(server) })
	if server.IpcSet(fmt.Sprintf("private_key=%x\n%spublic_key=%x\nallowed_ip=192.0.2.1/32\nallowed_ip=2001:db8::1/128\n", b.Bytes(), serverExtra, a.PublicKey().Bytes())) != nil || server.Up() != nil {
		t.Fatal("server configuration")
	}
	enc := base64.StdEncoding.EncodeToString
	src := fmt.Sprintf("[Interface]\nAddress = 192.0.2.1/32, 2001:db8::1/128\nDNS = 192.0.2.2\nPrivateKey = %s\n%s[Peer]\nPublicKey = %s\nEndpoint = 127.0.0.1:1\nAllowedIPs = 192.0.2.2/32, 2001:db8::2/128\n", enc(a.Bytes()), extra, enc(b.PublicKey().Bytes()))
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	client := &Session{ctx: ctx, cancel: cancel, wg: true, state: "starting"}
	t.Cleanup(client.Close)
	cfg, e := parseWG(src)
	if e != nil {
		t.Fatal(e)
	}
	if e = client.openWGUsing(cfg, binds[0], discovery); e != nil {
		t.Fatal(e)
	}
	return client, stack, loss
}

func waitWGConnected(t *testing.T, client *Session) {
	t.Helper()
	for client.Snapshot().State != "connected" {
		select {
		case <-client.ctx.Done():
			t.Fatal("handshake timeout")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestWGDatagramDestination(t *testing.T) {
	t.Parallel()
	client, stack, _ := testWGPair(t, "MTU = 1420\n", "", mtuDiscovery{})
	waitWGConnected(t, client)
	dst := netip.MustParseAddrPort("[2001:db8::2]:5000")
	peer, err := stack.ListenUDPAddrPort(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	ctx, cancel := context.WithCancel(client.ctx)
	cancel()
	if c, err := client.Dial(ctx, "udp", dst.String()); c != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled UDP dial: %v", err)
	}
	for _, network := range []string{"tcp", "udp"} {
		if c, err := client.Dial(client.ctx, network, "invalid.example:5000"); err == nil || c != nil {
			t.Fatalf("%s accepted a non-numeric address", network)
		}
	}
	c, err := client.Dial(client.ctx, "udp", dst.String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	deadline, _ := client.ctx.Deadline()
	peer.SetDeadline(deadline)
	c.SetDeadline(deadline)
	if _, err := c.Write([]byte("query")); err != nil {
		t.Fatal(err)
	}
	var data [64]byte
	n, addr, err := peer.ReadFrom(data[:])
	if err != nil || string(data[:n]) != "query" {
		t.Fatalf("IPv6 request: %v", err)
	}
	if _, err := peer.WriteTo([]byte("answer"), addr); err != nil {
		t.Fatal(err)
	}
	if n, err := c.Read(data[:]); err != nil || string(data[:n]) != "answer" {
		t.Fatalf("IPv6 response: %v", err)
	}
	// A confirmed peer can resume on the same session after a timeout.
	client.transition("error", model.Problem("wgTimeout"))
	if _, err := peer.WriteTo([]byte("resumed"), addr); err != nil {
		t.Fatal(err)
	}
	if n, err := c.Read(data[:]); err != nil || string(data[:n]) != "resumed" {
		t.Fatal("data path did not resume", err)
	}
	waitWGConnected(t, client)
	// Late packets may trigger ICMP responses during device shutdown.
	c.Close()
	for range 64 {
		if _, err := peer.WriteTo([]byte("late"), addr); err != nil {
			t.Fatal(err)
		}
	}
	client.Close()
}

// Exercise the packaged MTU bridge with real AWG and gVisor on memory
// channels. Only the Windows path lookup and the echo are simulated.
func TestWGAdaptiveMTU(t *testing.T) {
	if _, ok := any(new(device.Device)).(interface{ SetTunnelMTU(int) bool }); !ok {
		if os.Getenv("TUNGSTEN_REQUIRE_OBSERVER") == "1" {
			t.Fatal("package missing the MTU bridge")
		}
		t.Skip("live MTU changes require the observer build")
	}
	t.Parallel()
	const outer = 1400
	const inner = 1312 // 1320 bytes after IPv4, UDP, WG and S4, rounded down for padding
	var probeSize atomic.Int32
	proceed := make(chan struct{})
	discovery := mtuDiscovery{
		lookup: func(netip.Addr) routeLimits {
			if probeSize.Load() == 0 {
				return routeLimits{link: 1500}
			}
			return routeLimits{link: 1500, path: outer}
		},
		probe: func(_ netip.Addr, size int) {
			select {
			case <-proceed:
				probeSize.Store(int32(size))
			case <-t.Context().Done():
			}
		},
	}
	client, stack, path := testWGPair(t, "S4 = 20\n", "s4=20\n", discovery)
	dst := netip.MustParseAddrPort("192.0.2.2:5000")
	listener, err := stack.ListenTCPAddrPort(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	// A routed application can dial while the PMTU check is still running.
	ctx, cancel := context.WithTimeout(client.ctx, 150*time.Millisecond)
	defer cancel()
	if early, err := client.Dial(ctx, "tcp", dst.String()); !errors.Is(err, context.DeadlineExceeded) || early != nil || path.mss.Load() != 0 {
		t.Fatal("a TCP SYN escaped before MTU discovery, or the wait ignored cancellation")
	}
	close(proceed)
	waitWGConnected(t, client)
	if got := client.Snapshot().TunnelMTU; got != inner || probeSize.Load() != 1480 {
		t.Fatalf("probe size %d, live MTU %d", probeSize.Load(), got)
	}
	path.limit.Store(outer - 20 - 8)
	stream, err := client.Dial(client.ctx, "tcp", dst.String())
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if mss := path.mss.Load(); mss != inner-40 {
		t.Fatalf("TCP SYN advertised MSS %d, want %d", mss, inner-40)
	}
	server, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	deadline, _ := client.ctx.Deadline()
	stream.SetDeadline(deadline)
	server.SetDeadline(deadline)
	path.largest.Store(0)
	data := bytes.Repeat([]byte("test"), 32<<10)
	done := make(chan error, 1)
	go func() { _, err := server.Write(data); done <- err }()
	read := make([]byte, len(data))
	if _, err := io.ReadFull(stream, read); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil || !bytes.Equal(data, read) {
		t.Fatal("incomplete download", err)
	}
	// gVisor reserves room for TCP options even on segments without SACK.
	if got := path.largest.Load() + 28; got > outer || got < outer-header.TCPOptionsMaximumSize || path.discarded.Load() != 0 {
		t.Fatalf("largest outer packet %d, drops %d", got, path.discarded.Load())
	}
	// The peer has a larger TUN and can round a full inner datagram up
	// to the next padding multiple, even when the client would not.
	udp, err := stack.ListenUDPAddrPort(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	sock, err := client.Dial(client.ctx, "udp", dst.String())
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()
	udp.SetDeadline(deadline)
	sock.SetDeadline(time.Now().Add(time.Second))
	if _, err := sock.Write([]byte("ready")); err != nil {
		t.Fatal(err)
	}
	_, addr, err := udp.ReadFrom(read)
	if err != nil {
		t.Fatal(err)
	}
	packet := data[:inner-20-8]
	path.largest.Store(0)
	if _, err := udp.WriteTo(packet, addr); err != nil {
		t.Fatal(err)
	}
	if n, err := sock.Read(read); err != nil || !bytes.Equal(packet, read[:n]) || path.discarded.Load() != 0 {
		t.Fatalf("full UDP datagram: %d bytes, %d discarded, %v", n, path.discarded.Load(), err)
	}
	if got := path.largest.Load() + 28; got > outer || got != inner+20+8+32+20 {
		t.Fatalf("unexpected padded packet size %d", got)
	}
}

func TestWGMeasurements(t *testing.T) {
	for _, variant := range []string{"wg", "awg", "awg-protected"} {
		t.Run(variant, func(t *testing.T) {
			t.Parallel()
			var extra, serverExtra string
			wantMTU := 1420 // The loopback route has no finite MTU.
			if variant != "wg" {
				extra = "S4 = 20\nH1 = 101\nH2 = 102\nH3 = 103\nH4 = 104\nContentPaddingAddition = 12\nRandomTrailers = true\n"
				serverExtra = "s4=20\nh1=101\nh2=102\nh3=103\nh4=104\ncontent_padding_addition=12\nrandom_trailers=1\n"
				wantMTU -= 20
			}
			if variant == "awg-protected" {
				var key [32]byte
				rand.Read(key[:])
				extra += "S1 = 12\nS2 = 12\nS3 = 12\nHeaderProtectionKey = " + base64.StdEncoding.EncodeToString(key[:]) + "\n"
				serverExtra += fmt.Sprintf("s1=12\ns2=12\ns3=12\nheader_protection_key=%x\n", key)
			}
			client, stack, loss := testWGPair(t, extra, serverExtra, mtuDiscovery{readRouteLimits, checkPathMTU})
			waitWGConnected(t, client)
			ctx := client.ctx
			ip := netip.MustParseAddr("192.0.2.2")
			dst := netip.AddrPortFrom(ip, 5000)
			udp, e := stack.ListenUDPAddrPort(dst)
			if e != nil {
				t.Fatal(e)
			}
			defer udp.Close()
			info := client.Snapshot()
			if info.TunnelMTU != wantMTU {
				t.Fatalf("live MTU = %d, want %d", info.TunnelMTU, wantMTU)
			}
			if info.RTT == nil || *info.RTT <= 0 || info.RTTAt == 0 || info.Loss != nil || info.Tx != 0 || info.Rx != 0 {
				t.Fatalf("expected only a measured handshake before data. RTT present %t, loss present %t, TX %d RX %d", info.RTT != nil, info.Loss != nil, info.Tx, info.Rx)
			}
			payload, e := client.Dial(ctx, "udp", dst.String())
			if e != nil {
				t.Fatal(e)
			}
			defer payload.Close()
			deadline, _ := ctx.Deadline()
			udp.SetDeadline(deadline)
			payload.SetDeadline(deadline)
			if _, e = payload.Write([]byte("ready")); e != nil {
				t.Fatal(e)
			}
			var buf [64]byte
			_, addr, e := udp.ReadFrom(buf[:])
			if e != nil {
				t.Fatal(e)
			}
			for i := range 10 {
				if i == 4 {
					loss.drop.Store(true)
				}
				if _, e = udp.WriteTo([]byte{byte(i)}, addr); e != nil {
					t.Fatal(e)
				}
				if i == 4 {
					for loss.drop.Load() && ctx.Err() == nil {
						time.Sleep(time.Millisecond)
					}
					continue
				}
				n, err := payload.Read(buf[:])
				if err != nil || n != 1 || int(buf[0]) != i {
					t.Fatalf("logical datagram %d failed: %v", i, err)
				}
			}
			info = client.Snapshot()
			if info.Rx != 9 {
				t.Fatalf("expected nine datagrams, got %d", info.Rx)
			}
			if info.TunnelMTU != wantMTU {
				t.Fatal("incidental packet loss changed the MTU")
			}
			if _, ok := any(new(device.Peer)).(interface{ ObserveInbound(func(uint32, uint64)) }); ok {
				if info.Loss == nil || *info.Loss != 10 || info.LossCount != 1 || info.SampleCount != 10 {
					t.Fatal("one dropped packet should report 10%")
				}
				t.Log("normal handshake, no extra packets, 1 of 10 datagrams dropped, 10% estimated")
			} else if os.Getenv("TUNGSTEN_REQUIRE_OBSERVER") == "1" || info.Loss != nil {
				t.Fatal("missing or inconsistent receiver instrumentation")
			}

			// Only after checking passive measurements, explicitly request the
			// exit address. The synthetic peer should see its DNS query.
			dns, err := stack.ListenUDPAddrPort(netip.AddrPortFrom(ip, 53))
			if err != nil {
				t.Fatal(err)
			}
			defer dns.Close()
			_ = dns.SetDeadline(deadline)
			lookup, stop := context.WithCancel(ctx)
			defer stop()
			done := make(chan struct{})
			go func() { client.LookupExternalIP(lookup, FreeIPAPI); close(done) }()
			var query [512]byte
			n, _, err := dns.ReadFrom(query[:])
			if err != nil || !strings.Contains(string(query[:n]), "\x04free\x09freeipapi\x03com\x00") {
				t.Fatalf("missing in-tunnel DNS request: %v", err)
			}
			stop()
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("lookup ignored cancellation")
			}
			if after := client.Snapshot(); after.Tx != info.Tx || after.Rx != info.Rx || after.State != "connected" {
				t.Fatal("lookup changed traffic counters or session state")
			}
		})
	}
}
