package service

import (
	"context"
	"testing"
	"time"

	"tungsten/internal/engine"
	"tungsten/internal/model"
)

type latencyEngine struct {
	dummyEngine
	requests chan context.Context
	reply    chan time.Duration
}

func (e *latencyEngine) ProbeLatency(ctx context.Context) time.Duration {
	e.requests <- ctx
	select {
	case <-ctx.Done():
		return time.Hour // A late reply must not reappear after cancellation.
	case d := <-e.reply:
		return d
	}
}

func TestGlobalLatencySettings(t *testing.T) {
	dir := t.TempDir()
	m := testManager(t, dir, false)
	cfg := m.data.Settings
	if cfg.PanelCheckSeconds != 30 || cfg.StatsCheckSeconds != 5 {
		t.Fatal("unexpected panel or details interval")
	}
	cfg.HideExternalIP = true
	cfg.MultiConnect = true
	must(t, m, model.Request{Method: "settings", Settings: cfg})
	var ids []string
	for i := range 2 {
		p := must(t, m, profileReq(i)).(model.Profile)
		ids = append(ids, p.ID)
		must(t, m, model.Request{Method: "start", ID: p.ID})
		m.sessions[p.ID].transport.(*dummyEngine).snap.State = "connected"
	}
	now := time.Now()
	m.tick(now)
	first := m.sessions[ids[0]]
	first.probe.last = now
	first.sum.Latency = []model.LatencySample{{At: now.Unix(), MS: 42}}
	for _, bad := range [][2]int{{0, 5}, {30, -1}, {3601, 1}, {5, 3601}} {
		invalid := cfg
		invalid.PanelCheckSeconds, invalid.StatsCheckSeconds = bad[0], bad[1]
		if _, err := m.Call(model.Request{Method: "settings", Settings: invalid}, false); err == nil {
			t.Fatal("invalid interval accepted")
		}
	}
	cfg.PanelCheckSeconds, cfg.StatsCheckSeconds = 90, 7
	must(t, m, model.Request{Method: "settings", Settings: cfg})
	if m.sessions[ids[0]] != first || first.transport.(*dummyEngine).closed {
		t.Fatal("settings replaced the session")
	}
	m.tick(now.Add(80 * time.Second))
	if len(first.sum.Latency) != 1 {
		t.Fatal("discarded latest reading before the longer interval elapsed")
	}
	for i, mode := range []string{"latencyPanel", "latencyDetails"} {
		id := ids[i]
		must(t, m, model.Request{Method: "select", ID: id})
		a := m.sessions[id]
		a.probe.last = now
		at := now.Add([]time.Duration{90 * time.Second, 7 * time.Second}[i])
		m.requestLatency(id, mode, at.Add(-time.Millisecond))
		if a.probe.result != nil {
			t.Fatal("check before custom interval", mode)
		}
		m.requestLatency(id, mode, at)
		if a.probe.result == nil {
			t.Fatal("custom interval ignored", mode)
		}
	}
	m.Close()
	saved := testManager(t, dir, false).data.Settings
	if saved.PanelCheckSeconds != 90 || saved.StatsCheckSeconds != 7 {
		t.Fatal("global intervals were not persisted")
	}
}

