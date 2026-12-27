package service

import (
	"context"
	"errors"
	"net"
	"time"

	"tungsten/internal/model"
	"tungsten/internal/release"
)

var errUpdateTunnel = errors.New("Выбранный VPN-профиль недоступен для обновлений")

// A ready proxy accepts connections before its first reply confirms it.
func updateReady(a *active) bool {
	if a == nil || a.transport == nil || a.updateToken == "" || a.state.State == "stopping" {
		return false
	}
	state := a.transport.Snapshot().State
	return state == "connected" || state == "ready" && (a.source.Kind == "xray" || a.source.Kind == "socks5")
}

func (m *Manager) updateRoute(preferred string) (model.UpdateRoute, error) {
	if len(m.sessions) == 0 {
		return model.UpdateRoute{Direct: true}, nil
	}
	route := func(id string, a *active) model.UpdateRoute {
		name := a.source.Name
		if p := m.find(id); p != nil {
			name = p.Name
		}
		return model.UpdateRoute{ID: id, Session: a.updateToken, Name: name}
	}
	if m.data.Settings.MultiConnect && preferred != "" {
		a := m.sessions[preferred]
		if updateReady(a) {
			return route(preferred, a), nil
		}
		if updateStarting(a) {
			return model.UpdateRoute{Waiting: true}, nil
		}
		return model.UpdateRoute{}, errUpdateTunnel
	}
	if a := m.sessions[m.data.Selected]; updateReady(a) {
		return route(m.data.Selected, a), nil
	}
	waiting := false
	for _, p := range m.data.Profiles {
		a := m.sessions[p.ID]
		if updateReady(a) {
			return route(p.ID, a), nil
		}
		waiting = waiting || updateStarting(a)
	}
	if waiting {
		return model.UpdateRoute{Waiting: true}, nil
	}
	return model.UpdateRoute{}, errUpdateTunnel
}

func updateStarting(a *active) bool {
	if a == nil {
		return false
	}
	if a.transport == nil {
		return a.state.State == "starting"
	}
	return a.transport.Snapshot().State == "starting"
}

// The pipe supplies a cancellable deadline. Brief contention with a stats
// tick must not abort a redirect or switch a download to a new session.
func (m *Manager) updateDial(req model.Request) (any, error) {
	if !release.UpdateHost(req.Name) || req.ID == "" || req.Revision == "" {
		return nil, errUpdateTunnel
	}
	id, token, host := req.ID, req.Revision, req.Name
	return func(ctx context.Context) (net.Conn, error) {
		for !m.op.TryLock() {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(20 * time.Millisecond):
			}
		}
		a := m.sessions[id]
		if m.closed || m.draining.Load() || !updateReady(a) || a.updateToken != token {
			m.op.Unlock()
			return nil, errUpdateTunnel
		}
		transport := a.transport
		m.op.Unlock()
		return transport.DialUpdate(ctx, host)
	}, nil
}
