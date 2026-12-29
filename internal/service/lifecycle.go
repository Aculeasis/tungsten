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
	return m.prepareReplacing(p, p.ID)
}

func (m *Manager) prepareReplacing(p model.Profile, replacing string) (model.Profile, *routing.Policy, error) {
	if m.offline {
		return p, nil, model.Problem("connectionService")
	}
	q, err := routing.Compile(p, m.data.Settings)
	if err != nil {
		return p, nil, err
	}
	list := []*routing.Policy{q}
	for _, a := range m.sessions {
		if m.data.Settings.MultiConnect && a.source.ID != replacing {
			list = append(list, a.policy)
		}
	}
	// If multiple profiles conflict, report the same one on every retry.
	slices.SortFunc(list[1:], func(a, b *routing.Policy) int { return strings.Compare(a.ID, b.ID) })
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
	if m.stopWaiters[id] == nil {
		m.stopWaiters[id] = new(stopWaiter)
	}
	m.stopWaiters[id].count++
	m.stopMu.Unlock()
	m.interrupt(id)
}

func (m *Manager) dequeueStop(id string) bool {
	m.stopMu.Lock()
	defer m.stopMu.Unlock()
	w := m.stopWaiters[id]
	w.count--
	if w.count == 0 {
		delete(m.stopWaiters, id)
	}
	return w.interrupted
}

func (m *Manager) stopping(id string) bool {
	m.stopMu.Lock()
	defer m.stopMu.Unlock()
	return m.draining.Load() || m.stopWaiters[""] != nil || m.stopWaiters[id] != nil
}

// Mutations are serialized, but a Stop request must be able to interrupt
// a slow PreUp, resolver, or transport open before waiting on that lock.
func (m *Manager) interrupt(id string) {
	if op := m.pending.Load(); op != nil && (id == "" || op.id == id || op.fromID == id) {
		op.cancel()
	}
}

