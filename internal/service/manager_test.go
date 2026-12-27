package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"tungsten/internal/engine"
	"tungsten/internal/model"
	"tungsten/internal/packet"
)

func (m *Manager) state(logs bool) model.State {
	return m.fullState(m.view.Load(), logs)
}

type dummyEngine struct {
	snap   engine.Snapshot
	closed bool
}

func (d *dummyEngine) Snapshot() engine.Snapshot                  { return d.snap }
func (d *dummyEngine) ProbeLatency(context.Context) time.Duration { return 0 }
func (d *dummyEngine) Close()                                     { d.closed = true }
func (d *dummyEngine) LookupExternalIP(context.Context, engine.IPProvider) engine.ExternalIPResult {
	return engine.ExternalIPResult{Failure: "unavailable"}
}
func (d *dummyEngine) Dial(context.Context, string, string) (net.Conn, error) {
	return nil, errors.New("offline")
}
func (d *dummyEngine) DialUpdate(context.Context, string) (net.Conn, error) {
	return nil, errors.New("offline")
}

type dummyCapture struct {
	done    chan struct{}
	stopped []string
	updates int
}

func (c *dummyCapture) Close() error          { close(c.done); return nil }
func (c *dummyCapture) Done() <-chan struct{} { return c.done }
func (c *dummyCapture) StopProfile(id string) { c.stopped = append(c.stopped, id) }
func (c *dummyCapture) Invalidate()           { c.updates++ }

func testManager(t *testing.T, dir string, offline bool) *Manager {
	t.Helper()
	m, err := New(dir, "", offline)
	if err != nil {
		t.Fatal(err)
	}
	m.intercept = func(context.Context, string, packet.Decide) (capture, error) {
		return &dummyCapture{done: make(chan struct{})}, nil
	}
	m.open = func(context.Context, model.Profile) (runtime, error) {
		return &dummyEngine{snap: engine.Snapshot{State: "ready", Since: time.Now().Unix()}}, nil
	}
	t.Cleanup(m.Close)
	return m
}
func must(t *testing.T, m *Manager, r model.Request) any {
	t.Helper()
	v, e := m.Call(r, false)
	if e != nil {
		t.Fatalf("%s: %v", r.Method, e)
	}
	return v
}
func TestImportProfilesWithRoutingRules(t *testing.T) {
	m := testManager(t, t.TempDir(), true)
	req := model.Request{Method: "import"}
	for _, name := range []string{"Test-Xray.yaml", "Test-SOCKS5.yaml"} {
		data, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		req.Files = append(req.Files, model.ImportFile{Name: name, Data: data})
	}
	result := must(t, m, req).(model.ImportResult)
	if len(result.IDs) != 2 || len(result.Messages) != 0 {
		t.Fatal("example import failed", result.Messages)
	}
	for i, kind := range []string{"xray", "socks5"} {
		p := must(t, m, model.Request{Method: "read", ID: result.IDs[i]}).(model.Profile)
		r := p.Options.Rules
		if p.Kind != kind || !p.Options.Local || p.Options.OnFailure != "inherit" || len(r.Apps) == 0 || len(r.ExcludeApps) == 0 || len(r.Nets) == 0 || len(r.ExcludeNets) == 0 {
			t.Fatalf("expected %s with application and network rules and exclusions", kind)
		}
	}
}

func profileReq(index int) model.Request {
	return model.Request{Method: "save", Mode: "text", Profile: model.Profile{Name: fmt.Sprintf("Test %d", index), Source: fmt.Sprintf(`#@wt:Kind = socks5
#@wt:LocalRules = true
#@wt:AllowedApps = app%d.exe
outbounds:
  - protocol: socks
    settings:
      address: 192.0.2.1
      port: 1080
      user: synthetic
      pass: hidden-by-default
`, index)}}
}
func enableMultiConnect(t *testing.T, m *Manager) {
	t.Helper()
	cfg := m.data.Settings
	cfg.MultiConnect = true
	cfg.HideExternalIP = true
	must(t, m, model.Request{Method: "settings", Settings: cfg})
}

