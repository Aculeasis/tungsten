package engine

import (
	"context"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn"
	"github.com/amnezia-vpn/amneziawg-go/v3/device"
	"github.com/amnezia-vpn/amneziawg-go/v3/tun"
	"github.com/amnezia-vpn/amneziawg-go/v3/tun/netstack"
	"github.com/amnezia-vpn/amneziawg-windows/v3/conf"
	"tungsten/internal/model"
	"tungsten/internal/udpport"
	"tungsten/internal/wgconf"
)

func parseWG(src string) (*conf.Config, error) {
	c, err := wgconf.Parse(src)
	if err != nil {
		return nil, model.Problem("awgRejected")
	}
	i := c.Interface
	if i.PreUp != "" || i.PostUp != "" || i.PreDown != "" || i.PostDown != "" {
		return nil, model.Problem("wgScripts")
	}
	if len(i.Addresses) == 0 || len(c.Peers) == 0 {
		return nil, model.Problem("wgEndpoints")
	}
	if i.MTU != 0 && (i.MTU < 576 || i.MTU > 9000) {
		return nil, model.Problem("wgMTU")
	}
	for _, p := range c.Peers {
		if len(p.AllowedIPs) == 0 || p.Endpoint.Host == "" || p.Endpoint.Port == 0 {
			return nil, model.Problem("wgPeer")
		}
	}
	return c, nil
}

func (s *Session) openWG(c *conf.Config, port *udpport.Reservation) error {
	var peer netip.AddrPort
	if port != nil && len(c.Peers) == 1 {
		ep := c.Peers[0].Endpoint
		if ip, err := netip.ParseAddr(ep.Host); err == nil {
			peer = netip.AddrPortFrom(ip, uint16(ep.Port))
		}
	}
	return s.openWGUsing(c, port.Bind(conn.NewDefaultBind(), peer), mtuDiscovery{readRouteLimits, checkPathMTU})
}

// Split rules are enforced before Dial. The in-memory WireGuard device
// also needs a peer for each redirected resolver, even with narrow routes.
// Never assign a resolver to an arbitrary peer in a multi-peer profile.
func includeWGResolvers(c *conf.Config, servers []netip.Addr) {
	if len(c.Peers) != 1 {
		return
	}
	peer := &c.Peers[0]
next:
	for _, ip := range servers {
		for _, route := range peer.AllowedIPs {
			network := route.IPNet()
			if network.Contains(ip.AsSlice()) {
				continue next
			}
		}
		peer.AllowedIPs = append(peer.AllowedIPs, conf.IPCidr{IP: ip.AsSlice(), Cidr: uint8(ip.BitLen())})
	}
}

// The upstream Windows service wrapper retries temporary DNS errors for
// minutes at boot, without a cancellation hook. Limit all peer lookups
// together, keep its IPv4 preference and pass it only numeric endpoints.
func resolvePeers(parent context.Context, c *conf.Config, lookup func(context.Context, string, string) ([]netip.Addr, error)) error {
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	for i := range c.Peers {
		if ctx.Err() != nil {
			return model.Problem("wgResolveCancelled")
		}
		endpoint := &c.Peers[i].Endpoint
		if _, err := netip.ParseAddr(endpoint.Host); err == nil {
			continue
		}
		ips, err := lookup(ctx, "ip", endpoint.Host)
		if ctx.Err() != nil {
			return model.Problem("wgResolveCancelled")
		}
		if err != nil {
			return model.Problem("wgResolve")
		}
		var selected netip.Addr
		for _, ip := range ips {
			ip = ip.Unmap()
			if !ip.IsValid() {
				continue
			}
			if !selected.IsValid() || ip.Is4() {
				selected = ip
			}
			if selected.Is4() {
				break
			}
		}
		if !selected.IsValid() {
			return model.Problem("wgResolve")
		}
		endpoint.Host = selected.String()
	}
	return nil
}

// A late UDP packet can still generate an ICMP reply. Stop the receiver
// before netstack closes its notification channel.
func closeWGDevice(d *device.Device) {
	_ = d.Down()
	d.Close()
}

