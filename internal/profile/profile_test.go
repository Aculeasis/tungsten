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

func testKey(b byte) string {
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = b
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func wgFixture() string {
	return "[Interface]\nPrivateKey = " + testKey(1) + "\nAddress = 192.0.2.3/32\n" +
		"# keep this comment\n#@ws:BypassLanTraffic = true\n" +
		"PreUp = echo DO_NOT_EXECUTE\n#@ws:ScriptExecTimeout = 12\n" +
		"[Peer]\nPublicKey = " + testKey(2) + "\nEndpoint = vpn.example:51820\n" +
		"AllowedIPs = 192.0.2.0/24\n#@ws:AllowedApps = demo.exe\n"
}

func TestWGImportAndEdit(t *testing.T) {
	source := wgFixture()
	p, err := Parse("Test", source)
	if err != nil {
		t.Fatal(err)
	}
	if p.Kind != "wg" || p.Native == "" || p.Source != source || p.Options.BypassLAN != "on" ||
		!reflect.DeepEqual(p.Options.Rules.Apps, []string{"demo.exe"}) ||
		!reflect.DeepEqual(p.Options.Rules.Nets, []string{"192.0.2.0/24"}) ||
		p.Fields["PreUp"] != "echo DO_NOT_EXECUTE" || p.Fields["ScriptExecTimeout"] != "12" {
		t.Fatal("incorrect imported profile")
	}
	for _, s := range []string{"PreUp", "DO_NOT_EXECUTE", "ScriptExecTimeout", "BypassLanTraffic", "AllowedApps", "#@"} {
		if strings.Contains(p.Native, s) {
			t.Fatalf("client directive %s reached the engine", s)
		}
	}
	p.ID, p.FallbackID = "test-id", "test-target"
	if unchanged, err := Render(p); err != nil || unchanged.FallbackID != p.FallbackID || unchanged.Source != source {
		t.Fatal("index-only edit changed source or lost fallback", err)
	}
	p.Options.Rules.Apps = []string{"other.exe", "third.exe"}
	p.Options.OnFailure = "block"
	updated, err := Render(p)
	if err != nil {
		t.Fatal(err)
	}
	if updated.ID != p.ID || updated.FallbackID != p.FallbackID || strings.Contains(updated.Source, p.FallbackID) ||
		updated.Options.OnFailure != "block" ||
		!reflect.DeepEqual(updated.Options.Rules.Apps, p.Options.Rules.Apps) ||
		!strings.Contains(updated.Source, "# keep this comment") ||
		!strings.Contains(updated.Source, "#@wt:AllowedApps = other.exe, third.exe") ||
		!strings.Contains(updated.Source, "PreUp = echo DO_NOT_EXECUTE") {
		t.Fatal("form edit did not preserve or update the document")
	}
}

func TestNewWGWithOnlyApps(t *testing.T) {
	p := model.Profile{ID: "test", Name: "Test", Kind: "wg", Options: model.DefaultOptions(), Fields: map[string]string{
		"PrivateKey": testKey(1), "PublicKey": testKey(2), "Address": "192.0.2.3/32", "Endpoint": "vpn.example:51820",
	}}
	p.Options.Rules.Apps = []string{"demo.exe"}
	result, err := Render(p)
	if err != nil {
		t.Fatal(err)
	}
	if result.Native == "" || len(result.Options.Rules.Nets) != 2 || result.Options.Rules.Apps[0] != "demo.exe" {
		t.Fatal("new profile must have explicit catch-all peer networks")
	}
	if _, err := Parse(result.Name, result.Source); err != nil {
		t.Fatal(err)
	}
}

func TestScriptTextIsExactAndNeverNative(t *testing.T) {
	source := strings.Replace(wgFixture(), "PreUp = echo DO_NOT_EXECUTE", "PreUp = echo 'a#b' # note", 1)
	p, err := Parse("Test", source)
	if err != nil {
		t.Fatal(err)
	}
	if p.Fields["PreUp"] != "echo 'a#b' # note" || strings.Contains(p.Native, "a#b") {
		t.Fatal("script text was changed or reached the engine")
	}
	p.Fields["PreUp"] = "echo 'c#d'"
	p, err = Render(p)
	if err != nil || p.Fields["PreUp"] != "echo 'c#d'" || strings.Contains(p.Native, "c#d") {
		t.Fatal("script edit was not preserved", err)
	}
}

func TestUnsupportedRootDoesNotApplySettings(t *testing.T) {
	source := "outbounds:\n  - protocol: socks\n    settings: {address: proxy.example, port: 1080}\ntungsten:\n  options:\n    onFailure: block\n    rules:\n      apps: [demo.exe]\n"
	p, err := Parse("Test", source)
	if err != nil || p.Native != "" || len(p.Warnings) == 0 || p.Source != "#@wt:AllowedIPs = 0.0.0.0/0, ::/0\n"+source || p.Options.OnFailure != "inherit" || len(p.Options.Rules.Apps) != 0 {
		t.Fatal("unsupported root must not configure a profile or allow activation", err)
	}
}

// These are the JSON shapes sent by the form in desktop/web/app.js.
func TestNewFormProfiles(t *testing.T) {
	for _, kind := range []string{"wg", "awg", "xray", "socks5"} {
		t.Run(kind, func(t *testing.T) {
			p := model.Profile{Name: "Example", Kind: kind, Fields: map[string]string{}, Options: model.DefaultOptions()}
			switch kind {
			case "wg", "awg":
				p.Fields = map[string]string{
					"PrivateKey": testKey(1), "PublicKey": testKey(2), "Address": "192.0.2.3/32",
					"Endpoint": "vpn.example:51820", "DNS": "192.0.2.53", "MTU": "1420",
				}
			case "xray":
				p.Fields = map[string]string{"Protocol": "vless", "Port": "443", "Server": "vpn.example", "UUID": "11111111-1111-4111-8111-111111111111"}
			case "socks5":
				p.Fields = map[string]string{"Protocol": "socks", "Port": "1080", "Server": "proxy.example", "Username": "example", "Password": "synthetic"}
			}
			p.Options.Rules.Apps = []string{"example.exe"}
			p.Options.Local = false
			p.Options.BypassLAN = "on"
			p.Options.OnFailure = "direct"
			q, err := Render(p)
			if err != nil {
				t.Fatal(err)
			}
			if q.Kind != kind || q.Native == "" || q.Options.Local || q.Options.BypassLAN != "on" ||
				q.Options.OnFailure != "direct" || !reflect.DeepEqual(q.Options.Rules.Apps, p.Options.Rules.Apps) {
				t.Fatal("form values did not survive rendering")
			}
			if !reflect.DeepEqual(q.Options.Rules.Nets, []string{"0.0.0.0/0", "::/0"}) ||
				strings.Count(q.Source, "AllowedIPs = 0.0.0.0/0, ::/0") != 1 {
				t.Fatal("new form does not cover both address families explicitly")
			}
			empty := q
			empty.Options.Rules.Nets = nil
			if _, err := Render(empty); err == nil || model.UserMessage(err).Code != "networksRequired" {
				t.Fatal("removed networks accepted in form", err)
			}
			for line := range strings.SplitSeq(q.Source, "\n") {
				if strings.Contains(line, "AllowedIPs = ") {
					for _, replacement := range []string{"", strings.TrimSuffix(line, "0.0.0.0/0, ::/0")} {
						if _, err := ParseEdit(p.Name, strings.Replace(q.Source, line, replacement, 1)); err == nil || model.UserMessage(err).Code != "networksRequired" {
							t.Fatal("removed networks accepted in text mode", err)
						}
					}
				}
			}
			for _, line := range []string{"#@wt:OnFailure = direct", "#@wt:LocalRules = false", "#@wt:BypassLanTraffic = true", "#@wt:AllowedApps = example.exe"} {
				if strings.Count(q.Source, line) != 1 || strings.Contains(q.Native, wtPrefix) || strings.Contains(q.Source, "tungsten:") {
					t.Fatal("wrong client directive", line)
				}
			}
			r, err := Parse(q.Name, q.Source)
			if err != nil || r.Kind != kind || !reflect.DeepEqual(r.Options, q.Options) {
				t.Fatal("text round trip failed", err)
			}
			if kind == "xray" || kind == "socks5" {
				if _, err := core.LoadConfig("json", strings.NewReader(q.Native)); err != nil {
					t.Fatal("Xray rejected form output", err)
				}
			}
			q.Options.OnFailure = "block"
			q, err = Render(q)
			if err != nil || q.Options.OnFailure != "block" || strings.Count(q.Source, "#@wt:OnFailure = block") != 1 {
				t.Fatal("failed to enable Kill Switch", err)
			}
			legacy := strings.Replace(q.Source, "OnFailure = block", "OnFailure = fallback", 1)
			for _, parse := range []func(string, string) (model.Profile, error){Parse, ParseNew, ParseEdit} {
				migrated, err := parse(q.Name, legacy)
				if err != nil || migrated.Options.OnFailure != "block" || migrated.Source != q.Source {
					t.Fatal("legacy outage mode did not migrate to Kill Switch", err)
				}
			}
			q.Options.OnFailure = "fallback"
			if _, err := Render(q); err == nil {
				t.Fatal("form accepted a removed outage mode")
			}
			q.Options.OnFailure = "direct"
			q, err = Render(q)
			if err != nil || q.Options.OnFailure != "direct" || !strings.Contains(q.Source, "#@wt:OnFailure = direct") {
				t.Fatal("failed to persist explicit direct", err)
			}
			q.Options.OnFailure = "inherit"
			q, err = Render(q)
			if err != nil || q.Options.OnFailure != "inherit" || strings.Contains(q.Source, "OnFailure") {
				t.Fatal("failed to restore inheritance", err)
			}
		})
	}
}

func TestProxyDestinationDefaults(t *testing.T) {
	const body = "# keep\r\n#@wt:AllowedApps = demo.exe\r\n#@wt:DisallowedIPs = 192.0.2.1\r\noutbounds:\r\n  - protocol: socks\r\n    settings: {address: proxy.example, port: 1080}\r\n"
	for _, kind := range []string{"socks5", "xray"} {
		for _, directive := range []string{"", "#@wt:AllowedIPs = \r\n", "#@wt:AllowedIPs = 2001:db8::/32\r\n"} {
			source := "#@wt:Kind = " + kind + "\r\n" + directive + body
			p, err := Parse("Example", source)
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"0.0.0.0/0", "::/0"}
			if strings.Contains(directive, "2001:") {
				want = []string{"2001:db8::/32"}
				if p.Source != source {
					t.Fatal("changed a restricted profile")
				}
			} else if directive == "" && p.Source != "#@wt:AllowedIPs = 0.0.0.0/0, ::/0\r\n"+source {
				t.Fatal("unexpected changes to original YAML")
			}
			if !reflect.DeepEqual(p.Options.Rules.Nets, want) || p.Fields["DNS"] != "" || p.Kind != kind ||
				!reflect.DeepEqual(p.Options.Rules.Apps, []string{"demo.exe"}) || !reflect.DeepEqual(p.Options.Rules.ExcludeNets, []string{"192.0.2.1"}) ||
				!strings.Contains(p.Source, "# keep") || strings.Count(p.Source, "AllowedIPs") != 1 || strings.Contains(p.Native, "AllowedIPs") {
				t.Fatal("migration lost options, changed DNS or duplicated a directive")
			}
			q, err := ParseEdit(p.Name, p.Source)
			if err != nil || q.Source != p.Source || q.Native != p.Native || !reflect.DeepEqual(q.Options, p.Options) {
				t.Fatal("migrated document did not round-trip", err)
			}
		}
	}
	for _, source := range []string{body, `{"outbounds":[{"protocol":"socks","settings":{"address":"proxy.example","port":1080}}]}`,
		"trojan://synthetic@proxy.example:443"} {
		p, err := ParseNew("Example", source)
		if err != nil || !reflect.DeepEqual(p.Options.Rules.Nets, model.DefaultRules().Nets) ||
			strings.Count(p.Source, "#@wt:AllowedIPs = 0.0.0.0/0, ::/0") != 1 {
			t.Fatal("missing proxy import defaults", err)
		}
	}
	large := body + "#" + strings.Repeat("x", maxSource-len(body)-1)
	if p, err := Parse("Example", large); err != nil || p.Source != large || !reflect.DeepEqual(p.Options.Rules.Nets, model.DefaultRules().Nets) {
		t.Fatal("a full legacy document became unreadable", err)
	}
}