func TestFiveSessionsAndRestore(t *testing.T) {
	dir := t.TempDir()
	m := testManager(t, dir, false)
	enableMultiConnect(t, m)
	var ids []string
	for i := 1; i <= 6; i++ {
		p := must(t, m, profileReq(i)).(model.Profile)
		ids = append(ids, p.ID)
		if i <= 5 {
			must(t, m, model.Request{Method: "start", ID: p.ID})
		}
	}
	if _, e := m.Call(model.Request{Method: "start", ID: ids[5]}, false); e == nil {
		t.Fatal("sixth active profile")
	}
	must(t, m, model.Request{Method: "select", ID: ids[5]})
	must(t, m, model.Request{Method: "read", ID: ids[1]})
	if len(m.sessions) != 5 || m.state(false).Selected != ids[5] {
		t.Fatal("read or select changed active sessions")
	}
	cfg := m.data.Settings
	cfg.Startup = "restore"
	must(t, m, model.Request{Method: "settings", Settings: cfg})
	data, _ := json.Marshal(m.state(true))
	if strings.Contains(string(data), "hidden-by-default") || strings.Contains(string(data), "synthetic") {
		t.Fatal("secret in summary or journal")
	}
	if !slices.Equal(m.data.Restore, ids[:5]) {
		t.Fatal("restore list")
	}
	m.Close()
	other := testManager(t, dir, false)
	done := make(chan struct{})
	go func() { other.Run(); close(done) }()
	defer func() { other.Close(); <-done }()
	until := time.Now().Add(2 * time.Second)
	for {
		snapshot := other.state(false)
		n := 0
		for _, p := range snapshot.Profiles {
			if p.Active {
				n++
			}
		}
		if n == 5 {
			break
		}
		if time.Now().After(until) {
			t.Fatal("restore timeout")
		}
		time.Sleep(time.Millisecond)
	}
	must(t, other, model.Request{Method: "stopAll"})
	if len(other.data.Restore) != 0 || other.capture != nil {
		t.Fatal("manual disconnect must remove restore list and capture")
	}
}
func TestFailedOpenKeepsPolicyWithoutTransport(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	req := profileReq(1)
	req.Profile.Source = "#@wt:OnFailure = block\n" + req.Profile.Source
	p := must(t, m, req).(model.Profile)
	m.open = func(context.Context, model.Profile) (runtime, error) {
		return (*engine.Session)(nil), errors.New("open failed")
	}
	if _, err := m.Call(model.Request{Method: "start", ID: p.ID}, false); err == nil {
		t.Fatal("expected transport failure")
	}
	m.tick(time.Now())
	if a := m.sessions[p.ID]; a == nil || a.transport != nil || a.state.State != "error" || a.next.IsZero() || !appRoute(m, "app1").Block {
		t.Fatal("failed session must block traffic and wait for retry without a transport")
	}
	must(t, m, model.Request{Method: "stop", ID: p.ID})
}

func TestOutageWithoutKillSwitch(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	req := profileReq(1)
	req.Profile.Source = "#@wt:DNS = 192.0.2.53\n" + req.Profile.Source
	p := must(t, m, req).(model.Profile)
	must(t, m, model.Request{Method: "start", ID: p.ID})
	a := m.sessions[p.ID]
	a.transport.(*dummyEngine).snap.State = "error"
	m.tick(time.Now())
	for _, dest := range []string{"192.0.2.10:443", "192.0.2.10:53"} {
		r := m.decide(packet.Flow{App: "app1.exe", Network: "udp", Destination: netip.MustParseAddrPort(dest)})
		if r.Block || r.Profile != "" || r.Dial != nil || r.Destination.IsValid() {
			t.Fatal("unspecified outage policy must allow direct traffic", dest)
		}
	}
}

