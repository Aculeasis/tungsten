package engine

import (
	"encoding/base64"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/amnezia-vpn/amneziawg-windows/v3/conf"
	"github.com/xtls/xray-core/common/buf"
	xnet "github.com/xtls/xray-core/common/net"
	"golang.org/x/sys/windows"
	"tungsten/internal/tcpinfo"
)

func TestWireGuardMTU(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		outer, configured, s4 int
		ipv6                  bool
		want                  int
	}{
		{"Ethernet", 1500, 0, 0, false, 1420},
		{"PPPoE", 1492, 0, 0, true, 1412},
		{"AWG", 1500, 0, 20, true, 1400},
		{"AWG over smaller link", 1440, 0, 24, false, 1336},
		{"manual is already inner", 1440, 1392, 32, true, 1392},
		{"no route info", 0, 0, 20, false, 1400},
		{"IPv6 minimum", 1280, 0, 24, true, 1280},
		{"IPv4 minimum", 576, 0, 24, false, 576},
		{"large prefix cannot wrap", 1492, 0, 65535, false, 576},
		{"jumbo LAN", 16384, 0, 0, false, 1420},
		{"jumbo LAN with AWG", 9000, 0, 24, false, 1396},
		{"manual jumbo", 9000, 8900, 24, false, 8900},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := conf.Config{Peers: []conf.Peer{{Endpoint: conf.Endpoint{Host: "192.0.2.1"}}}}
			cfg.Interface.MTU = uint16(tc.configured)
			cfg.Interface.TransportPacketJunkSize = uint16(tc.s4)
			cfg.Interface.Addresses = []conf.IPCidr{{IP: net.ParseIP("192.0.2.2")}}
			if tc.ipv6 {
				cfg.Interface.Addresses = append(cfg.Interface.Addresses, conf.IPCidr{IP: net.ParseIP("2001:db8::1")})
			}
			got := newWGMTU(&cfg, mtuDiscovery{lookup: func(addr netip.Addr) routeLimits {
				if tc.configured != 0 || !addr.Is4() {
					t.Fatal("unexpected route lookup")
				}
				return routeLimits{link: tc.outer}
			}}).current
			if got != tc.want || int(cfg.Interface.MTU) != tc.configured {
				t.Fatalf("got %d, want %d without changing the configured value", got, tc.want)
			}
		})
	}
}

func TestWireGuardMTUFromProfile(t *testing.T) {
	// The wrapper's implicit default and an explicit MTU of 1420 must differ.
	key := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", 32)))
	for _, tc := range []struct {
		line string
		want int
	}{
		{"# MTU = 1420", 1392},
		{"  mTu  = 1420 # manual", 1420},
		{"MTU = 1380", 1380},
	} {
		src := fmt.Sprintf("[Interface]\nPrivateKey = %s\nAddress = 192.0.2.1/32\nS4 = 20\n%s\n"+
			"[Peer]\nPublicKey = %s\nEndpoint = 192.0.2.2:1\nAllowedIPs = 0.0.0.0/0\n", key, tc.line, key)
		cfg, err := parseWG(src)
		if err != nil {
			t.Fatal(err)
		}
		d := mtuDiscovery{lookup: func(netip.Addr) routeLimits { return routeLimits{link: 1492} }}
		if got := newWGMTU(cfg, d).current; got != tc.want {
			t.Errorf("%s: got %d, want %d", tc.line, got, tc.want)
		}
	}
}

// Only query Windows' local route table. No network traffic or interface changes.
func TestRouteMTU(t *testing.T) {
	var path ipPathRow
	if unsafe.Sizeof(path) != 136 || unsafe.Offsetof(path.index) != 64 || unsafe.Offsetof(path.mtu) != 96 {
		t.Fatal("MIB_IPPATH_ROW layout does not match the Windows x64 SDK")
	}
	if err := getIPPathEntry.Find(); err != nil {
		t.Fatal(err)
	}
	if routeMTU(netip.Addr{}) != 0 {
		t.Fatal("invalid address has an MTU")
	}
	for _, test := range []struct {
		addr   netip.Addr
		family uint16
	}{
		{netip.MustParseAddr("192.0.2.1"), windows.AF_INET},
		{netip.MustParseAddr("2001:db8::1"), windows.AF_INET6},
	} {
		var dst windows.Sockaddr
		if test.addr.Is4() {
			dst = &windows.SockaddrInet4{Addr: test.addr.As4()}
		} else {
			dst = &windows.SockaddrInet6{Addr: test.addr.As16()}
		}
		row := windows.MibIpInterfaceRow{Family: test.family}
		if windows.GetBestInterfaceEx(dst, &row.InterfaceIndex) != nil || windows.GetIpInterfaceEntry(&row) != nil {
			continue // Offline hosts may have neither route.
		}
		if got := routeMTU(test.addr); row.NlMtu > 0 && row.NlMtu <= 65535 && (got <= 0 || got > int(row.NlMtu)) {
			t.Errorf("incorrect interface MTU for family %d", test.family)
		}
	}
}

