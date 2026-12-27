package engine

import (
	"net"
	"net/netip"
	"strings"

	"github.com/xtls/xray-core/common/buf"
	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/core"
	ss "github.com/xtls/xray-core/proxy/shadowsocks"
	ss2022 "github.com/xtls/xray-core/proxy/shadowsocks_2022"
	"github.com/xtls/xray-core/proxy/socks"
)

// Bytes added by Xray to a native UDP request, excluding the destination
// address and port. Stream transports have no fixed per-datagram budget:
// Windows segments the encrypted byte stream according to its negotiated MSS.
func udpEnvelope(cfg *core.Config) int {
	// Use Xray's parsed settings, including any method aliases. Do not retain
	// the credentials in the flow or the service's measurement snapshot.
	settings := cfg.Outbound[0].GetProxySettings()
	if settings == nil {
		return 0
	}
	client, err := settings.GetInstance()
	if err != nil {
		return 0
	}
	switch c := client.(type) {
	case *socks.ClientConfig:
		return 3 // RFC 1928, RSV and FRAG
	case *ss.ClientConfig:
		account := c.GetServer().GetUser().GetAccount()
		if account == nil {
			return 0
		}
		msg, err := account.GetInstance()
		a, ok := msg.(*ss.Account)
		if err != nil || !ok {
			return 0
		}
		switch a.CipherType {
		case ss.CipherType_AES_128_GCM:
			return 16 + 16 // salt and tag
		case ss.CipherType_AES_256_GCM, ss.CipherType_CHACHA20_POLY1305, ss.CipherType_XCHACHA20_POLY1305:
			return 32 + 16
		}
	case *ss2022.ClientConfig:
		switch c.Method {
		case ss2022.MethodAES128GCM, ss2022.MethodAES256GCM:
			// SIP022 session/packet IDs, identity headers, request header, tag.
			return 16 + 16*strings.Count(c.Key, ":") + 11 + ss2022.AEADTagSize
		case ss2022.MethodChaCha20Poly1305:
			return ss2022.PacketNonceSize + 27 + ss2022.AEADTagSize
		}
	}
	return 0
}

func udpHeader(envelope int, target netip.Addr) int {
	if envelope == 0 {
		return 0
	}
	return envelope + 1 + target.Unmap().BitLen()/8 + 2 // ATYP, address, port
}

// The UDP relay and final destination may use different address families.
// A large datagram may still be deliverable with IP fragmentation. Only
// Xray's buffer size is a hard limit on the logical Write.
func udpPayload(mtu int, relay netip.Addr, header int) int {
	if mtu == 0 || header == 0 {
		return 0
	}
	return max(0, min(mtu-udpOverhead(relay), buf.Size)-header)
}

func (flow *tcpFlow) observeUDP(c *xnet.PacketConnWrapper, lookup func(netip.Addr) int) {
	socket, ok := c.PacketConn.(*net.UDPConn)
	remote, valid := c.RemoteAddr().(*net.UDPAddr)
	if !ok || !valid {
		return
	}
	relay := remote.AddrPort().Addr()
	mtu := lookup(relay)
	if mtu > 0 {
		// If the option is unavailable Winsock still applies its own path MTU.
		_ = setUDPMTU(socket, relay, mtu)
	}
	flow.tracker.setUDPPayload(udpPayload(mtu, relay, flow.udpHeader))
}
