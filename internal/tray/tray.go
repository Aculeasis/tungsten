// Package tray implements Tungsten's Windows notification area integration.
package tray

import (
	"fmt"
	"strings"

	"tungsten/internal/instance"
	"tungsten/internal/model"
)

type profile struct {
	id, name, kind, state string
	active                bool
}

// snapshot deliberately excludes endpoints, documents, and log messages.
type snapshot struct {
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

func languageFor(setting string, systemLang uint16) string {
	if setting == "ru" || setting == "en" {
		return setting
	}
	if systemLang&0x3ff == 0x19 {
		return "ru"
	}
	return "en"
}

func summarize(st model.State, systemLang uint16) snapshot {
	s := snapshot{
		theme: st.Settings.Theme, language: languageFor(st.Settings.Language, systemLang),
		notify: st.Settings.Notifications, online: st.Online, profiles: make([]profile, 0, len(st.Profiles)),
	}
	s.selected, s.multi, s.exit = st.Selected, st.Settings.MultiConnect, selectedExit(st)
	for _, p := range st.Profiles {
		s.profiles = append(s.profiles, profile{id: p.ID, name: p.Name, kind: p.Kind, state: p.State, active: p.Active})
	}
	return s
}
func (s snapshot) matches(st model.State, systemLang uint16) bool {
	if s.theme != st.Settings.Theme || s.selected != st.Selected || s.multi != st.Settings.MultiConnect || s.exit != selectedExit(st) {
		return false
	}
	if s.online != st.Online || s.notify != st.Settings.Notifications || s.language != languageFor(st.Settings.Language, systemLang) || len(s.profiles) != len(st.Profiles) {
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
		if s.language == "ru" {
			return instance.Name + " · Нет связи со службой"
		}
		return instance.Name + " · Service unavailable"
	}
	label := "Active connections"
	if s.language == "ru" {
		label = "Активные подключения"
	}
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
	ru := s.language == "ru"
	label := func(a, b string) string {
		if ru {
			return a
		}
		return b
	}
	items := []menuItem{
		{label: label("Показать пульт", "Show control panel"), action: "show"},
		{label: label("Параметры", "Preferences"), action: "settings"},
		{label: label("Журналы", "Logs"), action: "logs"},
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
				verb, item.action = label("Отключить", "Disconnect"), "stop"
				item.disabled = item.disabled || p.state == "stopping"
			case !s.multi && p.id != s.selected:
				verb, item.action = label("Выбрать", "Select"), "select"
				if count > 0 {
					verb = label("Переключиться на", "Switch to")
				}
			default:
				verb, item.action = label("Подключить", "Connect"), "start"
				item.disabled = item.disabled || count >= model.MaxActive
			}
			item.label = verb + " · " + name
			items = append(items, item)
		}
		if s.multi && s.online && count > 0 {
			items = append(items, menuItem{label: label("Отключить всё", "Disconnect all"), action: "stopAll"})
		}
	}
	return append(items, menuItem{separator: true}, menuItem{label: label("Выход", "Quit"), action: "quit"})
}

// notification reports only a change of state, without disclosing a profile
// name, endpoint, or error message. The initial snapshot is silent.
func notification(previous, current snapshot, initialized bool) string {
	if !initialized || !current.notify {
		return ""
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
			if current.language == "ru" {
				return "Подключение установлено"
			}
			return "Connection established"
		case "error":
			if current.language == "ru" {
				return "Ошибка подключения"
			}
			return "Connection error"
		case "off":
			if current.language == "ru" {
				return "Подключение отключено"
			}
			return "Connection disconnected"
		}
	}
	return ""
}