func TestOuterMTU(t *testing.T) {
	for _, tc := range []struct {
		adapter, iface, path int
		want                 int
	}{
		{1500, 1500, 0, 1500},
		{1492, 1500, 1500, 1492},
		{9000, 1500, 0, 1500},
		{1500, 1500, 1292, 1292},
		{0, 1500, 0xffffffff, 1500},
		{0, 0, 1400, 1400},
		{0xffffffff, 0, 0, 0},
	} {
		if got := smallestMTU(tc.adapter, tc.iface, tc.path); got != tc.want {
			t.Errorf("outer MTU = %d, want %d", got, tc.want)
		}
	}
}

func TestWireGuardMTUMultiplePeers(t *testing.T) {
	cfg := conf.Config{Peers: []conf.Peer{
		{Endpoint: conf.Endpoint{Host: "2001:db8::1"}},
		{Endpoint: conf.Endpoint{Host: "192.0.2.1"}},
	}}
	cfg.Interface.TransportPacketJunkSize = 12
	lookup := func(addr netip.Addr) routeLimits {
		if addr.Is6() {
			return routeLimits{link: 1500, path: 1400}
		}
		return routeLimits{link: 1500}
	}
	for range 2 {
		if got := newWGMTU(&cfg, mtuDiscovery{lookup: lookup}).current; got != 1296 {
			t.Fatalf("shared MTU = %d", got)
		}
		cfg.Peers[0], cfg.Peers[1] = cfg.Peers[1], cfg.Peers[0]
	}
}

func TestWireGuardPathLimit(t *testing.T) {
	for _, tc := range []struct {
		endpoint         string
		link, path, want int
	}{
		{"192.0.2.1", 1500, 1500, 1400}, // keep the normal link reserve
		{"192.0.2.1", 1500, 1400, 1312}, // IPv4 outer headers and padding
		{"192.0.2.1", 1500, 1407, 1312},
		{"192.0.2.1", 1500, 1408, 1328}, // the next whole block fits
		{"::ffff:192.0.2.1", 1500, 1400, 1312},
		{"2001:db8::1", 1500, 1400, 1296}, // IPv6 outer headers
		{"192.0.2.1", 0, 1400, 1312},
		{"192.0.2.1", 1410, 1500, 1310},
	} {
		cfg := conf.Config{Peers: []conf.Peer{{Endpoint: conf.Endpoint{Host: tc.endpoint}}}}
		cfg.Interface.TransportPacketJunkSize = 20
		m := newWGMTU(&cfg, mtuDiscovery{lookup: func(netip.Addr) routeLimits {
			return routeLimits{link: tc.link, path: tc.path}
		}})
		if m.current != tc.want {
			t.Errorf("%+v: got %d", tc, m.current)
		}
	}
}

func TestWireGuardPathRefresh(t *testing.T) {
	cfg := conf.Config{Peers: []conf.Peer{{Endpoint: conf.Endpoint{Host: "192.0.2.1"}}}}
	cfg.Interface.TransportPacketJunkSize = 20
	r := routeLimits{link: 1500}
	probes, updates := 0, 0
	d := mtuDiscovery{
		lookup: func(netip.Addr) routeLimits { return r },
		probe: func(addr netip.Addr, size int) {
			probes++
			if !addr.Is4() || size != 1480 {
				t.Fatalf("wrong probe size %d", size)
			}
			// No response and no numeric PMTU update.
		},
	}
	m := newWGMTU(&cfg, d)
	m.apply = func(int) bool { updates++; return true }
	now := time.Now()
	step := func(ready bool) {
		m.refresh(now, func(int) bool { return ready })
		now = now.Add(time.Second)
	}
	step(false)
	if probes != 0 {
		t.Fatal("sent a probe before the peer authenticated")
	}
	for range 600 {
		step(true)
	}
	if probes != 1 || updates != 0 || m.current != 1400 {
		t.Fatal("timeout caused retry or MTU drift")
	}
	r.path = 1400
	for range 60 {
		step(true)
	}
	r.path = 0 // expiry does not erase the confirmed limit
	for range 60 {
		step(true)
	}
	if probes != 1 || updates != 1 || m.current != 1312 {
		t.Fatalf("probes %d, updates %d, MTU %d", probes, updates, m.current)
	}
	if newWGMTU(&cfg, d).current != 1400 {
		t.Fatal("a stale limit survived reconnect")
	}
	cfg.Interface.MTU = 1390
	manual := newWGMTU(&cfg, mtuDiscovery{})
	manual.refresh(now, nil)
	if manual.current != 1390 {
		t.Fatal("overrode a manual MTU")
	}
}

func TestWireGuardProbeOnlyAuthenticatedPeer(t *testing.T) {
	cfg := conf.Config{Peers: []conf.Peer{
		{Endpoint: conf.Endpoint{Host: "192.0.2.1"}},
		{Endpoint: conf.Endpoint{Host: "2001:db8::1"}},
	}}
	var probed []int
	m := newWGMTU(&cfg, mtuDiscovery{
		lookup: func(netip.Addr) routeLimits { return routeLimits{link: 1500} },
		probe:  func(_ netip.Addr, size int) { probed = append(probed, size) },
	})
	now := time.Now()
	m.refresh(now, func(i int) bool { return i == 1 })
	if len(probed) != 1 || probed[0] != 1500 {
		t.Fatal("expected only the IPv6 peer")
	}
	m.refresh(now.Add(time.Second), func(int) bool { return true })
	if len(probed) != 2 || probed[1] != 1480 {
		t.Fatal("expected one additional IPv4 check")
	}
}

