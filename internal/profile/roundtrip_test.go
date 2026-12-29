package profile

import (
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/xtls/xray-core/core"
	"tungsten/internal/model"
)

func TestRepeatedWGScriptFieldsRequireTextRepair(t *testing.T) {
	for _, v := range []struct{ field, lines string }{
		{"PostUp", "PostUp = first-synthetic\n#@wt:postup = second-synthetic"},
		{"PreUp", "#@ws:PREUP = repeated-synthetic"},
		{"ScriptExecTimeout", "ScriptExecTimeout = 30"},
	} {
		t.Run(v.field, func(t *testing.T) {
			source := strings.Replace(wgFixture(), "# keep this comment", v.lines, 1)
			p, err := Parse("Synthetic", source)
			if err != nil || p.Source != source || p.Native != "" || len(p.Warnings) != 1 ||
				p.Warnings[0].Code != "profileRepeatedScript" || !reflect.DeepEqual(p.Warnings[0].Args, []string{v.field}) {
				t.Fatal("expected a readable, blocked document with an actionable diagnostic", err)
			}
			for _, name := range strings.Fields(scriptNames) {
				if _, exists := p.Fields[name]; exists {
					t.Fatal("ambiguous script group reached the form")
				}
			}
			p.Fields["Endpoint"] = "new.example:51820"
			q, err := Render(p)
			if err != nil || !strings.Contains(q.Source, v.lines) || q.Native != "" {
				t.Fatal("unrelated field edit damaged the original text", err)
			}
			q.Fields[v.field] = "15"
			if _, err := Render(q); err == nil || !strings.Contains(err.Error(), v.field) {
				t.Fatal("the form could overwrite multiple values", err)
			}
			fixed, err := Parse(p.Name, strings.Replace(q.Source, v.lines, "", 1))
			if err != nil || fixed.Native == "" || fixed.Fields["ScriptExecTimeout"] != "12" || fixed.Fields["PreUp"] == "" {
				t.Fatal("text repair did not restore the script group", err)
			}
		})
	}
}

func TestRepeatedWGFieldsAndEmptyAWGOptions(t *testing.T) {
	source := strings.Replace(wgFixture(), "Address = 192.0.2.3/32", "Address = 192.0.2.3/32\nAddress = 2001:db8::3/128\nDNS = 192.0.2.53 # first DNS\nDNS = 2001:db8::53 # second DNS\nJc = \nI1 = ", 1)
	p, err := Parse("Example", source)
	if err != nil || p.Kind != "awg" || p.Native == "" {
		t.Fatal("empty optional AWG fields", err)
	}
	if p.Fields["Address"] != "192.0.2.3/32, 2001:db8::3/128" || p.Fields["DNS"] != "192.0.2.53, 2001:db8::53" {
		t.Fatal("repeated fields lost")
	}
	p.Fields["DNS"] = "192.0.2.54, 2001:db8::54"
	q, err := Render(p)
	if err != nil || q.Fields["DNS"] != p.Fields["DNS"] || q.Fields["Address"] != p.Fields["Address"] ||
		!strings.Contains(q.Source, "I1 = ") || !strings.Contains(q.Source, "# first DNS") ||
		!strings.Contains(q.Source, "# second DNS") || strings.Contains(q.Native, "PreUp") {
		t.Fatal("repeated field edit", err)
	}
}

func TestWGEndpointEditPreservesQuotedAppList(t *testing.T) {
	const rule = `#@wt:AllowedApps = ["C:\\Apps\\Example, Inc\\app.exe"]`
	src := strings.Replace(wgFixture(), "#@ws:AllowedApps = demo.exe", rule, 1)
	p, err := Parse("Example", src)
	if err != nil || len(p.Options.Rules.Apps) != 1 || p.Options.Rules.Apps[0] != `C:\Apps\Example, Inc\app.exe` {
		t.Fatal("quoted rule list was not read", err)
	}
	p.Fields["Endpoint"] = "other.example:51820"
	p.Options.Rules.ExcludeApps = []string{"other.exe"}
	q, err := Render(p)
	if err != nil || q.Fields["Endpoint"] != p.Fields["Endpoint"] || !strings.Contains(q.Source, rule) || !reflect.DeepEqual(q.Options, p.Options) {
		t.Fatal("unrelated field edit changed the existing list", err)
	}
}