func TestMigrateFullProxyDocument(t *testing.T) {
	const oldMode = "#@wt:OnFailure = fallback\n"
	const body = "outbounds: [{protocol: socks, settings: {address: proxy.example, port: 1080}}]\n"
	for _, key := range []string{"OnFailure", "onfailure", "OnFaİlure"} {
		note := "note: |\n  " + oldMode
		prefix := note + "#@wt:" + key + " = "
		suffix := "\n" + body + "#"
		suffix += strings.Repeat("x", maxSource-len(prefix)-len("fallback")-len(suffix))
		src := prefix + "fallback" + suffix
		want := prefix + "block" + suffix
		if p, err := Parse("Example", src); err != nil || p.Options.OnFailure != "block" || p.Source != want {
			t.Fatal("full legacy document did not migrate only the outage directive", err)
		}
	}
}

func TestEmptyProxyDirectivePreservesOtherComments(t *testing.T) {
	const header = "#@wt:LocalRules = true\n#@wt:DNS =\n#@wt:AllowedApps = [\"Demo\\u2028App.exe\"]\n"
	const body = "outbounds:\n  - protocol: socks\n    settings: {address: proxy.example, port: 1080} # keep\n"
	for _, text := range []string{"", "    tag: |\n      #@wt:AllowedIPs =\n"} {
		src := header + "#@wt:AllowedIPs =\n" + body + text
		p, err := Parse("Old", src)
		if err != nil || text == "" && !strings.HasPrefix(p.Source, header) || !strings.Contains(p.Source, "# keep") ||
			!strings.Contains(p.Source, "#@wt:LocalRules = true") || !strings.Contains(p.Source, "#@wt:DNS =") ||
			!reflect.DeepEqual(p.Options.Rules.Apps, []string{"Demo\u2028App.exe"}) || !reflect.DeepEqual(p.Options.Rules.Nets, model.DefaultRules().Nets) {
			t.Fatal("migration lost explicit options or modified a quoted value", err)
		}
		q, err := ParseEdit("Old", p.Source)
		if err != nil || p.Native != q.Native || !reflect.DeepEqual(p.Options, q.Options) {
			t.Fatal("migration changed scalar contents", err)
		}
		imported, err := ParseNew("File", src)
		if err != nil || imported.Fields["DNS"] != DefaultProxyDNS || !reflect.DeepEqual(imported.Options, p.Options) {
			t.Fatal("old standalone export was not imported", err)
		}
	}
}