func TestProxyDatagramBudget(t *testing.T) {
	v4, v6 := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("2001:db8::1")
	for _, tc := range []struct {
		protocol, method     string
		relay, target        netip.Addr
		mtu, extraKeys, want int
	}{
		{"socks", "", v4, v4, 1500, 0, 1462},
		{"socks", "", v4, v4, 1400, 0, 1362},
		{"socks", "", v4, v6, 1400, 0, 1350},
		{"socks", "", v4, v6, 1500, 0, 1450},
		{"socks", "", v6, v4, 1500, 0, 1442},
		{"socks", "", v6, v6, 1492, 0, 1422},
		{"socks", "", v6, v6, 9000, 0, buf.Size - 22},
		{"socks", "", v4, v4, 0, 0, 0},
		{"shadowsocks", "aes-128-gcm", v4, v4, 1500, 0, 1433},
		{"shadowsocks", "chacha20-ietf-poly1305", v6, v6, 1500, 0, 1385},
		{"shadowsocks", "2022-blake3-aes-256-gcm", v4, v4, 1500, 1, 1406},
		{"shadowsocks", "2022-blake3-chacha20-poly1305", v4, v4, 1500, 0, 1398},
		{"shadowsocks", "aead_aes_256_gcm", v4, v4, 1500, 0, 1417},
		{"vless", "", v4, v4, 1500, 0, 0},
		{"vmess", "", v4, v4, 1500, 0, 0},
		{"trojan", "", v4, v4, 1500, 0, 0},
	} {
		var fields string
		switch tc.protocol {
		case "shadowsocks":
			key := base64.StdEncoding.EncodeToString(make([]byte, 32))
			fields = fmt.Sprintf(`,"method":%q,"password":%q`, tc.method, strings.Repeat(key+":", tc.extraKeys)+key)
		case "vless", "vmess":
			fields = `,"id":"11111111-2222-4333-8444-555555555555"`
			if tc.protocol == "vless" {
				fields += `,"encryption":"none"`
			}
		case "trojan":
			fields = `,"password":"example"`
		}
		cfg, err := parseXray(fmt.Sprintf(`{"outbounds":[{"protocol":%q,"settings":{"address":"127.0.0.1","port":443%s}}]}`, tc.protocol, fields))
		if err != nil {
			t.Fatalf("%s %s: %v", tc.protocol, tc.method, err)
		}
		header := udpHeader(udpEnvelope(cfg), tc.target)
		if got := udpPayload(tc.mtu, tc.relay, header); got != tc.want {
			t.Errorf("%s %s: got %d want %d", tc.protocol, tc.method, got, tc.want)
		}
	}
}

func TestTCPSizesUseNegotiatedSegment(t *testing.T) {
	var totals tcpTotals
	if totals.result().TCPMSS != 0 {
		t.Fatal("unobserved MSS")
	}
	slot := new(trackedTCP)
	for _, mss := range []uint32{1460, 1412, 1280} {
		totals.add(slot, tcpinfo.Info{MSS: mss})
		if got := totals.result().TCPMSS; got != int(mss) {
			t.Fatalf("MSS = %d", got)
		}
	}
}

// Only sets an option on a private loopback socket. No packet is sent.
func TestUDPUserMTU(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "::1"} {
		ip := netip.MustParseAddr(host)
		sock, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip, 0)))
		if err != nil {
			t.Fatal(err)
		}
		defer sock.Close()
		flow := tcpFlow{tracker: &tcpTracker{}, udpHeader: 10}
		flow.tracker.measure() // Cache a sample taken before UDP starts.
		relay := &xnet.PacketConnWrapper{PacketConn: sock, Dest: sock.LocalAddr()}
		flow.observeUDP(relay, func(dst netip.Addr) int {
			if dst.Unmap() != ip {
				t.Fatal("wrong relay")
			}
			return 1400
		})
		if got := flow.tracker.measure().UDPPayload; got != udpPayload(1400, ip, 10) {
			t.Fatalf("UDP payload = %d", got)
		}
		flow.observeUDP(relay, func(netip.Addr) int { return 0 })
		if flow.tracker.measure().UDPPayload != 0 {
			t.Fatal("retained estimate from a previous route")
		}
		level := windows.IPPROTO_IP
		if ip.Is6() {
			level = windows.IPPROTO_IPV6
		}
		raw, err := sock.SyscallConn()
		if err != nil {
			t.Fatal(err)
		}
		if err = raw.Control(func(fd uintptr) {
			size, err := windows.GetsockoptInt(windows.Handle(fd), level, 76)
			if err != nil || size != 1400 {
				t.Errorf("socket MTU = %d, %v", size, err)
			}
		}); err != nil {
			t.Fatal(err)
		}
	}
}