func TestWGApplicationPathsWithPunctuation(t *testing.T) {
	p, err := Parse("Synthetic", wgFixture())
	if err != nil {
		t.Fatal(err)
	}
	p.Options.Rules.Apps = []string{`C:\Apps\Example, Inc\app.exe`, "a#b.exe", "demo.exe"}
	p.Options.Rules.ExcludeApps = []string{`C:\Apps\#2, Inc\excluded.exe`, `C:\u0023\literal.exe`}
	q, err := Render(p)
	if err != nil || q.Native == "" || !strings.Contains(q.Source, `a\u0023b.exe`) || !reflect.DeepEqual(q.Options, p.Options) {
		t.Fatal("quoted application list lost punctuation or changed routing", err)
	}
	q.Options.Rules.Apps = append(q.Options.Rules.Apps, "other.exe")
	edited, err := Render(q)
	if err != nil || !reflect.DeepEqual(edited.Options, q.Options) || strings.Contains(edited.Native, ".exe") {
		t.Fatal("editing the quoted list changed or leaked an application rule", err)
	}
}

func TestWGUnrepresentableRulesAndSections(t *testing.T) {
	p, err := Parse("Example", wgFixture())
	if err != nil {
		t.Fatal(err)
	}
	for _, app := range []string{" leading.exe", "a\n#@wt:OnFailure = direct", "a\x00b", ""} {
		p.Options.Rules.Apps = []string{app}
		if _, err := Render(p); err == nil {
			t.Fatal("unrepresentable rule silently changed")
		}
	}
	for _, source := range []string{
		wgFixture() + "[Interface]\n",
		strings.Replace(wgFixture(), "[Peer]", "[Peer]\n[Peer]", 1),
	} {
		p, err := Parse("Example", source)
		if err == nil {
			p.Options.OnFailure = "block"
			if _, err := Render(p); err == nil {
				t.Fatal("ambiguous section edit accepted")
			}
		}
	}
}

func TestRealityPasswordAliasAndShortXray(t *testing.T) {
	key := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	other := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("x", 32)))
	source := "outbounds:\n  - protocol: vless\n    settings: {address: vpn.example, port: 443, id: 11111111-1111-4111-8111-111111111111, encryption: none, flow: xtls-rprx-vision}\n    streamSettings:\n      network: tcp\n      security: reality\n      realitySettings: {serverName: front.example, fingerprint: chrome, password: " + key + ", publicKey: legacy, shortId: aabb, futureOption: keep-me}\n"
	p, err := Parse("Example", source)
	if err != nil || p.Fields["PublicKey"] != key || p.Native == "" {
		t.Fatal("Reality alias import", err)
	}
	p.Fields["PublicKey"] = other
	p.Fields["ServerName"] = "other.example"
	q, err := Render(p)
	if err != nil || q.Fields["PublicKey"] != other || q.Fields["ServerName"] != "other.example" ||
		!strings.Contains(q.Source, "futureOption: keep-me") || strings.Contains(q.Source, "publicKey: legacy") {
		t.Fatalf("Reality edit lost effective settings: err=%v key=%t name=%t future=%t legacy=%t", err,
			q.Fields["PublicKey"] == other, q.Fields["ServerName"] == "other.example",
			strings.Contains(q.Source, "futureOption: keep-me"), strings.Contains(q.Source, "publicKey: legacy"))
	}
	if _, err := core.LoadConfig("json", strings.NewReader(q.Native)); err != nil {
		t.Fatal("Xray rejected edited Reality config", err)
	}
}

func TestCommonRealityLinkAndVMessGRPC(t *testing.T) {
	key := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	link := "vless://11111111-1111-4111-8111-111111111111@vpn.example:443?type=tcp&headerType=none&security=reality&sni=front.example&fp=chrome&pbk=" + key + "&sid=aabb&flow=xtls-rprx-vision&encryption=none"
	p, err := Parse("Example", link)
	if err != nil || p.Native == "" || p.Fields["PublicKey"] != key || strings.Contains(p.Source, "#@wt:Unhandled") || len(p.Warnings) != 0 {
		t.Fatal("common Reality link", err)
	}
	vmess := base64.StdEncoding.EncodeToString([]byte(`{"add":"vpn.example","port":"443","id":"11111111-1111-4111-8111-111111111111","net":"grpc","path":"service","tls":"tls"}`))
	p, err = Parse("Example", "vmess://"+vmess)
	if err != nil || p.Fields["ServiceName"] != "service" || p.Fields["Path"] != "" || !strings.Contains(p.Native, "serviceName") {
		t.Fatal("VMess gRPC service name", err)
	}
}

func TestSecurityModeChangesAndTrojanDefault(t *testing.T) {
	p, err := Parse("Example", "trojan://synthetic@vpn.example:443?sni=front.example")
	if err != nil || p.Fields["Security"] != "tls" || p.Fields["ServerName"] != "front.example" {
		t.Fatal("Trojan default TLS", err)
	}
	p.Fields["ALPN"] = "h2, http/1.1"
	p, err = Render(p)
	if err != nil {
		t.Fatal(err)
	}
	p.Fields["Security"] = "none"
	p, err = Render(p)
	if err != nil || p.Fields["ServerName"] != "" || p.Fields["ALPN"] != "" {
		t.Fatal("inactive TLS fields remained active", err)
	}
	p.Fields["Security"] = "tls"
	p, err = Render(p)
	if err != nil || p.Fields["ServerName"] != "front.example" || p.Fields["ALPN"] != "h2, http/1.1" {
		t.Fatal("inactive TLS settings were lost", err)
	}
	p.Fields["PublicKey"] = "ignored"
	if _, err := Render(p); err == nil {
		t.Fatal("unsupported TLS public key was silently accepted")
	}
}

