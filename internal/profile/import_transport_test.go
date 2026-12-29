package profile

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/xtls/xray-core/app/proxyman"
	"github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/transport/internet"
	"github.com/xtls/xray-core/transport/internet/splithttp"
)

func TestEmptyOptionalURIFieldsAreIgnored(t *testing.T) {
	for _, link := range []string{
		"trojan://synthetic@proxy.example:443",
		"vmess://11111111-1111-4111-8111-111111111111@vpn.example:443",
		"ss://aes-128-gcm:synthetic@vpn.example:8388",
	} {
		p, err := ParseNew("Example", link+"?type=tcp")
		if err != nil || p.Native == "" {
			t.Fatal("baseline URI", err)
		}
		q, err := ParseNew("Example", link+"?type=tcp&flow=&encryption=")
		if err != nil || p.Native != q.Native || len(q.Warnings) != 0 {
			t.Fatal("empty optional fields changed the imported URI", err)
		}
	}
}

func TestShadowsocksWholeLinkBase64(t *testing.T) {
	for _, tc := range []struct{ name, password, encodedSuffix, fragment, wantName string }{
		{"reserved", "synthetic:/?#@+%", "", "#Example", "Example"},
		{"percent", "synthetic%23value", "", "#Example", "Example"},
		{"tag", "synthetic", "", "#Lab@Home", "Lab@Home"},
		{"encoded tag", "synthetic", "#Lab@Home:443", "", "Lab@Home:443"},
		{"encoded query", "synthetic", "?type=ws&path=user@edge.example:443", "#Example", "Example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := "aes-128-gcm:" + tc.password + "@proxy.example:8388" + tc.encodedSuffix
			p, err := ParseNew("", "ss://"+base64.StdEncoding.EncodeToString([]byte(raw))+tc.fragment)
			if err != nil || p.Name != tc.wantName || p.Fields["Password"] != tc.password ||
				p.Fields["Method"] != "aes-128-gcm" || p.Fields["Server"] != "proxy.example" || p.Fields["Port"] != "8388" {
				t.Fatal("base64 import changed the credentials, endpoint or name", err)
			}
			p.Fields["Server"] = "other.example"
			q, err := Render(p)
			if err != nil || q.Fields["Password"] != tc.password || q.Fields["Server"] != p.Fields["Server"] {
				t.Fatal("credentials changed after editing the server", err)
			}
			if _, err := core.LoadConfig("json", strings.NewReader(q.Native)); err != nil {
				t.Fatal("Xray rejected edited Shadowsocks configuration")
			}
		})
	}
}

func compiledStream(t *testing.T, native string) *internet.StreamConfig {
	t.Helper()
	cfg, err := core.LoadConfig("json", strings.NewReader(native))
	if err != nil {
		t.Fatal("Xray rejected synthetic configuration", err)
	}
	sender, err := cfg.Outbound[0].SenderSettings.GetInstance()
	if err != nil {
		t.Fatal(err)
	}
	return sender.(*proxyman.SenderConfig).StreamSettings
}

func TestXrayTransportPrecedence(t *testing.T) {
	const base = "outbounds:\n  - protocol: socks\n    settings: {address: proxy.example, port: 1080}\n    streamSettings:\n"
	const active = "{path: /active, host: active.example, mode: stream-up, future: keep}\n"
	for _, tc := range []struct{ name, stream, network, untouched string }{
		{"splitOnly", "      network: xhttp\n      splithttpSettings: " + active, "xhttp", "splithttpSettings:"},
		{"null", "      network: xhttp\n      method: null\n      xhttpSettings: null\n      splithttpSettings: " + active, "xhttp", "xhttpSettings: null"},
		{"both", "      network: splithttp\n      splithttpSettings: {path: /inactive}\n      xhttpSettings: " + active, "splithttp", "/inactive"},
		{"method", "      network: tcp\n      method: xhttp\n      splithttpSettings: " + active, "xhttp", "network: tcp"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := ParseNew("Example", base+tc.stream)
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"active", "edited"} {
				if name == "edited" {
					p.Fields["Path"], p.Fields["Host"] = "/edited", "edited.example"
					p, err = Render(p)
					if err != nil {
						t.Fatal(err)
					}
				}
				stream := compiledStream(t, p.Native)
				transport, err := stream.TransportSettings[0].Settings.GetInstance()
				if err != nil {
					t.Fatal(err)
				}
				x := transport.(*splithttp.Config)
				if stream.ProtocolName != "xhttp" || p.Fields["Network"] != tc.network ||
					p.Fields["Path"] != "/"+name || x.Path != p.Fields["Path"] ||
					p.Fields["Host"] != name+".example" || x.Host != p.Fields["Host"] ||
					p.Fields["XHTTPMode"] != "stream-up" || x.Mode != p.Fields["XHTTPMode"] ||
					!strings.Contains(p.Source, tc.untouched) || !strings.Contains(p.Source, "future: keep") {
					t.Fatal("effective settings differed from the form or an unrelated field changed")
				}
			}
		})
	}
}

