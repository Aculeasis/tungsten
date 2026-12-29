package service

import (
	"reflect"
	"time"

	"tungsten/internal/model"
)

// Call exposes the same document commands in the offline editor and the
// installed client. The named pipe, never the request, determines privilege.
func (m *Manager) Call(req model.Request, elevated bool) (any, error) {
	if elevated != (req.Method == "approvePreview" || req.Method == "approve") {
		return nil, model.Problem("servicePermission")
	}
	switch req.Method {
	case "state":
		if req.PanelVisible {
			m.notePanel(time.Now())
		}
		return m.snapshot(req.Revision, req.Logs, req.LogRevision), nil
	case "clearLogs":
		m.journal.clear()
		return true, nil
	case "updateRoute":
		// Startup and profile hooks can hold op for a long time. Let the
		// desktop retry instead of queuing an update check behind them.
		if !m.op.TryLock() {
			// A connection visible before a stop or a cancelled start must
			// not turn into permission for a direct request on the next poll.
			if v := m.view.Load(); m.pending.Load() != nil || v != nil && len(v.live) != 0 {
				return model.UpdateRoute{Waiting: true}, nil
			}
			return model.UpdateRoute{Busy: true}, nil
		}
		defer m.op.Unlock()
		if m.closed || m.draining.Load() {
			return nil, model.Problem("serviceStopped")
		}
		return m.updateRoute(req.ID)
	case "updateDial":
		return m.updateDial(req)
	case "preview":
		p, err := parseInput(req.Profile, req.Mode, false)
		p.Revision = req.Profile.Revision
		return p, err
	case "stop":
		if req.ID == "" {
			return nil, errNotFound
		}
	case "stopAll":
		req.ID = ""
	}
	stopping := req.Method == "stop" || req.Method == "stopAll"
	if stopping {
		m.queueStop(req.ID)
	}
	m.op.Lock()
	defer m.op.Unlock()
	interrupted := stopping && m.dequeueStop(req.ID)
	if m.closed || m.draining.Load() {
		return nil, model.Problem("serviceStopped")
	}
	// An unavailable store can itself prevent switching. Acknowledging
	// the dialog touches only memory and must work during recovery.
	if req.Method == "ackFailover" {
		m.ackFailover(req.ID)
		return true, nil
	}
	if m.recovery && !stopping {
		if err := m.recoverStorage(); err != nil {
			return nil, err
		}
	}
	switch req.Method {
	case "read", "approvePreview":
		p := m.find(req.ID)
		if p == nil {
			return nil, errNotFound
		}
		if elevated {
			preview, err := approvePreview(*p)
			preview.Language = m.data.Settings.Language
			return preview, err
		}
		return editableProfile(*p), nil
	case "export", "exportAll":
		return m.export(req.ID, req.Method == "exportAll")
	case "start":
		return true, m.connect(req.ID, true)
	case "stop":
		// An interrupted replacement may already have stopped both profiles.
		// The original caller still needs the result of saving the group.
		if !m.stop(req.ID) && !interrupted {
			return true, nil
		}
		return true, m.remember()
	case "stopAll":
		m.stopAll()
		return true, m.remember()
	case "moveProfile":
		return true, m.moveProfile(req.ID, req.BeforeID)
	case "select":
		if m.find(req.ID) == nil {
			return nil, errNotFound
		}
		if m.data.Selected == req.ID {
			return true, nil
		}
		if !m.data.Settings.MultiConnect && len(m.sessions) != 0 {
			return true, m.connect(req.ID, true)
		}
		d := m.data
		d.Selected = req.ID
		if err := m.commitIndex(d); err != nil {
			return nil, err
		}
		// Idle selection and multi-connect browsing leave routes alone.
		st := *m.view.Load()
		st.base.Selected = d.Selected
		st.revise()
		m.view.Store(&st)
		return true, nil
	}
	defer m.publish()
	switch req.Method {
	case "approve":
		return true, m.approve(req.ID, req.Digest)
	case "revoke":
		// Revocation can only reduce the authority of an existing profile.
		// Never pass a request-supplied digest from the regular pipe.
		return true, m.approve(req.ID, "")
	case "rename", "delete", "duplicate":
		return m.change(req.ID, req.Name, req.Method)
	case "save":
		return m.save(req)
	case "settings":
		// A restore may still be committing when the client loses its reply.
		// Compare under op, after the restore, without racing a state poll.
		if req.SettingsBase != nil && !reflect.DeepEqual(*req.SettingsBase, m.data.Settings) {
			return nil, model.Problem("settingsChanged")
		}
		return true, m.update(req.Settings)
	case "import":
		return m.importProfiles(req)
	default:
		return nil, model.Problem("unknownCommand")
	}
}
