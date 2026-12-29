package service

import (
	"net/netip"
	"strings"
	"testing"

	"tungsten/internal/model"
	"tungsten/internal/packet"
	"tungsten/internal/profile"
)

func TestDNSValidatesMappedAddresses(t *testing.T) {
	for _, ip := range []string{"0.0.0.0", "::", "::ffff:0.0.0.0", "::ffff:0:0", "::ffff:224.0.0.1", "::ffff:192.0.2.53%2"} {
		req := profileReq(1)
		req.Profile.Source = "#@wt:DNS = " + ip + "\n" + req.Profile.Source
		if _, err := parseInput(req.Profile, req.Mode, false); err == nil || model.UserMessage(err).Code != "routeDNS" {
			t.Errorf("invalid resolver %q accepted or wrong error: %v", ip, err)
		}
	}
	m := testManager(t, t.TempDir(), false)
	req := profileReq(1)
	req.Profile.Source = "#@wt:DNS = ::ffff:192.0.2.53\n" + req.Profile.Source
	p := must(t, m, req).(model.Profile)
	must(t, m, model.Request{Method: "start", ID: p.ID})
	query := packet.Flow{App: "app1.exe", Network: "udp", Destination: netip.MustParseAddrPort("192.0.2.1:53")}
	if got := m.decide(query).Destination; got != netip.MustParseAddrPort("192.0.2.53:53") {
		t.Errorf("valid mapped resolver did not reach the IPv4 route: %v", got)
	}
}

func TestDNSOverridesOnlyMatchingAppsAndSharedQueries(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	req := profileReq(1)
	req.Profile.Source = "#@wt:DNS = 192.0.2.53, 2001:db8::53\n" +
		"#@wt:BypassLanTraffic = true\n#@wt:DisallowedIPs = 192.168.0.0/16\n" +
		"#@wt:DisallowedApps = other.exe\n" + req.Profile.Source
	p := must(t, m, req).(model.Profile)
	must(t, m, model.Request{Method: "start", ID: p.ID})
	for _, app := range []string{`C:\Tools\app1.exe`, `C:\Windows\System32\svchost.exe`, ""} {
		for _, network := range []string{"tcp", "udp"} {
			for dest, want := range map[string]string{
				"192.168.1.1:53": "192.0.2.53:53", "[fd00::1]:53": "[2001:db8::53]:53",
			} {
				r := m.decide(packet.Flow{PID: 123, App: app, Network: network, Destination: netip.MustParseAddrPort(dest)})
				if r.Profile != p.ID || r.Block || r.Dial == nil || r.Destination.String() != want {
					t.Errorf("DNS %q %s %s: %+v", app, network, dest, r)
				}
			}
		}
	}
	for _, app := range []string{"other.exe", "outside.exe", `C:\Tools\APP1.EXE`} {
		for _, network := range []string{"tcp", "udp"} {
			for _, dest := range []string{"192.168.1.1:53", "[fd00::1]:53", "203.0.113.53:53"} {
				r := m.decide(packet.Flow{PID: 456, App: app, Network: network, Destination: netip.MustParseAddrPort(dest)})
				if r.Profile != "" || r.Block || r.Dial != nil || r.Destination.IsValid() {
					t.Errorf("outside DNS %q %s %s: %+v", app, network, dest, r)
				}
			}
		}
	}
	for _, tc := range []struct{ app, network, dest, want string }{
		{"app1.exe", "tcp", "198.51.100.1:443", p.ID},
		{"other.exe", "tcp", "198.51.100.1:443", ""},
		{"app1.exe", "tcp", "192.168.1.1:443", ""},
		{"app1.exe", "udp", "224.0.0.251:5353", ""},
		{"app1.exe", "udp", "[ff02::fb]:5353", ""},
	} {
		r := m.decide(packet.Flow{PID: 123, App: tc.app, Network: tc.network, Destination: netip.MustParseAddrPort(tc.dest)})
		if r.Profile != tc.want || r.Block || r.Destination.IsValid() {
			t.Errorf("non-DNS %+v: %+v", tc, r)
		}
	}
}

