package service

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"tungsten/internal/model"
	"tungsten/internal/storage"
)

type importItem struct {
	model.ImportFile
	backup bool
}

func expandFiles(files []model.ImportFile) ([]importItem, *storage.BackupSettings, error) {
	if len(files) > model.MaxProfilesPerImport {
		return nil, nil, model.Problem("importLimit")
	}
	var out []importItem
	var settings *storage.BackupSettings
	var size, inputSize int
	for _, file := range files {
		inputSize += len(file.Data)
		if inputSize > model.MaxArchiveBytes {
			return nil, nil, model.Problem("importLimit")
		}
		batch := []model.ImportFile{file}
		backup := false
		if strings.EqualFold(filepath.Ext(file.Name), ".zip") {
			var e error
			var s *storage.BackupSettings
			batch, s, e = storage.Unpack(file.Data)
			if e != nil {
				return nil, nil, e
			}
			if s != nil {
				if settings != nil {
					return nil, nil, model.Problem("singleBackup")
				}
				settings = s
				backup = true
			}
		}
		for _, item := range batch {
			size += len(item.Data)
			if size > model.MaxArchiveBytes || len(out) >= model.MaxProfilesPerImport || len(item.Data) > model.MaxProfileBytes {
				return nil, nil, model.Problem("importLimit")
			}
			if !utf8.Valid(item.Data) {
				return nil, nil, model.Problem("importEncoding")
			}
			out = append(out, importItem{ImportFile: item, backup: backup})
		}
	}
	return out, settings, nil
}

// A small file can produce thousands of warnings. Bound the report before
// joining labels to messages so a committed import always fits its IPC reply.
type importReport struct {
	model.ImportResult
	messageBytes int
}

func (r *importReport) add(m model.ImportMessage) {
	n := len(m.Label) + len(m.Code) + len(m.Text)
	for _, arg := range m.Args {
		n += len(arg)
	}
	if len(r.Messages) >= 200 || r.messageBytes+n > 256<<10 {
		r.Omitted++
		return
	}
	r.messageBytes += n
	r.Messages = append(r.Messages, m)
}

