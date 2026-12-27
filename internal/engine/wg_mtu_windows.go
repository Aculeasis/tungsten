package engine

import (
	"net/netip"
	"time"

	"github.com/amnezia-vpn/amneziawg-go/v3/device"
	"github.com/amnezia-vpn/amneziawg-windows/v3/conf"
)

const maxWGOuterMTU = 1500

type mtuDiscovery struct {
	lookup func(netip.Addr) routeLimits
	probe  func(netip.Addr, int)
}

type wgPath struct {
	addr    netip.Addr
	checked bool
}

// All peers share a single gVisor link. Only the session watcher changes
// this state. Snapshots read the synchronized link MTU directly.
type wgMTU struct {
	current, floor, framing int
	apply                   func(int) bool
	sized                   chan struct{}
	paths                   []wgPath
	discovery               mtuDiscovery
	nextRead                time.Time
}

func newWGMTU(c *conf.Config, discovery mtuDiscovery) *wgMTU {
	if c.Interface.MTU != 0 {
		return &wgMTU{current: int(c.Interface.MTU)}
	}
	m := &wgMTU{
		current: maxWGOuterMTU, floor: 576,
		framing:   device.MessageTransportSize + int(c.Interface.TransportPacketJunkSize),
		discovery: discovery,
	}
	for _, local := range c.Interface.Addresses {
		if local.IP.To4() == nil {
			m.floor = 1280 // IPv6 minimum link MTU
		}
	}
	for _, peer := range c.Peers {
		ip, _ := netip.ParseAddr(peer.Endpoint.Host) // resolved before setup
		ip = ip.Unmap()
		m.paths = append(m.paths, wgPath{addr: ip})
		m.current = min(m.current, m.limit(ip))
	}
	return m
}

// Reserve an outer IPv6 header on the local link, including on an IPv4
// route. A smaller destination PMTU has its own budget using the actual
// outer IP family. Both limits include UDP, WG header/tag and AWG S4 once.
func (m *wgMTU) limit(ip netip.Addr) int {
	r := m.discovery.lookup(ip)
	link := smallestMTU(maxWGOuterMTU, r.link)
	inner := link - (40 + 8) - m.framing
	if r.path > 0 && r.path < link {
		// A peer with a larger TUN may pad up to the next full WG
		// block. Leave room for that padding on a constrained path.
		budget := r.path - udpOverhead(ip) - m.framing
		inner = min(inner, budget-budget%device.PaddingMultiple)
	}
	return max(m.floor, inner)
}

// Probe each authenticated peer once, at most one per tick. Thereafter
// only read local Windows state. Loss, timeouts and expiring cache entries
// cannot ratchet the MTU down or undo a known limit. Reconnect starts fresh.
func (m *wgMTU) refresh(now time.Time, authenticated func(int) bool) {
	if len(m.paths) == 0 {
		return
	}
	checked := false
	for i := range m.paths {
		p := &m.paths[i]
		if !p.checked && authenticated(i) {
			p.checked = true
			m.discovery.probe(p.addr, m.current+udpOverhead(p.addr)+m.framing)
			checked = true
			break
		}
	}
	if !checked && now.Before(m.nextRead) {
		return
	}
	m.nextRead = now.Add(15 * time.Second)
	next := m.current
	for _, p := range m.paths {
		next = min(next, m.limit(p.addr))
	}
	if next < m.current && m.apply(next) {
		m.current = next
	}
}