func TestTransportMethodOverride(t *testing.T) {
	const source = `outbounds:
  - protocol: socks
    settings: {address: proxy.example, port: 1080}
    streamSettings:
      network: xhttp
      method: tcp # preferred
      xhttpSettings: {path: /stored}
`
	p, err := Parse("Example", source)
	if err != nil || compiledStream(t, p.Native).ProtocolName != "raw" ||
		p.Fields["Network"] != "tcp" || p.Fields["Path"] != "" || p.Sections["xhttp"]["Path"] != "/stored" {
		t.Fatal("stream method failed to override network", err)
	}
	p, err = Parse("Example", "#@wt:FutureSetting = keep\n"+source)
	if err != nil || p.Native != "" {
		t.Fatal("expected blocked input", err)
	}
	p.Fields["Network"] = "splithttp"
	p, err = Render(p)
	if err != nil || p.Native != "" || p.Fields["Network"] != "splithttp" || p.Fields["Path"] != "/stored" ||
		!strings.Contains(p.Source, "method: splithttp # preferred") || !strings.Contains(p.Source, "network: xhttp") {
		t.Fatal("switching the effective transport changed its inactive selector or removed a blocker", err)
	}
	p.Fields["Network"] = ""
	p, err = Render(p)
	if err != nil || p.Native != "" || p.Fields["Network"] != "" || p.Fields["Path"] != "" ||
		!strings.Contains(p.Source, "# preferred") || p.Sections["xhttp"]["Path"] != "/stored" {
		t.Fatal("clearing the transport reactivated an inactive selector", err)
	}
}

func TestImportedTCPHeaderNone(t *testing.T) {
	for _, network := range []string{"", "&type=tcp", "&type=raw"} {
		p, err := ParseNew("Example", "vless://11111111-1111-4111-8111-111111111111@vpn.example:443?encryption=none&headerType=none"+network)
		if err != nil || p.Native == "" || len(p.Warnings) != 0 || strings.Contains(p.Source, "Unhandled") {
			t.Fatalf("TCP header: %v", err)
		}
		if _, err := core.LoadConfig("json", strings.NewReader(p.Native)); err != nil {
			t.Fatal("Xray rejected TCP config", err)
		}
	}
	for _, query := range []string{"type=ws&headerType=none", "type=tcp&headerType=http", "type=tcp&unknown=value"} {
		p, err := ParseNew("Example", "vless://11111111-1111-4111-8111-111111111111@vpn.example:443?encryption=none&"+query)
		if err != nil || p.Native != "" || !strings.Contains(p.Source, "#@wt:Unhandled") {
			t.Fatalf("unsupported parameter was not blocked: %v", err)
		}
	}
}

func TestImportedGRPCRealityAndWebsocket(t *testing.T) {
	key := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	base := "vless://11111111-1111-4111-8111-111111111111@vpn.example:443?encryption=none&"
	for _, mode := range []string{"gun", "multi"} {
		p, err := ParseNew("Example", base+"type=GRPC&serviceName=svc&authority=front.example&mode="+mode+"&security=reality&sni=front.example&fp=chrome&pbk="+key+"&spx=%2Fprobe")
		if err != nil || p.Native == "" || len(p.Warnings) != 0 || p.Fields["GRPCMode"] != mode ||
			p.Fields["GRPCAuthority"] != "front.example" || p.Fields["SpiderX"] != "/probe" {
			t.Fatalf("gRPC Reality import: %v", err)
		}
		p.Fields["Server"] = "other.example"
		p, err = Render(p)
		if err != nil || !strings.Contains(p.Native, `"spiderX":"/probe"`) ||
			!strings.Contains(p.Native, `"authority":"front.example"`) ||
			!strings.Contains(p.Native, `"multiMode":`+map[string]string{"gun": "false", "multi": "true"}[mode]) {
			t.Fatalf("gRPC Reality edit: %v", err)
		}
		if _, err := core.LoadConfig("json", strings.NewReader(p.Native)); err != nil {
			t.Fatal("Xray rejected gRPC Reality", err)
		}
	}
	p, err := ParseNew("Example", base+"type=WebSocket&path=%2Fsocket&host=front.example")
	if err != nil || p.Fields["Network"] != "ws" || p.Fields["Path"] != "/socket" || p.Fields["Host"] != "front.example" {
		t.Fatal("WebSocket alias", err)
	}
	if _, err := core.LoadConfig("json", strings.NewReader(p.Native)); err != nil {
		t.Fatal("Xray rejected WebSocket", err)
	}
	for _, query := range []string{"type=ws&mode=multi", "type=ws&spx=%2Fprobe", "type=tcp&authority=front.example", "type=grpc&mode=invalid"} {
		p, err := ParseNew("Example", base+query)
		if err != nil || p.Native != "" || !strings.Contains(p.Source, "#@wt:Unhandled") {
			t.Fatal("unsupported contextual parameter was not blocked", err)
		}
	}
}