func TestMissingWGPeerRoutesNeverBecomeDefaults(t *testing.T) {
	for _, src := range []string{
		strings.Replace(wgFixture(), "AllowedIPs = 192.0.2.0/24", "", 1),
		wgFixture() + "[Peer]\nPublicKey = " + testKey(3) + "\nEndpoint = vpn.example:51821\n",
	} {
		p, err := Parse("Old", src)
		if err != nil || p.Native != "" || p.Source != src || strings.Contains(p.Source, "0.0.0.0/0") {
			t.Fatal("incomplete stored WG document must stay available for repair", err)
		}
		for _, parse := range []func(string, string) (model.Profile, error){ParseNew, ParseEdit} {
			if _, err := parse("Example", src); err == nil || model.UserMessage(err).Code != "networksRequired" {
				t.Fatal("missing route for peer accepted", err)
			}
		}
	}
}

func TestImportedLinksFormEdit(t *testing.T) {
	vmess := base64.StdEncoding.EncodeToString([]byte(`{"v":"2","ps":"Example","add":"vpn.example","port":"443","id":"11111111-1111-4111-8111-111111111111","aid":"0","scy":"auto","net":"tcp"}`))
	for _, link := range []string{
		"vless://11111111-1111-4111-8111-111111111111@vpn.example:443?security=tls&sni=front.example",
		"trojan://synthetic@vpn.example:443?security=tls",
		"ss://aes-128-gcm:synthetic@vpn.example:8388",
		"vmess://" + vmess,
	} {
		p, err := Parse("Example", link)
		if err != nil {
			t.Fatal(err)
		}
		p.Fields["Server"] = "other.example"
		p.Options.Local = false
		p.Options.Rules.Apps = []string{"example.exe"}
		q, err := Render(p)
		if err != nil || q.Fields["Server"] != "other.example" || q.Options.Local ||
			!reflect.DeepEqual(q.Options.Rules.Apps, p.Options.Rules.Apps) {
			t.Fatal("imported link edit failed", err)
		}
		if _, err := core.LoadConfig("json", strings.NewReader(q.Native)); err != nil {
			t.Fatal("Xray rejected edited outbound", err)
		}
	}
}

