// Package service owns profile state and a single immutable forwarding
// table. The GUI is a client of this package, never the network authority.
package service

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tungsten/internal/engine"
	"tungsten/internal/model"
	"tungsten/internal/packet"
	"tungsten/internal/routing"
	"tungsten/internal/storage"
)

type runtime interface {
	Dial(context.Context, string, string) (net.Conn, error)
	DialUpdate(context.Context, string) (net.Conn, error)
	LookupExternalIP(context.Context, engine.IPProvider) engine.ExternalIPResult
	Snapshot() engine.Snapshot
	Close()
}

type capture interface {
	Close() error
	StopProfile(string)
	Invalidate()
	Done() <-chan struct{}
}

type active struct {
	source      model.Profile
	updateToken string
	policy      *routing.Policy
	transport   runtime
	cancel      context.CancelFunc
	state       engine.Snapshot
	sum         model.Summary
	lookup      ipLookup
	last        time.Time
	next        time.Time
	attempts    int
	failover    failoverState
	history     qualityWindow
	upFired     bool
	stopUp      func()
	global      bool
	globalRules model.Rules
	bypassLAN   bool
}

// Keep the rule source and the actual global inputs applied at connection
// time. Publishing a snapshot must never rebuild the indexes of a running
// policy or replace the live configuration with a newly saved draft.
func (a *active) changed(p model.Profile, s model.Settings) bool {
	if p.Source != a.source.Source {
		return true
	}
	if (p.Options.BypassLAN == "" || p.Options.BypassLAN == "inherit") && a.bypassLAN != s.BypassLAN {
		return true
	}
	if p.Options.Local {
		return false
	}
	if a.global != s.Global {
		return true
	}
	if !a.global {
		return false
	}
	r := a.globalRules
	return !slices.Equal(r.Apps, s.Rules.Apps) || !slices.Equal(r.ExcludeApps, s.Rules.ExcludeApps) ||
		!slices.Equal(r.Nets, s.Rules.Nets) || !slices.Equal(r.ExcludeNets, s.Rules.ExcludeNets)
}

type opening struct {
	id     string
	fromID string
	cancel context.CancelFunc
}
type stopWaiter struct {
	count       int
	interrupted bool // the requested profile's replacement was already stopped
}
type routeTable struct {
	candidates []routing.Candidate
	profiles   map[string]*profileRoutes
}

type profileRoutes struct {
	standard   packet.Route
	dns4, dns6 *packet.Route
}

// Published states are immutable. Only the small array of active entries
// (at most five) needs a new backing store on each statistics tick.
type published struct {
	base      model.State
	live      []model.Summary
	positions []int
}

func (v *published) revise() { v.base.Revision = storage.NewID() }

type Manager struct {
	op             sync.Mutex
	pending        atomic.Pointer[opening]
	draining       atomic.Bool
	stopMu         sync.Mutex
	stopWaiters    map[string]*stopWaiter
	ctx            context.Context
	cancel         context.CancelFunc
	dir, driver    string
	offline        bool
	closed         bool
	recovery       bool
	data           storage.Data
	sessions       map[string]*active
	panelOpened    time.Time
	panelUntil     time.Time
	problems       map[string]*model.UserError
	failoverID     string
	failoverErrors []model.FailoverEvent
	capture        capture
	view           atomic.Pointer[published]
	routes         atomic.Pointer[routeTable]
	journal        logBuffer
	runScript      func(context.Context, string) error
	open           func(context.Context, model.Profile) (runtime, error)
	intercept      func(context.Context, string, packet.Decide) (capture, error)
}

func New(dir, driver string, offline bool) (*Manager, error) {
	d, err := storage.Load(dir)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{ctx: ctx, cancel: cancel, dir: dir, driver: driver, offline: offline, data: d, sessions: map[string]*active{}, problems: map[string]*model.UserError{}}
	m.stopWaiters = make(map[string]*stopWaiter)
	m.runScript = executeScript
	m.open = func(ctx context.Context, p model.Profile) (runtime, error) {
		if c, ok := m.capture.(*packet.Capture); ok {
			return engine.OpenWithTransport(ctx, p, c.TransportPort())
		}
		return engine.Open(ctx, p)
	}
	m.intercept = func(ctx context.Context, path string, fn packet.Decide) (capture, error) {
		return packet.StartWithTransport(ctx, path, fn, m.transportPlan())
	}
	if m.find(d.Selected) == nil && len(d.Profiles) != 0 {
		m.data.Selected = d.Profiles[0].ID
	}
	m.publishRoutes()
	m.publish()
	return m, nil
}
func (m *Manager) find(id string) *model.Profile {
	for i := range m.data.Profiles {
		if m.data.Profiles[i].ID == id {
			return &m.data.Profiles[i]
		}
	}
	return nil
}