func TestGlobalOutagePolicyUpdatesOnlyInheritingSessions(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	enableMultiConnect(t, m)
	cfg := m.data.Settings
	if cfg.OnFailure != "direct" {
		t.Fatal("unexpected global default")
	}
	cfg.OnFailure = "block"
	must(t, m, model.Request{Method: "settings", Settings: cfg})
	inherited := must(t, m, profileReq(1)).(model.Profile)
	override := profileReq(2)
	override.Profile.Source = "#@wt:OnFailure = direct\n" + override.Profile.Source
	direct := must(t, m, override).(model.Profile)
	for _, id := range []string{inherited.ID, direct.ID} {
		must(t, m, model.Request{Method: "start", ID: id})
		m.sessions[id].transport.(*dummyEngine).snap.State = "error"
	}
	m.tick(time.Now())
	a := m.sessions[inherited.ID]
	original, transport := a.policy, a.transport
	check := func(block bool) {
		t.Helper()
		for _, addr := range []string{"192.0.2.10:443", "192.0.2.10:53"} {
			for i, want := range []bool{block, false} {
				r := m.decide(packet.Flow{App: fmt.Sprintf("app%d.exe", i+1), Network: "udp", Destination: netip.MustParseAddrPort(addr)})
				if r.Block != want || (want && r.Profile != inherited.ID) || (!want && r.Profile != "") {
					t.Fatalf("unexpected decision for app %d, %s", i+1, addr)
				}
			}
		}
		if m.sessions[inherited.ID].transport != transport || original.Failure != "block" || m.state(false).Profiles[0].Changed {
			t.Fatal("global change restarted a session, mutated a published policy or marked it stale")
		}
	}
	check(true)
	for _, mode := range []string{"direct", "fallback", "block"} {
		cfg.OnFailure = mode
		must(t, m, model.Request{Method: "settings", Settings: cfg})
		if a.policy.Failure != mode {
			t.Fatal("stale live outage mode")
		}
		check(mode == "block")
	}
	cfg.OnFailure = "inherit"
	if _, err := m.Call(model.Request{Method: "settings", Settings: cfg}, false); err == nil {
		t.Fatal("invalid global inheritance")
	}
	check(true)
}