func TestInvalidTextAndSocksAuthentication(t *testing.T) {
	for _, source := range []string{"[Interface]\n# \xff", "[Interface]\n#\x00"} {
		if _, err := Parse("Example", source); err == nil {
			t.Fatal("invalid text accepted")
		}
	}
	p, err := Parse("Example", "outbounds:\n  - protocol: socks\n    settings: {address: proxy.example, port: 1080, pass: synthetic}\n")
	if err != nil || p.Native != "" || len(p.Warnings) == 0 {
		t.Fatal("password without SOCKS user should block activation", err)
	}
	p.Fields["Server"] = "other.example"
	if _, err := Render(p); err == nil {
		t.Fatal("password without SOCKS user should be rejected on form edit")
	}
}

func TestTransportHostAndPathEdits(t *testing.T) {
	for _, network := range []string{"ws", "xhttp", "splithttp", "httpupgrade"} {
		t.Run(network, func(t *testing.T) {
			settings := network + "Settings"
			source := "outbounds:\n  - protocol: socks\n    settings: {address: proxy.example, port: 1080}\n    streamSettings:\n      network: " + network + "\n      " + settings + ": {host: old.example, path: /old, future: keep}"
			if network == "ws" {
				source = strings.Replace(source, "host: old.example", "host: old.example, headers: {host: stale.example, X-Test: keep}", 1)
			}
			p, err := Parse("Example", source)
			if err != nil || p.Fields["Host"] != "old.example" || p.Fields["Path"] != "/old" {
				t.Fatal("transport import", err)
			}
			p.Fields["Host"], p.Fields["Path"] = "", "/new"
			q, err := Render(p)
			if err != nil || q.Fields["Host"] != "" || q.Fields["Path"] != "/new" || !strings.Contains(q.Source, "future: keep") ||
				strings.Contains(q.Source, "stale.example") {
				t.Fatal("transport edit", err)
			}
		})
	}
}

func TestSocksCredentialsAndYAMLLists(t *testing.T) {
	source := "#@wt:AllowedApps = [\"a, b\"]\noutbounds:\n  - protocol: socks\n    settings: {address: proxy.example, port: 1080, user: old, pass: secret, password: unrelated}\n"
	p, err := Parse("Example", source)
	if err != nil {
		t.Fatal(err)
	}
	p.Fields["Username"], p.Fields["Password"] = " user: #, ", " p@ss: #, \\ unicode-λ\nnext "
	p.Options.Rules.Apps = []string{"a", "b"}
	q, err := Render(p)
	if err != nil || q.Fields["Username"] != p.Fields["Username"] || q.Fields["Password"] != p.Fields["Password"] ||
		!reflect.DeepEqual(q.Options.Rules.Apps, p.Options.Rules.Apps) || !strings.Contains(q.Source, "password: unrelated") {
		t.Fatal("credential or list edit", err)
	}
	q.Fields["Password"] = ""
	q, err = Render(q)
	if err != nil || q.Fields["Password"] != "" || !strings.Contains(q.Source, "password: unrelated") {
		t.Fatal("cleared password was restored from unrelated field", err)
	}
	var native map[string]any
	if err := json.Unmarshal([]byte(q.Native), &native); err != nil {
		t.Fatal(err)
	}
}

func TestFormAndLinkPortsAreDecimal(t *testing.T) {
	for _, path := range []string{"form", "link"} {
		t.Run(path, func(t *testing.T) {
			var p model.Profile
			var err error
			if path == "form" {
				p = newProfile("Example")
				p.Kind = "socks5"
				p.Fields["Server"], p.Fields["Port"] = "proxy.example", "0443"
				p, err = Render(p)
			} else {
				p, err = ParseNew("Example", "trojan://synthetic@proxy.example:0443")
			}
			if err != nil || p.Fields["Port"] != "443" || !strings.Contains(p.Native, `"port":443`) {
				t.Fatal("leading zero changed the destination port", err)
			}
		})
	}
}

