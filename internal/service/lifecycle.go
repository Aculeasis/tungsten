package service

import (
	"context"
	"slices"
	"strings"
	"time"

	"tungsten/internal/engine"
	"tungsten/internal/locales"
	"tungsten/internal/model"
	"tungsten/internal/routing"
	"tungsten/internal/storage"
)

func (m *Manager) prepared(p model.Profile) (model.Profile, *routing.Policy, error) {
	if m.offline {
		return p, nil, model.Problem("connectionService")
	}
	q, err := routing.Compile(p, m.data.Settings)
	if err != nil {
		return p, nil, err
	}
	list := []*routing.Policy{q}
	for _, a := range m.sessions {
		if m.data.Settings.MultiConnect && a.source.ID != p.ID {
			list = append(list, a.policy)
		}
	}
	if err = routing.Check(list); err != nil {
		return p, nil, err
	}
	if err = validateTransport(p); err != nil {
		return p, nil, err
	}
	if !p.Options.Local && (p.Kind == "wg" || p.Kind == "awg") {
		// A single client peer can follow the chosen global network list.
		// Never redistribute multiple peers' cryptokey routing implicitly.
		nets := routing.Effective(p, m.data.Settings).Nets
		if !slices.Equal(nets, p.Options.Rules.Nets) {
			if strings.Count(strings.ToLower(p.Native), "[peer]") != 1 {
				// List order doesn't assign networks to peers. If only the
				// order differs, keep every original AllowedIPs line intact.
				if len(nets) == len(p.Options.Rules.Nets) &&
					slices.Equal(slices.Sorted(slices.Values(nets)), slices.Sorted(slices.Values(p.Options.Rules.Nets))) {
					return p, q, nil
				}
				return p, nil, model.Problem("wgPeerNetworks")
			}
			var out strings.Builder
			for line := range strings.SplitSeq(p.Native, "\n") {
				k, _, ok := strings.Cut(line, "=")
				if ok && strings.EqualFold(strings.TrimSpace(k), "AllowedIPs") {
					continue
				}
				out.WriteString(line)
				out.WriteByte('\n')
			}
			p.Native = out.String() + "AllowedIPs = " + strings.Join(nets, ", ") + "\n"
			if err = engine.Validate(p); err != nil {
				return p, nil, err
			}
		}
	}
	return p, q, nil
}

// A stop can arrive between two opens, including while a retry closes
// its previous transport. Keep it visible until it owns the operation lock.
// The empty key stops the whole group. Other keys affect only one profile.
func (m *Manager) queueStop(id string) {
	m.stopMu.Lock()
	m.stopWaiters[id]++
	m.stopMu.Unlock()
	m.interrupt(id)
}

func (m *Manager) dequeueStop(id string) {
	m.stopMu.Lock()
	m.stopWaiters[id]--
	if m.stopWaiters[id] == 0 {
		delete(m.stopWaiters, id)
	}
	m.stopMu.Unlock()
}

func (m *Manager) stopping(id string) bool {
	m.stopMu.Lock()
	defer m.stopMu.Unlock()
	return m.draining.Load() || m.stopWaiters[""] != 0 || m.stopWaiters[id] != 0
}

// Mutations are serialized, but a Stop request must be able to interrupt
// a slow PreUp, resolver, or transport open before waiting on that lock.
func (m *Manager) interrupt(id string) {
	if op := m.pending.Load(); op != nil && (id == "" || op.id == id) {
		op.cancel()
	}
}

func (m *Manager) openingContext(a *active) context.Context {
	ctx, cancel := context.WithCancel(m.ctx)
	a.cancel = cancel
	m.pending.Store(&opening{id: a.source.ID, cancel: cancel})
	if m.stopping(a.source.ID) {
		cancel()
	}
	return ctx
}

func (m *Manager) connect(id string, remember bool) error {
	if m.stopping(id) {
		return context.Canceled
	}
	p := m.find(id)
	if p == nil {
		return errNotFound
	}
	if m.sessions[id] != nil {
		return nil
	}
	delete(m.problems, id)
	compiled, policy, err := m.prepared(*p)
	if err != nil {
		return m.failure(id, err)
	}
	// A single connection always follows the panel selection. Validate the
	// replacement before changing either the selection or the live route.
	if !m.data.Settings.MultiConnect && m.data.Selected != id {
		d := m.data
		d.Selected = id
		if err := m.commitIndex(d); err != nil {
			return err
		}
	}
	if m.capture == nil {
		c, err := m.intercept(m.ctx, m.driver, m.decide)
		if err != nil {
			return m.failure(id, model.WrapProblem("captureUnavailable", err))
		}
		m.capture = c
	}
	return m.activate(compiled, policy, remember)
}

