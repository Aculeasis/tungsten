package service

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"tungsten/internal/engine"
	"tungsten/internal/model"
	"tungsten/internal/storage"
)

func linkProfiles(t *testing.T, m *Manager, from, to string) {
	t.Helper()
	p := model.Profile{ID: from, Revision: editableProfile(*m.find(from)).Revision, FallbackID: to}
	must(t, m, model.Request{Method: "save", Mode: "fallback", Profile: p})
}

func failoverPair(t *testing.T, m *Manager) (string, string) {
	t.Helper()
	r := profileReq(1)
	r.Profile.Source = "#@wt:OnFailure = block\n" + r.Profile.Source
	a := must(t, m, r).(model.Profile).ID
	b := must(t, m, model.Request{Method: "duplicate", ID: a}).(model.Profile).ID
	linkProfiles(t, m, a, b)
	linkProfiles(t, m, b, a)
	return a, b
}

func failSession(m *Manager, id string, now time.Time) {
	m.sessions[id].transport.(*dummyEngine).snap = engine.Snapshot{State: "error", Problem: model.Problem("serverUnreachable")}
	m.tick(now)
}

func TestFailoverCycleDelayAndRecovery(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	a, b := failoverPair(t, m)
	must(t, m, model.Request{Method: "start", ID: a})
	now := time.Now()
	for _, delay := range []int{0, 10, 20, 40, 80, 160, 300, 300} {
		prev := m.state(false).FailoverID
		failSession(m, a, now)
		if delay != 0 {
			now = now.Add(time.Duration(delay) * time.Second)
			m.tick(now.Add(-time.Millisecond))
			if m.sessions[a] == nil || !appRoute(m, "app1").Block || m.state(false).FailoverID != prev {
				t.Fatal("switched early or dropped the kill switch", delay)
			}
			m.tick(now)
		}
		st := m.state(false)
		if len(m.sessions) != 1 || m.sessions[b] == nil || st.Selected != b || st.FailoverID == prev ||
			st.FailoverID == m.sessions[b].updateToken || !slices.Equal(m.data.Restore, []string{b}) ||
			m.problems[a] == nil || m.problems[b] != nil || len(st.FailoverErrors) != 0 {
			t.Fatal("incorrect failover state", delay)
		}
		a, b = b, a
		now = now.Add(time.Second)
	}
	// A quick reply followed by another failure is not stable recovery.
	live := m.sessions[a].transport.(*dummyEngine)
	live.snap = engine.Snapshot{State: "connected", Since: now}
	m.tick(now)
	m.tick(now.Add(59 * time.Second))
	if m.sessions[a].failover.switches == 0 {
		t.Fatal("delay reset too early")
	}
	// Reconnected between polls. The previous 59 seconds no longer count.
	now = now.Add(time.Minute)
	live.snap.Since = now
	m.tick(now)
	if m.sessions[a].failover.switches == 0 {
		t.Fatal("an interruption between polls reset the delay")
	}
	m.tick(now.Add(time.Minute))
	failSession(m, a, now.Add(61*time.Second))
	if m.sessions[b] == nil {
		t.Fatal("stable recovery did not reset the chain delay")
	}
}