// No disk, IPC, or settings lock on the path from an intercepted packet.
func (m *Manager) decide(f packet.Flow) packet.Route {
	t := m.routes.Load()
	if t == nil || len(t.candidates) == 0 {
		return packet.Route{}
	}
	addr := f.Destination.Addr()
	dns := f.Destination.Port() == 53
	var r routing.Result
	if dns {
		r = routing.DNS(t.candidates, f.App, addr)
	} else {
		r = routing.Select(t.candidates, f.App, addr)
	}
	if r.ID == "" {
		return packet.Route{}
	}
	p := t.profiles[r.ID]
	if r.Block || p == nil {
		return packet.Route{Profile: r.ID, Block: true}
	}
	if dns && p.dns4 != nil {
		if addr.Unmap().Is6() {
			return *p.dns6
		}
		return *p.dns4
	}
	return p.standard
}

func (m *Manager) publishRoutes() {
	t := &routeTable{profiles: make(map[string]*profileRoutes, len(m.sessions))}
	// Shared DNS priority follows saved profile order, never connection timing.
	for i := range m.data.Profiles {
		id := m.data.Profiles[i].ID
		a := m.sessions[id]
		if a == nil {
			continue
		}
		// Hold traffic during an immediate handoff. A delay or a rejected
		// switch uses the profile's normal loss policy.
		switching := a.failover.pending && a.next.IsZero()
		t.candidates = append(t.candidates, routing.Candidate{Policy: a.policy, Failed: a.state.State == "error" && !switching})
		p := &profileRoutes{standard: packet.Route{Profile: id, Block: a.transport == nil || switching}}
		if a.transport != nil {
			p.standard.Dial = a.transport.Dial
		}
		if servers := a.policy.Resolvers; len(servers) != 0 {
			p.dns4 = packet.DNSRoute(p.standard, servers, false)
			p.dns6 = packet.DNSRoute(p.standard, servers, true)
		}
		t.profiles[id] = p
	}
	m.routes.Store(t)
	if m.capture != nil {
		m.capture.Invalidate()
	}
}
func endpoint(p model.Profile) string {
	e := p.Fields["Endpoint"]
	if e == "" && p.Fields["Server"] != "" {
		e = net.JoinHostPort(strings.Trim(p.Fields["Server"], "[]"), p.Fields["Port"])
	}
	if strings.ContainsAny(e, "@/?#\\\r\n") || len(e) > 320 {
		return ""
	}
	return e
}
func (m *Manager) publish() {
	v := &published{live: make([]model.Summary, 0, len(m.sessions)), positions: make([]int, 0, len(m.sessions))}
	v.base = model.State{Online: !m.offline, Version: model.Version, Settings: m.data.Settings, Selected: m.data.Selected, Profiles: make([]model.Summary, 0, len(m.data.Profiles)), Logs: []model.Entry{}}
	v.revise()
	st := &v.base
	st.FailoverID = m.failoverID
	st.FailoverErrors = slices.Clone(m.failoverErrors)
	for _, p := range m.data.Profiles {
		a := m.sessions[p.ID]
		var item model.Summary
		if a != nil {
			if m.data.Settings.HideExternalIP || a.state.State != "connected" {
				a.clearExternalIP()
			}
			item = a.sum
			item.Link = a.state.Link
			item.State = a.state.State
			item.Active = true
			item.Problem = a.state.Problem
			item.Since = a.state.Since.Unix()
			item.Changed = a.changed(p, m.data.Settings)
			item.Local = a.source.Options.Local
			item.Global = a.global
			item.LiveKind = a.source.Kind
			item.Split = a.policy.Restricted()
			item.Endpoint = endpoint(a.source)
			if item.Changed {
				if saved := endpoint(p); saved != item.Endpoint {
					item.SavedEndpoint = &saved
				}
			}
		} else {
			item.State = "off"
			if message := m.problems[p.ID]; message != nil {
				item.State = "error"
				item.Problem = message
			}
			item.Local = p.Options.Local
			item.Global = !item.Local && m.data.Settings.Global
			item.Split = routing.Restricted(routing.Effective(p, m.data.Settings))
			item.Endpoint = endpoint(p)
		}
		item.ID, item.Name, item.Kind = p.ID, p.Name, p.Kind
		item.FallbackID = p.FallbackID
		item.HasScripts = hasCommands(p)
		item.Approved = !m.recovery && item.HasScripts && m.approved(p)
		if item.Active {
			v.positions = append(v.positions, len(st.Profiles))
			v.live = append(v.live, item)
		}
		st.Profiles = append(st.Profiles, item)
	}
	m.view.Store(v)
}
func (m *Manager) snapshot(revision string, logs bool, logRevision uint64) any {
	v := m.view.Load()
	if revision == "" || revision != v.base.Revision {
		return m.fullState(v, logs)
	}
	u := model.Updates{Revision: revision, Updates: v.live}
	if logs {
		u.Logs, u.LogRevision = m.journal.snapshot(v.base.Settings.LogLimit, logRevision)
	}
	return u
}

