package service

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"tungsten/internal/model"
	"tungsten/internal/packet"
	"tungsten/internal/storage"
)

func TestMultiPeerReorderedRoutes(t *testing.T) {
	key := func(v byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{v}, 32)) }
	src := "[Interface]\n#@wt:LocalRules = false\nPrivateKey = " + key(1) + "\nAddress = 192.0.2.5/32, 2001:db8::5/128\n" +
		"[Peer]\nPublicKey = " + key(2) + "\nEndpoint = 192.0.2.10:51820\nAllowedIPs = ::/0\n" +
		"[Peer]\nPublicKey = " + key(3) + "\nEndpoint = 192.0.2.11:51820\nAllowedIPs = 0.0.0.0/0\n"
	m := testManager(t, t.TempDir(), false)
	p := must(t, m, model.Request{Method: "save", Mode: "text", Profile: model.Profile{Name: "Routes", Source: src}}).(model.Profile)
	must(t, m, model.Request{Method: "start", ID: p.ID})
	live := m.sessions[p.ID].source
	if live.Native == "" || live.Native != p.Native || !slices.Equal(live.Options.Rules.Nets, []string{"::/0", "0.0.0.0/0"}) ||
		!slices.Equal(m.data.Settings.Rules.Nets, model.DefaultRules().Nets) {
		t.Fatal("startup changed peer assignments or sorted the saved rules in place")
	}
	must(t, m, model.Request{Method: "stop", ID: p.ID})
	for _, nets := range [][]string{{"::/0", "192.0.2.0/24"}, {"::/0", "::/0"}, {"::/0"}} {
		s := m.data.Settings
		s.Global, s.Rules.Nets = true, nets
		must(t, m, model.Request{Method: "settings", Settings: s})
		if _, err := m.Call(model.Request{Method: "start", ID: p.ID}, false); err == nil || model.UserMessage(err).Code != "wgPeerNetworks" || m.capture != nil {
			t.Fatalf("changed multi-peer routes reached capture or wrong error: %v", err)
		}
	}
}

func TestRestoreOldNetworksIncludingIncompletePeer(t *testing.T) {
	const wgPath = "profiles/wg/Incomplete.conf"
	s := model.DefaultSettings()
	s.Rules = model.Rules{Apps: []string{"global.exe"}}
	s.AutoProfiles = []string{wgPath}
	metadata, err := json.Marshal(map[string]any{"version": 1, "settings": s})
	if err != nil {
		t.Fatal(err)
	}
	key := func(b byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, 32)) }
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, doc := range map[string]string{
		"tungsten-settings.json":   string(metadata),
		wgPath:                     "[Interface]\nPrivateKey = " + key(1) + "\nAddress = 192.0.2.3/32\n[Peer]\nPublicKey = " + key(2) + "\nEndpoint = 192.0.2.11:51820\n",
		"profiles/socks5/Old.yaml": "#@wt:AllowedIPs =\n" + profileReq(1).Profile.Source,
		"profiles/xray/Old.yaml":   strings.Replace(profileReq(2).Profile.Source, "Kind = socks5", "Kind = xray", 1),
	} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(doc)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	m := testManager(t, dir, false)
	got := must(t, m, model.Request{Method: "import", Files: []model.ImportFile{{Name: "old.zip", Data: buf.Bytes()}}, Restore: true, Conflict: "keep"}).(model.ImportResult)
	d, err := storage.Load(dir)
	if err != nil || !got.Restored || len(d.Profiles) != 3 || !slices.Equal(d.Settings.Rules.Nets, model.DefaultRules().Nets) ||
		!slices.Equal(d.Settings.Rules.Apps, s.Rules.Apps) {
		t.Fatal("incomplete restoration", err)
	}
	for _, p := range d.Profiles {
		if p.Kind == "wg" {
			if p.Native != "" || len(p.Warnings) == 0 || len(p.Options.Rules.Nets) != 0 || !slices.Equal(d.Settings.AutoProfiles, []string{p.ID}) {
				t.Fatal("damaged peer was lost or assigned default routes")
			}
			if _, err := m.Call(model.Request{Method: "start", ID: p.ID}, false); err == nil || m.capture != nil {
				t.Fatal("damaged peer reached capture")
			}
		} else if !slices.Equal(p.Options.Rules.Nets, model.DefaultRules().Nets) || p.Fields["DNS"] != "" || len(p.Options.Rules.Apps) != 1 {
			t.Fatal("proxy settings lost on restore")
		}
	}
}

