package service

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"tungsten/internal/model"
	"tungsten/internal/packet"
)

func TestMoveProfilePersistsWithoutChangingSelectionOrDocuments(t *testing.T) {
	dir := t.TempDir()
	m := testManager(t, dir, true)
	a := must(t, m, profileReq(1)).(model.Profile)
	b := must(t, m, profileReq(2)).(model.Profile)
	c := must(t, m, profileReq(3)).(model.Profile)
	check := func(m *Manager, ids ...string) {
		t.Helper()
		st := m.state(false)
		var got []string
		for _, p := range st.Profiles {
			got = append(got, p.ID)
		}
		if !slices.Equal(got, ids) || st.Selected != a.ID {
			t.Fatal("wrong order or changed selection")
		}
	}
	rev := m.state(false).Revision
	must(t, m, model.Request{Method: "moveProfile", ID: a.ID, BeforeID: c.ID})
	check(m, b.ID, a.ID, c.ID)
	if _, ok := m.snapshot(rev, false, 0).(model.State); !ok {
		t.Fatal("reorder needs a full snapshot")
	}
	must(t, m, model.Request{Method: "moveProfile", ID: c.ID, BeforeID: b.ID})
	must(t, m, model.Request{Method: "moveProfile", ID: b.ID})
	check(m, c.ID, a.ID, b.ID)
	rev = m.state(false).Revision
	for _, before := range []string{a.ID, b.ID} {
		must(t, m, model.Request{Method: "moveProfile", ID: a.ID, BeforeID: before})
	}
	for _, req := range []model.Request{
		{Method: "moveProfile", ID: "missing", BeforeID: a.ID},
		{Method: "moveProfile", ID: a.ID, BeforeID: "missing"},
	} {
		if _, err := m.Call(req, false); !errors.Is(err, errNotFound) {
			t.Fatal("missing move target", err)
		}
	}
	if m.state(false).Revision != rev {
		t.Fatal("no-op or invalid move changed the snapshot")
	}
	m.Close()
	reopened := testManager(t, dir, true)
	check(reopened, c.ID, a.ID, b.ID)
	for _, p := range []model.Profile{a, b, c} {
		got := must(t, reopened, model.Request{Method: "read", ID: p.ID}).(model.Profile)
		if got.Revision != p.Revision || got.Source != p.Source {
			t.Fatal("moving a profile invalidated an open draft")
		}
	}
}

func TestCancelOneOpeningProfile(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	enableMultiConnect(t, m)
	first := must(t, m, profileReq(1)).(model.Profile)
	second := must(t, m, profileReq(2)).(model.Profile)
	must(t, m, model.Request{Method: "start", ID: first.ID})
	live := m.sessions[first.ID].transport.(*dummyEngine)
	entered := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	m.open = func(ctx context.Context, p model.Profile) (runtime, error) {
		close(entered)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			return nil, errors.New("test timed out")
		}
	}
	results := make(chan error, 2)
	command := func(method string) {
		_, err := m.Call(model.Request{Method: method, ID: second.ID}, false)
		results <- err
	}
	go command("start")
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("no open attempt")
	}
	if s := m.state(false); s.Profiles[1].State != "starting" {
		t.Fatal("opening state unavailable")
	}
	m.interrupt(first.ID)
	if appRoute(m, "app1").Profile != first.ID || !appRoute(m, "app2").Block {
		t.Fatal("wrong policy during startup")
	}
	go command("stop")
	for range 2 {
		select {
		case e := <-results:
			if e != nil {
				t.Fatal(e)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("stop waited behind an uninterruptible open")
		}
	}
	if m.pending.Load() != nil || live.closed || m.sessions[second.ID] != nil || appRoute(m, "app1").Profile != first.ID || appRoute(m, "app2").Profile != "" {
		t.Fatal("cancellation affected another profile or kept a stale route")
	}
}

