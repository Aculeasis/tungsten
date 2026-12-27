package service

import (
	"context"
	"fmt"
	"time"

	"tungsten/internal/engine"
	"tungsten/internal/model"
)

type ipAttempt struct {
	engine.ExternalIPResult
	elapsed  time.Duration
	fallback bool
}

type ipLookup struct {
	result       <-chan ipAttempt
	geoAt        time.Time
	cancel       context.CancelFunc
	provider     engine.IPProvider
	limitedUntil [2]time.Time
	failures     int
	failedAt     time.Time
	lastFailure  [2]string
}

// The visible panel polls once per second. Expire the signal even if the
// desktop exits without sending a final message. Never queue a state read.
func (m *Manager) notePanel(now time.Time) {
	if !m.op.TryLock() {
		return
	}
	defer m.op.Unlock()
	if !now.Before(m.panelUntil) {
		m.panelOpened = now
	}
	m.panelUntil = now.Add(3 * time.Second)
}

func (a *active) clearExternalIP() {
	if a.lookup.cancel != nil {
		a.lookup.cancel()
	}
	a.lookup = ipLookup{}
	a.sum.ExternalIP = nil
}

func (m *Manager) lookupDue(p *ipLookup, now time.Time) bool {
	if p.failures == 0 {
		return true
	}
	delay := time.Hour
	if now.Before(m.panelUntil) {
		if m.panelOpened.After(p.failedAt) {
			return true
		}
		switch p.failures {
		case 1:
			delay = 5 * time.Second
		case 2:
			delay = time.Minute
		default:
			delay = 5 * time.Minute
		}
	}
	return now.Sub(p.failedAt) >= delay
}

// Respect each provider's cooldown even on reopening the panel.
func (p *ipLookup) selectProvider(now time.Time) bool {
	if p.failures != 0 {
		other := engine.IPify
		if p.provider == engine.IPify {
			other = engine.FreeIPAPI
		}
		if !now.Before(p.limitedUntil[other]) {
			p.provider = other
		}
	}
	return !now.Before(p.limitedUntil[p.provider])
}

// Keep the timeout handoff inside the worker. Waiting for the manager's
// next tick would add up to a second before ipify even starts.
func (p *ipLookup) start(parent context.Context, transport runtime, allowFallback bool) {
	ctx, cancel := context.WithCancel(parent)
	result := make(chan ipAttempt, 2)
	p.result, p.cancel = result, cancel
	go func(provider engine.IPProvider) {
		defer cancel()
		request := func(provider engine.IPProvider) ipAttempt {
			start := time.Now()
			info := transport.LookupExternalIP(ctx, provider)
			return ipAttempt{ExternalIPResult: info, elapsed: time.Since(start)}
		}
		first := request(provider)
		first.fallback = allowFallback && first.Failure == "timeout"
		result <- first
		if first.fallback && ctx.Err() == nil {
			result <- request(engine.IPify)
		}
	}(p.provider)
}

func (m *Manager) recordIPAttempt(a *active, info ipAttempt, now time.Time) {
	p := &a.lookup
	if info.Failure == "" {
		m.logProfile(a.source.ID, "info", fmt.Sprintf("%s lookup succeeded (%d ms)", p.provider, info.elapsed.Milliseconds()))
		return
	}
	level := "warning"
	if info.Failure == p.lastFailure[p.provider] && (a.sum.ExternalIP == nil || a.sum.ExternalIP.Address == "") {
		level = "debug"
	}
	m.logProfile(a.source.ID, level, fmt.Sprintf("%s lookup failed: %s (%d ms)", p.provider, info.Failure, info.elapsed.Milliseconds()))
	p.lastFailure[p.provider] = info.Failure
	if info.RetryAfter > 0 {
		p.limitedUntil[p.provider] = now.Add(info.RetryAfter)
	}
}

func (m *Manager) updateExternalIP(a *active, now time.Time) {
	if m.data.Settings.HideExternalIP || a.transport == nil || a.state.State != "connected" {
		a.clearExternalIP()
		return
	}
	p := &a.lookup
	haveIP := a.sum.ExternalIP != nil && a.sum.ExternalIP.Address != ""
	if p.result == nil {
		if haveIP {
			// A single location retry after ipify must never restart IP discovery.
			if p.geoAt.IsZero() || now.Before(p.geoAt) || now.Before(p.limitedUntil[engine.FreeIPAPI]) {
				return
			}
			p.geoAt = time.Time{}
			p.provider = engine.FreeIPAPI
		} else if !m.lookupDue(p, now) || !p.selectProvider(now) {
			return
		}
		if p.failures == 0 || haveIP {
			m.logProfile(a.source.ID, "info", p.provider.String()+" lookup started")
		}
		allowFallback := !haveIP && p.provider == engine.FreeIPAPI && !now.Before(p.limitedUntil[engine.IPify])
		p.start(m.ctx, a.transport, allowFallback)
		return
	}
	// The channel can already contain both results. Only the manager
	// publishes snapshots, so hiding the IP or stopping discards late replies.
	for {
		var info ipAttempt
		select {
		case info = <-p.result:
		default:
			return
		}
		if haveIP && info.Failure == "" && info.Address != a.sum.ExternalIP.Address {
			info.Failure = "different exit address"
		}
		m.recordIPAttempt(a, info, now)
		if info.fallback {
			p.provider = engine.IPify
			continue
		}
		p.result, p.cancel = nil, nil
		if info.Failure == "" {
			a.sum.ExternalIP = &info.ExternalIP
			if p.provider == engine.IPify {
				p.geoAt = now.Add(5 * time.Minute)
			}
		} else if !haveIP {
			if p.failures == 0 {
				a.sum.ExternalIP = &model.ExternalIP{}
			}
			p.failures++
			p.failedAt = now
		}
		return
	}
}