func TestRoutingFailureAndSwitch(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	enableMultiConnect(t, m)
	req := profileReq(1)
	req.Profile.Source = "#@wt:OnFailure = block\n" + req.Profile.Source
	p := must(t, m, req).(model.Profile)
	must(t, m, model.Request{Method: "start", ID: p.ID})
	copy := must(t, m, model.Request{Method: "duplicate", ID: p.ID}).(model.Profile)
	if _, e := m.Call(model.Request{Method: "start", ID: copy.ID}, false); e == nil {
		t.Fatal("two identical rules")
	}
	if _, e := m.Call(model.Request{Method: "delete", ID: p.ID}, false); e == nil {
		t.Fatal("delete active")
	}
	f := packet.Flow{App: `C:\Sample\app1.exe`, Network: "tcp", Destination: netip.MustParseAddrPort("192.0.2.10:443")}
	if r := m.decide(f); r.Profile != p.ID || r.Dial == nil || r.Block {
		t.Fatal("selected route")
	}
	a := m.sessions[p.ID]
	c := m.capture.(*dummyCapture)
	updates := c.updates
	rt := a.transport.(*dummyEngine)
	v := 12.5
	rt.snap = engine.Snapshot{State: "connected", Tx: 4096, Rx: 2048, Link: model.Link{Quality: "tcp", RTT: &v}}
	m.tick(a.last.Add(2 * time.Second))
	info := m.state(false).Profiles[0]
	if info.RTT == nil || *info.RTT != v || info.RxRate != 1024 || info.TxRate != 2048 || c.updates != updates {
		t.Fatal("statistics should not invalidate routes", info)
	}
	rt.snap.State = "error"
	m.tick(time.Now())
	if !m.decide(f).Block {
		t.Fatal("profile failed open")
	}
	m.tick(time.Now().Add(time.Minute))
	if !rt.closed || len(c.stopped) != 1 || m.decide(f).Block {
		t.Fatal("retry")
	}
	close(c.done)
	m.tick(time.Now())
	if m.capture != nil || len(m.sessions) != 0 || m.state(false).Profiles[0].State != "error" {
		t.Fatal("unexpected capture failure")
	}
}
func TestCommandsTrustAndBackup(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	req := profileReq(1)
	req.Profile.Source = "#@wt:PreUp = synthetic-command-one\n" + req.Profile.Source
	p := must(t, m, req).(model.Profile)
	if !hasCommands(p) || m.approved(p) {
		t.Fatal("unexpected command state")
	}
	if _, e := m.Call(model.Request{Method: "approve", ID: p.ID, Digest: scriptDigest(p)}, false); e == nil {
		t.Fatal("unprivileged approval")
	}
	preview, e := m.Call(model.Request{Method: "approvePreview", ID: p.ID}, true)
	if e != nil {
		t.Fatal(e)
	}
	trust := model.Request{Method: "approve", ID: p.ID, Digest: preview.(Approval).Digest}
	if _, e = m.Call(trust, true); e != nil || !m.approved(p) {
		t.Fatal("approval failed", e)
	}
	revoke := model.Request{Method: "revoke", ID: p.ID, Digest: trust.Digest}
	must(t, m, revoke)
	must(t, m, revoke)
	if m.approved(p) || m.state(false).Profiles[0].Approved {
		t.Fatal("revocation must ignore the caller's digest and clear the public status")
	}
	if _, e = m.Call(trust, true); e != nil || !m.approved(p) {
		t.Fatal("renewing approval failed", e)
	}
	duplicate := must(t, m, model.Request{Method: "duplicate", ID: p.ID}).(model.Profile)
	if m.approved(duplicate) {
		t.Fatal("trust copied")
	}
	zip := must(t, m, model.Request{Method: "exportAll"}).(model.ImportFile)
	second := testManager(t, t.TempDir(), true)
	local := second.data.Settings
	local.DisableProxyChecks, local.PanelCheckSeconds, local.StatsCheckSeconds = true, 120, 15
	must(t, second, model.Request{Method: "settings", Settings: local})
	batch := model.Request{Method: "import", Files: []model.ImportFile{zip}}
	if c, ok := must(t, second, batch).(model.Conflict); !ok || !c.Settings {
		t.Fatal("missing confirmation")
	}
	if len(second.data.Profiles) != 0 {
		t.Fatal("import committed before confirmation")
	}
	batch.Restore = true
	batch.Conflict = "keep"
	result := must(t, second, batch).(model.ImportResult)
	if !result.Restored || len(result.IDs) != 2 || len(second.data.Approvals) > 0 || second.data.Settings.Encryption {
		t.Fatal("backup or trust import", result.Messages)
	}
	if got := second.data.Settings; !got.DisableProxyChecks || got.PanelCheckSeconds != 120 || got.StatsCheckSeconds != 15 {
		t.Fatal("backup replaced local proxy check settings")
	}
	if _, e = second.Call(model.Request{Method: "start", ID: result.IDs[0]}, false); e == nil {
		t.Fatal("offline start")
	}
	req.Profile.ID, req.Profile.Revision = p.ID, p.Revision
	req.Profile.Source = strings.Replace(req.Profile.Source, "command-one", "command-two", 1)
	changed := must(t, m, req).(model.Profile)
	if m.approved(changed) {
		t.Fatal("changed script trusted")
	}
	if _, e = m.Call(trust, true); e == nil {
		t.Fatal("stale confirmation accepted")
	}
	// Tests never start a profile containing commands, even after approval.
}
func TestSnapshotDuringOperation(t *testing.T) {
	m := testManager(t, t.TempDir(), true)
	first := must(t, m, profileReq(1)).(model.Profile)
	second := must(t, m, profileReq(2)).(model.Profile)
	var wg sync.WaitGroup
	m.op.Lock()
	done := make(chan struct{})
	go func() { m.Call(model.Request{Method: "state", Logs: true}, false); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		m.op.Unlock()
		t.Fatal("blocked on settings lock")
	}
	m.op.Unlock()
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				_, _ = json.Marshal(m.state(true))
			}
		}()
	}
	for range 4 {
		for _, p := range []model.Profile{first, second} {
			must(t, m, model.Request{Method: "select", ID: p.ID})
		}
	}
	wg.Wait()
}