func appRoute(m *Manager, app string) packet.Route {
	return m.decide(packet.Flow{App: app, Network: "tcp", Destination: netip.MustParseAddrPort("192.0.2.10:443")})
}
func TestReconnectKeepsGuard(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	p := must(t, m, profileReq(1)).(model.Profile)
	must(t, m, model.Request{Method: "start", ID: p.ID})
	guard := m.capture
	transport := m.sessions[p.ID].transport.(*dummyEngine)
	m.intercept = nil // a second open during reconnect is a regression
	open := m.open
	m.open = func(ctx context.Context, p model.Profile) (runtime, error) {
		r := appRoute(m, "app1")
		if !r.Block || r.Profile != p.ID || m.capture != guard || !transport.closed {
			t.Fatal("temporary gap or stale transport during reconnect")
		}
		return open(ctx, p)
	}
	edit := profileReq(1)
	edit.Profile.ID, edit.Profile.Revision = p.ID, p.Revision
	edit.Reconnect = true
	must(t, m, edit)
	if r := appRoute(m, "app1"); r.Block || r.Profile != p.ID || r.Dial == nil || m.capture != guard {
		t.Fatal("replacement transport unavailable")
	}
	select {
	case <-guard.Done():
		t.Fatal("capture stopped during reconnect")
	default:
	}
}

func TestEditPreservesSessionsUntilConfirmed(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	enableMultiConnect(t, m)
	p := must(t, m, profileReq(1)).(model.Profile)
	other := must(t, m, profileReq(2)).(model.Profile)
	for _, id := range []string{p.ID, other.ID} {
		must(t, m, model.Request{Method: "start", ID: id})
	}
	a, b := m.sessions[p.ID].transport.(*dummyEngine), m.sessions[other.ID].transport.(*dummyEngine)
	edit := profileReq(1)
	edit.Profile.ID, edit.Profile.Revision = p.ID, p.Revision
	edit.Profile.Source = strings.NewReplacer("app1.exe", "app3.exe", "192.0.2.1", "192.0.2.5").Replace(p.Source)
	edit.Profile.Revision = must(t, m, edit).(model.Profile).Revision
	m.tick(time.Now())
	current := m.state(false).Profiles[0]
	if !current.Changed || !current.Active || current.Endpoint != "192.0.2.1:1080" ||
		current.SavedEndpoint == nil || *current.SavedEndpoint != "192.0.2.5:1080" || a.closed || b.closed {
		t.Fatalf("editing changed active transport: %+v", current)
	}
	if appRoute(m, "app1").Profile != p.ID || appRoute(m, "app3").Profile != "" {
		t.Fatal("unsaved route replacement")
	}
	conflict := edit
	conflict.Reconnect = true
	conflict.Profile.Source = strings.Replace(edit.Profile.Source, "app3.exe", "app2.exe", 1)
	if _, err := m.Call(conflict, false); err == nil || !strings.Contains(err.Error(), other.Name) {
		t.Fatalf("expected named conflict, got %v", err)
	}
	if a.closed || b.closed || len(m.capture.(*dummyCapture).stopped) > 0 || m.find(p.ID).Source != edit.Profile.Source {
		t.Fatal("invalid reconnection discarded changes or stopped an active profile")
	}
	edit.Reconnect = true
	must(t, m, edit)
	current = m.state(false).Profiles[0]
	if current.Changed || !current.Active || current.Endpoint != "192.0.2.5:1080" || current.SavedEndpoint != nil || !a.closed || b.closed {
		t.Fatalf("incorrect reconnection: %+v", current)
	}
	if appRoute(m, "app1").Profile != "" || appRoute(m, "app3").Profile != p.ID || appRoute(m, "app2").Profile != other.ID {
		t.Fatal("route replacement")
	}
}