func TestFailoverReplacesOnlySourceAtLimit(t *testing.T) {
	dir := t.TempDir()
	m := testManager(t, dir, false)
	enableMultiConnect(t, m)
	a, b := failoverPair(t, m)
	must(t, m, model.Request{Method: "start", ID: a})
	other := map[string]runtime{}
	var selected string
	for i := 2; i <= model.MaxActive; i++ {
		selected = must(t, m, profileReq(i)).(model.Profile).ID
		must(t, m, model.Request{Method: "start", ID: selected})
		other[selected] = m.sessions[selected].transport
	}
	must(t, m, model.Request{Method: "select", ID: selected})
	guard := m.capture.(*dummyCapture)
	original, open := m.sessions[a].transport.(*dummyEngine), m.open
	m.open = func(ctx context.Context, p model.Profile) (runtime, error) {
		if r := appRoute(m, "app1"); !r.Block || r.Profile != b || p.ID != b || !original.closed ||
			m.capture != guard || len(m.sessions) != model.MaxActive {
			t.Fatal("replacement lost protection, capture or sibling sessions")
		}
		return open(ctx, p)
	}
	failSession(m, a, time.Now())
	for id, tr := range other {
		if m.sessions[id].transport != tr {
			t.Fatal("unrelated transport replaced")
		}
	}
	st := m.state(false)
	if !slices.Equal(guard.stopped, []string{a}) || st.Selected != selected || st.Profiles[0].Active ||
		st.Profiles[0].State != "error" || st.Profiles[0].Problem.Code != "serverUnreachable" ||
		!st.Profiles[1].Active || st.Profiles[1].FallbackID != a || appRoute(m, "app1").Profile != b {
		t.Fatal("unexpected state after switch")
	}
	d, err := storage.Load(dir)
	if err != nil || d.Selected != selected || !slices.Equal(d.Restore, m.data.Restore) ||
		len(d.Restore) != model.MaxActive || d.Restore[0] != b {
		t.Fatal("replacement not persisted", err)
	}
}

func TestFailoverRoutesBeforeHooks(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	enableMultiConnect(t, m)
	a := must(t, m, profileReq(1)).(model.Profile).ID
	b := must(t, m, profileReq(2)).(model.Profile).ID
	c := must(t, m, model.Request{Method: "duplicate", ID: b}).(model.Profile).ID
	linkProfiles(t, m, b, c)
	must(t, m, model.Request{Method: "start", ID: a})
	must(t, m, model.Request{Method: "start", ID: b})
	now := time.Now()
	failSession(m, a, now)
	if appRoute(m, "app1").Profile != "" {
		t.Fatal("expected direct routing on ordinary loss")
	}
	linkProfiles(t, m, a, c)
	if !appRoute(m, "app1").Block {
		t.Fatal("live link edit left an immediate handoff on the direct route")
	}
	linkProfiles(t, m, a, "")
	if r := appRoute(m, "app1"); r.Block || r.Profile != "" {
		t.Fatal("removing the pending fallback did not restore the loss policy")
	}
	m.sessions[a].transport.(*dummyEngine).snap = engine.Snapshot{State: "connected", Since: now}
	m.sessions[b].stopUp = func() {
		if appRoute(m, "app1").Profile != a || !appRoute(m, "app2").Block {
			t.Error("direct route exposed during handoff or sibling recovery")
		}
	}
	failSession(m, b, now.Add(time.Second))
	if appRoute(m, "app2").Profile != c {
		t.Fatal("replacement never took over")
	}
}