func TestDNSFollowsAppWhileWindowsUsesSavedOrder(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	enableMultiConnect(t, m)
	first := must(t, m, profileReq(1)).(model.Profile)
	req := profileReq(2)
	req.Profile.Source = "#@wt:DNS = 192.0.2.54\n" + req.Profile.Source
	second := must(t, m, req).(model.Profile)
	query := packet.Flow{App: "svchost.exe", Network: "udp", Destination: netip.MustParseAddrPort("[fd00::1]:53")}
	check := func(id, server string) {
		t.Helper()
		r := m.decide(query)
		if r.Block || r.Profile != id || r.Destination != netip.MustParseAddrPort(server) || r.Dial == nil {
			t.Fatalf("wrong DNS route: %+v", r)
		}
	}
	must(t, m, model.Request{Method: "start", ID: second.ID})
	check(second.ID, "192.0.2.54:53")
	must(t, m, model.Request{Method: "start", ID: first.ID})
	must(t, m, model.Request{Method: "select", ID: second.ID})
	check(first.ID, "1.1.1.1:53")
	a, b := m.sessions[first.ID], m.sessions[second.ID]
	must(t, m, model.Request{Method: "moveProfile", ID: second.ID, BeforeID: first.ID})
	check(second.ID, "192.0.2.54:53")
	if m.sessions[first.ID] != a || m.sessions[second.ID] != b || m.state(false).Selected != second.ID {
		t.Fatal("reordering changed a live session or selection")
	}
	query.App = "app2.exe"
	check(second.ID, "192.0.2.54:53")
	query.App = "app1.exe"
	check(first.ID, "1.1.1.1:53")
	first.Fields["DNS"] = ""
	edit := model.Request{Method: "save", Mode: "form", Profile: first}
	edit.Profile = must(t, m, edit).(model.Profile)
	check(first.ID, "1.1.1.1:53")
	edit.Reconnect = true
	must(t, m, edit)
	if r := m.decide(query); r.Profile != first.ID || r.Destination.IsValid() || r.Block {
		t.Fatal("a profile with empty DNS must not borrow another profile's resolver", r)
	}
	query.App = "svchost.exe"
	check(second.ID, "192.0.2.54:53")
	must(t, m, model.Request{Method: "stop", ID: second.ID})
	if r := m.decide(query); r.Profile != "" || r.Destination.IsValid() || r.Block {
		t.Fatal("stale resolver after disconnect")
	}
	query.App = "app1.exe"
	if r := m.decide(query); r.Profile != first.ID || r.Destination.IsValid() || r.Block {
		t.Fatal("no DNS override should use normal split rules")
	}
}

func TestDefaultDNSImportSaveAndRestore(t *testing.T) {
	m := testManager(t, t.TempDir(), true)
	original := profileReq(1).Profile.Source
	files := []model.ImportFile{
		{Name: "socks.yaml", Data: []byte(original)},
		{Name: "xray.json", Data: []byte(`{"outbounds":[{"protocol":"trojan","settings":{"address":"proxy.example","port":443,"password":"synthetic"}}]}`)},
		{Data: []byte("trojan://synthetic@proxy.example:443#link")},
		{Name: "custom.yaml", Data: []byte("#@wt:DNS = 192.0.2.53\n" + original)},
		{Name: "empty.yaml", Data: []byte("#@wt:DNS = \n" + original)},
	}
	got := must(t, m, model.Request{Method: "import", Files: files}).(model.ImportResult)
	if len(got.IDs) != len(files) {
		t.Fatal(got.Messages)
	}
	for i, id := range got.IDs {
		p := must(t, m, model.Request{Method: "read", ID: id}).(model.Profile)
		want := "1.1.1.1, 1.0.0.1"
		if i == 3 {
			want = "192.0.2.53"
		}
		export := must(t, m, model.Request{Method: "export", ID: id}).(model.ImportFile)
		reopened, err := profile.Parse(p.Name, string(export.Data))
		if err != nil || p.Fields["DNS"] != want || reopened.Fields["DNS"] != want || strings.Count(p.Source, "#@wt:DNS =") != 1 || strings.Contains(reopened.Native, want) {
			t.Fatalf("incorrect DNS after import/export %d: %v", i, err)
		}
	}
	p := must(t, m, model.Request{Method: "read", ID: got.IDs[0]}).(model.Profile)
	p.Fields["DNS"] = ""
	p = must(t, m, model.Request{Method: "save", Mode: "form", Profile: p}).(model.Profile)
	if p.Fields["DNS"] != "" || strings.Contains(p.Source, "#@wt:DNS") {
		t.Fatal("DNS removal ignored")
	}
	backup := must(t, m, model.Request{Method: "exportAll"}).(model.ImportFile)
	for _, restore := range []bool{false, true} {
		other := testManager(t, t.TempDir(), true)
		restored := must(t, other, model.Request{Method: "import", Files: []model.ImportFile{backup}, Conflict: "keep", Restore: restore}).(model.ImportResult)
		if len(restored.IDs) != len(files) || restored.Restored != restore {
			t.Fatal("backup import changed the number of documents or ignored the settings choice")
		}
		if q := other.find(restored.IDs[0]); q.Fields["DNS"] != "" || q.Source != p.Source {
			t.Fatal("backup import changed a saved document with intentionally empty DNS")
		}
	}
}

func TestNewDraftKeepsClearedDNSWhenSwitchingToText(t *testing.T) {
	m := testManager(t, t.TempDir(), true)
	p := model.Profile{Name: "New", Kind: "socks5", Options: model.DefaultOptions(), Fields: map[string]string{
		"Server": "proxy.example", "Port": "1080", "Protocol": "socks", "DNS": "",
	}}
	p = must(t, m, model.Request{Method: "preview", Mode: "form", Profile: p}).(model.Profile)
	for _, method := range []string{"preview", "save"} {
		q := must(t, m, model.Request{Method: method, Mode: "text", Profile: p}).(model.Profile)
		if q.Fields["DNS"] != "" || q.Source != p.Source {
			t.Fatalf("%s changed the editor's DNS choice", method)
		}
	}
}