func TestFormRulesAreOneCompleteSet(t *testing.T) {
	for _, source := range []string{wgFixture(), "outbounds:\n  - protocol: socks\n    settings: {address: proxy.example, port: 1080}\n"} {
		p, err := Parse("Example", source)
		if err != nil {
			t.Fatal(err)
		}
		p.Options.Rules = model.Rules{
			Apps: []string{"example.exe"}, ExcludeApps: []string{"other.exe"},
			Nets: []string{"192.0.2.0/24"}, ExcludeNets: []string{"192.0.2.1/32"},
		}
		p.Options.Local = false
		q, err := Render(p)
		if err != nil || q.Options.Local || !reflect.DeepEqual(q.Options.Rules, p.Options.Rules) {
			t.Fatal("disabled local rules were lost", err)
		}
		q.Options.Local = true
		r, err := Render(q)
		if err != nil || !r.Options.Local || !reflect.DeepEqual(r.Options.Rules, p.Options.Rules) {
			t.Fatal("re-enabled local rules were lost", err)
		}
	}
}

func TestFormRejectsIgnoredCredentials(t *testing.T) {
	p := model.Profile{Name: "Example", Kind: "xray", Options: model.DefaultOptions(), Fields: map[string]string{
		"Protocol": "shadowsocks", "Server": "proxy.example", "Port": "8388",
		"Method": "aes-128-gcm", "Password": "synthetic", "Username": "ignored",
	}}
	if _, err := Render(p); err == nil {
		t.Fatal("protocol-inapplicable field was silently ignored")
	}
}

