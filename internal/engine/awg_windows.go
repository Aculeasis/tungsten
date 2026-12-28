package engine

import (
	"context"
	"errors"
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
		return nil, errors.New("AmneziaWG отклонил параметры профиля")
	}
	i := c.Interface
	if i.PreUp != "" || i.PostUp != "" || i.PreDown != "" || i.PostDown != "" {
		return nil, errors.New("Скрипты не должны передаваться движку")
	}
	if len(i.Addresses) == 0 || len(c.Peers) == 0 {
		return nil, errors.New("Укажите адрес интерфейса и удалённый сервер")
	}
	if i.MTU != 0 && (i.MTU < 576 || i.MTU > 9000) {
		return nil, errors.New("MTU должен быть от 576 до 9000")
	}
	for _, p := range c.Peers {
		if len(p.AllowedIPs) == 0 || p.Endpoint.Host == "" || p.Endpoint.Port == 0 {
			return nil, errors.New("Для каждого пира укажите Endpoint и AllowedIPs")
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
			return errors.New("Прервано определение адреса WG")
		}
		endpoint := &c.Peers[i].Endpoint
		if _, err := netip.ParseAddr(endpoint.Host); err == nil {
			continue
		}
		ips, err := lookup(ctx, "ip", endpoint.Host)
		if ctx.Err() != nil {
			return errors.New("Прервано определение адреса WG")
		}
		if err != nil {
			return errors.New("Не удалось определить адрес сервера WG")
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
			return errors.New("Не удалось определить адрес сервера WG")
		}
		endpoint.Host = selected.String()
	}
	return nil
}

func (s *Session) openWGUsing(c *conf.Config, bind conn.Bind, discovery mtuDiscovery) error {
	var local, dns []netip.Addr
	for _, ad := range c.Interface.Addresses {
		ip, ok := netip.AddrFromSlice(ad.IP)
		if !ok {
			return errors.New("Неверный адрес интерфейса")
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
		return errors.New("Не удалось определить адрес сервера WG")
	}
	dev, stack, err := netstack.CreateNetTUN(local, dns, mtu.current)
	if err != nil {
		return errors.New("Не удалось создать сетевой стек WG")
	}
	// The virtual TUN starts with one queued EventUp. Do not start it
	// before observers are attached, including when a peer has keepalive.
	select {
	case event := <-dev.Events():
		if event != tun.EventUp {
			dev.Close()
			return errors.New("Не удалось подготовить интерфейс WG")
		}
	default:
	}
	q := new(wgQuality)
	s.measure = func() model.Link {
		link := q.sample()
		link.TunnelMTU, _ = dev.MTU()
		return link
	}
	logger := device.NewLogger(device.LogLevelSilent, "")
	logger.Verbosef = func(format string, args ...any) {
		if strings.Contains(format, "giving up") {
			q.gaveUp.Store(true)
		}
		q.log(format, args...)
	}
	ad := device.NewDevice(batchWGReads(dev, bind.BatchSize()), bind, logger)
	s.shutdown = ad.Close
	if ad.IpcSet(uapi) != nil {
		return errors.New("Не удалось запустить WG. Проверьте конфигурацию и ListenPort")
	}
	peers := make([]*device.Peer, 0, len(c.Peers))
	for _, p := range c.Peers {
		peer := ad.LookupPeer(device.NoisePublicKey(p.PublicKey))
		if peer == nil {
			return errors.New("Не найден настроенный пир WG")
		}
		q.attach(peer)
		peers = append(peers, peer)
	}
	if ad.Up() != nil {
		return errors.New("Не удалось запустить WG. Проверьте конфигурацию и ListenPort")
	}
	for _, p := range peers {
		if p.SendHandshakeInitiation(false) != nil {
			return errors.New("Не удалось отправить рукопожатие WG")
		}
	}
	// The service can route traffic to us while the handshake is in flight.
	// Hold the first TCP SYN until the link can advertise the correct MSS.
	if resizer, ok := any(ad).(interface{ SetTunnelMTU(int) bool }); ok && len(mtu.paths) > 0 {
		mtu.apply = resizer.SetTunnelMTU
		mtu.sized = make(chan struct{})
	}
	s.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		if _, e := netip.ParseAddrPort(address); e != nil {
			return nil, errors.New("Неверное назначение")
		}
		ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		stop := context.AfterFunc(s.ctx, cancel)
		defer stop()
		if mtu.sized != nil && network == "tcp" {
			select {
			case <-mtu.sized:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return stack.DialContext(ctx, network, address)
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
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ad.Wait():
			s.transition("error", "WireGuard device stopped")
			return
		case now := <-poll.C:
			best, err := latestWG(ad, peers)
			if err != nil {
				s.transition("error", "WireGuard device status unavailable")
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
			if best > latest {
				latest = best
				q.gaveUp.Store(false)
				s.transition("connected", "")
			} else if q.gaveUp.Swap(false) {
				s.transition("error", "WireGuard handshake timed out")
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
