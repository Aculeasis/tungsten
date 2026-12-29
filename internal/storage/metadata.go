package storage

import (
	"errors"
	"fmt"
	"os"

	"tungsten/internal/model"
	"tungsten/internal/routing"
)

// A cycle between distinct profiles is intentional. Check only the direct link.
func validFallback(id, target string, ids map[string]bool) bool {
	return target == "" || target != id && ids[target]
}

// validateMetadata checks references without reading profile documents.
func validateMetadata(d Data, ids map[string]bool) error {
	s := d.Settings
	if !s.Valid() || !model.ValidProfileList(d.Restore) {
		return errors.New("invalid storage settings")
	}
	if err := routing.ValidateRules(s.Rules); err != nil {
		return errors.New("invalid storage routing rules")
	}
	if d.Selected != "" && !ids[d.Selected] {
		return errors.New("selected profile is missing")
	}
	for i := range d.Profiles {
		p := &d.Profiles[i]
		if !validFallback(p.ID, p.FallbackID, ids) {
			return errors.New("invalid fallback profile")
		}
	}
	for _, list := range [][]string{d.Restore, s.AutoProfiles} {
		for _, id := range list {
			if !ids[id] {
				return errors.New("invalid restored or automatic profile")
			}
		}
	}
	if !validApprovals(d.Approvals, ids) {
		return errors.New("invalid local approvals")
	}
	return nil
}

// SaveMetadata updates only the index. The caller must serialize writes and
// supply the same ordered profile identities and encryption mode as the
// committed index. Fallback links belong to the index. Profile documents
// and derived fields are ignored. Pending recovery requires Load first.
func SaveMetadata(dir string, d Data) error {
	return saveMetadata(dir, d, false)
}

// SaveProfileOrder permits a permutation of the existing records, keeping
// each file bound to its original ID and name without opening the payload.
func SaveProfileOrder(dir string, d Data) error {
	return saveMetadata(dir, d, true)
}

func saveMetadata(dir string, d Data, reorder bool) error {
	if len(d.Profiles) > model.MaxProfilesPerImport {
		return errors.New("too many profiles")
	}
	ids := make(map[string]bool, len(d.Profiles))
	for _, p := range d.Profiles {
		if !validID(p.ID) || ids[p.ID] || model.ValidProfileName(p.Name) != nil {
			return errors.New("invalid profile identity")
		}
		ids[p.ID] = true
	}
	if err := validateMetadata(d, ids); err != nil {
		return err
	}
	abs, err := checkDirectory(dir, false)
	if errors.Is(err, os.ErrNotExist) {
		if len(d.Profiles) != 0 {
			return errors.New("storage index is missing")
		}
		return Save(dir, d)
	}
	if err != nil {
		return err
	}
	m, err := readManifest(abs)
	if errors.Is(err, os.ErrNotExist) {
		if len(d.Profiles) != 0 {
			return fmt.Errorf("%w: storage index is missing", ErrRecoveryRequired)
		}
		// Save checks for orphan payloads before creating the first index.
		return Save(abs, d)
	}
	if err != nil {
		return err
	}
	if m.Pending {
		return fmt.Errorf("%w: pending cleanup", ErrRecoveryRequired)
	}
	if m.Settings.Encryption != d.Settings.Encryption || len(m.Profiles) != len(d.Profiles) {
		return errors.New("profile list or encryption mode changed")
	}
	if reorder {
		byID := make(map[string]record, len(m.Profiles))
		for _, r := range m.Profiles {
			byID[r.ID] = r
		}
		for i, p := range d.Profiles {
			m.Profiles[i] = byID[p.ID]
		}
	}
	for i, r := range m.Profiles {
		p := &d.Profiles[i]
		if r.ID != p.ID || r.Name != p.Name || (reorder && r.FallbackID != p.FallbackID) {
			return errors.New("profile list or encryption mode changed")
		}
		m.Profiles[i].FallbackID = p.FallbackID
	}
	m.Settings, m.Selected, m.Restore, m.Approvals = d.Settings, d.Selected, d.Restore, d.Approvals
	return commitManifest(abs, m)
}