func (m *Manager) importProfiles(req model.Request) (any, error) {
	items, backup, err := expandFiles(req.Files)
	if err != nil {
		return nil, err
	}
	if !slices.Contains([]string{"", "skip", "keep", "replace"}, req.Conflict) {
		return nil, model.Problem("importConflict")
	}
	conflicts := model.Conflict{Settings: backup != nil}
	var result importReport
	d := m.clone()
	names := indexNames(d.Profiles)
	backupIDs := make(map[string]string)
	// Each written document remembers its final backup path, or "" for a
	// standalone import. A later replacement must not inherit earlier links.
	written := make(map[int]string)
	var order []int
	for pos, item := range items {
		var name string
		if item.Name != "" {
			name = strings.TrimSuffix(filepath.Base(item.Name), filepath.Ext(item.Name))
		}
		// Backups contain saved documents, even when the user declines
		// to restore application settings. Don't reapply creation defaults.
		p, err := parseInput(model.Profile{Name: name, Source: string(item.Data)}, "text", item.backup)
		if err != nil {
			problem := model.UserMessage(err)
			result.add(model.ImportMessage{Label: "№" + strconv.Itoa(pos+1), Code: problem.Code, Args: problem.Args, Text: problem.Text})
			continue
		}
		if item.backup && !strings.HasPrefix(item.Name, "profiles/"+p.Kind+"/") {
			return nil, model.Problem("backupFolder")
		}
		fallbackName := model.ValidProfileName(p.Name) != nil
		if fallbackName {
			if item.Name != "" {
				result.add(model.ImportMessage{Label: "№" + strconv.Itoa(pos+1), Code: "importInvalidName"})
				continue
			}
			p.Name = "Xray"
		}
		i, exists := names.index[p.NameKey()]
		if exists {
			label := model.ProfileLabel(p.Name, p.Kind)
			switch req.Conflict {
			case "":
				conflicts.Names = append(conflicts.Names, label)
				continue
			case "skip":
				// A standalone file added earlier in this batch is not
				// the existing local target the backup refers to.
				if _, added := written[i]; item.backup && !added {
					backupIDs[item.Name] = d.Profiles[i].ID
				}
				result.add(model.ImportMessage{Label: label, Code: "importSkipped"})
				continue
			case "keep":
				p.Name = names.copyName(p)
				exists = false
			case "replace":
				if m.sessions[d.Profiles[i].ID] != nil {
					if req.Restore && item.backup && slices.Contains(backup.AutoProfiles, item.Name) {
						return nil, model.Problem("profileActive", label)
					}
					result.add(model.ImportMessage{Label: label, Code: "importActive"})
					continue
				}
				if _, ok := written[i]; ok {
					result.add(model.ImportMessage{Label: label, Code: "importReplaced"})
				}
			}
		}
		if !exists {
			if len(d.Profiles) >= model.MaxProfilesPerImport {
				return nil, model.Problem("storeLimit")
			}
			p.ID = storage.NewID()
			i = len(d.Profiles)
			names.index[p.NameKey()] = i
			d.Profiles = append(d.Profiles, p)
		} else {
			p.ID = d.Profiles[i].ID
			d.Profiles[i] = p
			delete(d.Approvals, p.ID)
		}
		if fallbackName {
			result.add(model.ImportMessage{Label: model.ProfileLabel(p.Name, p.Kind), Code: "importRenamed"})
		}
		if d.Selected == "" {
			d.Selected = p.ID
		}
		if previous, ok := written[i]; !ok {
			order = append(order, i)
		} else if previous != "" {
			delete(backupIDs, previous)
		}
		if item.backup {
			backupIDs[item.Name] = p.ID
			written[i] = item.Name
		} else {
			written[i] = ""
		}
	}
	if req.Conflict == "" && (conflicts.Settings || len(conflicts.Names) > 0) {
		return conflicts, nil
	}
	// Resolve links only after all conflicts have been settled. A skipped
	// document can be a target, but must keep its own local settings.
	if backup != nil {
		for i, path := range written {
			if target := backup.Fallbacks[path]; target != "" {
				id := backupIDs[target]
				if id == "" || id == d.Profiles[i].ID {
					return nil, model.Problem("archiveFallback")
				}
				d.Profiles[i].FallbackID = id
			}
		}
	}
	if req.Restore && backup != nil {
		if err := restoreSettings(&d, *backup.Settings, backupIDs); err != nil {
			return nil, err
		}
		result.Restored = true
	}
	if len(order) > 0 || result.Restored {
		if err := m.commit(d); err != nil {
			return nil, err
		}
	}
	// Report each final document once. Errors and skipped items have priority
	// over warnings from successfully written profiles.
	for _, i := range order {
		p := d.Profiles[i]
		delete(m.problems, p.ID)
		result.IDs = append(result.IDs, p.ID)
		if len(p.Warnings) != 0 {
			label := model.ProfileLabel(p.Name, p.Kind)
			for _, warning := range p.Warnings {
				result.add(model.ImportMessage{Label: label, Code: warning.Code, Args: warning.Args})
			}
		}
	}
	return result.ImportResult, nil
}

func restoreSettings(d *storage.Data, s model.Settings, ids map[string]string) error {
	s.Encryption = d.Settings.Encryption
	s.Startup = "off"
	s.Launch = d.Settings.Launch
	s.HideExternalIP = d.Settings.HideExternalIP
	s.MultiConnect = d.Settings.MultiConnect
	s.ConnectOnLaunch = false
	mapped := make([]string, len(s.AutoProfiles))
	for i, name := range s.AutoProfiles {
		id := ids[name]
		if id == "" {
			// A referenced file can fail parsing or replacement. Never
			// commit unrelated settings with a truncated startup group.
			return model.Problem("invalidArchiveProfiles")
		}
		mapped[i] = id
	}
	s.AutoProfiles = mapped
	if err := checkSettings(s, *d); err != nil {
		return err
	}
	d.Settings = s
	return nil
}