func TestGlobalEditsDoNotLeakIntoLocal(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	enableMultiConnect(t, m)
	cfg := m.data.Settings
	cfg.Global = true
	cfg.Rules.Apps = []string{"global.exe"}
	must(t, m, model.Request{Method: "settings", Settings: cfg})
	inherited := profileReq(1)
	inherited.Profile.Source = strings.Replace(inherited.Profile.Source, "LocalRules = true", "LocalRules = false", 1)
	first := must(t, m, inherited).(model.Profile)
	second := must(t, m, profileReq(2)).(model.Profile)
	for _, id := range []string{first.ID, second.ID} {
		must(t, m, model.Request{Method: "start", ID: id})
	}
	cfg.Rules.Apps = []string{"new.exe"}
	must(t, m, model.Request{Method: "settings", Settings: cfg})
	s := m.state(false)
	if !s.Profiles[0].Changed || !s.Profiles[0].Global || s.Profiles[1].Changed || s.Profiles[1].Global || appRoute(m, "global").Profile != first.ID || appRoute(m, "new").Profile != "" {
		t.Fatal("changing global settings changed live routes or marked an unaffected local profile")
	}
	cfg.Global = false
	must(t, m, model.Request{Method: "settings", Settings: cfg})
	if !m.state(false).Profiles[0].Global || !m.state(false).Profiles[0].Changed {
		t.Fatal("live summary lost the global rules before reconnect")
	}
	cfg.Global = true
	must(t, m, model.Request{Method: "settings", Settings: cfg})
	must(t, m, model.Request{Method: "stop", ID: first.ID})
	must(t, m, model.Request{Method: "start", ID: first.ID})
	if appRoute(m, "new").Profile != first.ID || appRoute(m, "app2").Profile != second.ID || appRoute(m, "app1").Profile != "" {
		t.Fatal("wrong rule source after reconnect")
	}
}

func TestAutomaticStartRevalidatesBeforeOpening(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	enableMultiConnect(t, m)
	first := must(t, m, profileReq(1)).(model.Profile)
	second := must(t, m, profileReq(2)).(model.Profile)
	cfg := m.data.Settings
	cfg.Startup = "selected"
	cfg.AutoProfiles = []string{first.ID, second.ID}
	must(t, m, model.Request{Method: "settings", Settings: cfg})
	edited := profileReq(2)
	edited.Profile.ID, edited.Profile.Revision = second.ID, second.Revision
	edited.Profile.Source = first.Source
	must(t, m, edited)
	m.autoConnect()
	if m.capture != nil || len(m.sessions) != 0 {
		t.Fatal("started part of a conflicting group")
	}
	for _, s := range m.state(false).Profiles {
		if s.State != "error" || s.Problem == nil || s.Problem.Code != "conflictApp" ||
			len(s.Problem.Args) != 3 || s.Problem.Args[0] != model.ProfileLabel(first.Name, first.Kind) ||
			s.Problem.Args[1] != model.ProfileLabel(second.Name, second.Kind) || s.Problem.Args[2] != "app1" {
			t.Fatal("missing startup diagnostic")
		}
	}
}

func TestRecoveryInvalidatesApprovalState(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	req := profileReq(1)
	req.Profile.Source = "#@wt:PreDown = synthetic-placeholder\n" + req.Profile.Source
	p := must(t, m, req).(model.Profile)
	if _, e := m.Call(model.Request{Method: "approve", ID: p.ID, Digest: scriptDigest(p)}, true); e != nil {
		t.Fatal(e)
	}
	m.recovery = true
	m.publish()
	if m.state(false).Profiles[0].Approved || !errors.Is(m.commit(m.data), errRecovery) {
		t.Fatal("recovery must disable approvals and writes")
	}
	// The recovery path reloads the committed manifest. No hook is run.
	must(t, m, model.Request{Method: "read", ID: p.ID})
	if m.recovery || !m.state(false).Profiles[0].Approved {
		t.Fatal("cannot read committed approval after successful recovery")
	}
}
