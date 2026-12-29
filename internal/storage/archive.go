package storage

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	"tungsten/internal/model"
	"tungsten/internal/profile"
)

const settingsFile = "tungsten-settings.json"

// Each fallback adds two paths instead of a local ID. Reserve room for
// JSON-escaped profile names and their fixed directory and extension.
const maxBackupSettings = maxIndexBytes + 2*model.MaxProfilesPerImport*(6*model.MaxNameUnits+64)

// BackupSettings uses archive paths for all profile references. Fallbacks
// travel with the profiles even when importing without application settings.
type BackupSettings struct {
	Version         int `json:"version"`
	*model.Settings `json:"settings"`
	Fallbacks       map[string]string `json:"fallbacks,omitempty"`
}

// SourceExtension returns the filename extension for a plaintext profile.
func SourceExtension(kind string) string {
	if kind == "wg" || kind == "awg" {
		return ".conf"
	}
	return ".yaml"
}

// Export creates an unencrypted portable archive. It never includes local
// approvals or DPAPI blobs. Scripts remain in source documents and require
// a new local approval after import.
func Export(d Data) ([]byte, error) {
	if len(d.Profiles) > model.MaxProfilesPerImport {
		return nil, model.Problem("archiveProfiles")
	}
	if !model.ValidProfileList(d.Settings.AutoProfiles) {
		return nil, model.Problem("invalidArchiveProfiles")
	}
	byID, names := map[string]string{}, map[string]bool{}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	total := 0
	add := func(name string, data []byte) error {
		total += len(data)
		if total > model.MaxArchiveBytes {
			return model.Problem("archiveSize")
		}
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}
	for _, p := range d.Profiles {
		key := p.NameKey()
		if model.ValidProfileName(p.Name) != nil || !validID(p.ID) || byID[p.ID] != "" || names[key] {
			return nil, model.Problem("archiveIdentity")
		}
		parsed, err := profile.Parse(p.Name, p.Source)
		if err != nil || parsed.Kind != p.Kind {
			return nil, model.Problem("archiveExport")
		}
		// The relative path also identifies startup and fallback selections,
		// when local IDs change and a name may belong to several kinds.
		file := "profiles/" + p.Kind + "/" + p.Name + SourceExtension(p.Kind)
		byID[p.ID], names[key] = file, true
		if err := add(file, []byte(parsed.Source)); err != nil {
			return nil, err
		}
	}
	settings := d.Settings
	settings.AutoProfiles = make([]string, 0, len(d.Settings.AutoProfiles))
	for _, id := range d.Settings.AutoProfiles {
		name, ok := byID[id]
		if !ok {
			return nil, model.Problem("archiveAuto")
		}
		settings.AutoProfiles = append(settings.AutoProfiles, name)
	}
	settings.Encryption = false
	backup := BackupSettings{Version: formatVersion, Settings: &settings, Fallbacks: make(map[string]string)}
	for _, p := range d.Profiles {
		if p.FallbackID == "" {
			continue
		}
		if p.FallbackID == p.ID || byID[p.FallbackID] == "" {
			return nil, model.Problem("archiveFallback")
		}
		backup.Fallbacks[byID[p.ID]] = byID[p.FallbackID]
	}
	b, err := json.Marshal(backup)
	if err != nil {
		return nil, err
	}
	if len(b) > maxBackupSettings {
		return nil, model.Problem("archiveSize")
	}
	if err := add(settingsFile, b); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	if buf.Len() > model.MaxArchiveBytes {
		return nil, model.Problem("archiveSize")
	}
	return buf.Bytes(), nil
}

