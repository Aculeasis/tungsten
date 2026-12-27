package model

// Request is the entire command vocabulary. Neither scripts nor config
// files are ever referenced by client-supplied paths on the service.
type Request struct {
	Method       string       `json:"method"`
	Revision     string       `json:"revision,omitempty"`
	ID           string       `json:"id,omitempty"`
	BeforeID     string       `json:"beforeId,omitempty"`
	Name         string       `json:"name,omitempty"`
	Profile      Profile      `json:"profile,omitzero"`
	Mode         string       `json:"mode,omitempty"`
	PanelVisible bool         `json:"panelVisible,omitempty"`
	Settings     Settings     `json:"settings,omitzero"`
	SettingsBase *Settings    `json:"settingsBase,omitempty"`
	Files        []ImportFile `json:"files,omitempty"`
	Reconnect    bool         `json:"reconnect,omitempty"`
	Logs         bool         `json:"logs,omitempty"`
	LogRevision  uint64       `json:"logRevision,omitempty"`
	Digest       string       `json:"digest,omitempty"`
	Conflict     string       `json:"conflict,omitempty"`
	Restore      bool         `json:"restore,omitempty"`
}

type Conflict struct {
	Names    []string `json:"names"`
	Settings bool     `json:"settings"`
}

// UpdateRoute pins one check or download to a live session. Only an
// explicit Direct reply allows normal networking when VPN is enabled.
type UpdateRoute struct {
	Direct  bool   `json:"direct"`
	Busy    bool   `json:"busy"`
	ID      string `json:"id"`
	Session string `json:"session"`
	Name    string `json:"name"`
	Waiting bool   `json:"waiting"`
}