func TestAWG31AndUnsupportedFormFields(t *testing.T) {
	source := strings.Replace(wgFixture(), "# keep this comment", "Jc = 4\nJmin = 40\nJmax = 80\nS1 = 10\nS2 = 20\nS3 = 30\nS4 = 40\nH1 = 1\nH2 = 2\nH3 = 3\nH4 = 4\nRandomTrailers = true\nContentPaddingAddition = 10-20\n# keep this comment", 1)
	p, err := Parse("Example", source)
	if err != nil || p.Kind != "awg" || p.Native == "" {
		t.Fatal("AWG import", err)
	}
	p.Fields["H4"] = "5"
	p.Fields["Socks5Proxy"] = "proxy.example:1080"
	p.Fields["Socks5ProxyUsername"] = "example"
	p.Fields["Socks5ProxyPassword"] = "synthetic"
	p.Fields["Socks5ProxyAllTraffic"] = "true"
	q, err := Render(p)
	if err != nil || q.Fields["H4"] != "5" || q.Fields["Socks5Proxy"] != "proxy.example:1080" || q.Native != "" {
		t.Fatal("unsupported proxy must be editable and block activation", err)
	}
	q.Fields["Socks5Proxy"] = ""
	q, err = Render(q)
	if err != nil || q.Native == "" || strings.Contains(q.Native, "synthetic") {
		t.Fatal("inactive proxy must not reach engine", err)
	}
}