func (m *Manager) fullState(v *published, logs bool) model.State {
	st := v.base
	if len(v.live) > 0 {
		st.Profiles = slices.Clone(st.Profiles)
		for i, idx := range v.positions {
			st.Profiles[idx] = v.live[i]
		}
	}
	if logs {
		// A full state may follow a restart or a change to the entry limit.
		// Never rely on the caller's previous log revision in that case.
		st.Logs, st.LogRevision = m.journal.snapshot(st.Settings.LogLimit, 0)
	}
	return st
}
func (m *Manager) commit(d storage.Data) error {
	return m.persist(d, storage.Save)
}
func (m *Manager) commitIndex(d storage.Data) error {
	return m.persist(d, storage.SaveMetadata)
}
func (m *Manager) persist(d storage.Data, save func(string, storage.Data) error) error {
	if m.recovery {
		return errRecovery
	}
	if err := save(m.dir, d); err != nil {
		if errors.Is(err, storage.ErrRecoveryRequired) {
			// The attempted change may not have reached the index yet, or
			// cleanup after a commit may be incomplete. Never display an
			// unconfirmed change or use approvals before a successful Load.
			m.recovery = true
			m.log("error", "Write incomplete. Check storage permissions and free space. Writes and scripts are disabled until recovery")
			m.publish()
			return errRecovery
		}
		return model.Problem("saveData")
	}
	m.applyData(d)
	return nil
}

var errRecovery = model.Problem("storageRecovery")

func (m *Manager) recoverStorage() error {
	d, e := storage.Load(m.dir)
	if e != nil {
		return errRecovery
	}
	m.applyData(d)
	m.recovery = false
	m.publish()
	return nil
}

// Keep active routing inputs intact, including unsaved differences between
// the running session and its stored profile. Never mutate a published policy.
func (m *Manager) applyData(d storage.Data) {
	previous := m.data.Settings.OnFailure
	m.data = d
	changed := false
	for id, a := range m.sessions {
		// Editing the live fallback can start or cancel an immediate
		// handoff on an already failed route without reopening it.
		if p := m.find(id); p != nil && a.source.FallbackID != p.FallbackID {
			a.source.FallbackID = p.FallbackID
			a.failover = failoverState{}
			if a.state.State == "error" {
				m.schedule(a, time.Now())
				changed = true
			}
		}
		mode := a.source.Options.OnFailure
		if previous == d.Settings.OnFailure || mode != "" && mode != "inherit" {
			continue
		}
		policy := *a.policy
		policy.Failure = d.Settings.OnFailure
		a.policy = &policy
		changed = true
	}
	m.failoverErrors = slices.DeleteFunc(m.failoverErrors, func(e model.FailoverEvent) bool {
		p := m.find(e.FromID)
		return p == nil || p.FallbackID != e.ToID
	})
	if changed {
		m.publishRoutes()
	}
}

func (m *Manager) remember() error {
	return m.rememberSwitch("", "")
}

// Persist the proposed group and selection together, before stopping the
// source. Other selections in multi-connect mode belong to the user.
func (m *Manager) rememberSwitch(from, to string) error {
	ids := make([]string, 0, len(m.sessions))
	for _, p := range m.data.Profiles {
		if p.ID == to || p.ID != from && m.sessions[p.ID] != nil {
			ids = append(ids, p.ID)
		}
	}
	d := m.data
	// A partial automatic startup keeps the last complete restore group
	// until the user explicitly connects or disconnects a profile.
	if from != "" && (len(d.Restore) != len(m.sessions) || slices.ContainsFunc(d.Restore, func(id string) bool { return m.sessions[id] == nil })) {
		ids = d.Restore
	}
	if to != "" && (!d.Settings.MultiConnect || d.Selected == from) {
		d.Selected = to
	}
	if d.Selected == m.data.Selected && slices.Equal(ids, m.data.Restore) {
		return nil
	}
	d.Restore = ids
	return m.commitIndex(d)
}

type logBuffer struct {
	mu      sync.Mutex
	entries []model.Entry
	head    int
	changes uint64
}

func (l *logBuffer) snapshot(limit int, known uint64) ([]model.Entry, uint64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	// Revision zero is reserved for a window without a cached journal.
	rev := l.changes + 1
	if known == rev {
		return nil, rev
	}
	n := min(max(0, limit), len(l.entries))
	out := make([]model.Entry, n)
	for i := range n {
		out[i] = l.entries[(l.head+len(l.entries)-n+i)%len(l.entries)]
	}
	return out, rev
}
func (l *logBuffer) clear() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = nil
	l.head = 0
	l.changes++
}
func (m *Manager) log(level, msg string) {
	m.logProfile("", level, msg)
}
func (m *Manager) logProfile(id, level, msg string) {
	switch m.data.Settings.LogLevel {
	case "error":
		if level != "error" {
			return
		}
	case "warning":
		if level != "error" && level != "warning" {
			return
		}
	case "info":
		if level == "debug" {
			return
		}
	}
	m.journal.append(id, level, msg)
}
func (l *logBuffer) append(id, level, msg string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.changes++
	entry := model.Entry{ProfileID: id, At: time.Now().Unix(), Level: level, Message: msg}
	if len(l.entries) == model.MaxLogEntries {
		l.entries[l.head] = entry
		l.head = (l.head + 1) % len(l.entries)
	} else {
		l.entries = append(l.entries, entry)
	}
}