func TestLatencyVisibleSelectedProfile(t *testing.T) {
	m := testManager(t, t.TempDir(), false)
	enableMultiConnect(t, m)
	p := must(t, m, profileReq(1)).(model.Profile)
	other := must(t, m, profileReq(2)).(model.Profile)
	e := &latencyEngine{dummyEngine: dummyEngine{snap: engine.Snapshot{State: "ready"}}, requests: make(chan context.Context, 10), reply: make(chan time.Duration, 1)}
	m.open = func(context.Context, model.Profile) (runtime, error) { return e, nil }
	must(t, m, model.Request{Method: "start", ID: p.ID})
	must(t, m, model.Request{Method: "select", ID: p.ID})
	a := m.sessions[p.ID]
	req := model.Request{Method: "state", ID: p.ID, Mode: "latencyPanel"}
	must(t, m, req)
	if a.probe.result != nil {
		t.Fatal("checked unconfirmed session")
	}
	e.snap.State = "connected"
	m.tick(time.Now())
	must(t, m, model.Request{Method: "state"})             // Tray
	must(t, m, model.Request{Method: "state", Logs: true}) // Preferences
	m.requestLatency(other.ID, "latencyDetails", time.Now())
	m.requestLatency(p.ID, "invalid", time.Now())
	a.source.Kind = "wg"
	m.requestLatency(p.ID, "latencyPanel", time.Now())
	a.source.Kind = "socks5"
	if a.probe.result != nil {
		t.Fatal("background, invalid, unselected or WG request started a check")
	}
	wait := func() context.Context {
		t.Helper()
		select {
		case ctx := <-e.requests:
			return ctx
		case <-time.After(time.Second):
			t.Fatal("no latency check")
			return nil
		}
	}
	done := func(ctx context.Context) {
		t.Helper()
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
			t.Fatal("check was not released")
		}
	}
	before := must(t, m, req).(model.State)
	first := wait()
	start := a.probe.last
	m.requestLatency(p.ID, "latencyDetails", start.Add(time.Minute))
	if a.probe.last != start {
		t.Fatal("overlapping checks")
	}
	e.reply <- 84 * time.Millisecond
	done(first)
	m.tick(start.Add(time.Second))
	update := must(t, m, model.Request{Method: "state", Revision: before.Revision}).(model.Updates)
	if len(before.Profiles[0].Latency) != 0 || len(update.Updates[0].Latency) != 1 || update.Updates[0].Latency[0].MS != 84 {
		t.Fatal("check did not publish an immutable live update")
	}
	for _, step := range []struct {
		mode     string
		interval time.Duration
	}{
		{"latencyPanel", 30 * time.Second},
		{"latencyDetails", 5 * time.Second},
		{"latencyDetails", 5 * time.Second},
		{"latencyPanel", 30 * time.Second},
	} {
		start = start.Add(step.interval)
		m.requestLatency(p.ID, step.mode, start.Add(-time.Nanosecond))
		if a.probe.result != nil {
			t.Fatal("early check", step.mode)
		}
		m.requestLatency(p.ID, step.mode, start)
		ctx := wait()
		e.reply <- 0
		done(ctx)
		m.tick(start.Add(time.Second))
	}
	if len(a.sum.Latency) != 4 || a.sum.Latency[0].MS != 0 || update.Updates[0].Latency[0].MS != 84 {
		t.Fatal("failure or history expiration affected previous samples")
	}
	start = start.Add(5 * time.Second)
	m.requestLatency(p.ID, "latencyDetails", start)
	pending := wait()
	must(t, m, model.Request{Method: "select", ID: other.ID})
	done(pending)
	m.requestLatency(p.ID, "latencyDetails", start.Add(time.Minute))
	if a.probe.result != nil {
		t.Fatal("unselected profile checked")
	}
	must(t, m, model.Request{Method: "select", ID: p.ID})
	m.requestLatency(p.ID, "latencyDetails", start.Add(5*time.Second))
	pending = wait()
	cfg := m.data.Settings
	cfg.DisableProxyChecks = true
	must(t, m, model.Request{Method: "settings", Settings: cfg})
	done(pending)
	m.requestLatency(p.ID, "latencyDetails", start.Add(time.Minute))
	m.tick(start.Add(6 * time.Second))
	if a.probe.result != nil || len(m.state(false).Profiles[0].Latency) != 0 || len(e.requests) != 0 {
		t.Fatal("disabled check or canceled reply leaked into session")
	}
	cfg.DisableProxyChecks = false
	cfg.PanelCheckSeconds, cfg.StatsCheckSeconds = 3600, 1
	must(t, m, model.Request{Method: "settings", Settings: cfg})
	start = start.Add(7 * time.Second)
	m.requestLatency(p.ID, "latencyPanel", start)
	if a.probe.result == nil {
		t.Fatal("re-enabling checks should allow a fresh measurement on the next visible poll")
	}
	e.reply <- 22 * time.Millisecond
	done(wait())
	m.tick(start.Add(time.Second))
	m.requestLatency(p.ID, "latencyPanel", start.Add(3599*time.Second))
	if a.probe.result != nil || len(a.sum.Latency) != 1 || a.sum.Latency[0].MS != 22 {
		t.Fatal("re-enabled panel ignored the new interval or reused an old result")
	}
}
