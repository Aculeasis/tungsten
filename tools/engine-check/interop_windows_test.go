package enginecheck

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	ac "github.com/amnezia-vpn/amneziawg-go/v3/conn"
	awg "github.com/amnezia-vpn/amneziawg-go/v3/device"
	at "github.com/amnezia-vpn/amneziawg-go/v3/tun/tuntest"
	"github.com/amnezia-vpn/amneziawg-windows/v3/conf"
	wc "golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/conn/bindtest"
	wg "golang.zx2c4.com/wireguard/device"
	wt "golang.zx2c4.com/wireguard/tun/tuntest"
)

// Both ends use WireGuard's channel transport. Adapt only the named Go
// interfaces. No UDP sockets, OS network interfaces or packet conversion.
type awgTestBind struct{ wc.Bind }

func (b awgTestBind) Open(port uint16) ([]ac.ReceiveFunc, uint16, error) {
	receivers, actual, err := b.Bind.Open(port)
	if err != nil {
		return nil, 0, err
	}
	out := make([]ac.ReceiveFunc, len(receivers))
	for i, recv := range receivers {
		out[i] = func(bufs [][]byte, sizes []int, eps []ac.Endpoint) (int, error) {
			from := make([]wc.Endpoint, len(eps))
			n, err := recv(bufs, sizes, from)
			for j := 0; j < n; j++ {
				eps[j] = from[j]
			}
			return n, err
		}
	}
	return out, actual, nil
}
func (b awgTestBind) Send(bufs [][]byte, to ac.Endpoint) error    { return b.Bind.Send(bufs, to) }
func (b awgTestBind) ParseEndpoint(s string) (ac.Endpoint, error) { return b.Bind.ParseEndpoint(s) }

func TestPlainWireGuardWithAWG(t *testing.T) {
	newKey := func() *ecdh.PrivateKey {
		k, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	client, server := newKey(), newKey()
	aIP, bIP := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2")
	raw := fmt.Sprintf("[Interface]\nPrivateKey = %s\nAddress = %s/32\n[Peer]\nPublicKey = %s\nAllowedIPs = %s/32\n",
		base64.StdEncoding.EncodeToString(client.Bytes()), aIP, base64.StdEncoding.EncodeToString(server.PublicKey().Bytes()), bIP)
	cfg, err := conf.FromWgQuick(raw, "PlainWG")
	if err != nil {
		t.Fatal("Windows parser rejected a plain WG profile")
	}
	uapi, err := cfg.ToUAPI()
	if err != nil {
		t.Fatal("Windows profile conversion failed")
	}
	binds := bindtest.NewChannelBinds()
	a, b := at.NewChannelTUN(), wt.NewChannelTUN()
	ad := awg.NewDevice(a.TUN(), awgTestBind{binds[0]}, awg.NewLogger(awg.LogLevelSilent, ""))
	defer ad.Close()
	wd := wg.NewDevice(b.TUN(), binds[1], wg.NewLogger(wg.LogLevelSilent, ""))
	defer wd.Close()
	// The numeric endpoint identifies the other channel in bindtest.
	if err := ad.IpcSet(uapi + "endpoint=127.0.0.1:1\n"); err != nil {
		t.Fatal("AWG configuration failed")
	}
	if err := wd.IpcSet(fmt.Sprintf("private_key=%x\npublic_key=%x\nallowed_ip=%s/32\n", server.Bytes(), client.PublicKey().Bytes(), aIP)); err != nil {
		t.Fatal("WG test peer configuration failed")
	}
	if err := wd.Up(); err != nil {
		t.Fatal(err)
	}
	if err := ad.Up(); err != nil {
		t.Fatal(err)
	}
	// With one peer and no automatic keepalive, bringing up the device
	// alone does not confirm a handshake. Never log the full UAPI response.
	lastHandshake := func() int64 {
		t.Helper()
		status, err := ad.IpcGet()
		if err != nil {
			t.Fatal("reading AWG status failed")
		}
		for line := range strings.SplitSeq(status, "\n") {
			if value, ok := strings.CutPrefix(line, "last_handshake_time_sec="); ok {
				if stamp, err := strconv.ParseInt(value, 10, 64); err == nil {
					return stamp
				}
				break
			}
		}
		t.Fatal("missing or malformed AWG handshake timestamp")
		return 0
	}
	if lastHandshake() != 0 {
		t.Fatal("unexpected handshake before the first request")
	}
	peer := ad.LookupPeer(awg.NoisePublicKey(server.PublicKey().Bytes()))
	if peer == nil || peer.SendHandshakeInitiation(false) != nil {
		t.Fatal("could not request a handshake with the configured WG peer")
	}
	deadline := time.Now().Add(4 * time.Second)
	for lastHandshake() <= 0 {
		if time.Now().After(deadline) {
			t.Fatal("no handshake confirmation before data exchange")
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Log("AWG confirmed the WG handshake before any application traffic")

	exchange := func(direction string, out chan<- []byte, in <-chan []byte, packet []byte) {
		t.Helper()
		deadline := time.After(4 * time.Second)
		select {
		case out <- bytes.Clone(packet):
		case <-deadline:
			t.Fatal(direction, "send timeout")
		}
		select {
		case received := <-in:
			if !bytes.Equal(packet, received) {
				t.Fatal(direction, "payload mismatch")
			}
		case <-deadline:
			t.Fatal(direction, "receive timeout")
		}
	}
	exchange("AWG to WG", a.Outbound, b.Inbound, wt.Ping(bIP, aIP))
	exchange("WG to AWG", b.Outbound, a.Inbound, wt.Ping(aIP, bIP))
}
