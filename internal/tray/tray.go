// Package tray implements Tungsten's Windows notification area integration.
package tray

import (
	"fmt"
	"strings"

	"tungsten/internal/instance"
	"tungsten/internal/locales"
	"tungsten/internal/model"
)

type profile struct {
	id, name, kind, state string
	active                bool
}

// snapshot deliberately excludes endpoints, documents, and log messages.
type snapshot struct {
	failoverID      string
	language, theme string
	notify          bool
	online          bool
	multi           bool
	selected        string
	exit            model.ExternalIP
	profiles        []profile
}

func selectedExit(st model.State) model.ExternalIP {
	if st.Online && !st.Settings.HideExternalIP {
		for _, p := range st.Profiles {
			if p.ID == st.Selected && p.Active && p.State == "connected" && p.ExternalIP != nil {
				return *p.ExternalIP
			}
		}
	}
	return model.ExternalIP{}
}

func summarize(st model.State) snapshot {
	s := snapshot{
		failoverID: st.FailoverID,
		theme:      st.Settings.Theme, language: locales.Resolve(st.Settings.Language),
		notify: st.Settings.Notifications, online: st.Online, profiles: make([]profile, 0, len(st.Profiles)),
	}
	s.selected, s.multi, s.exit = st.Selected, st.Settings.MultiConnect, selectedExit(st)
	for _, p := range st.Profiles {
		s.profiles = append(s.profiles, profile{id: p.ID, name: p.Name, kind: p.Kind, state: p.State, active: p.Active})
	}
	return s
}
func (s snapshot) matches(st model.State) bool {
	if s.failoverID != st.FailoverID {
		return false
	}
	if s.theme != st.Settings.Theme || s.selected != st.Selected || s.multi != st.Settings.MultiConnect || s.exit != selectedExit(st) {
		return false
	}
	if s.online != st.Online || s.notify != st.Settings.Notifications || s.language != locales.Resolve(st.Settings.Language) || len(s.profiles) != len(st.Profiles) {
		return false
	}
	for i, p := range st.Profiles {
		old := s.profiles[i]
		if old.id != p.ID || old.name != p.Name || old.kind != p.Kind || old.state != p.State || old.active != p.Active {
			return false
		}
	}
	return true
}

func activeCount(s snapshot) int {
	n := 0
	for _, p := range s.profiles {
		if p.active {
			n++
		}
	}
	return n
}

func tooltip(s snapshot) string {
	if !s.online {
		return instance.Name + " · " + locales.Text(s.language, "tray.offline")
	}
	label := locales.Text(s.language, "tray.active")
	tip := fmt.Sprintf("%s · %s: %d", instance.Name, label, activeCount(s))
	if s.multi {
		tip += fmt.Sprintf(" / %d", model.MaxActive)
	}
	if s.exit.Address != "" {
		tip += "\n" + s.exit.Address
		if location := strings.Trim(strings.Join([]string{s.exit.Country, s.exit.City}, ", "), ", "); location != "" {
			tip += " (" + location + ")"
		}
	}
	return tip
}

type menuItem struct {
	label, action, id   string
	kind, state         string
	separator, disabled bool
}

// Native text is also available to accessibility tools. Escape mnemonic
// markers only here; the custom renderer draws literal text.
func (item menuItem) nativeLabel() string {
	return strings.ReplaceAll(model.ProfileLabel(item.label, item.kind), "&", "&&")
}

func menuItems(s snapshot) []menuItem {
	label := func(key string) string { return locales.Text(s.language, key) }
	items := []menuItem{
		{label: label("tray.show"), action: "show"},
		{label: label("settings"), action: "settings"},
		{label: label("logs"), action: "logs"},
	}
	if len(s.profiles) > 0 {
		count := activeCount(s)
		items = append(items, menuItem{separator: true})
		for _, p := range s.profiles {
			name := p.name
			r := []rune(name)
			if len(r) > 70 {
				name = string(r[:70]) + "…"
			}
			item := menuItem{id: p.id, kind: p.kind, state: p.state, disabled: !s.online}
			var verb string
			switch {
			case p.active:
				verb, item.action = label("disconnect"), "stop"
				item.disabled = item.disabled || p.state == "stopping"
			case !s.multi && p.id != s.selected:
				verb, item.action = label("tray.select"), "select"
				if count > 0 {
					verb = label("tray.switchTo")
				}
			default:
				verb, item.action = label("connect"), "start"
				item.disabled = item.disabled || count >= model.MaxActive
			}
			item.label = verb + " · " + name
			items = append(items, item)
		}
		if s.multi && s.online && count > 0 {
			items = append(items, menuItem{label: label("tray.disconnectAll"), action: "stopAll"})
		}
	}
	return append(items, menuItem{separator: true}, menuItem{label: label("tray.quit"), action: "quit"})
}

// notification reports only a change of state, without disclosing a profile
// name, endpoint, or error message. The initial snapshot is silent.
func notification(previous, current snapshot, initialized bool) string {
	if !initialized || !current.notify {
		return ""
	}
	if previous.online && current.failoverID != "" && current.failoverID != previous.failoverID {
		return locales.Text(current.language, "tray.failover")
	}
	old := make(map[string]string, len(previous.profiles))
	for _, p := range previous.profiles {
		old[p.id] = p.state
	}
	for _, p := range current.profiles {
		before, ok := old[p.id]
		if !ok || before == p.state {
			continue
		}
		switch p.state {
		case "connected":
			return locales.Text(current.language, "tray.established")
		case "error":
			return locales.Text(current.language, "error")
		case "off":
			return locales.Text(current.language, "tray.disconnected")
		}
	}
	return ""
}
