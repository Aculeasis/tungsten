package service

import (
	"slices"
	"time"

	"tungsten/internal/model"
	"tungsten/internal/storage"
)

// Only the switch count follows a chain. A new proxy can be ready without
// having received a single reply, so opening it must not reset the delay.
type failoverState struct {
	switches int
	pending  bool
	rejected *model.UserError
}

func (m *Manager) schedule(a *active, now time.Time) {
	if id := a.source.FallbackID; id != "" && m.sessions[id] == nil {
		a.failover.pending = true
		a.next = time.Time{} // Immediate handoff, no interval on the direct route.
		// Once rejected, recheck after ordinary retries without charging
		// the chain delay again for the same failed switch.
		if n := a.failover.switches; n > 0 && (a.failover.rejected == nil || a.attempts == 0) {
			a.next = now.Add(time.Duration(min(300, 10<<min(n-1, 5))) * time.Second)
		}
		return
	}
	a.scheduleRetry(now)
}

func (a *active) scheduleRetry(now time.Time) {
	a.failover.pending = false
	a.attempts++
	a.next = now.Add(time.Duration(min(60, 5<<min(a.attempts-1, 4))) * time.Second)
}

func (m *Manager) tryFailover(a *active, now time.Time) {
	from, to := a.source.ID, a.source.FallbackID
	if m.stopping(from) {
		return
	}
	// A second source may have claimed this destination in the same tick.
	if to == "" || m.sessions[to] != nil || m.stopping(to) {
		a.scheduleRetry(now)
		return
	}
	target := m.find(to)
	if target == nil {
		m.rejectFailover(a, errNotFound, now)
		return
	}
	compiled, policy, err := m.prepareReplacing(*target, from)
	if m.stopping(from) || m.stopping(to) {
		a.scheduleRetry(now)
		return
	}
	// Record a recovery during preflight so a new outage gets a new delay.
	if m.observe(a, now) {
		return
	}
	if err == nil {
		err = m.rememberSwitch(from, to)
	}
	if err != nil {
		m.rejectFailover(a, err, now)
		return
	}
	// The switch is committed. A failure opening the replacement is a
	// failure of that profile and follows its own rules on the next tick.
	m.problems[from] = a.state.Problem
	delete(m.problems, to)
	_ = m.activate(compiled, policy, false, a)
}

func (m *Manager) rejectFailover(a *active, err error, now time.Time) {
	a.scheduleRetry(now)
	problem := model.UserMessage(err)
	if problem.Equal(a.failover.rejected) {
		return
	}
	a.failover.rejected = problem
	// Conflict details may contain profile names, paths or networks. Only
	// the owner's dialog receives those arguments, never the journal.
	id := a.source.ID
	m.logProfile(id, "error", "Cannot switch to fallback profile ("+problem.Code+")")
	event := model.FailoverEvent{ID: storage.NewID(), FromID: id, ToID: a.source.FallbackID, Problem: problem}
	// Keep at most one outstanding dialog per source, even without a client.
	for i, prev := range m.failoverErrors {
		if prev.FromID == id {
			if prev.ToID != event.ToID || !prev.Problem.Equal(problem) {
				m.failoverErrors[i] = event
				m.publish()
			}
			return
		}
	}
	m.failoverErrors = append(m.failoverErrors, event)
	m.publish()
}

func (m *Manager) ackFailover(eventID string) {
	before := len(m.failoverErrors)
	m.failoverErrors = slices.DeleteFunc(m.failoverErrors, func(e model.FailoverEvent) bool { return e.ID == eventID })
	if len(m.failoverErrors) != before {
		m.publish()
	}
}