func closeTransport(a *active) {
	a.clearExternalIP()
	if a.cancel != nil {
		a.cancel()
	}
	if a.transport != nil {
		a.transport.Close()
		a.transport = nil
	}
}

// A reconnect or single-profile switch replaces its entry without publishing an
// empty table or unloading the capture shared by the old and new session.
func (m *Manager) activate(compiled model.Profile, policy *routing.Policy, remember bool) error {
	id := compiled.ID
	a := &active{source: compiled, policy: policy, last: time.Now(), state: engine.Snapshot{State: "starting", Since: time.Now().Unix()}}
	a.bypassLAN = m.data.Settings.BypassLAN
	a.global = !compiled.Options.Local && m.data.Settings.Global
	if a.global {
		a.globalRules = m.data.Settings.Rules
	}
	ctx := m.openingContext(a)
	defer m.pending.Store(nil)
	old := m.sessions[id]
	if !m.data.Settings.MultiConnect {
		for _, session := range m.sessions {
			old = session
		}
	}
	if old != nil {
		old.state.State = "stopping"
		m.publish()
		old.finishUp()
		m.hook(ctx, old.source, "PreDown")
		delete(m.sessions, old.source.ID)
	}
	m.sessions[id] = a
	m.publishRoutes()
	m.publish()
	if old != nil {
		m.capture.StopProfile(old.source.ID)
		closeTransport(old)
		m.hook(ctx, old.source, "PostDown")
	}
	m.hook(ctx, a.source, "PreUp")
	if ctx.Err() != nil {
		return nil
	}
	transport, err := m.open(ctx, compiled)
	if err == nil {
		a.transport = transport
	}
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		// Failures after interception retain the selected loss policy until
		// manual disconnect or recovery. A preflight failure creates no session.
		a.state.State = "error"
		a.state.Problem = model.UserMessage(err)
		m.schedule(a)
		m.publishRoutes()
		m.logProfile(compiled.ID, "error", "Failed to start transport")
	} else {
		a.updateToken = storage.NewID()
		a.state = a.transport.Snapshot()
		m.publishRoutes()
		m.logProfile(compiled.ID, "info", "Profile enabled")
		m.postUp(a)
		m.updateExternalIP(a, time.Now())
	}
	if remember {
		if e := m.remember(); e != nil {
			m.log("error", "Failed to save the active profile list")
		}
	}
	m.publish()
	return err
}
func (m *Manager) failure(id string, err error) error {
	m.problems[id] = model.UserMessage(err)
	m.publish()
	return err
}

func (m *Manager) stop(id string, shutdown bool) error {
	a := m.sessions[id]
	if a == nil {
		delete(m.problems, id)
		m.publish()
		return nil
	}
	a.state.State = "stopping"
	m.publish()
	a.finishUp()
	m.hook(m.ctx, a.source, "PreDown")
	if m.capture != nil {
		m.capture.StopProfile(id)
	}
	delete(m.sessions, id)
	m.publishRoutes()
	closeTransport(a)
	if len(m.sessions) == 0 && m.capture != nil {
		_ = m.capture.Close()
		m.capture = nil
	}
	m.hook(m.ctx, a.source, "PostDown")
	delete(m.problems, id)
	m.logProfile(a.source.ID, "info", "Profile disabled")
	m.publish()
	if !shutdown {
		return m.remember()
	}
	return nil
}
func (m *Manager) stopAll(shutdown bool) error {
	for id := range m.sessions {
		_ = m.stop(id, true)
	}
	if !shutdown {
		return m.remember()
	}
	return nil
}

func (m *Manager) schedule(a *active) {
	a.attempts++
	a.next = time.Now().Add(time.Duration(min(60, 5<<min(a.attempts-1, 4))) * time.Second)
}
func (m *Manager) retry(a *active) {
	a.finishUp()
	a.updateToken = ""
	if m.capture != nil {
		m.capture.StopProfile(a.source.ID)
	}
	closeTransport(a)
	ctx := m.openingContext(a)
	defer m.pending.Store(nil)
	if ctx.Err() != nil {
		return
	}
	transport, err := m.open(ctx, a.source)
	if err != nil {
		a.state.Problem = model.UserMessage(err)
		a.state.State = "error"
		m.schedule(a)
		return
	}
	a.transport = transport
	a.updateToken = storage.NewID()
	a.state = transport.Snapshot()
	a.sum = model.Summary{}
	a.history = qualityWindow{}
	a.last = time.Now()
	a.next = time.Time{}
	m.logProfile(a.source.ID, "info", "Reconnecting")
}
func perSecond(delta uint64, elapsed time.Duration) uint64 {
	if elapsed <= 0 {
		return 0
	}
	return uint64(float64(delta) / elapsed.Seconds())
}