func (s *Session) openWGUsing(c *conf.Config, bind conn.Bind, discovery mtuDiscovery) error {
	var local, dns []netip.Addr
	for _, ad := range c.Interface.Addresses {
		ip, ok := netip.AddrFromSlice(ad.IP)
		if !ok {
			return model.Problem("wgAddress")
		}
		local = append(local, ip.Unmap())
	}
	for _, a := range c.Interface.DNS {
		if ip, ok := netip.AddrFromSlice(a); ok {
			dns = append(dns, ip.Unmap())
		}
	}
	includeWGResolvers(c, dns)
	// External IP and update requests need DNS inside this stack. The
	// fallback resolver follows the profile's existing peer routes.
	if len(dns) == 0 {
		resolver := netip.MustParseAddr("2606:4700:4700::1111")
		for _, ip := range local {
			if ip.Is4() {
				resolver = netip.MustParseAddr("1.1.1.1")
				break
			}
		}
		dns = []netip.Addr{resolver}
	}
	// Resolve user-specified endpoints only at connection time.
	if err := resolvePeers(s.ctx, c, net.DefaultResolver.LookupNetIP); err != nil {
		return err
	}
	mtu := newWGMTU(c, discovery)
	uapi, err := c.ToUAPI()
	if err != nil {
		return model.Problem("wgResolve")
	}
	dev, stack, err := netstack.CreateNetTUN(local, dns, mtu.current)
	if err != nil {
		return model.Problem("wgStack")
	}
	// The virtual TUN starts with one queued EventUp. Do not start it
	// before observers are attached, including when a peer has keepalive.
	select {
	case event := <-dev.Events():
		if event != tun.EventUp {
			dev.Close()
			return model.Problem("wgInterface")
		}
	default:
	}
	q := newWGQuality(c.Interface.MaxHandshakeAttempts, c.Interface.RekeyTimeout)
	s.measure = func() model.Link {
		link := q.sample()
		link.TunnelMTU, _ = dev.MTU()
		return link
	}
	logger := device.NewLogger(device.LogLevelSilent, "")
	logger.Verbosef = q.log
	ad := device.NewDevice(batchWGReads(dev, bind.BatchSize()), bind, logger)
	s.shutdown = func() { closeWGDevice(ad) }
	if ad.IpcSet(uapi) != nil {
		return model.Problem("wgStart")
	}
	peers := make([]*device.Peer, 0, len(c.Peers))
	for _, p := range c.Peers {
		peer := ad.LookupPeer(device.NoisePublicKey(p.PublicKey))
		if peer == nil {
			return model.Problem("wgMissingPeer")
		}
		q.attach(peer)
		peers = append(peers, peer)
	}
	if ad.Up() != nil {
		return model.Problem("wgStart")
	}
	for _, p := range peers {
		if p.SendHandshakeInitiation(false) != nil {
			return model.Problem("wgHandshake")
		}
	}
	// The service can route traffic to us while the handshake is in flight.
	// Hold the first TCP SYN until the link can advertise the correct MSS.
	if resizer, ok := any(ad).(interface{ SetTunnelMTU(int) bool }); ok && len(mtu.paths) > 0 {
		mtu.apply = resizer.SetTunnelMTU
		mtu.sized = make(chan struct{})
	}
	relay, _ := any(stack).(relayEndpointFactory)
	s.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		dst, err := netip.ParseAddrPort(address)
		if err != nil {
			return nil, model.Problem("invalidDestination")
		}
		// Session.Dial has checked both contexts. A connected UDP endpoint
		// is created synchronously, with no lookup or handshake to cancel.
		if network == "udp" {
			if relay != nil {
				return dialRelay(ctx, relay, dst, true)
			}
			conn, err := stack.DialUDPAddrPort(netip.AddrPort{}, dst)
			if err != nil {
				return nil, err
			}
			return conn, nil
		}
		ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		stop := context.AfterFunc(s.ctx, cancel)
		defer stop()
		if mtu.sized != nil {
			select {
			case <-mtu.sized:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if relay != nil {
			return dialRelay(ctx, relay, dst, false)
		}
		conn, err := stack.DialContextTCPAddrPort(ctx, dst)
		if err != nil {
			return nil, err
		}
		return conn, nil
	}
	s.dialHTTPS = func(ctx context.Context, host string) (net.Conn, error) {
		return stack.DialContext(ctx, "tcp", host+":443")
	}
	go s.watchWG(ad, peers, q, mtu)
	return nil
}

// An idle tunnel can remain perfectly healthy without a recent handshake.
// A completed handshake and a failed protocol retry sequence are distinct.
func (s *Session) watchWG(ad *device.Device, peers []*device.Peer, q *wgQuality, mtu *wgMTU) {
	poll := time.NewTicker(time.Second)
	defer poll.Stop()
	var fastUntil time.Time
	if mtu.sized != nil {
		// Avoid a full second of startup delay without polling a dead peer
		// at the higher rate indefinitely.
		fastUntil = time.Now().Add(time.Second)
		poll.Reset(50 * time.Millisecond)
	}
	authenticated := func(i int) bool {
		p, ok := any(peers[i]).(interface{ LatestHandshakeNano() int64 })
		return ok && p.LatestHandshakeNano() > 0
	}
	var latest int64
	var previousRX uint64
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ad.Wait():
			s.transition("error", model.Problem("wgStopped"))
			return
		case now := <-poll.C:
			best, err := latestWG(ad, peers)
			if err != nil {
				s.transition("error", model.Problem("wgStatus"))
				return
			}
			if !fastUntil.IsZero() && (best > 0 || !now.Before(fastUntil)) {
				poll.Reset(time.Second)
				fastUntil = time.Time{}
			}
			if best > 0 && mtu.sized != nil {
				mtu.refresh(now, authenticated)
				if latest == 0 {
					close(mtu.sized)
				}
			}
			// A confirmed peer can resume on the same session. Only count
			// actual replies, never handshake requests or a sibling's traffic.
			rx := s.rx.Load()
			replied := len(peers) == 1 && latest > 0 && rx > previousRX
			previousRX = rx
			if replied {
				q.replied(peers[0])
			}
			timedOut := q.gaveUp.Swap(false)
			if best > latest || replied && !s.connected.Load() {
				latest = best
				s.transition("connected", nil)
			} else if timedOut && !replied {
				s.transition("error", model.Problem("wgTimeout"))
			}
		}
	}
}

// Distribution builds read just a timestamp. This avoids periodically
// formatting the entire device configuration, which includes secret keys.
func latestWG(ad *device.Device, peers []*device.Peer) (int64, error) {
	var best int64
	for _, p := range peers {
		if counter, ok := any(p).(interface{ LatestHandshakeNano() int64 }); ok {
			best = max(best, counter.LatestHandshakeNano())
			continue
		}
		// Plain "go test" can still exercise an unmodified upstream module.
		status, err := ad.IpcGet()
		if err != nil {
			return 0, err
		}
		for line := range strings.SplitSeq(status, "\n") {
			if v, ok := strings.CutPrefix(line, "last_handshake_time_sec="); ok {
				if ts, e := strconv.ParseInt(v, 10, 64); e == nil {
					best = max(best, ts)
				}
			}
		}
		break
	}
	return best, nil
}