func TestNetworkEditsCannotWidenRoutes(t *testing.T) {
	for _, kind := range []string{"socks5", "xray"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			m := testManager(t, dir, false)
			req := profileReq(1)
			req.Profile.Source = strings.Replace(req.Profile.Source, "Kind = socks5", "Kind = "+kind, 1)
			p := must(t, m, req).(model.Profile)
			if !slices.Equal(p.Options.Rules.Nets, model.DefaultRules().Nets) {
				t.Fatal("proxy did not start with explicit networks")
			}
			must(t, m, model.Request{Method: "start", ID: p.ID})
			check := func(app, destination, want string) {
				t.Helper()
				r := m.decide(packet.Flow{PID: 123, App: app, Network: "tcp", Destination: netip.MustParseAddrPort(destination)})
				if r.Block || r.Profile != want {
					t.Fatalf("unexpected route for %s to %s", app, destination)
				}
			}
			check("app1.exe", "[2001:db8::1]:443", p.ID)
			check("app1.exe", "192.0.2.9:443", p.ID)
			check("other.exe", "192.0.2.9:443", "")
			p.Options.Rules.Nets = []string{"192.0.2.0/24"}
			p = must(t, m, model.Request{Method: "save", Profile: p, Mode: "form", Reconnect: true}).(model.Profile)
			active := m.sessions[p.ID]
			reject := func(r model.Request) {
				t.Helper()
				if _, err := m.Call(r, false); err == nil || model.UserMessage(err).Code != "networksRequired" {
					t.Fatalf("%s %s accepted missing networks or returned wrong error: %v", r.Method, r.Mode, err)
				}
			}
			for _, method := range []string{"preview", "save"} {
				for _, source := range []string{
					"trojan://synthetic@proxy.example:443",
					"#@wt:LocalRules = false\n" + strings.Replace(p.Source, "192.0.2.0/24", `[""]`, 1),
					"#@wt:LocalRules = false\n" + strings.Replace(p.Source, "192.0.2.0/24", "bad/network", 1),
				} {
					q := p
					q.Source = source
					if _, err := m.Call(model.Request{Method: method, Profile: q, Mode: "text", Reconnect: true}, false); err == nil {
						t.Fatal("invalid or missing rules accepted in the editor")
					}
				}
				q := p
				q.Options.Rules.Nets = []string{}
				reject(model.Request{Method: method, Profile: q, Mode: "form", Reconnect: true})
				q.Source = strings.Replace(p.Source, "#@wt:AllowedIPs = 192.0.2.0/24\n", "", 1)
				reject(model.Request{Method: method, Profile: q, Mode: "text", Reconnect: true})
				q.ID, q.Revision = "", ""
				reject(model.Request{Method: method, Profile: q, Mode: "text"})
			}
			s := m.data.Settings
			s.Rules.Nets = nil
			for _, global := range []bool{false, true} {
				s.Global = global
				reject(model.Request{Method: "settings", Settings: s})
			}
			d, err := storage.Load(dir)
			if err != nil || len(d.Profiles) != 1 || d.Profiles[0].Source != p.Source || m.sessions[p.ID] != active ||
				!slices.Equal(d.Settings.Rules.Nets, model.DefaultRules().Nets) {
				t.Fatal("rejected edit affected disk or active session", err)
			}
			check("app1.exe", "192.0.2.9:443", p.ID)
			check("other.exe", "192.0.2.9:443", "")
			check("app1.exe", "[2001:db8::1]:443", "")
			check("app1.exe", "198.51.100.1:443", "")
		})
	}
}