func TestUnsupportedWGIsNeverActivated(t *testing.T) {
	cases := []struct {
		field   string
		blocked bool
	}{
		{"#@ws:VirtualAdapterMode = false", false},
		{"#@ws:Jd = 0", false},
		{"#@ws:VirtualAdapterMode = true", true},
		{"#@ws:Socks5Proxy = proxy.example:1080", true},
		{"#@ws:Id = masking.example", true},
		{"FutureField = 123", true},
		{"#@wt:FutureSetting = 123", true},
	}
	for _, tc := range cases {
		t.Run(tc.field[:strings.Index(tc.field, " ")], func(t *testing.T) {
			source := strings.Replace(wgFixture(), "# keep this comment", tc.field+"\n# keep this comment", 1)
			p, err := Parse("Test", source)
			if err != nil {
				t.Fatal(err)
			}
			if (p.Native == "") != tc.blocked {
				t.Fatal("incorrect activation decision")
			}
			if tc.blocked && len(p.Warnings) == 0 {
				t.Fatal("missing warning")
			}
			if p.Source != source {
				t.Fatal("source changed")
			}
		})
	}
}

func TestMultiplePeers(t *testing.T) {
	source := wgFixture() + "[Peer]\nPublicKey = " + testKey(3) + "\nAllowedIPs = 198.51.100.0/24\n"
	p, err := Parse("Test", source)
	if err != nil {
		t.Fatal(err)
	}
	if p.Native != "" {
		t.Fatal("peer-specific app rules must block activation")
	}
	p.Options.OnFailure = "block"
	if _, err := Render(p); err == nil {
		t.Fatal("form must not edit multiple peers")
	}
	source = strings.Replace(source, "#@ws:AllowedApps = demo.exe\n", "", 1)
	p, err = Parse("Test", source)
	if err != nil || p.Native == "" || strings.Count(p.Native, "[Peer]") != 2 {
		t.Fatal("multiple peers were not retained")
	}
}

