// Package model defines Tungsten documents and the local UI contract.
package model

// ProfileLabel distinguishes profiles with the same name in user-facing text.
func ProfileLabel(name, kind string) string {
	if tag := ProfileKindLabel(kind); tag != "" {
		return name + " · " + tag
	}
	return name
}

func ProfileKindLabel(kind string) string {
	switch kind {
	case "wg":
		return "WG"
	case "awg":
		return "AWG"
	case "socks5":
		return "SOCKS5"
	case "xray":
		return "Xray"
	default:
		return ""
	}
}

// Rules select processes and destinations. Apps is optional. Nets is required.
type Rules struct {
	Apps        []string `json:"apps"`
	ExcludeApps []string `json:"excludeApps"`
	Nets        []string `json:"nets"`
	ExcludeNets []string `json:"excludeNets"`
}

func DefaultRules() Rules {
	return Rules{Nets: []string{"0.0.0.0/0", "::/0"}}
}

type Options struct {
	Local     bool   `json:"local"`
	Rules     Rules  `json:"rules"`
	BypassLAN string `json:"bypassLan"` // inherit, on, off
	OnFailure string `json:"onFailure"` // inherit, block, direct
}

func DefaultOptions() Options {
	return Options{Local: true, Rules: DefaultRules(), BypassLAN: "inherit", OnFailure: "inherit"}
}

// Profile contains secrets. Keep it out of state snapshots and diagnostics.
// Native is compiled input for the selected engine, never an IPC field.
type Profile struct {
	ID         string            `json:"id"`
	FallbackID string            `json:"fallbackId,omitempty"` // Local index reference, never embedded in Source.
	Revision   string            `json:"revision,omitempty"`   // Editor's original document, only on IPC copies.
	Name       string            `json:"name"`
	Kind       string            `json:"kind"` // wg, awg, xray, socks5
	Source     string            `json:"source"`
	Fields     map[string]string `json:"fields"`
	Options    Options           `json:"options"`
	Warnings   []*UserError      `json:"warnings,omitempty"`
	Native     string            `json:"-"`
	// Inactive Xray form controls for the editor. Derived from Source on
	// read and preview, never used as input when rendering edits.
	Sections map[string]map[string]string `json:"sections,omitempty"`
}
