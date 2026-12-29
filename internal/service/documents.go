package service

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"tungsten/internal/engine"
	"tungsten/internal/model"
	"tungsten/internal/profile"
	"tungsten/internal/routing"
	"tungsten/internal/storage"
)

var errNotFound = model.Problem("profileMissing")
var errNameTaken = model.Problem("profileNameTaken")

// Imports can replace a document under the same ID. Include its fallback
// link so a stale editor cannot undo a deletion or a metadata-only edit.
func editableProfile(p model.Profile) model.Profile {
	h := sha256.New()
	h.Write([]byte(p.Name))
	h.Write([]byte{0})
	h.Write([]byte(p.Source))
	h.Write([]byte{0})
	h.Write([]byte(p.FallbackID))
	p.Revision = hex.EncodeToString(h.Sum(nil))
	return p
}

func indexOf(d storage.Data, id string) int {
	return slices.IndexFunc(d.Profiles, func(p model.Profile) bool { return p.ID == id })
}
func nameIndex(d storage.Data, name, kind string) int {
	return slices.IndexFunc(d.Profiles, func(p model.Profile) bool { return p.Kind == kind && strings.EqualFold(name, p.Name) })
}

// A batch only appends or replaces in place, so the indexes stay valid.
// Long names can share a stem after reserving space for a copy number.
type profileNames struct {
	index map[string]int
	last  map[copySeries]int
}

type copySeries struct {
	stem  string
	width int
}

func indexNames(profiles []model.Profile) profileNames {
	n := profileNames{index: make(map[string]int, len(profiles)), last: make(map[copySeries]int)}
	for i, p := range profiles {
		n.index[p.NameKey()] = i
	}
	return n
}

func (n profileNames) copyName(p model.Profile) string {
	name := p.Name
	for i := 1; ; i++ {
		suffix := "(" + strconv.Itoa(i) + ")"
		p.Name = name
		remaining := model.MaxNameUnits - len(suffix)
		for pos, r := range name {
			remaining -= utf16.RuneLen(r)
			if remaining < 0 {
				p.Name = name[:pos]
				break
			}
		}
		// Moving from (9) to (10) can shorten the stem. Keep separate
		// counters so a shorter name can still use its first free number.
		k := copySeries{p.NameKey(), len(suffix)}
		if last := n.last[k]; last >= i {
			i = last
			continue
		}
		if _, taken := n.index[k.stem+suffix]; !taken {
			n.last[k] = i
			return p.Name + suffix
		}
	}
}
func (m *Manager) clone() storage.Data {
	d := m.data
	d.Profiles = slices.Clone(d.Profiles)
	d.Approvals = maps.Clone(d.Approvals)
	return d
}

// Anchor the insertion to a profile identity, even if an import or deletion
// changed the list since the last snapshot. An empty anchor means the end.
func (m *Manager) moveProfile(id, beforeID string) error {
	d := m.data
	from, to := indexOf(d, id), len(d.Profiles)
	if beforeID != "" {
		to = indexOf(d, beforeID)
	}
	if from < 0 || to < 0 {
		return errNotFound
	}
	if to > from {
		to--
	}
	if from == to {
		return nil
	}
	p := d.Profiles[from]
	rest := slices.Delete(slices.Clone(d.Profiles), from, from+1)
	d.Profiles = slices.Insert(rest, to, p)
	if err := m.persist(d, storage.SaveProfileOrder); err != nil {
		return err
	}
	// Shared DNS follows the order of the live profiles.
	if m.sessions[id] != nil && len(m.sessions) > 1 {
		m.publishRoutes()
	}
	m.publish()
	return nil
}

