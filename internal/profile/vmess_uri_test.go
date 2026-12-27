package profile

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/xtls/xray-core/core"
)

func TestVMessURIAndLegacySecureDefaults(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	for _, source := range []string{
		"vmess://" + id + "@vpn.example:443?security=tls&type=ws&host=front.example&path=%2Fdemo&encryption=auto",
		"vmess://" + base64.StdEncoding.EncodeToString([]byte(`{"add":"vpn.example","port":"443","id":"`+id+`","net":"ws","host":"front.example","path":"/demo","tls":"tls","scy":"auto","insecure":"0"}`)),
		"vmess://" + base64.StdEncoding.EncodeToString([]byte(`{"add":"vpn.example","port":443,"id":"`+id+`","net":"ws","host":"front.example","path":"/demo","tls":"tls","scy":"auto","insecure":false}`)),
	} {
		p, err := Parse("Synthetic", source)
		if err != nil {
			t.Fatal(err)
		}
		if p.Fields["Protocol"] != "vmess" || p.Fields["UUID"] != id ||
			p.Fields["Host"] != "front.example" || p.Fields["Path"] != "/demo" ||
			p.Native == "" || strings.Contains(p.Source, "#@wt:Unhandled") {
			t.Fatal("VMess settings were not preserved")
		}
		if _, err := core.LoadConfig("json", strings.NewReader(p.Native)); err != nil {
			t.Fatal("Xray rejected VMess configuration", err)
		}
	}
}

func TestVMessInsecureLegacyIsNotSilentlyEnabled(t *testing.T) {
	source := "vmess://" + base64.StdEncoding.EncodeToString([]byte(`{"add":"vpn.example","port":"443","id":"11111111-1111-4111-8111-111111111111","tls":"tls","insecure":"1"}`))
	p, err := Parse("Synthetic", source)
	if err != nil || p.Native != "" || !strings.Contains(p.Source, "#@wt:Unhandled") {
		t.Fatal("insecure TLS request must remain blocked", err)
	}
}