func TestFailoverValidationDialogAndOrdinaryRetry(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	enableMultiConnect(t, m)
	a := must(t, m, profileReq(1)).(model.Profile).ID
	b := must(t, m, profileReq(2)).(model.Profile).ID
	c := must(t, m, model.Request{Method: "duplicate", ID: b}).(model.Profile).ID
	linkProfiles(t, m, a, b)
	must(t, m, model.Request{Method: "start", ID: c})
	must(t, m, model.Request{Method: "start", ID: a})
	old := m.sessions[a].transport.(*dummyEngine)
	now := time.Now()
	failSession(m, a, now)
	st := m.state(true)
	if len(st.FailoverErrors) != 1 || old.closed || m.sessions[b] != nil || m.data.Selected != a ||
		!slices.Equal(m.data.Restore, []string{a, c}) || !m.sessions[a].next.Equal(now.Add(5*time.Second)) {
		t.Fatal("rejected switch disturbed original sessions")
	}
	event := st.FailoverErrors[0]
	if r := appRoute(m, "app1"); r.Block || r.Profile != "" {
		t.Fatal("a rejected switch did not restore the original loss policy")
	}
	if event.ID == "" || event.FromID != a || event.ToID != b || event.Problem.Code != "conflictApp" {
		t.Fatal("missing validation error")
	}
	entry := st.Logs[len(st.Logs)-1]
	if entry.Level != "error" || !strings.Contains(entry.Message, "conflictApp") || strings.Contains(entry.Message, "Test 2") {
		t.Fatal("incorrect journal entry")
	}
	must(t, m, model.Request{Method: "ackFailover", ID: "stale"})
	if len(m.state(false).FailoverErrors) != 1 {
		t.Fatal("stale ack removed error")
	}
	must(t, m, model.Request{Method: "ackFailover", ID: event.ID})
	if len(m.state(false).FailoverErrors) != 0 || st.FailoverErrors[0].ID != event.ID {
		t.Fatal("ack failed or modified published snapshot")
	}
	m.tick(now.Add(5 * time.Second))
	if !old.closed || m.sessions[a].state.State != "ready" {
		t.Fatal("ordinary retry skipped")
	}
	failSession(m, a, now.Add(6*time.Second))
	if len(m.state(false).FailoverErrors) != 0 {
		t.Fatal("same conflict raised repeatedly")
	}
	must(t, m, model.Request{Method: "stop", ID: c})
	m.tick(now.Add(16 * time.Second))
	failSession(m, a, now.Add(17*time.Second))
	if m.sessions[b] == nil || m.sessions[a] != nil {
		t.Fatal("retry did not revalidate after conflict resolved")
	}
}

func TestFailoverActiveDestinationAndManualStop(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	enableMultiConnect(t, m)
	a := must(t, m, profileReq(1)).(model.Profile).ID
	b := must(t, m, profileReq(2)).(model.Profile).ID
	must(t, m, model.Request{Method: "start", ID: a})
	must(t, m, model.Request{Method: "start", ID: b})
	linkProfiles(t, m, a, b)
	now := time.Now()
	failSession(m, b, now)
	failSession(m, a, now)
	if len(m.sessions) != 2 || m.sessions[a].failover.pending || len(m.state(false).FailoverErrors) != 0 {
		t.Fatal("already active destination was not ignored")
	}
	must(t, m, model.Request{Method: "stop", ID: b})
	m.tick(now.Add(5 * time.Second))
	failSession(m, a, now.Add(6*time.Second))
	if m.sessions[b] == nil {
		t.Fatal("active link edit did not apply")
	}
	linkProfiles(t, m, b, a)
	must(t, m, model.Request{Method: "delete", ID: a})
	if m.sessions[b].source.FallbackID != "" || m.state(false).Profiles[0].FallbackID != "" {
		t.Fatal("deleted reference remained live")
	}
	must(t, m, model.Request{Method: "stop", ID: b})
	m.tick(now.Add(time.Hour))
	if len(m.sessions) != 0 || m.capture != nil {
		t.Fatal("manual stop triggered automatic replacement")
	}
}

func TestFailoverStartupAndOpenFailure(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	a, b := failoverPair(t, m)
	cfg := m.data.Settings
	cfg.Startup, cfg.AutoProfiles = "selected", []string{a}
	must(t, m, model.Request{Method: "settings", Settings: cfg})
	open := m.open
	m.open = func(context.Context, model.Profile) (runtime, error) {
		return nil, model.Problem("xrayStart")
	}
	m.autoConnect()
	m.tick(time.Now())
	if m.sessions[b] == nil || m.sessions[b].state.State != "error" || m.sessions[a] != nil ||
		m.state(false).FailoverID != "" || len(m.state(false).FailoverErrors) != 0 {
		t.Fatal("open error should follow the new profile's policy")
	}
	m.open = open
	m.tick(m.sessions[b].next)
	if m.sessions[a] == nil || m.sessions[a].state.State != "ready" || m.state(false).FailoverID == "" {
		t.Fatal("cycle did not recover")
	}
}

func TestStopInterruptsFailover(t *testing.T) {
	t.Run("persist", func(t *testing.T) { checkInterruptedSwitch(t, false) })
	t.Run("store unavailable", func(t *testing.T) { checkInterruptedSwitch(t, true) })
}

