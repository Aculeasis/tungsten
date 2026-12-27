// The tests use synthetic profiles and in-memory channels only. They never
// start a Windows service, open a real adapter or dial a network endpoint.
package enginecheck

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/amnezia-vpn/amneziawg-go/v3/device"
	"github.com/amnezia-vpn/amneziawg-windows/v3/conf"
	"github.com/amnezia-vpn/amneziawg-windows/v3/tunnel"
	"github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/proxy/socks"
	"github.com/xtls/xray-core/proxy/tun"
	"google.golang.org/protobuf/proto"
)

// Keep the Windows service entry point and both engines in the same link.
// Do not invoke any of them, including in TestMain.
func TestWindowsBindings(t *testing.T) {
	var run func(string) error = tunnel.Run
	t.Logf("Windows service %T, AWG device %T, Xray instance %T", run, device.NewDevice, core.New)
}

func TestXrayTunAndSocksConfig(t *testing.T) {
	const document = `{
		"inbounds": [{"protocol":"tun","settings":{"name":"OfflineCheck"}}],
		"outbounds": [{"protocol":"socks","settings":{"address":"192.0.2.1","port":1080}}]
	}`
	cfg, err := core.LoadConfig("json", strings.NewReader(document))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Inbound) != 1 || len(cfg.Outbound) != 1 {
		t.Fatal("expected one inbound and one outbound")
	}
	in, err := cfg.Inbound[0].ProxySettings.GetInstance()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cfg.Outbound[0].ProxySettings.GetInstance()
	if err != nil {
		t.Fatal(err)
	}
	if tunCfg, ok := in.(*tun.Config); !ok || tunCfg.Name != "OfflineCheck" {
		t.Fatalf("unexpected TUN configuration type or name (%T)", in)
	}
	if _, ok := out.(*socks.ClientConfig); !ok {
		t.Fatalf("expected a SOCKS client, got %T", out)
	}
}

// The engine's compiled config cannot serve as the editor's source document.
func TestXrayYAMLAndJSON(t *testing.T) {
	const fromJSON = `{"outbounds":[{"tag":"offline","protocol":"socks","settings":{"address":"192.0.2.1","port":1080}}]}`
	const fromYAML = `outbounds:
  - tag: offline
    protocol: socks
    settings:
      address: 192.0.2.1
      port: 1080
`
	want, err := core.LoadConfig("json", strings.NewReader(fromJSON))
	if err != nil {
		t.Fatal(err)
	}
	if len(want.Outbound) != 1 || want.Outbound[0].Tag != "offline" {
		t.Fatal("expected a single tagged outbound")
	}
	for _, extra := range []string{"", "# edited locally\nexampleFutureField: 42\n"} {
		got, err := core.LoadConfig("yaml", strings.NewReader(fromYAML+extra))
		if err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(want, got) {
			t.Fatalf("YAML and JSON produced different runtime configs (extra field: %t)", extra != "")
		}
	}
}

// Intentional version check. Revisit migration if Xray accepts the old shape again.
func TestXrayLegacySocksShape(t *testing.T) {
	const legacy = `{"outbounds":[{"protocol":"socks","settings":{"servers":[{"address":"192.0.2.1","port":1080}]}}]}`
	if _, err := core.LoadConfig("json", strings.NewReader(legacy)); err == nil {
		t.Fatal("legacy settings.servers was unexpectedly accepted")
	}
}

func sampleAWG() string {
	// Synthetic placeholder for the parser. No peer, server or real key.
	placeholder := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	return "[Interface]\nPrivateKey = " + placeholder + "\nContentPaddingAddition = 12\nRandomTrailers = true\n"
}

func TestAWGWindowsRoundTrip(t *testing.T) {
	cfg, err := conf.FromWgQuick(sampleAWG(), "OfflineCheck")
	if err != nil {
		t.Fatal(err)
	}
	again, err := conf.FromWgQuick(cfg.ToWgQuick(), "OfflineCheck")
	if err != nil {
		t.Fatal(err)
	}
	// The sample has no peer, so there is no endpoint to resolve.
	uapi, err := again.ToUAPI()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"content_padding_addition=12", "random_trailers=1"} {
		if !strings.Contains("\n"+uapi, "\n"+want+"\n") {
			t.Errorf("missing AWG parameter %q after round trip", want)
		}
	}
}

// The parser can reject a future field before the device gets a chance to see it.
func TestAWGWindowsUnknownField(t *testing.T) {
	if _, err := conf.FromWgQuick(sampleAWG()+"ExampleFutureField = 1\n", "OfflineCheck"); err == nil {
		t.Fatal("review handling of unknown fields in the updated Windows parser")
	}
}

// The upstream parser accepts commented directives but leaves their
// interpretation to the client.
func TestAWGWindowsIgnoresCommentDirectives(t *testing.T) {
	peer := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{2}, 32))
	document := sampleAWG() + `# Interface options
#@ws:BypassLanTraffic = true
#@wt:OnFailure = block
[Peer]
PublicKey = ` + peer + `
AllowedIPs = 192.0.2.0/24
PersistentKeepalive = 25-35
# Peer options
#@ws:AllowedApps = demo.exe
#@ws:DisallowedIPs = 192.0.2.4/32
`
	for _, prefix := range []string{"", "#@ws:"} {
		sample := strings.Replace(document, "AllowedIPs =", prefix+"AllowedIPs =", 1)
		cfg, err := conf.FromWgQuick(sample, "OfflineCheck")
		if err != nil {
			t.Fatal(err)
		}
		if len(cfg.Peers) != 1 || cfg.Peers[0].PersistentKeepalive != "25-35" {
			t.Fatal("expected a single peer with a keepalive range")
		}
		ips := cfg.Peers[0].AllowedIPs
		if prefix == "" && (len(ips) != 1 || ips[0].String() != "192.0.2.0/24") {
			t.Fatal("plain AllowedIPs was not parsed")
		}
		if prefix != "" && len(ips) != 0 {
			t.Fatal("review support for prefixed AllowedIPs in the updated Windows parser")
		}
		saved := cfg.ToWgQuick()
		for _, marker := range []string{"#@ws:", "#@wt:", "OnFailure", "BypassLanTraffic", "AllowedApps", "DisallowedIPs"} {
			if strings.Contains(saved, marker) {
				t.Errorf("review handling of %s in the updated Windows parser", marker)
			}
		}
	}
	for _, extra := range []string{"BypassLanTraffic = true", "[CustomSection]"} {
		if _, err := conf.FromWgQuick(sampleAWG()+extra+"\n", "OfflineCheck"); err == nil {
			t.Fatal("expected rejection of non-AWG extensions outside comments")
		}
	}
}