func TestProxyModeSwitchKeepsConfiguredSettings(t *testing.T) {
	const source = `outbounds:
  - protocol: vless
    settings: {address: proxy.example, port: 443}
    streamSettings:
      network: xhttp
      xhttpSettings: {path: /x, host: x.example}
      wsSettings:
        path: /ws
        headers:
          Host: ws.example # keep host
      security: tls
      tlsSettings: {serverName: tls.example, fingerprint: chrome}
      realitySettings: {serverName: other.example, fingerprint: firefox, password: preferred, publicKey: ignored, spiderX: /extra}
      grpcSettings: {serviceName: sample, authority: ignored.example}
      httpupgradeSettings: {}
`
	p, err := Parse("Example", source)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]map[string]string{
		"ws":          {"Path": "/ws", "Host": "ws.example"},
		"reality":     {"ServerName": "other.example", "Fingerprint": "firefox", "PublicKey": "preferred"},
		"grpc":        {"ServiceName": "sample"},
		"httpupgrade": {},
	}
	if !reflect.DeepEqual(p.Sections, want) || p.Fields["ServiceName"] != "" {
		t.Fatal("inactive sections should contain only configured form controls")
	}
	p.Fields["Network"], p.Fields["Security"] = "ws", "reality"
	for _, field := range []string{"Path", "Host", "ServerName", "Fingerprint"} {
		delete(p.Fields, field)
	}
	p.Sections["ws"]["Host"] = "untrusted.example"
	p, err = Render(p)
	if err != nil || p.Fields["Path"] != "/ws" || p.Fields["Host"] != "ws.example" ||
		p.Fields["ServerName"] != "other.example" || p.Fields["Fingerprint"] != "firefox" ||
		p.Fields["SpiderX"] != "/extra" || !strings.Contains(p.Source, "# keep host") {
		t.Fatal("switching modes overwrote previously configured values", err)
	}
	p.Fields["Network"], p.Fields["Security"] = "xhttp", "tls"
	// Explicit values can equal the controls just left, or be empty.
	p.Fields["Path"], p.Fields["Host"] = "/ws", ""
	p.Fields["ServerName"], p.Fields["Fingerprint"] = "other.example", ""
	p, err = Render(p)
	if err != nil || p.Fields["Path"] != "/ws" || p.Fields["Host"] != "" ||
		p.Fields["ServerName"] != "other.example" || p.Fields["Fingerprint"] != "" ||
		!reflect.DeepEqual(p.Sections, want) {
		t.Fatal("switching modes lost edits or changed inactive settings", err)
	}
}

func TestTransportSwitchKeepsInactiveSections(t *testing.T) {
	const source = `outbounds:
  - protocol: socks
    settings: {address: proxy.example, port: 1080}
    streamSettings:
      network: grpc
      grpcSettings: {serviceName: sample}
      wsSettings: {path: /socket, host: ws.example}
`
	p, err := Parse("Example", source)
	if err != nil || p.Fields["ServiceName"] != "sample" {
		t.Fatal("missing gRPC service", err)
	}
	delete(p.Fields, "Network")
	delete(p.Fields, "ServiceName")
	p, err = Render(p)
	if err != nil || p.Fields["ServiceName"] != "" || p.Fields["Path"] != "" || p.Fields["Host"] != "" ||
		p.Sections["grpc"]["ServiceName"] != "sample" || p.Sections["ws"]["Path"] != "/socket" {
		t.Fatal("default transport leaked or overwrote inactive settings", err)
	}
	p.Fields["Network"], p.Fields["Host"], p.Fields["Path"] = "ws", "", ""
	p, err = Render(p)
	if err != nil || p.Fields["Host"] != "" || p.Fields["Path"] != "" || p.Sections["grpc"]["ServiceName"] != "sample" {
		t.Fatal("explicitly cleared values reappeared on switch", err)
	}
}

func TestEditingALPNRetainsListNotes(t *testing.T) {
	const source = `outbounds:
  - protocol: socks
    settings: {address: proxy.example, port: 1080}
    streamSettings:
      security: tls
      tlsSettings:
        alpn:
          # preferred protocol
          - h2 # first
          - http/1.1 # fallback
        serverName: front.example
`
	for _, next := range []string{"h2", "http/1.1, h2", ""} {
		p, err := Parse("Example", source)
		if err != nil {
			t.Fatal(err)
		}
		p.Fields["ALPN"] = next
		p, err = Render(p)
		if err != nil || p.Fields["ALPN"] != next || p.Fields["ServerName"] != "front.example" {
			t.Fatal("ALPN edit failed", err)
		}
		if next != "" && !strings.Contains(p.Source, "h2 # first") {
			t.Fatal("reordering ALPN moved an inline comment to the wrong item")
		}
		for _, note := range []string{"# preferred protocol", "# first", "# fallback"} {
			if strings.Count(p.Source, note) != 1 {
				t.Fatal("ALPN edit lost or duplicated a comment")
			}
		}
	}
}

