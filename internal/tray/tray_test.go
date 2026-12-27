package tray

import (
	"strings"
	"testing"

	"tungsten/internal/model"
)

func TestLanguageAndMenu(t *testing.T) {
	if languageFor("auto", 0x419) != "ru" || languageFor("auto", 0x409) != "en" || languageFor("en", 0x419) != "en" {
		t.Fatal("language selection")
	}
	st := model.State{Online: true, Settings: model.Settings{Language: "en", Notifications: true, MultiConnect: true}, Profiles: []model.Summary{
		{ID: "one", Name: "A & B", State: "connected", Active: true, Endpoint: "192.0.2.1:1234"},
		{ID: "two", Name: "Other", State: "off"},
	}}
	s := summarize(st, 0x409)
	if activeCount(s) != 1 || strings.Contains(tooltip(s), "192.0.2.1") {
		t.Fatal("unsafe tooltip")
	}
	items := menuItems(s)
	var stop, start, all bool
	for _, item := range items {
		if item.action == "stop" && item.id == "one" && strings.Contains(item.nativeLabel(), "A && B") {
			stop = true
		}
		if item.action == "start" && item.id == "two" {
			start = true
		}
		if item.action == "stopAll" {
			all = true
		}
	}
	if !stop || !start || !all {
		t.Fatalf("missing menu actions: %+v", items)
	}
	st.Profiles[0].Tx = 9999
	if !s.matches(st, 0x409) {
		t.Fatal("periodic byte counters should not trigger shell updates")
	}
	st.Online = false
	if s.matches(st, 0x409) {
		t.Fatal("lost service ignored")
	}
	for _, item := range menuItems(summarize(st, 0x409)) {
		if (item.action == "stop" || item.action == "start" || item.action == "stopAll") && !item.disabled {
			t.Fatal("offline connection command enabled")
		}
	}
}

func TestNotificationDoesNotExposeProfileData(t *testing.T) {
	old := snapshot{language: "ru", notify: true, profiles: []profile{{id: "one", name: "Secret name", state: "starting"}}}
	next := snapshot{language: "ru", notify: true, profiles: []profile{{id: "one", name: "Secret name", state: "connected", active: true}}}
	if notification(old, next, false) != "" {
		t.Fatal("initial notification")
	}
	if got := notification(old, next, true); got != "Подключение установлено" || strings.Contains(got, "Secret") {
		t.Fatalf("notification %q", got)
	}
	next.notify = false
	if notification(old, next, true) != "" {
		t.Fatal("notifications disabled")
	}
}

func TestSameNameDifferentTypesInMenu(t *testing.T) {
	st := model.State{Online: true, Settings: model.DefaultSettings(), Profiles: []model.Summary{
		{ID: "one", Name: "A & B", Kind: "wg", State: "off"},
		{ID: "two", Name: "A & B", Kind: "xray", State: "off"},
	}}
	s := summarize(st, 0x409)
	items := menuItems(s)
	for id, label := range map[string]string{"one": "A && B · WG", "two": "A && B · Xray"} {
		found := false
		for _, item := range items {
			if item.id == id && strings.Contains(item.nativeLabel(), label) {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing typed menu item %s", id)
		}
	}
	st.Profiles[0].Kind = "awg"
	if s.matches(st, 0x409) {
		t.Fatal("profile type change ignored")
	}
}

func TestSingleModeTraySwitchAndPrivateTooltip(t *testing.T) {
	st := model.State{Online: true, Selected: "one", Settings: model.DefaultSettings(), Profiles: []model.Summary{
		{ID: "one", Name: "First", Active: true, State: "connected", Endpoint: "192.0.2.1:1234", ExternalIP: &model.ExternalIP{Address: "203.0.113.42", Country: "NL", City: "Amsterdam"}},
		{ID: "two", Name: "Second", State: "off"},
	}}
	s := summarize(st, 0x409)
	if tip := tooltip(s); !strings.Contains(tip, "203.0.113.42 (NL, Amsterdam)") || strings.Contains(tip, "192.0.2.1") || strings.Contains(tip, "/ 5") {
		t.Fatal("wrong location or endpoint exposed in tooltip")
	}
	found := false
	for _, item := range menuItems(s) {
		if item.action == "stopAll" {
			t.Fatal("unexpected multi-connect command")
		}
		if item.action == "select" && item.id == "two" {
			found = true
		}
	}
	if !found {
		t.Fatal("missing switch action")
	}
	st.Settings.HideExternalIP = true
	if s.matches(st, 0x409) || strings.Contains(tooltip(summarize(st, 0x409)), "203.0.113.42") {
		t.Fatal("hidden address persisted")
	}
	st.Settings.HideExternalIP = false
	st.Settings.MultiConnect = true
	st.Selected = "two"
	if s.matches(st, 0x409) || strings.Contains(tooltip(summarize(st, 0x409)), "Amsterdam") {
		t.Fatal("information from another profile")
	}
}

func TestIconPixels(t *testing.T) {
	for _, size := range []int{16, 32, 64} {
		p := IconPixels(size)
		if len(p) != size*size*4 {
			t.Fatal("incorrect pixel buffer")
		}
		var transparent, accent bool
		for i := 0; i < len(p); i += 4 {
			transparent = transparent || p[i+3] == 0
			accent = accent || (p[i+2] > 60 && p[i+1] > 150 && p[i+3] == 255)
		}
		if !transparent || !accent {
			t.Fatalf("missing transparency or accent at %d", size)
		}
	}
}