// Unpack reads an archive in memory without extracting any path. Only our
// own root settings file is recognized. Import never restores local trust or
// enables automatic startup and connections.
func Unpack(b []byte) ([]model.ImportFile, *BackupSettings, error) {
	if len(b) > model.MaxArchiveBytes {
		return nil, nil, model.Problem("archiveSize")
	}
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, nil, model.Problem("archiveZip")
	}
	if len(zr.File) > model.MaxProfilesPerImport+1 {
		return nil, nil, model.Problem("archiveEntries")
	}
	var files []model.ImportFile
	var settings *BackupSettings
	seen := map[string]bool{}
	total := int64(0)
	for _, f := range zr.File {
		n := f.Name
		// ZIP paths always use forward slashes. Reject ambiguous Windows paths.
		clean := strings.TrimSuffix(n, "/")
		if !utf8.ValidString(n) || clean == "" || strings.ContainsAny(n, `\:`) ||
			strings.HasPrefix(n, "/") || path.Clean(clean) != clean || clean == "." || clean == ".." ||
			strings.HasPrefix(clean, "../") {
			return nil, nil, model.Problem("archivePath")
		}
		key := model.FoldName(clean)
		if seen[key] {
			return nil, nil, model.Problem("archiveDuplicate")
		}
		seen[key] = true
		if f.Flags&1 != 0 {
			return nil, nil, model.Problem("archiveEncrypted")
		}
		if f.FileInfo().IsDir() {
			if f.Mode()&os.ModeType != os.ModeDir {
				return nil, nil, model.Problem("archiveUnsafe")
			}
			continue
		}
		if !f.Mode().IsRegular() {
			return nil, nil, model.Problem("archiveUnsafe")
		}
		limit := int64(model.MaxProfileBytes)
		isSettings := n == settingsFile
		if isSettings {
			limit = maxBackupSettings
		}
		if f.UncompressedSize64 > uint64(limit) || f.UncompressedSize64 > uint64(model.MaxArchiveBytes-total) {
			return nil, nil, model.Problem("archiveContents")
		}
		rc, err := f.Open()
		if err != nil {
			return nil, nil, model.Problem("archiveRead")
		}
		data, err := io.ReadAll(io.LimitReader(rc, limit+1))
		closeErr := rc.Close()
		if err != nil || closeErr != nil || uint64(len(data)) != f.UncompressedSize64 {
			return nil, nil, model.Problem("archiveDamaged")
		}
		total += int64(len(data))
		if isSettings {
			var envelope BackupSettings
			if err := json.Unmarshal(data, &envelope); err != nil || envelope.Version != formatVersion || envelope.Settings == nil {
				return nil, nil, model.Problem("archiveSettings")
			}
			s := envelope.Settings
			migrateSettings(s)
			if !model.ValidProfileList(s.AutoProfiles) {
				return nil, nil, model.Problem("invalidArchiveProfiles")
			}
			s.Encryption = false
			s.Startup = "off"
			s.Launch = false
			s.ConnectOnLaunch = false
			settings = &envelope
			continue
		}
		ext := strings.ToLower(path.Ext(n))
		if ext != ".conf" && ext != ".yaml" && ext != ".yml" && ext != ".json" {
			return nil, nil, model.Problem("archiveFile")
		}
		base := strings.TrimSuffix(path.Base(n), path.Ext(n))
		if model.ValidProfileName(base) != nil {
			return nil, nil, model.Problem("archiveName")
		}
		if len(files) >= model.MaxProfilesPerImport {
			return nil, nil, model.Problem("archiveProfiles")
		}
		files = append(files, model.ImportFile{Name: n, Data: data})
	}
	if len(files) == 0 && settings == nil {
		return nil, nil, model.Problem("archiveEmpty")
	}
	if settings != nil {
		paths := make(map[string]bool, len(files))
		for _, file := range files {
			kind, ok := strings.CutPrefix(path.Dir(file.Name), "profiles/")
			if !ok || (kind != "wg" && kind != "awg" && kind != "socks5" && kind != "xray") ||
				path.Ext(file.Name) != SourceExtension(kind) {
				return nil, nil, model.Problem("archiveLayout")
			}
			paths[file.Name] = true
		}
		for _, name := range settings.AutoProfiles {
			if !paths[name] {
				return nil, nil, model.Problem("invalidArchiveProfiles")
			}
		}
		for source, target := range settings.Fallbacks {
			if !paths[source] || !paths[target] || source == target {
				return nil, nil, model.Problem("archiveFallback")
			}
		}
	}
	return files, settings, nil
}
