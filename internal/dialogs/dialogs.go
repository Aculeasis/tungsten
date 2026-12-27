// Package dialogs provides local Windows file dialogs, clipboard access and
// process discovery. Dialog and clipboard calls must run on the UI's STA.
package dialogs

import (
	"errors"
	"path/filepath"
	"strings"

	"tungsten/internal/model"
)

// Process identifies a running process. Path is empty when Windows denies
// access to its image name.
type Process struct {
	PID     uint32 `json:"pid"`
	Name    string `json:"name"`
	Path    string `json:"path"`
	User    string `json:"user"`
	Current bool   `json:"current"`
	Icon    string `json:"icon,omitempty"`
}

// safeName prevents a name received over IPC from being interpreted as a
// path, alternate data stream, or Windows device name in a save dialog.
func safeName(name string) error {
	ext := filepath.Ext(name)
	if strings.TrimSpace(name) != name || model.ValidProfileName(strings.TrimSuffix(name, ext)) != nil {
		return errors.New("Недопустимое имя файла экспорта")
	}
	switch strings.ToLower(ext) {
	case ".conf", ".yaml", ".yml", ".json", ".zip", ".txt":
		return nil
	default:
		return errors.New("Недопустимое расширение файла экспорта")
	}
}