func TestReplacingALPNWithListKeepsComment(t *testing.T) {
	const base = `outbounds:
  - protocol: socks
    settings: {address: proxy.example, port: 1080}
    streamSettings:
      security: tls
      tlsSettings:
        alpn: `
	for _, value := range []string{"h2", "null", "[h2]"} {
		p, err := Parse("Example", base+value+" # keep note\n")
		if err != nil {
			t.Fatal(err)
		}
		p.Fields["ALPN"] = "h2, http/1.1"
		next, err := Render(p)
		if err != nil || next.Fields["ALPN"] != p.Fields["ALPN"] || strings.Count(next.Source, "# keep note") != 1 {
			t.Errorf("replacing %s lost the protocols or their comment: %v", value, err)
		}
	}
}

func TestWGSectionCommentsAndPeerCount(t *testing.T) {
	source := strings.Replace(wgFixture(), "[Interface]", "[Interface] # client", 1)
	source = strings.Replace(source, "[Peer]", "[Peer] # server", 1)
	p, err := Parse("Example", source)
	if err != nil || p.Native == "" {
		t.Fatal("inline section comments prevented import", err)
	}
	p.Fields["DNS"] = "192.0.2.53"
	p.Fields["PersistentKeepalive"] = "25"
	p, err = Render(p)
	if err != nil || p.Fields["DNS"] != "192.0.2.53" || p.Fields["PersistentKeepalive"] != "25" ||
		!strings.Contains(p.Source, "[Interface] # client") || !strings.Contains(p.Source, "[Peer] # server") {
		t.Fatal("section comments or edited fields were lost", err)
	}
	p, err = Parse("Example", source+"[Peer] # second\nPublicKey = "+testKey(3)+"\nAllowedIPs = 198.51.100.0/24\n")
	if err != nil || p.Native != "" {
		t.Fatal("another peer's application rules were applied to the entire profile", err)
	}
	p.Options.OnFailure = "block"
	if _, err := Render(p); err == nil {
		t.Fatal("inline comments hid multiple peers from the form")
	}
}

func TestRemovingWGFieldKeepsInlineCommentsInert(t *testing.T) {
	for _, prefix := range []string{wtPrefix, "#@ws:"} {
		note := prefix + "OnFailure = block"
		source := strings.Replace(wgFixture(), "# keep this comment", "DNS = 192.0.2.53 "+note, 1)
		p, err := Parse("Example", source)
		if err != nil || p.Options.OnFailure != "inherit" {
			t.Fatal("unexpected initial rule", err)
		}
		p.Fields["DNS"] = ""
		q, err := Render(p)
		if err != nil || q.Options.OnFailure != "inherit" || !strings.Contains(q.Source, note) {
			t.Fatal("field removal turned an inline note into an active directive", err)
		}
	}
}

func TestFormDoesNotReplaceUnsupportedWGEntries(t *testing.T) {
	for _, line := range []string{
		"Kind = unsupported", "#@ws:Kind = unknown", "OnFailure = unknown",
		"LocalRules = invalid", "#@wt:DNS = 192.0.2.99",
	} {
		source := strings.Replace(wgFixture(), "# keep this comment", "Jc = 3\n"+line, 1)
		p, err := ParseNew("Example", source)
		if err != nil || p.Native != "" {
			t.Fatal("expected blocked input", err)
		}
		p.Fields["DNS"] = "192.0.2.53"
		p.Options.Local, p.Options.OnFailure = false, "block"
		p, err = Render(p)
		if err != nil || p.Native != "" || !strings.Contains(p.Source, line+"\n") ||
			p.Fields["DNS"] != "192.0.2.53" || p.Options.Local || p.Options.OnFailure != "block" {
			t.Fatal("an edit erased or activated an unsupported entry", err)
		}
		p.Options.Local, p.Options.OnFailure = true, "inherit"
		p, err = Render(p)
		if err != nil || p.Native != "" || !strings.Contains(p.Source, line+"\n") {
			t.Fatal("clearing a directive removed an unsupported entry", err)
		}
	}
}

func TestEditWGProxyInOriginalSection(t *testing.T) {
	source := strings.Replace(wgFixture(), "# keep this comment", "#@ws:Socks5Proxy = old.example:1080 # original", 1)
	p, err := Parse("Example", source)
	if err != nil || p.Native != "" {
		t.Fatal("expected a blocked proxy", err)
	}
	p.Fields["Socks5Proxy"] = "new.example:1080"
	p, err = Render(p)
	iface, _, _ := strings.Cut(p.Source, "[Peer]")
	if err != nil || p.Native != "" || !strings.Contains(iface, "Socks5Proxy = new.example:1080") ||
		strings.Contains(p.Source, "old.example") || strings.Count(p.Source, "Socks5Proxy") != 1 {
		t.Fatal("proxy edit left a stale value or changed its section", err)
	}
	p.Fields["Socks5Proxy"] = ""
	p, err = Render(p)
	if err != nil || p.Native == "" || strings.Contains(p.Source, "Socks5Proxy") || !strings.Contains(p.Source, "# original") {
		t.Fatal("clearing the only unsupported option did not restore the tunnel", err)
	}
}