func checkInterruptedSwitch(t *testing.T, failSave bool) {
	m := testManager(t, t.TempDir(), false)
	a, _ := failoverPair(t, m)
	must(t, m, model.Request{Method: "start", ID: a})
	entered := make(chan struct{})
	unavailable := t.TempDir()
	m.open = func(ctx context.Context, p model.Profile) (runtime, error) {
		if failSave {
			m.dir = unavailable // index lost after committing the replacement
		}
		close(entered)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(5 * time.Second):
			t.Error("stop did not interrupt replacement")
			return nil, context.DeadlineExceeded
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		m.op.Lock()
		defer m.op.Unlock()
		failSession(m, a, time.Now())
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("no attempt")
	}
	_, err := m.Call(model.Request{Method: "stop", ID: a}, false)
	<-done
	if (err != nil) != failSave {
		t.Fatal("stop did not report the result of persisting the group", err)
	}
	if len(m.sessions) != 0 || !failSave && len(m.data.Restore) != 0 || m.capture != nil {
		t.Fatal("stop left a replacement running")
	}
}

func TestFailoverAckDuringStorageRecovery(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	m.recovery = true
	m.failoverErrors = []model.FailoverEvent{{ID: "one"}, {ID: "two"}}
	must(t, m, model.Request{Method: "ackFailover", ID: "one"})
	if !m.recovery || len(m.failoverErrors) != 1 || m.failoverErrors[0].ID != "two" {
		t.Fatal("dialog dismissal should only update the in-memory queue")
	}
}

func TestFailoverSimultaneousRecovery(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	enableMultiConnect(t, m)
	a, b := failoverPair(t, m)
	c := must(t, m, profileReq(2)).(model.Profile).ID
	d := must(t, m, model.Request{Method: "duplicate", ID: c}).(model.Profile).ID
	linkProfiles(t, m, c, d)
	for _, id := range []string{a, c} {
		must(t, m, model.Request{Method: "start", ID: id})
		m.sessions[id].transport.(*dummyEngine).snap = engine.Snapshot{State: "error", Problem: model.Problem("serverUnreachable")}
	}
	open := m.open
	first := ""
	m.open = func(ctx context.Context, p model.Profile) (runtime, error) {
		if first == "" {
			first = p.ID
			sibling := a
			if first == b {
				sibling = c
			}
			m.sessions[sibling].transport.(*dummyEngine).snap = engine.Snapshot{State: "connected"}
		}
		return open(ctx, p)
	}
	m.tick(time.Now())
	recovered := m.sessions[a]
	if first == b {
		recovered = m.sessions[c]
	}
	if recovered == nil || recovered.state.State != "connected" || recovered.failover.pending {
		t.Fatal("late recovery left a stale switch pending")
	}
}

func TestFailoverRepeatedConflict(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	enableMultiConnect(t, m)
	a := must(t, m, profileReq(1)).(model.Profile).ID
	c := must(t, m, profileReq(2)).(model.Profile).ID
	d := must(t, m, profileReq(3)).(model.Profile).ID
	req := profileReq(4)
	req.Profile.Source = strings.Replace(req.Profile.Source, "app4.exe", "app2.exe, app3.exe", 1)
	b := must(t, m, req).(model.Profile).ID
	linkProfiles(t, m, a, b)
	for _, id := range []string{a, c, d} {
		must(t, m, model.Request{Method: "start", ID: id})
	}
	now := time.Now()
	dialogs := 0
	for i := 0; i < 60; i++ {
		failSession(m, a, now)
		if len(m.failoverErrors) > 0 {
			dialogs++
			m.ackFailover(m.failoverErrors[0].ID)
		}
		now = now.Add(65 * time.Second)
		m.tick(now)
		now = now.Add(time.Second)
	}
	if dialogs != 1 {
		t.Fatalf("received %d dialogs with unchanged configuration", dialogs)
	}
}