func (m *Manager) change(id, name, kind string) (any, error) {
	d := m.clone()
	i := indexOf(d, id)
	if i < 0 {
		return nil, errNotFound
	}
	p := d.Profiles[i]
	if kind != "duplicate" && m.sessions[id] != nil {
		return nil, model.Problem("disconnectFirst")
	}
	switch kind {
	case "delete":
		d.Profiles = slices.Delete(d.Profiles, i, i+1)
		for i := range d.Profiles {
			if d.Profiles[i].FallbackID == id {
				d.Profiles[i].FallbackID = ""
			}
		}
		if d.Selected == id {
			d.Selected = ""
			if len(d.Profiles) > 0 {
				d.Selected = d.Profiles[min(i, len(d.Profiles)-1)].ID
			}
		}
		d.Settings.AutoProfiles = slices.DeleteFunc(slices.Clone(d.Settings.AutoProfiles), func(item string) bool { return item == id })
		d.Restore = slices.DeleteFunc(slices.Clone(d.Restore), func(item string) bool { return item == id })
		delete(d.Approvals, id)
	case "rename":
		if err := model.ValidProfileName(name); err != nil {
			return nil, err
		}
		if j := nameIndex(d, name, p.Kind); j >= 0 && j != i {
			return nil, errNameTaken
		}
		d.Profiles[i].Name = name
	case "duplicate":
		if len(d.Profiles) >= model.MaxProfilesPerImport {
			return nil, model.Problem("storeLimit")
		}
		p.ID = storage.NewID()
		p.Name = indexNames(d.Profiles).copyName(p)
		if err := model.ValidProfileName(p.Name); err != nil {
			return nil, err
		}
		d.Profiles = append(d.Profiles, p)
	default:
		return nil, model.Problem("unknownOperation")
	}
	if err := m.commit(d); err != nil {
		return nil, err
	}
	if kind == "duplicate" {
		return editableProfile(p), nil
	}
	delete(m.problems, id)
	return true, nil
}

func validateTransport(p model.Profile) error {
	if err := profile.ValidateEndpoint(p); err != nil {
		return err
	}
	return engine.Validate(p)
}

func parseInput(p model.Profile, mode string, backup bool) (model.Profile, error) {
	var q model.Profile
	var e error
	if len(p.Source) > model.MaxProfileBytes {
		return q, model.Problem("documentSize")
	}
	switch mode {
	case "text":
		switch {
		case backup:
			q, e = profile.Parse(p.Name, p.Source)
		case p.ID == "" && p.Fields == nil:
			q, e = profile.ParseNew(p.Name, p.Source)
		default:
			// A draft already has its defaults. Do not reinstate removed
			// DNS or networks when switching modes or saving.
			q, e = profile.ParseEdit(p.Name, p.Source)
		}
		q.ID, q.FallbackID = p.ID, p.FallbackID
	case "form":
		q, e = profile.Render(p)
	default:
		e = model.Problem("documentMode")
	}
	if e != nil {
		return q, e
	}
	if len(q.Source) > model.MaxProfileBytes {
		return q, model.Problem("documentSize")
	}
	if q.Native != "" {
		if err := validateTransport(q); err != nil {
			return q, err
		}
	}
	// Validate the rules being edited even if this profile currently
	// inherits its routes. Old backups may contain an incomplete WG peer.
	// Keep it available for repair, still blocked by its empty Native.
	check := q
	if !backup {
		check.Options.Local = true
	} else if q.Native == "" && (q.Kind == "wg" || q.Kind == "awg") && len(q.Options.Rules.Nets) == 0 {
		check.Options.Local = false
	}
	if _, err := routing.Compile(check, model.DefaultSettings()); err != nil {
		return q, err
	}
	if ts := q.Fields["ScriptExecTimeout"]; ts != "" {
		n, e := strconv.Atoi(ts)
		if e != nil || n < 1 || n > 600 {
			return q, model.Problem("scriptTimeout")
		}
	}
	return q, nil
}
func (m *Manager) save(req model.Request) (model.Profile, error) {
	p := req.Profile
	i := indexOf(m.data, p.ID)
	if i < 0 && (p.ID != "" || req.Mode == "fallback") {
		return p, errNotFound
	}
	if i >= 0 && p.Revision != editableProfile(m.data.Profiles[i]).Revision {
		return p, model.Problem("profileChanged")
	}
	if p.FallbackID != "" && (p.FallbackID == p.ID || indexOf(m.data, p.FallbackID) < 0) {
		return p, model.Problem("invalidFallback")
	}
	var e error
	if req.Mode != "fallback" {
		p, e = parseInput(p, req.Mode, false)
		if e != nil {
			return p, e
		}
		if e = model.ValidProfileName(p.Name); e != nil {
			return p, e
		}
	}
	d := m.clone()
	if i >= 0 {
		old := &d.Profiles[i]
		// Editing the index must work even when a legacy document needs
		// repair. A form edit can also render back to the original source.
		if req.Mode == "fallback" || old.Name == p.Name && old.Source == p.Source && old.FallbackID != p.FallbackID {
			old.FallbackID = p.FallbackID
			return editableProfile(*old), m.commitIndex(d)
		}
	}
	if j := nameIndex(d, p.Name, p.Kind); j >= 0 && j != i {
		return p, errNameTaken
	}
	active := m.sessions[p.ID] != nil
	var prepared model.Profile
	var policy *routing.Policy
	if active && req.Reconnect {
		if prepared, policy, e = m.prepared(p); e != nil {
			return p, e
		}
	}
	if i < 0 {
		if len(d.Profiles) >= model.MaxProfilesPerImport {
			return p, model.Problem("storeLimit")
		}
		p.ID = storage.NewID()
		d.Profiles = append(d.Profiles, p)
		if d.Selected == "" {
			d.Selected = p.ID
		}
	} else {
		if d.Approvals[p.ID] != "" && scriptDigest(d.Profiles[i]) != scriptDigest(p) {
			delete(d.Approvals, p.ID)
		}
		d.Profiles[i] = p
	}
	if e = m.commit(d); e != nil {
		return p, e
	}
	delete(m.problems, p.ID)
	if active && req.Reconnect {
		if e = m.activate(prepared, policy, false, nil); e != nil {
			return p, model.WrapProblem("changesSaved", e)
		}
	}
	return editableProfile(p), nil
}