func TestSOCKSEndpointValidation(t *testing.T) {
	for _, port := range []string{"0", "1", "65535", "65536", "-1", "null"} {
		source := "outbounds: [{protocol: socks, settings: {address: proxy.example, port: " + port + "}}]"
		p, err := Parse("Example", source)
		if err != nil {
			t.Fatal("the stored profile must remain editable", err)
		}
		valid := port == "1" || port == "65535"
		if (ValidateEndpoint(p) == nil) != valid {
			t.Fatal("incorrect SOCKS endpoint validation")
		}
		p.Fields["Port"] = "1080"
		p, err = Render(p)
		if err != nil || ValidateEndpoint(p) != nil {
			t.Fatal("failed to correct the stored port", err)
		}
	}
}

func TestWGEditsPreserveCRLF(t *testing.T) {
	source := strings.ReplaceAll(wgFixture(), "\n", "\r\n")
	p, err := Parse("Example", source)
	if err != nil {
		t.Fatal(err)
	}
	p.Fields["Endpoint"] = "other.example:51820"
	p.Fields["MTU"] = "1420"
	p.Fields["PersistentKeepalive"] = "25"
	p.Options.BypassLAN = "inherit"
	q, err := Render(p)
	if err != nil || q.Fields["Endpoint"] != p.Fields["Endpoint"] || q.Fields["MTU"] != "1420" ||
		q.Fields["PersistentKeepalive"] != "25" || q.Options.BypassLAN != "inherit" ||
		!strings.HasSuffix(q.Source, "\r\n") || strings.ContainsAny(strings.ReplaceAll(q.Source, "\r\n", ""), "\r\n") {
		t.Fatal("editing mixed line endings or lost values", err)
	}
}

func TestImportEmptyDNSKeepsBlockedProfileEditable(t *testing.T) {
	source := "#@wt:DNS =\n# keep this note\noutbounds:\n  - protocol: custom\n    settings: {future: keep}\n"
	p, err := ParseNew("Example", source)
	if err != nil || p.Native != "" || p.Fields["DNS"] != DefaultProxyDNS ||
		!strings.Contains(p.Source, "# keep this note") || !strings.Contains(p.Source, "future: keep") {
		t.Fatal("default DNS should not require a form-editable outbound", err)
	}
	q, err := Parse(p.Name, p.Source)
	if err != nil || q.Native != "" || q.Fields["DNS"] != DefaultProxyDNS {
		t.Fatal("blocked profile changed after reopening", err)
	}
}

func TestImportedYAMLPortMatchesEngine(t *testing.T) {
	const source = "outbounds:\n  - protocol: socks\n    settings: {address: proxy.example, port: 0443}\n"
	p, err := ParseNew("Example", source)
	if err != nil || p.Native == "" || !strings.Contains(p.Native, `"port":`+p.Fields["Port"]+`}`) {
		t.Fatal("displayed port differs from the engine's YAML integer", err)
	}
}

func TestClearingCredentialKeepsYAMLNotes(t *testing.T) {
	const source = `outbounds:
  - protocol: socks
    settings:
      address: proxy.example
      port: 1080
      user: example
      # keep this note
      pass: synthetic # rotation note
      future: keep
`
	p, err := Parse("Example", source)
	if err != nil {
		t.Fatal(err)
	}
	p.Fields["Password"] = ""
	q, err := Render(p)
	if err != nil || strings.Contains(q.Source, "synthetic") || !strings.Contains(q.Source, "# keep this note") ||
		!strings.Contains(q.Source, "# rotation note") || !strings.Contains(q.Source, "future: keep") {
		t.Fatal("credential removal lost comments or unrelated settings", err)
	}
}

func TestWGFormRejectsUnboundFields(t *testing.T) {
	for _, key := range []string{"dns", "AllowedIPs", "Unknown"} {
		p, err := Parse("Example", wgFixture())
		if err != nil {
			t.Fatal(err)
		}
		p.Fields[key] = "192.0.2.1"
		if _, err := Render(p); err == nil {
			t.Errorf("accepted a form field that would be silently dropped: %s", key)
		}
	}
}

func BenchmarkWGFormEdit(b *testing.B) {
	source := strings.Replace(wgFixture(), "# keep this comment", strings.Repeat("DNS = 192.0.2.53\n", 500), 1)
	p, err := Parse("Example", source)
	if err != nil {
		b.Fatal(err)
	}
	p.Fields["DNS"] = "192.0.2.54"
	p.Fields["MTU"] = "1300"
	p.Fields["PersistentKeepalive"] = "25"
	p.Fields["Endpoint"] = "other.example:51820"
	p.Options.OnFailure = "block"
	p.Options.Local = false
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Render(p); err != nil {
			b.Fatal(err)
		}
	}
}

