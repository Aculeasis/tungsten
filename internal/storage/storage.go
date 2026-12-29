// Package storage persists Tungsten documents in a private, single-writer directory.
// The installer must restrict access to that directory. The caller serializes writes.
package storage

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"tungsten/internal/model"
	"tungsten/internal/profile"
)

type Data struct {
	Settings  model.Settings
	Selected  string
	Restore   []string
	Profiles  []model.Profile
	Approvals map[string]string
}

const indexName = "index.json"
const formatVersion = 1
const maxIndexBytes = 4 << 20
const maxPayloadBytes = model.MaxProfileBytes + (64 << 10)

type record struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	File       string `json:"file"`
	FallbackID string `json:"fallbackId,omitempty"`
}

type manifest struct {
	Version   int               `json:"version"`
	Pending   bool              `json:"cleanupPending,omitempty"`
	Settings  model.Settings    `json:"settings"`
	Selected  string            `json:"selected"`
	Restore   []string          `json:"restore"`
	Profiles  []record          `json:"profiles"`
	Approvals map[string]string `json:"approvals"`
}

func (m manifest) metadata() Data {
	return Data{Settings: m.Settings, Selected: m.Selected, Restore: m.Restore, Approvals: m.Approvals}
}

// ErrRecoveryRequired means rollback, cleanup or recovery could not safely
// finish. The caller must reload before proceeding.
var ErrRecoveryRequired = errors.New("storage recovery required")

