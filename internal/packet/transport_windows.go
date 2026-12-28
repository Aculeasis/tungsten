//go:build windows && amd64

package packet

import (
	"fmt"
	"net/netip"

	"golang.org/x/sys/windows"
	"tungsten/internal/udpport"
)

func (c *Capture) TransportPort() *udpport.Reservation {
	return c.driver.transport
}

func transportFilter(peer netip.AddrPort, port uint16) string {
	// Only the reserved WG socket can send from this source port. Traffic
	// to the same server from other applications still takes the usual
	// process policy path, as do fragments and driver-injected packets.
	return clientPackets + fmt.Sprintf(" and (tcp or ipv6 or fragment or impostor or udp.SrcPort != %d or udp.DstPort != %d or ip.DstAddr != %s)",
		port, peer.Port(), peer.Addr())
}

func openNetwork(plan udpport.Plan, open func(string, uintptr, uintptr) (windows.Handle, error)) (windows.Handle, *udpport.Reservation, error) {
	if r := plan.Reserve(); r != nil {
		if h, err := open(transportFilter(plan.Peer, r.Port()), 0, 0); err == nil {
			return h, r, nil
		}
		// No network handle was created. Fall back to the original filter.
		r.Retire(true)
	}
	h, err := open(clientPackets, 0, 0)
	return h, nil, err
}
