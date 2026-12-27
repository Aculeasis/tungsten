package storage

import (
	"encoding/base64"
	"path"
	"reflect"
	"strings"
	"testing"

	"tungsten/internal/model"
	"tungsten/internal/profile"
)

func TestPortableProfileRoundTrip(t *testing.T) {
	key := func(b byte) string {
		return base64.StdEncoding.EncodeToString([]byte(strings.Repeat(string([]byte{b}), 32)))
	}
	reality := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	sources := []struct{ name, source string }{
		{"Wire", "[Interface]\nPrivateKey = " + key(1) + "\nAddress = 192.0.2.3/32\n#@ws:BypassLanTraffic = true\nPreUp = echo synthetic\n[Peer]\nPublicKey = " + key(2) + "\nEndpoint = vpn.example:51820\nAllowedIPs = 0.0.0.0/0, ::/0\n#@ws:AllowedApps = demo.exe\n"},
		{"Amnezia", "[Interface]\nPrivateKey = " + key(1) + "\nJc = 4\nJmin = 40\nJmax = 80\nS3 = 30\nS4 = 40\nH1 = 1\nH2 = 2\nH3 = 3\nH4 = 4\nRandomTrailers = true\nContentPaddingAddition = 10-20\n[Peer]\nPublicKey = " + key(2) + "\nEndpoint = vpn.example:51820\nAllowedIPs = 0.0.0.0/0\n"},
		{"Reality", "vless://11111111-1111-4111-8111-111111111111@vpn.example:443?type=tcp&headerType=none&security=reality&sni=front.example&fp=chrome&pbk=" + reality + "&sid=aabb"},
		{"Proxy", "outbounds:\n  - protocol: socks\n    settings: {address: proxy.example, port: 1080, user: example, pass: synthetic, future: keep}\n#@wt:PostDown = echo synthetic\n"},
	}
	d := Data{Settings: model.DefaultSettings(), Approvals: map[string]string{}}
	for _, s := range sources {
		p, err := profile.ParseNew("Example", s.source)
		if err != nil {
			t.Fatal(s.name, err)
		}
		p.ID = NewID()
		p.Options.Local = false
		p.Options.OnFailure = "block"
		p.Options.Rules.Apps = []string{"demo.exe"}
		if p.Kind == "wg" || p.Kind == "awg" {
			p.Fields["Endpoint"] = "other.example:51820"
		} else {
			p.Fields["Server"] = "other.example"
			p.Fields["DNS"] = ""
		}
		q, err := profile.Render(p)
		if err != nil || q.ID != p.ID || !reflect.DeepEqual(q.Options, p.Options) ||
			q.Fields["Server"] != p.Fields["Server"] || q.Fields["Endpoint"] != p.Fields["Endpoint"] ||
			q.Fields["DNS"] != "" || q.Fields["PreUp"] != p.Fields["PreUp"] || q.Fields["PostDown"] != p.Fields["PostDown"] {
			t.Fatal(s.name, "form edit", err)
		}
		d.Profiles = append(d.Profiles, q)
		d.Settings.AutoProfiles = append(d.Settings.AutoProfiles, p.ID)
		d.Approvals[p.ID] = strings.Repeat("a", 64)
	}
	dir := t.TempDir()
	if err := Save(dir, d); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(dir)
	if err != nil || !reflect.DeepEqual(loaded.Profiles, d.Profiles) {
		t.Fatal("profiles changed after saving", err)
	}
	archive, err := Export(loaded)
	if err != nil {
		t.Fatal(err)
	}
	files, settings, err := Unpack(archive)
	if err != nil || settings == nil || len(files) != len(sources) || len(settings.AutoProfiles) != len(sources) {
		t.Fatal("portable archive", err)
	}
	if settings.Encryption || settings.Startup != "off" || settings.Launch || settings.ConnectOnLaunch {
		t.Fatal("unsafe settings restored")
	}
	restored := Data{Settings: *settings, Approvals: map[string]string{}}
	for i, file := range files {
		name := strings.TrimSuffix(path.Base(file.Name), path.Ext(file.Name))
		p, err := profile.Parse(name, string(file.Data))
		if err != nil {
			t.Fatal(name, err)
		}
		original := loaded.Profiles[i]
		if p.Kind != original.Kind || p.Source != original.Source || p.Native != original.Native ||
			!reflect.DeepEqual(p.Fields, original.Fields) || !reflect.DeepEqual(p.Options, original.Options) ||
			settings.AutoProfiles[i] != file.Name || path.Dir(file.Name) != "profiles/"+original.Kind || name != original.Name {
			t.Fatal("portable profile differs", name)
		}
		p.ID = NewID()
		restored.Profiles = append(restored.Profiles, p)
		restored.Settings.AutoProfiles[i] = p.ID
	}
	dir2 := t.TempDir()
	if err := Save(dir2, restored); err != nil {
		t.Fatal(err)
	}
	again, err := Load(dir2)
	if err != nil || len(again.Approvals) != 0 || len(again.Profiles) != len(sources) {
		t.Fatal("restored store", err)
	}
}