// NewID returns a random 128-bit identifier.
func NewID() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func validID(s string) bool {
	if len(s) != 32 || s != strings.ToLower(s) {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func validApprovals(approvals map[string]string, ids map[string]bool) bool {
	for id, hash := range approvals {
		if !ids[id] || len(hash) != 64 || hash != strings.ToLower(hash) {
			return false
		}
		if _, err := hex.DecodeString(hash); err != nil {
			return false
		}
	}
	return true
}

// checkDirectory rejects reparse points, including junctions, in the path.
// The private directory ACL and single-writer contract prevent path replacement
// between this check and file access.
func checkDirectory(dir string, create bool) (string, error) {
	if dir == "" {
		return "", errors.New("empty storage directory")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	var chain []string
	for p := abs; ; p = filepath.Dir(p) {
		chain = append(chain, p)
		if filepath.Dir(p) == p {
			break
		}
	}
	for i := len(chain) - 1; i >= 0; i-- {
		p := chain[i]
		info, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			// Only the requested directory may be created. Its parents must
			// already exist and must not redirect to another location.
			if !create || p != abs {
				return "", os.ErrNotExist
			}
			if err = os.Mkdir(p, 0700); err != nil {
				return "", err
			}
			info, err = os.Lstat(p)
		}
		if err != nil {
			return "", err
		}
		if !info.IsDir() || isReparse(info) {
			return "", errors.New("storage directory contains a reparse point or non-directory")
		}
	}
	return abs, nil
}

func readFile(dir, name string, limit int64) ([]byte, error) {
	if filepath.Base(name) != name || name == "." || name == ".." {
		return nil, errors.New("invalid storage filename")
	}
	path := filepath.Join(dir, name)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || isReparse(info) || info.Size() > limit {
		return nil, errors.New("invalid storage file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errors.New("storage file exceeds size limit")
	}
	return b, nil
}

func managedFile(s string) bool {
	if !strings.HasPrefix(s, "p-") {
		return false
	}
	ext := filepath.Ext(s)
	if ext != ".conf" && ext != ".yaml" && ext != ".dapi" {
		return false
	}
	return validID(strings.TrimSuffix(s[2:], ext))
}

// Migrate saved settings and backups before validation. Live settings
// changes must already use a supported mode and explicit destinations.
func migrateSettings(s *model.Settings) {
	if s.OnFailure == "fallback" {
		s.OnFailure = "block"
	}
	// An empty global list in 0.1.0 matched both address families.
	if len(s.Rules.Nets) == 0 {
		s.Rules.Nets = model.DefaultRules().Nets
	}
}

func readManifest(dir string) (manifest, error) {
	b, err := readFile(dir, indexName, maxIndexBytes)
	if err != nil {
		return manifest{}, err
	}
	var m manifest
	if err = json.Unmarshal(b, &m); err != nil || m.Version != formatVersion {
		return manifest{}, errors.New("invalid storage index")
	}
	migrateSettings(&m.Settings)
	if err := m.validate(); err != nil {
		if m.Pending {
			return manifest{}, fmt.Errorf("%w: %v", ErrRecoveryRequired, err)
		}
		return manifest{}, err
	}
	return m, nil
}

func (m manifest) validate() error {
	// Save always writes an array, even after deleting the last profile.
	// A missing or null list must never authorize cleanup of every payload.
	if m.Profiles == nil {
		return errors.New("missing stored profile list")
	}
	if len(m.Profiles) > model.MaxProfilesPerImport {
		return errors.New("too many stored profiles")
	}
	ids, files := map[string]bool{}, map[string]bool{}
	for _, r := range m.Profiles {
		if !validID(r.ID) || model.ValidProfileName(r.Name) != nil || !managedFile(r.File) || ids[r.ID] || files[r.File] ||
			(m.Settings.Encryption != strings.HasSuffix(r.File, ".dapi")) {
			return errors.New("invalid storage record")
		}
		ids[r.ID], files[r.File] = true, true
	}
	for _, r := range m.Profiles {
		if !validFallback(r.ID, r.FallbackID, ids) {
			return errors.New("invalid stored fallback profile")
		}
	}
	return validateMetadata(m.metadata(), ids)
}

func readSource(dir string, r record, encrypted bool) ([]byte, error) {
	b, err := readFile(dir, r.File, maxPayloadBytes)
	if err != nil {
		return nil, err
	}
	if encrypted {
		b, err = unprotect(b)
	}
	if err != nil {
		return nil, errors.New("cannot decrypt stored profile")
	}
	if len(b) > model.MaxProfileBytes {
		return nil, errors.New("stored profile exceeds size limit")
	}
	return b, nil
}

// Kind comes from the document, so we can only check name collisions after
// reading the payloads. Validate all of them before any recovery cleanup.
func readProfiles(dir string, m manifest) ([]model.Profile, error) {
	var profiles []model.Profile
	names := make(map[string]bool, len(m.Profiles))
	for _, r := range m.Profiles {
		b, err := readSource(dir, r, m.Settings.Encryption)
		if err != nil {
			return nil, err
		}
		p, err := profile.Parse(r.Name, string(b))
		if err != nil {
			return nil, fmt.Errorf("cannot parse stored profile %s: %w", r.ID, err)
		}
		key := p.NameKey()
		if names[key] {
			return nil, errors.New("duplicate stored profile name within type")
		}
		names[key] = true
		p.ID, p.FallbackID = r.ID, r.FallbackID
		profiles = append(profiles, p)
	}
	return profiles, nil
}

// Load returns defaults when the index does not exist. A damaged index is an error.
func Load(dir string) (Data, error) {
	empty := Data{Settings: model.DefaultSettings(), Approvals: map[string]string{}}
	dir, err := checkDirectory(dir, false)
	if errors.Is(err, os.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return Data{}, err
	}
	m, err := readManifest(dir)
	if errors.Is(err, os.ErrNotExist) {
		hasOrphans, scanErr := needsCleanup(dir, nil)
		if scanErr != nil {
			return Data{}, scanErr
		}
		if hasOrphans {
			return Data{}, fmt.Errorf("%w: index missing while profile files exist", ErrRecoveryRequired)
		}
		return empty, nil
	}
	if err != nil {
		return Data{}, err
	}
	profiles, err := readProfiles(dir, m)
	if err != nil {
		if m.Pending {
			return Data{}, fmt.Errorf("%w: %v", ErrRecoveryRequired, err)
		}
		return Data{}, err
	}
	if m.Pending {
		if err := finishRecovery(dir, &m); err != nil {
			return Data{}, err
		}
	}
	d := m.metadata()
	d.Profiles = profiles
	if d.Approvals == nil {
		d.Approvals = map[string]string{}
	}
	// Recover obsolete plaintext files after an interrupted encryption change.
	if m.Settings.Encryption {
		if err := cleanup(dir, m.Profiles); err != nil {
			return Data{}, fmt.Errorf("%w: %v", ErrRecoveryRequired, err)
		}
	}
	return d, nil
}

func commitManifest(dir string, m manifest) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(b) > maxIndexBytes {
		return errors.New("storage index exceeds size limit")
	}
	tmp := "i-" + NewID() + ".tmp"
	if err := writeNew(dir, tmp, b); err != nil {
		return err
	}
	defer os.Remove(filepath.Join(dir, tmp))
	return os.Rename(filepath.Join(dir, tmp), filepath.Join(dir, indexName))
}

// Never remove previous payloads until all committed replacements can be read
// and parsed. A pending index prevents callers from observing a partial change.
func recoverManifest(dir string, m *manifest) error {
	if _, err := readProfiles(dir, *m); err != nil {
		return fmt.Errorf("%w: %v", ErrRecoveryRequired, err)
	}
	return finishRecovery(dir, m)
}

func finishRecovery(dir string, m *manifest) error {
	if err := cleanup(dir, m.Profiles); err != nil {
		return fmt.Errorf("%w: %v", ErrRecoveryRequired, err)
	}
	m.Pending = false
	if err := commitManifest(dir, *m); err != nil {
		return fmt.Errorf("%w: cannot finalize index", ErrRecoveryRequired)
	}
	return nil
}

func writeNew(dir, name string, b []byte) error {
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(filepath.Join(dir, name))
	}
	return err
}

func cleanup(dir string, keep []record) error {
	live := map[string]bool{}
	for _, r := range keep {
		live[r.File] = true
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !managedFile(name) || live[name] {
			continue
		}
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || isReparse(info) {
			return errors.New("unexpected reparse point in storage")
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			return errors.New("cannot remove obsolete stored profile")
		}
	}
	return nil
}

func needsCleanup(dir string, keep []record) (bool, error) {
	live := make(map[string]bool, len(keep))
	for _, r := range keep {
		live[r.File] = true
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if managedFile(entry.Name()) && !live[entry.Name()] {
			return true, nil
		}
	}
	return false, nil
}

// Save writes new payloads first and commits by replacing the index. Existing
// payloads are reused when their source and encryption mode have not changed.
// The caller must serialize calls and protect the directory with Windows ACLs.
func Save(dir string, d Data) (saveErr error) {
	if len(d.Profiles) > model.MaxProfilesPerImport {
		return errors.New("too many profiles")
	}
	ids, names := map[string]bool{}, map[string]bool{}
	for _, p := range d.Profiles {
		key := p.NameKey()
		if !validID(p.ID) || model.ValidProfileName(p.Name) != nil || ids[p.ID] || names[key] {
			return errors.New("invalid or duplicate profile identity")
		}
		ids[p.ID], names[key] = true, true
	}
	if err := validateMetadata(d, ids); err != nil {
		return err
	}
	// Only the canonical source is needed for writing. Do not retain another
	// copy of every document's decoded fields and engine input during I/O.
	sources := make([]string, len(d.Profiles))
	for i, p := range d.Profiles {
		parsed, err := profile.Parse(p.Name, p.Source)
		if err != nil {
			return fmt.Errorf("invalid profile %s: %w", p.ID, err)
		}
		if parsed.Kind != p.Kind {
			return errors.New("profile kind does not match source")
		}
		sources[i] = parsed.Source
	}
	dir, err := checkDirectory(dir, true)
	if err != nil {
		return err
	}
	old, err := readManifest(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if errors.Is(err, os.ErrNotExist) {
		hasOrphans, scanErr := needsCleanup(dir, nil)
		if scanErr != nil {
			return scanErr
		}
		if hasOrphans {
			return fmt.Errorf("%w: index missing while profile files exist", ErrRecoveryRequired)
		}
	}
	if old.Pending {
		if err := recoverManifest(dir, &old); err != nil {
			return err
		}
	}
	oldByID := map[string]record{}
	for _, r := range old.Profiles {
		oldByID[r.ID] = r
	}
	m := manifest{Version: formatVersion, Settings: d.Settings, Selected: d.Selected,
		Restore: d.Restore, Approvals: d.Approvals, Profiles: make([]record, 0, len(d.Profiles))}
	created := []string{}
	committed := false
	defer func() {
		if !committed {
			for _, f := range created {
				_ = os.Remove(filepath.Join(dir, f))
			}
			// A failed switch away from DPAPI can leave plaintext even if
			// writeNew failed before adding a file to created. Require Load
			// to finish cleanup against the committed encrypted index.
			if old.Settings.Encryption && !d.Settings.Encryption {
				if stale, err := needsCleanup(dir, old.Profiles); err != nil || stale {
					saveErr = fmt.Errorf("%w: cannot discard uncommitted plaintext", ErrRecoveryRequired)
				}
			}
		}
	}()
	for i, p := range d.Profiles {
		r := record{ID: p.ID, Name: p.Name, FallbackID: p.FallbackID}
		if previous, ok := oldByID[p.ID]; ok && old.Settings.Encryption == d.Settings.Encryption {
			source, err := readSource(dir, previous, old.Settings.Encryption)
			if err != nil {
				return err
			}
			if string(source) == sources[i] {
				r.File = previous.File
			}
		}
		if r.File == "" {
			b := []byte(sources[i])
			ext := SourceExtension(p.Kind)
			if d.Settings.Encryption {
				b, err = protect(b)
				if err != nil {
					return errors.New("cannot protect profile with DPAPI")
				}
				ext = ".dapi"
			}
			r.File = "p-" + NewID() + ext
			if err := writeNew(dir, r.File, b); err != nil {
				return err
			}
			created = append(created, r.File)
		}
		m.Profiles = append(m.Profiles, r)
	}
	m.Pending, err = needsCleanup(dir, m.Profiles)
	if err != nil {
		return err
	}
	if err := commitManifest(dir, m); err != nil {
		return err
	}
	committed = true
	if !m.Pending {
		return nil
	}
	// A crash or cleanup error leaves an explicit recovery marker. Load and
	// subsequent saves must finish recovery before returning usable data.
	return recoverManifest(dir, &m)
}