func TestFillEmptyStreamSections(t *testing.T) {
	const base = `#@wt:Kind = xray
outbounds:
  - protocol: socks
    settings: {address: proxy.example, port: 1080}
    streamSettings:`
	for _, section := range []string{" null", "\n      wsSettings:", "\n      tlsSettings: null"} {
		p, err := Parse("Example", base+section+" # keep note\n")
		if err != nil {
			t.Fatal(err)
		}
		p.Fields["Network"], p.Fields["Path"] = "ws", "/new"
		p.Fields["Security"], p.Fields["ServerName"] = "tls", "front.example"
		q, err := Render(p)
		if err != nil || q.Fields["Path"] != "/new" || q.Fields["ServerName"] != "front.example" || !strings.Contains(q.Source, "# keep note") {
			t.Fatal("empty section could not be edited without losing the note", err)
		}
	}
	for _, section := range []string{" data", " [one, two]"} {
		p, err := Parse("Example", base+section+"\n")
		if err != nil {
			t.Fatal("expected an editable text document", err)
		}
		p.Fields["Network"] = "ws"
		if _, err := Render(p); err == nil {
			t.Fatal("overwrote a populated non-object stream section")
		}
	}
}

func TestProtocolSettingsUseOnlyEffectiveKeys(t *testing.T) {
	const source = `outbounds:
  - protocol: vmess
    settings:
      address: proxy.example
      port: 443
      id: 11111111-1111-4111-8111-111111111111
      security: auto
      encryption: unrelated
`
	p, err := Parse("Example", source)
	if err != nil || p.Fields["Encryption"] != "auto" {
		t.Fatal("VMess form displayed the wrong setting", err)
	}
	p.Fields["Encryption"] = ""
	q, err := Render(p)
	if err != nil || q.Fields["Encryption"] != "" || !strings.Contains(q.Source, "encryption: unrelated") || strings.Contains(q.Source, "security:") {
		t.Fatal("cleared VMess field was restored from a different setting", err)
	}
	if _, err := core.LoadConfig("json", strings.NewReader(q.Native)); err != nil {
		t.Fatal("Xray rejected the updated VMess profile", err)
	}
	p, err = Parse("Example", strings.Replace(source, "protocol: vmess", "protocol: vless", 1))
	if err != nil || p.Fields["Encryption"] != "unrelated" {
		t.Fatal("VLESS must read the encryption key", err)
	}
}

func TestVMessAlterIDCorrection(t *testing.T) {
	const source = `outbounds:
  - protocol: vmess
    settings:
      address: proxy.example
      port: 443
      id: 11111111-1111-4111-8111-111111111111
      security: auto
      alterId: 1 # operator note
`
	for _, replacement := range []string{"", "0"} {
		p, err := ParseNew("Example", source)
		if err != nil || p.Native != "" {
			t.Fatal("nonzero AlterID must block activation", err)
		}
		p.Fields["AlterID"] = replacement
		q, err := Render(p)
		if err != nil || q.Native == "" || q.Fields["AlterID"] != replacement || !strings.Contains(q.Source, "# operator note") {
			t.Fatal("form correction lost the note or retained the unsupported value", err)
		}
		if _, err := core.LoadConfig("json", strings.NewReader(q.Native)); err != nil {
			t.Fatal("Xray rejected corrected VMess data")
		}
	}
}

func TestProxyDirectives(t *testing.T) {
	const base = "outbounds:\n  - protocol: socks\n    settings: {address: proxy.example, port: 1080}\n"
	for _, source := range []string{base, wgFixture(), strings.Replace(wgFixture(), "[Interface]", "[Interface]\nJc = 3", 1),
		`{"outbounds":[{"protocol":"socks","settings":{"address":"proxy.example","port":1080}}]}`} {
		p, err := Parse("Test", source)
		if err != nil || p.Options.OnFailure != "inherit" || p.Native == "" {
			t.Fatal("missing failure mode", err)
		}
	}
	const line = "#@wt:OnFailure = block\n"
	for _, source := range []string{line + base, base + line, strings.ReplaceAll(base+line, "\n", "\r\n")} {
		p, err := Parse("Test", source)
		if err != nil || p.Options.OnFailure != "block" {
			t.Fatal("comment not applied", err)
		}
	}
	for _, source := range []string{line + line + base, "#@wt:OnFailure = invalid\n" + base, "#@wt:LocalRules\n" + base} {
		if _, err := Parse("Test", source); err == nil {
			t.Fatal("invalid directive accepted")
		}
	}
	source := base + "    note: |\n      #@wt:OnFailure = block\n      #@wt:PreUp = synthetic\n"
	p, err := Parse("Test", source)
	if err != nil || p.Options.OnFailure != "inherit" || p.Fields["PreUp"] != "" {
		t.Fatal("scalar treated as configuration", err)
	}
	p, err = Parse("Test", "#@wt:FutureSetting = keep\n"+base)
	if err != nil || p.Native != "" {
		t.Fatal("unknown directive accepted", err)
	}
	p.Fields["Port"] = "1081"
	q, err := Render(p)
	if err != nil || q.Native != "" || !strings.Contains(q.Source, "#@wt:FutureSetting = keep") {
		t.Fatal("unknown directive lost", err)
	}
}