func TestYAMLSourceAndNative(t *testing.T) {
	source := `# preserve this comment
#@wt:Kind = socks5
#@wt:DNS = 192.0.2.53
#@wt:PreUp = echo DO_NOT_EXECUTE
outbounds:
  - protocol: socks
    settings:
      address: proxy.example
      port: 1080
      user: user
      pass: password
      futureOption: keep-me
`
	p, err := Parse("Test", source)
	if err != nil {
		t.Fatal(err)
	}
	if p.Kind != "socks5" || p.Fields["Password"] != "password" || p.Fields["DNS"] != "192.0.2.53" ||
		p.Fields["PreUp"] != "echo DO_NOT_EXECUTE" || p.Native == "" {
		t.Fatal("incorrect YAML import")
	}
	if strings.Contains(p.Native, "DO_NOT_EXECUTE") || strings.Contains(p.Native, "tungsten") {
		t.Fatal("client metadata leaked to engine")
	}
	p.Fields["Server"] = "other.example"
	updated, err := Render(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(updated.Source, "# preserve this comment") || !strings.Contains(updated.Source, "futureOption: keep-me") ||
		updated.Fields["Server"] != "other.example" || updated.Fields["Password"] != "password" {
		t.Fatal("YAML edit lost data")
	}
	var native map[string]any
	if err := json.Unmarshal([]byte(updated.Native), &native); err != nil {
		t.Fatal(err)
	}
}

func TestXrayRootSectionsAndJSON(t *testing.T) {
	for _, tc := range []struct {
		root    string
		blocked bool
	}{
		{`"inbounds":[{"protocol":"socks","listen":"127.0.0.1","port":1080}]`, false},
		{`"inbounds":[{"protocol":"tun","listen":"127.0.0.1"}]`, true},
		{`"routing":{"rules":[]}`, true},
		{`"dns":{"servers":["192.0.2.53"]}`, true},
	} {
		source := `{"outbounds":[{"protocol":"socks","settings":{"address":"proxy.example","port":1080}},{"protocol":"freedom","tag":"direct"}],` + tc.root + `}`
		p, err := Parse("Test", source)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(strings.TrimSpace(p.Source), "{") {
			t.Fatal("JSON was not converted to YAML")
		}
		if (p.Native == "") != tc.blocked || len(p.Warnings) == 0 {
			t.Fatal("incorrect root section handling")
		}
		if !strings.Contains(p.Source, "freedom") {
			t.Fatal("secondary outbound lost")
		}
	}
}

func TestLinks(t *testing.T) {
	vmess := base64.StdEncoding.EncodeToString([]byte(`{"v":"2","ps":"Example","add":"vpn.example","port":"443","id":"11111111-1111-4111-8111-111111111111","aid":"0","scy":"auto","net":"ws","host":"front.example","path":"/ws","tls":"tls","sni":"vpn.example"}`))
	ss := base64.RawURLEncoding.EncodeToString([]byte("aes-128-gcm:example-password"))
	cases := []struct {
		link, protocol string
		blocked        bool
	}{
		{"vless://11111111-1111-4111-8111-111111111111@vpn.example:443?security=reality&sni=front.example&fp=chrome&pbk=" + base64.RawURLEncoding.EncodeToString(make([]byte, 32)) + "&sid=aabb&type=grpc&serviceName=test#Example", "vless", false},
		{"vmess://" + vmess, "vmess", false},
		{"trojan://example-password@vpn.example:443?security=tls&sni=front.example", "trojan", false},
		{"ss://" + ss + "@vpn.example:8388", "shadowsocks", false},
		{"ss://aes-128-gcm:example-password@vpn.example:8388", "shadowsocks", false},
		{"vless://11111111-1111-4111-8111-111111111111@vpn.example:443?unknown=secret", "vless", true},
	}
	for _, tc := range cases {
		p, err := Parse("", tc.link)
		if err != nil {
			t.Fatal(err)
		}
		if p.Fields["Protocol"] != tc.protocol || (p.Native == "") != tc.blocked {
			t.Fatal("incorrect link import")
		}
		if strings.Contains(p.Source, "://") {
			t.Fatal("raw share link should be converted to YAML")
		}
		if p.Options.OnFailure != "inherit" || strings.Contains(p.Source, "tungsten:") || strings.Contains(p.Source, "OnFailure") {
			t.Fatal("links must use comment directives and default to direct")
		}
		if !tc.blocked {
			if _, err := core.LoadConfig("json", strings.NewReader(p.Native)); err != nil {
				t.Fatalf("pinned Xray rejected the synthetic %s outbound: %v", tc.protocol, err)
			}
		}
	}
}

func TestInvalidInputDoesNotExposeSecrets(t *testing.T) {
	for _, source := range []string{
		"[Interface]\nPrivateKey = SECRET_TEST_VALUE\n",
		"vless://SECRET_TEST_VALUE@invalid",
		"outbounds: [SECRET_TEST_VALUE",
		"outbounds: &anchor []\ntungsten: *anchor",
		"outbounds: []\noutbounds: []",
	} {
		_, err := Parse("Test", source)
		if err == nil || strings.Contains(err.Error(), "SECRET_TEST_VALUE") {
			t.Fatal("invalid input should fail without exposing secrets")
		}
	}
}

func TestProfileWarningsIdentifyLocationsWithoutQuotingInput(t *testing.T) {
	for _, tc := range []struct {
		source string
		want   []*model.UserError
	}{
		{strings.Replace(wgFixture(), "# keep this comment", "UnknownWG = synthetic", 1),
			[]*model.UserError{model.Problem("profileUnsupportedField", "Interface", "4")}},
		{"#@wt:UnknownOption = synthetic\nUnknownRoot: synthetic\noutbounds: [{protocol: socks}]\n",
			[]*model.UserError{model.Problem("profileUnknownDirective", "1"), model.Problem("profileUnknownSection", "2")}},
	} {
		p, err := Parse("Test", tc.source)
		if err != nil || p.Native != "" || !reflect.DeepEqual(p.Warnings, tc.want) {
			t.Fatal("expected only warning codes and safe location arguments")
		}
	}
}