func TestImportedXHTTPModesSurviveEdits(t *testing.T) {
	for _, network := range []string{"xhttp", "splithttp"} {
		for _, mode := range []string{"auto", "packet-up", "stream-up", "stream-one"} {
			p, err := ParseNew("Example", "vless://11111111-1111-4111-8111-111111111111@vpn.example:443?encryption=none&type="+network+"&path=%2Fa&mode="+mode)
			if err != nil || p.Native == "" || p.Fields["XHTTPMode"] != mode || len(p.Warnings) != 0 {
				t.Fatalf("%s %s import: %v", network, mode, err)
			}
			p.Fields["Server"] = "other.example"
			p, err = Render(p)
			if err != nil || p.Fields["XHTTPMode"] != mode || !strings.Contains(p.Native, `"mode":"`+mode+`"`) {
				t.Fatalf("%s %s edit: %v", network, mode, err)
			}
			if _, err := core.LoadConfig("json", strings.NewReader(p.Native)); err != nil {
				t.Fatalf("Xray rejected %s %s: %v", network, mode, err)
			}
		}
	}
	p, err := ParseNew("Example", "vless://11111111-1111-4111-8111-111111111111@vpn.example:443?encryption=none&type=xhttp&mode=invalid")
	if err != nil || p.Native != "" || !strings.Contains(p.Source, "#@wt:Unhandled") {
		t.Fatal("invalid mode was not blocked", err)
	}
}

func TestImportedVerificationSettings(t *testing.T) {
	const base = "vless://11111111-1111-4111-8111-111111111111@vpn.example:443?"
	pin := strings.Repeat("ab", 32)
	key := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	verify := base64.RawURLEncoding.EncodeToString(make([]byte, 1952))
	for _, tc := range []struct {
		query  string
		fields map[string]string
	}{
		{"security=TLS&fp=none&allowInsecure=0&insecure=false&peer=front.example&pcs=" + pin + "&vcn=verify.example",
			map[string]string{"ServerName": "front.example", "PinnedPeerCertSHA256": pin, "VerifyPeerCertByName": "verify.example"}},
		{"security=reality&sni=front.example&fp=chrome&pbk=" + key + "&pqv=" + verify,
			map[string]string{"MLDSA65Verify": verify}},
	} {
		p, err := ParseNew("Example", base+tc.query)
		if err != nil || len(p.Warnings) != 0 || p.Native == "" {
			t.Fatal("verification settings blocked", err)
		}
		p.Fields["Port"] = "8443"
		p, err = Render(p)
		if err != nil {
			t.Fatal(err)
		}
		for k, want := range tc.fields {
			if p.Fields[k] != want || !strings.Contains(p.Native, want) {
				t.Fatal("lost verification option on edit", k)
			}
		}
		if _, err := core.LoadConfig("json", strings.NewReader(p.Native)); err != nil {
			t.Fatal("Xray rejected verification settings")
		}
	}
	for _, q := range []string{"allowInsecure=1", "insecure=true", "sni=a.example&peer=b.example", "pqv=invalid", "headerType=none&unknown=test", "type=tcp&path=%2Fa", "type=tcp&host=front.example", "type=ws&serviceName=test", "type=grpc&serviceName=a&path=b"} {
		p, err := ParseNew("Example", base+"security=tls&"+q)
		if err != nil || p.Native != "" || !strings.Contains(p.Source, "#@wt:Unhandled") {
			t.Fatal("unsupported or conflicting parameter accepted", err)
		}
	}
}

func TestExpandSettingsOnImportOnly(t *testing.T) {
	const source = "# example\n#@wt:Kind = xray\n#@wt:OnFailure = block\noutbounds:\n  - protocol: socks\n    settings: {address: proxy.example, port: 1080} # retained\n"
	read, err := Parse("Example", source)
	if err != nil || read.Source != "#@wt:AllowedIPs = 0.0.0.0/0, ::/0\n"+source {
		t.Fatal("reading changed the original body", err)
	}
	p, err := ParseNew("Example", source)
	if err != nil || strings.Contains(p.Source, "settings: {") || !strings.Contains(p.Source, "# retained") || p.Native != read.Native {
		t.Fatal("import expansion lost data or comments", err)
	}
	reopened, err := Parse(p.Name, p.Source)
	if err != nil || reopened.Kind != "xray" || reopened.Options.OnFailure != "block" || reopened.Native != read.Native {
		t.Fatal("expanded document changed after reopening", err)
	}
	p, err = ParseNew("Example", "trojan://synthetic@vpn.example:443")
	if err != nil || strings.Contains(p.Source, "settings: {") {
		t.Fatal("link settings not expanded", err)
	}
	p, err = ParseNew("", "trojan://synthetic@vpn.example:443#Named")
	if err != nil || p.Name != "Named" {
		t.Fatal("link name lost", err)
	}
	p, err = ParseNew("Example", "outbounds: [{protocol: socks, settings: {address: proxy.example, port: 1080}}]")
	if err != nil || strings.Contains(p.Source, "settings: {") || !strings.Contains(p.Source, "address: proxy.example") {
		t.Fatal("flow parent expansion", err)
	}
}