func checkSettings(s model.Settings, d storage.Data) error {
	if len(s.AutoProfiles) > model.MaxActive {
		return model.Problem("profileLimit")
	}
	if !s.Valid() {
		return model.Problem("invalidSettings")
	}
	if err := routing.ValidateRules(s.Rules); err != nil {
		return err
	}
	for _, id := range s.AutoProfiles {
		if indexOf(d, id) < 0 {
			return errNotFound
		}
	}
	if s.Startup == "selected" {
		return checkGroup(startupIDs(s, nil, ""), s, d)
	}
	return nil
}
func checkGroup(ids []string, s model.Settings, d storage.Data) error {
	var list []*routing.Policy
	for _, id := range ids {
		i := indexOf(d, id)
		if i < 0 {
			return errNotFound
		}
		q, e := routing.Compile(d.Profiles[i], s)
		if e != nil {
			return e
		}
		list = append(list, q)
	}
	return routing.Check(list)
}
func (m *Manager) update(s model.Settings) error {
	if e := checkSettings(s, m.data); e != nil {
		return e
	}
	d := m.data
	d.Settings = s
	if !s.MultiConnect {
		if len(m.sessions) > 1 {
			return model.Problem("singleConnection")
		}
		for id := range m.sessions {
			d.Selected = id
		}
	}
	if s.Encryption == m.data.Settings.Encryption {
		return m.commitIndex(d)
	}
	return m.commit(d)
}

func (m *Manager) export(id string, all bool) (model.ImportFile, error) {
	if all {
		zip, e := storage.Export(m.data)
		return model.ImportFile{Name: "Tungsten.zip", Data: zip}, e
	}
	p := m.find(id)
	if p == nil {
		return model.ImportFile{}, errNotFound
	}
	// A display name may start with whitespace. Suggest a safe basename
	// without changing the saved name or the backup's profile references.
	name := strings.TrimSpace(p.Name)
	if model.ValidProfileName(name) != nil {
		name = "Tungsten"
	}
	return model.ImportFile{Name: name + storage.SourceExtension(p.Kind), Data: []byte(p.Source)}, nil
}