func (m *Manager) openingContext(a *active, fromID string) context.Context {
	ctx, cancel := context.WithCancel(m.ctx)
	a.cancel = cancel
	m.pending.Store(&opening{id: a.source.ID, fromID: fromID, cancel: cancel})
	if m.stopping(a.source.ID) || fromID != "" && m.stopping(fromID) {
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
	return m.activate(compiled, policy, remember, nil)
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
func (m *Manager) activate(compiled model.Profile, policy *routing.Policy, remember bool, failed *active) error {
	id := compiled.ID
	now := time.Now()
	a := &active{source: compiled, policy: policy, last: now, state: engine.Snapshot{State: "starting", Since: now}}
	a.bypassLAN = m.data.Settings.BypassLAN
	a.global = !compiled.Options.Local && m.data.Settings.Global
	if a.global {
		a.globalRules = m.data.Settings.Rules
	}
	var fromID string
	old := m.sessions[id]
	if failed != nil {
		old = failed
		fromID = failed.source.ID
		a.failover.switches = failed.failover.switches + 1
	} else if !m.data.Settings.MultiConnect {
		for _, session := range m.sessions {
			old = session
		}
	}
	ctx := m.openingContext(a, fromID)
	defer func() {
		m.pending.Store(nil)
		// The panel may still display the old profile during an automatic
		// replacement. A stop for it must not leave the new transport running.
		if failed != nil && !m.stopping(id) {
			m.stopMu.Lock()
			stop := m.stopWaiters[fromID]
			m.stopMu.Unlock()
			if stop != nil {
				m.stop(id)
				stop.interrupted = true // read under the operation lock
			}
		}
	}()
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
	err := m.openTransport(ctx, a)
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		m.logProfile(id, "error", "Failed to start transport")
	} else {
		if failed != nil && a.state.State != "error" {
			m.failoverID = storage.NewID()
			m.logProfile(id, "info", "Switched to fallback profile")
		}
		m.logProfile(id, "info", "Profile enabled")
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

func (m *Manager) stop(id string) bool {
	a := m.sessions[id]
	if a == nil {
		delete(m.problems, id)
		m.publish()
		return false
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
	return true
}
func (m *Manager) stopAll() {
	for id := range m.sessions {
		m.stop(id)
	}
}

func (m *Manager) retry(a *active) {
	a.finishUp()
	a.updateToken = ""
	if m.capture != nil {
		m.capture.StopProfile(a.source.ID)
	}
	closeTransport(a)
	ctx := m.openingContext(a, "")
	defer m.pending.Store(nil)
	if m.openTransport(ctx, a) == nil {
		m.logProfile(a.source.ID, "info", "Reconnecting")
	}
}

// First start and retries use the same error policy and route publication.
// Only the first start runs PreUp and changes the saved group.
func (m *Manager) openTransport(ctx context.Context, a *active) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	transport, err := m.open(ctx, a.source)
	if err == nil {
		a.transport = transport
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	now := time.Now()
	if err != nil {
		a.state.Problem = model.UserMessage(err)
		a.state.State = "error"
	} else {
		a.updateToken = storage.NewID()
		a.state = transport.Snapshot()
		a.sum = model.Summary{}
		a.history = qualityWindow{}
		a.last = now
		a.next = time.Time{}
	}
	if a.state.State == "error" {
		m.schedule(a, now)
	}
	m.publishRoutes()
	m.postUp(a)
	m.updateExternalIP(a, now)
	return err
}
func perSecond(delta uint64, elapsed time.Duration) uint64 {
	if elapsed <= 0 {
		return 0
	}
	return uint64(float64(delta) / elapsed.Seconds())
}

// Sample once per tick and again before tearing down a failed transport.
// Return whether routing crossed the error boundary.
func (m *Manager) observe(a *active, now time.Time) bool {
	if a.transport == nil {
		return false
	}
	old := a.state.State
	a.state = a.transport.Snapshot()
	if old == a.state.State {
		return false
	}
	if a.state.State == "error" {
		m.schedule(a, now)
		if a.state.Problem != nil {
			m.logProfile(a.source.ID, "error", locales.ErrorText(a.state.Problem, "en"))
		}
		return true
	}
	a.next = time.Time{}
	a.failover.pending = false
	if a.state.State == "connected" {
		a.attempts = 0
		m.logProfile(a.source.ID, "info", "Connection confirmed")
	}
	return old == "error"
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
				m.stop(id)
				m.problems[id] = model.Problem("captureStopped")
			}
			m.publish()
			return
		default:
		}
	}
	changed := false
	var due []*active
	for _, a := range m.sessions {
		if m.stopping(a.source.ID) {
			continue
		}
		if m.observe(a, now) {
			changed = true
		}
		if a.transport != nil {
			a.history.update(now, &a.state.Link)
		}
		if a.state.State == "error" && !now.Before(a.next) {
			due = append(due, a)
		}
		// The transport can disconnect and reconnect between two polls.
		if (a.failover.switches > 0 || a.failover.rejected != nil) && a.state.State == "connected" && now.Sub(a.state.Since) >= time.Minute {
			a.failover = failoverState{}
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
	// Restore recovered routes before a sibling can publish its stopping
	// state and block on a hook. Replacements can change the session map.
	if changed {
		m.publishRoutes()
	}
	for _, a := range due {
		if a.failover.pending {
			m.tryFailover(a, now)
			if !a.failover.pending {
				m.publishRoutes()
			}
		} else if !m.stopping(a.source.ID) {
			if m.observe(a, now) {
				m.publishRoutes()
			} else {
				m.retry(a)
			}
		}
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
			item.Since = a.state.Since.Unix()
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
		case <-tick.C:
			if m.op.TryLock() {
				if !m.closed {
					// Resolving a replacement or running a hook may have
					// delayed this tick. Start delays at observation time.
					m.tick(time.Now())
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
	m.stopAll()
	m.cancel()
}