func TestProxyCommentsAfterFlowOpeners(t *testing.T) {
	const source = "outbounds: [ #@wt:OnFailure = block\n" +
		"  # intro\n" +
		"  {protocol: socks, tag: 'Пример [ #@wt:LocalRules = false', settings: {  #@wt:AllowedApps = demo.exe\n" +
		"    address: proxy.example, port: 1080}, streamSettings: { #@wt:BypassLanTraffic = true\n  }}] #@wt:DNS = 192.0.2.53\n"
	check := func(p model.Profile, err error) model.Profile {
		t.Helper()
		if err != nil || p.Native == "" || p.Options.OnFailure != "block" || p.Fields["DNS"] != "192.0.2.53" ||
			!reflect.DeepEqual(p.Options.Rules.Apps, []string{"demo.exe"}) || p.Options.BypassLAN != "on" || !p.Options.Local {
			t.Fatal("lost a flow comment or interpreted a scalar as a directive", err)
		}
		for _, note := range []string{"#@wt:OnFailure", "#@wt:AllowedApps", "#@wt:BypassLanTraffic", "# intro"} {
			if strings.Count(p.Source, note) != 1 {
				t.Errorf("missing or duplicate comment %s", note)
			}
		}
		return p
	}
	for _, newline := range []string{"\n", "\r\n"} {
		p := check(ParseNew("Test", strings.ReplaceAll(source, "\n", newline)))
		p = check(Parse(p.Name, p.Source))
		p.Fields["Port"] = "1081"
		p = check(Render(p))
		check(Parse(p.Name, p.Source))
	}
}

func TestProxyCommentRoundTrip(t *testing.T) {
	p := newProfile("Test")
	p.Kind = "xray"
	p.Fields = map[string]string{"Protocol": "socks", "Server": "proxy.example", "Port": "1080", "DNS": "192.0.2.53",
		"PreUp": "echo 'a#b' = synthetic", "ScriptExecTimeout": "15"}
	p.Options.Rules = model.Rules{Apps: []string{`C:\Example, Inc\demo.exe`, "two.exe"}, ExcludeApps: []string{"skip.exe"},
		Nets: []string{"192.0.2.0/24", "2001:db8::/32"}, ExcludeNets: []string{"192.0.2.1/32"}}
	q, err := Render(p)
	if err != nil || q.Kind != "xray" || q.Native == "" || !reflect.DeepEqual(p.Options, q.Options) || q.Fields["PreUp"] != p.Fields["PreUp"] ||
		q.Fields["DNS"] != p.Fields["DNS"] || strings.Contains(q.Native, "synthetic") || strings.Contains(q.Source, "OnFailure") {
		t.Fatal("proxy comment round trip", err)
	}
	q.Fields["Server"] = "other.example"
	q, err = Render(q)
	if err != nil || q.Kind != "xray" || strings.Count(q.Source, "#@wt:AllowedApps") != 1 || !reflect.DeepEqual(p.Options, q.Options) {
		t.Fatal("proxy comment edit", err)
	}
	q.Fields["PreUp"] = "synthetic\n#@wt:OnFailure = block"
	if _, err := Render(q); err == nil {
		t.Fatal("multiline directive accepted")
	}
}

func TestNewFormAllProtocols(t *testing.T) {
	for _, protocol := range []string{"vless", "vmess", "trojan", "shadowsocks", "socks"} {
		p := model.Profile{Name: "Example", Kind: "xray", Options: model.DefaultOptions(), Fields: map[string]string{
			"Protocol": protocol, "Server": "proxy.example", "Port": "443",
		}}
		switch protocol {
		case "vless", "vmess":
			p.Fields["UUID"] = "11111111-1111-4111-8111-111111111111"
		case "trojan":
			p.Fields["Password"] = "synthetic"
		case "shadowsocks":
			p.Fields["Password"], p.Fields["Method"] = "synthetic", "aes-128-gcm"
		case "socks":
			p.Fields["Username"], p.Fields["Password"] = "test", "synthetic"
		}
		q, err := Render(p)
		if err != nil || q.Native == "" {
			t.Fatalf("%s form: %v", protocol, err)
		}
		if _, err := core.LoadConfig("json", strings.NewReader(q.Native)); err != nil {
			t.Fatalf("%s Xray config: %v", protocol, err)
		}
	}
}
