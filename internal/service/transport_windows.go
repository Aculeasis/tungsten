//go:build windows && amd64

package service

import (
	"net/netip"
	"strconv"
	"strings"

	"tungsten/internal/udpport"
)

// connect selects and validates the single profile before opening capture.
// Do not look up a hostname early or change the filter for subsequent peers.
func (m *Manager) transportPlan() udpport.Plan {
	p := m.find(m.data.Selected)
	if m.data.Settings.MultiConnect || p == nil || (p.Kind != "wg" && p.Kind != "awg") ||
		strings.Count(p.Native, "\n[Peer]\n") != 1 {
		return udpport.Plan{}
	}
	if port := strings.TrimSpace(p.Fields["ListenPort"]); port != "" && port != "0" {
		return udpport.Plan{}
	}
	peer, err := netip.ParseAddrPort(strings.TrimSpace(p.Fields["Endpoint"]))
	if err != nil || !peer.Addr().Is4() || !peer.Addr().IsGlobalUnicast() || peer.Port() == 0 {
		return udpport.Plan{}
	}
	plan := udpport.Plan{Peer: peer}
	for _, profile := range m.data.Profiles {
		if profile.Kind == "wg" || profile.Kind == "awg" {
			port, err := strconv.ParseUint(strings.TrimSpace(profile.Fields["ListenPort"]), 10, 16)
			if err == nil && port != 0 {
				plan.Avoid = append(plan.Avoid, uint16(port))
			}
		}
	}
	return plan
}
