package service

import (
	"context"
	"time"

	"tungsten/internal/model"
)

type latencyProbe struct {
	last   time.Time
	result <-chan time.Duration
	cancel context.CancelFunc
}

func (p *latencyProbe) stop() {
	if p.cancel != nil {
		p.cancel()
		p.cancel, p.result = nil, nil
	}
}

func (a *active) clearLatency() {
	a.probe.stop()
	a.probe.last = time.Time{} // Allow a fresh reading when checks resume.
	a.sum.Latency = nil
}

// Only a visible panel requests checks. The service never schedules the next
// one itself, even if a client crashes. Reopening a view shares the same limit.
func (m *Manager) requestLatency(id, mode string, now time.Time) {
	// State reads must never queue behind a profile operation.
	if !m.op.TryLock() {
		return
	}
	defer m.op.Unlock()
	settings := &m.data.Settings
	if m.closed || m.offline || m.draining.Load() || settings.DisableProxyChecks || id != m.data.Selected {
		return
	}
	var seconds int
	switch mode {
	case "latencyPanel":
		seconds = settings.PanelCheckSeconds
	case "latencyDetails":
		seconds = settings.StatsCheckSeconds
	default:
		return
	}
	a := m.sessions[id]
	if a == nil || a.transport == nil || a.state.State != "connected" ||
		(a.source.Kind != "xray" && a.source.Kind != "socks5") {
		return
	}
	p := &a.probe
	if p.result != nil || now.Sub(p.last) < time.Duration(seconds)*time.Second {
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)
	result := make(chan time.Duration, 1)
	p.last, p.result, p.cancel = now, result, cancel
	transport := a.transport
	go func() {
		defer cancel()
		result <- transport.ProbeLatency(ctx)
	}()
}

func (a *active) collectLatency(now time.Time) {
	if a.state.State != "connected" {
		a.clearLatency()
		return
	}
	// Published slices are immutable. Retain the newest value even outside
	// the graph window, since either interval can be longer than a minute.
	history := a.sum.Latency
	if len(history) > 0 && history[len(history)-1].At > now.Unix() {
		// A backwards wall clock must not keep old points in the new window.
		history = nil
	}
	select {
	case elapsed := <-a.probe.result:
		a.probe.stop()
		sample := model.LatencySample{At: a.probe.last.Unix()}
		if elapsed > 0 {
			sample.MS = max(1, elapsed.Round(time.Millisecond).Milliseconds())
		}
		if sample.At >= now.Unix()-60 && sample.At <= now.Unix() {
			history = append(history[:len(history):len(history)], sample)
		}
	default:
	}
	for len(history) > 1 && history[0].At < now.Unix()-60 {
		history = history[1:]
	}
	a.sum.Latency = history
}