func (m *Manager) tick(now time.Time) {
	if len(m.sessions) == 0 {
		return
	}
	if m.capture != nil {
		select {
		case <-m.capture.Done():
			m.log("error", "Packet capture stopped. Traffic protection is unavailable")
			m.capture = nil
			for id := range m.sessions {
				_ = m.stop(id, true)
				m.problems[id] = model.Problem("captureStopped")
			}
			m.publish()
			return
		default:
		}
	}
	changed := false
	for _, a := range m.sessions {
		if m.stopping(a.source.ID) {
			continue
		}
		if a.transport != nil {
			next := a.transport.Snapshot()
			a.history.update(now, &next.Link)
			if next.State != a.state.State {
				changed = changed || next.State == "error" || a.state.State == "error"
				if next.State == "error" {
					m.schedule(a)
					if next.Problem != nil {
						m.logProfile(a.source.ID, "error", locales.ErrorText(next.Problem, "en"))
					}
				}
				if next.State == "connected" {
					a.attempts = 0
					a.next = time.Time{}
					m.logProfile(a.source.ID, "info", "Connection confirmed")
				}
			}
			a.state = next
		}
		if a.state.State == "error" && !a.next.IsZero() && !now.Before(a.next) {
			m.retry(a)
			changed = true
		}
		m.postUp(a)
		m.updateExternalIP(a, now)
		dt := now.Sub(a.last)
		if dt > 0 {
			a.sum.TxRate = perSecond(a.state.Tx-min(a.sum.Tx, a.state.Tx), dt)
			a.sum.RxRate = perSecond(a.state.Rx-min(a.sum.Rx, a.state.Rx), dt)
			a.sum.Tx, a.sum.Rx = a.state.Tx, a.state.Rx
			a.last = now
		}
	}
	if changed {
		m.publishRoutes()
	}
	// Reuse summaries for inactive profiles and never parse rules or commands on a timer.
	st := *m.view.Load()
	st.live = slices.Clone(st.live)
	for i := range st.live {
		item := &st.live[i]
		if a := m.sessions[item.ID]; a != nil {
			if item.State != a.state.State || !item.Problem.Equal(a.state.Problem) || item.ExternalIP != a.sum.ExternalIP {
				st.revise()
			}
			item.ExternalIP = a.sum.ExternalIP
			item.State = a.state.State
			item.Problem = a.state.Problem
			item.Since = a.state.Since
			item.Tx = a.sum.Tx
			item.Rx = a.sum.Rx
			item.TxRate = a.sum.TxRate
			item.RxRate = a.sum.RxRate
			item.Link = a.state.Link
		}
	}
	m.view.Store(&st)
}

// Keep configured startup lists intact across mode changes.
func startupIDs(s model.Settings, restore []string, selected string) []string {
	var ids []string
	switch s.Startup {
	case "selected":
		ids = s.AutoProfiles
	case "restore":
		ids = restore
		if !s.MultiConnect && slices.Contains(ids, selected) {
			return []string{selected}
		}
	}
	if !s.MultiConnect && len(ids) > 1 {
		return ids[:1]
	}
	return ids
}

// Profiles can be edited after setting the startup policy. A conflicting
// set must never select its winner based on the saved order.
func (m *Manager) autoConnect() {
	ids := startupIDs(m.data.Settings, m.data.Restore, m.data.Selected)
	if len(ids) == 0 {
		return
	}
	if err := checkGroup(ids, m.data.Settings, m.data); err != nil {
		for _, id := range ids {
			m.problems[id] = model.UserMessage(err)
		}
		m.log("error", "Auto-connect validation failed. Check the selected profiles")
		m.publish()
		return
	}
	for _, id := range ids {
		if m.stopping("") {
			return
		}
		if m.stopping(id) {
			continue
		}
		if e := m.connect(id, false); e != nil {
			m.logProfile(id, "error", "Failed to start profile automatically")
		}
	}
	// Before Windows finishes startup, a partial list must not invalidate
	// the previous successful restore point.
	if !m.stopping("") && len(m.sessions) == len(ids) && m.remember() != nil {
		m.log("error", "Failed to save the active profile list")
	}
}

// Run is called once by the service. Auto-connect is independent of window login.
func (m *Manager) Run() {
	m.op.Lock()
	if !m.closed && !m.offline {
		m.autoConnect()
	}
	m.op.Unlock()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case now := <-tick.C:
			if m.op.TryLock() {
				if !m.closed {
					m.tick(now)
				}
				m.op.Unlock()
			}
		}
	}
}
func (m *Manager) Close() {
	m.draining.Store(true)
	m.interrupt("")
	m.op.Lock()
	defer m.op.Unlock()
	if m.closed {
		return
	}
	m.closed = true
	_ = m.stopAll(true)
	m.cancel()
}
