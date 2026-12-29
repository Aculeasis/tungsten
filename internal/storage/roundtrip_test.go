package storage

import (
	"encoding/base64"
	"encoding/json"
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"

	"tungsten/internal/model"
	"tungsten/internal/profile"
)

func TestMigrateSavedNetworksAndOutageMode(t *testing.T) {
	const old = "#@wt:OnFailure = fallback\n#@wt:AllowedApps = demo.exe\noutbounds:\n  - protocol: socks\n    settings: {address: proxy.example, port: 1080}\n"
	for _, encrypted := range []bool{false, true} {
		dir := t.TempDir()
		settings := model.DefaultSettings()
		settings.Global, settings.Encryption = true, encrypted
		settings.OnFailure = "fallback"
		settings.Rules.Apps = []string{"global.exe"}
		settings.Rules.Nets = nil
		r := record{ID: NewID(), Name: "Example", File: "p-" + NewID() + ".yaml"}
		data := []byte(old)
		if encrypted {
			r.File = "p-" + NewID() + ".dapi"
			var err error
			data, err = protect(data)
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := writeNew(dir, r.File, data); err != nil {
			t.Fatal(err)
		}
		if err := commitManifest(dir, manifest{Version: 1, Settings: settings, Selected: r.ID, Profiles: []record{r}}); err != nil {
			t.Fatal(err)
		}
		d, err := Load(dir)
		if err != nil || len(d.Profiles) != 1 || d.Selected != r.ID || d.Settings.Encryption != encrypted || !d.Settings.Global ||
			!slices.Equal(d.Settings.Rules.Nets, model.DefaultRules().Nets) || !slices.Equal(d.Settings.Rules.Apps, settings.Rules.Apps) ||
			!slices.Equal(d.Profiles[0].Options.Rules.Nets, model.DefaultRules().Nets) ||
			!slices.Equal(d.Profiles[0].Options.Rules.Apps, []string{"demo.exe"}) || d.Profiles[0].Fields["DNS"] != "" {
			t.Fatal("reading old settings or profile changed routing or identity", err)
		}
		if d.Settings.OnFailure != "block" || d.Profiles[0].Options.OnFailure != "block" || !strings.Contains(d.Profiles[0].Source, "#@wt:OnFailure = block") {
			t.Fatal("old outage settings must block immediately on load")
		}
		backup, err := Export(d)
		if err != nil {
			t.Fatal(err)
		}
		files, exported, err := Unpack(backup)
		if err != nil || exported == nil || exported.OnFailure != "block" || len(files) != 1 || string(files[0].Data) != d.Profiles[0].Source {
			t.Fatal("export did not preserve migrated policy", err)
		}
		if err := Save(dir, d); err != nil {
			t.Fatal(err)
		}
		file := payload(t, dir)
		if file == r.File || strings.HasSuffix(file, ".dapi") != encrypted {
			t.Fatal("defaults did not persist with the original encryption mode")
		}
		again, err := Load(dir)
		if err != nil || !reflect.DeepEqual(d, again) || strings.Count(again.Profiles[0].Source, "#@wt:AllowedIPs = ") != 1 {
			t.Fatal("migration is not stable", err)
		}
		if err := Save(dir, again); err != nil || payload(t, dir) != file {
			t.Fatal("migrated profile rewritten on every save", err)
		}
		metadata, err := readFile(dir, indexName, maxIndexBytes)
		if err != nil || !strings.Contains(string(metadata), `"onFailure":"block"`) {
			t.Fatal("migrated outage mode missing from saved index", err)
		}
		if err != nil || !strings.Contains(string(metadata), `"nets":["0.0.0.0/0","::/0"]`) {
			t.Fatal("global destinations missing from saved index", err)
		}
		settings.Rules.Nets = []string{}
		body, err := json.Marshal(BackupSettings{Version: 1, Settings: &settings})
		if err != nil {
			t.Fatal(err)
		}
		_, restored, err := Unpack(makeZip(t, map[string]string{settingsFile: string(body), "profiles/socks5/Example.yaml": old}))
		if err != nil || restored == nil || restored.OnFailure != "block" || !slices.Equal(restored.Rules.Nets, model.DefaultRules().Nets) || !slices.Equal(restored.Rules.Apps, settings.Rules.Apps) {
			t.Fatal("backup lost global rules", err)
		}
	}
}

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
	files, backup, err := Unpack(archive)
	if err != nil || backup == nil || len(files) != len(sources) || len(backup.AutoProfiles) != len(sources) {
		t.Fatal("portable archive", err)
	}
	settings := backup.Settings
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
