//go:build windows && amd64

package desktop

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"

	"tungsten/internal/instance"
	"tungsten/internal/ipc"
	"tungsten/internal/locales"
	"tungsten/internal/model"
	"tungsten/internal/routing"
	"tungsten/internal/tray"
)

func TestSecondLaunchDoesNotOpenBackend(t *testing.T) {
	class := fmt.Sprint("Tungsten.Test.", os.Getpid())
	opened := errors.New("backend opened")
	open := func() (Config, error) { return Config{}, opened }
	err := runClient(class, func() (Config, error) {
		if err := runClient(class, open); err != nil {
			t.Fatalf("secondary client tried to open storage: %v", err)
		}
		return Config{}, opened
	})
	if !errors.Is(err, opened) || !errors.Is(runClient(class, open), opened) {
		t.Fatal("primary client could not open or release its backend")
	}
}

func TestConflictMessages(t *testing.T) {
	for _, tc := range []struct {
		rules        model.Rules
		port, ru, en string
	}{
		{model.Rules{Apps: []string{"demo.exe"}, Nets: model.DefaultRules().Nets}, "", "одно приложение: demo", "both route traffic for “demo”."},
		{model.Rules{Nets: []string{"192.0.2.0/24"}}, "", "одна сеть: 192.0.2.0/24", "both route traffic to 192.0.2.0/24."},
		{model.Rules{Apps: []string{"demo"}, Nets: []string{"192.0.2.0/24"}}, "", "совпадают приложение и сеть: demo, 192.0.2.0/24", "both route traffic for “demo” to 192.0.2.0/24."},
		{model.DefaultRules(), "", "два маршрута по умолчанию", "both define a default route."},
		{model.DefaultRules(), "51820", "совпадает UDP-порт ListenPort 51820", "both listen on UDP port 51820."},
	} {
		var policies []*routing.Policy
		for _, kind := range []string{"wg", "awg"} {
			p := model.Profile{ID: kind, Kind: kind, Name: "Office 100%", Options: model.DefaultOptions(), Fields: map[string]string{"ListenPort": tc.port}}
			p.Options.Rules = tc.rules
			q, err := routing.Compile(p, model.DefaultSettings())
			if err != nil {
				t.Fatal(err)
			}
			policies = append(policies, q)
		}
		err := routing.Check(policies)
		if got := locales.ErrorText(err, "en"); got != "“Office 100% · WG” and “Office 100% · AWG” "+tc.en {
			t.Errorf("English conflict: %s", got)
		}
		if got := locales.ErrorText(err, "ru"); got != "Конфликт профилей «Office 100% · WG» и «Office 100% · AWG» ("+tc.ru+")" {
			t.Errorf("Russian conflict: %s", got)
		}
	}
}

func TestFailoverDialogWithNotificationsOff(t *testing.T) {
	st := model.State{Profiles: []model.Summary{
		{ID: "a", Name: "Example 100%", Kind: "wg"}, {ID: "b", Name: "Example 100%", Kind: "socks5"},
	}}
	event := model.FailoverEvent{FromID: "a", ToID: "b", Problem: model.Problem("conflictDefault", "Second", "Third")}
	for _, lang := range []string{"ru", "en"} {
		st.Settings.Language = lang
		msg := failoverMessage(st, event)
		if !strings.Contains(msg, "Example 100% · WG") || !strings.Contains(msg, "Example 100% · SOCKS5") ||
			!strings.Contains(msg, locales.ErrorText(event.Problem, lang)) || strings.Contains(msg, "%!") {
			t.Fatal("missing source, target or reason for rejected switch")
		}
	}
}

func TestConflictSnapshotFollowsLanguage(t *testing.T) {
	issue := model.Problem("conflictApp", "Office · SOCKS5", "Office · Xray", "demo")
	st := model.State{Settings: model.DefaultSettings(), Profiles: []model.Summary{{ID: "one", State: "error", Problem: issue}}}
	app := &Application{done: make(chan struct{}), cfg: Config{Call: ipc.Local(func(model.Request, bool) (any, error) { return st, nil })}}
	close(app.done)
	for _, lang := range []string{"en", "ru", "en"} {
		st.Settings.Language = lang
		app.changed()
		data, err := app.getState(false)
		var result model.State
		if err != nil || json.Unmarshal(data, &result) != nil || len(result.Profiles) != 1 ||
			result.Profiles[0].Error != locales.ErrorText(issue, lang) || result.Profiles[0].Problem != nil {
			t.Fatal("profile error did not follow UI language", lang, err)
		}
	}
}

func TestLiveProblemUsesMatchingSnapshotLanguage(t *testing.T) {
	issue := model.Problem("profileActive", "Office 100%")
	live := []model.Summary{{ID: "one", Problem: issue}}
	st := model.State{Revision: "base", Settings: model.DefaultSettings()}
	app := &Application{done: make(chan struct{}), cfg: Config{Call: ipc.Local(func(req model.Request, _ bool) (any, error) {
		if req.Revision == "" {
			return st, nil
		}
		return model.Updates{Revision: st.Revision, Updates: live, Logs: []model.Entry{{Message: "sample"}}, LogRevision: 42}, nil
	})}}
	close(app.done)
	for _, lang := range []string{"ru", "en"} {
		st.Settings.Language, st.Revision = lang, "revision-"+lang
		app.changed()
		if _, err := app.getState(false); err != nil {
			t.Fatal(err)
		}
		data, err := app.snapshotFor(model.Request{Method: "state", Revision: st.Revision, Logs: true})
		var update model.Updates
		if err != nil || json.Unmarshal(data, &update) != nil || len(update.Updates) != 1 ||
			update.Revision != st.Revision || update.LogRevision != 42 || len(update.Logs) != 1 ||
			update.Updates[0].Error != locales.ErrorText(issue, lang) || update.Updates[0].Problem != nil ||
			live[0].Problem != issue || live[0].Error != "" {
			t.Fatal("translation changed the live update or its source", lang, err)
		}
	}
}

func TestEmbeddedDocumentPolicy(t *testing.T) {
	for _, kind := range []string{"main", "settings"} {
		html := document(kind, "aabbccdd")
		if !strings.Contains(html, "<title>"+instance.Name+"</title>") {
			t.Fatal("wrong client title")
		}
		_, tail, ok := strings.Cut(html, "<script>")
		src, _, end := strings.Cut(tail, "</script>")
		if !ok || !end || strings.Count(html, "<script>") != 1 || strings.Contains(html, "script-src 'unsafe-inline'") ||
			!strings.Contains(html, "connect-src 'none'") || !strings.Contains(html, "default-src 'none'") ||
			strings.Contains(html, "%!") || !strings.Contains(src, fmt.Sprintf(`)("aabbccdd",%q,%d,%d);`, kind, maxWindowMessage, model.MaxProfileBytes)) {
			t.Fatal("invalid embedded document or bindings")
		}
		digest := sha256.Sum256([]byte(src))
		if !strings.Contains(html, `id="help"`) || !strings.Contains(src, `"help.rxLoss"`) || !strings.Contains(src, "function createTooltips") {
			t.Fatal("field descriptions and tooltip logic must be embedded with the app")
		}
		if !strings.Contains(html, "script-src 'sha256-"+base64.StdEncoding.EncodeToString(digest[:])+"'") {
			t.Fatal("the integrity policy must exactly match the in-memory script")
		}
	}
}

func TestCountryFlag(t *testing.T) {
	w := window{kind: "main"}
	req := params{Request: model.Request{Method: "countryFlag"}, Text: "NL"}
	raw, err := w.perform(req, nil)
	var uri string
	if err != nil || json.Unmarshal(raw, &uri) != nil {
		t.Fatal("missing country flag")
	}
	data, ok := strings.CutPrefix(uri, "data:image/svg+xml;base64,")
	if svg, err := base64.StdEncoding.DecodeString(data); err != nil || !ok || !strings.Contains(string(svg), "<svg") {
		t.Fatal("expected an embedded SVG")
	}
	req.Text = "??"
	if raw, err := w.perform(req, nil); err != nil || string(raw) != `""` {
		t.Fatal("unknown countries must not supply a flag")
	}
	req.Text = "../NL"
	if _, err := w.perform(req, nil); !errors.Is(err, errCommand) {
		t.Fatal("expected a country code only")
	}
	req.Text, w.kind = "NL", "settings"
	if _, err := w.perform(req, nil); !errors.Is(err, errCommand) {
		t.Fatal("only the main panel should request flags")
	}
}

func TestGenerateAndDerive(t *testing.T) {
	generated, err := keys(true, "")
	var pair map[string]string
	if err != nil || json.Unmarshal(generated, &pair) != nil || pair["privateKey"] == "" || pair["publicKey"] == "" {
		t.Fatal("key generation failed")
	}
	derived, err := keys(false, pair["privateKey"])
	var fields map[string]string
	if err != nil || json.Unmarshal(derived, &fields) != nil || len(fields) != 1 || fields["publicKey"] != pair["publicKey"] {
		t.Fatal("derive must return just the matching public key")
	}
	if _, err := keys(false, "invalid-synthetic-key"); err == nil || strings.Contains(err.Error(), "invalid-synthetic-key") {
		t.Fatal("invalid key diagnostic")
	}
}

func TestGenerateHeaderKey(t *testing.T) {
	w := window{kind: "settings"}
	req := params{Request: model.Request{Method: "generateHeaderKey"}}
	previous := ""
	for range 2 {
		raw, err := w.perform(req, nil)
		var key string
		if err != nil || json.Unmarshal(raw, &key) != nil || key == previous {
			t.Fatal("expected a fresh header key")
		}
		if data, err := base64.StdEncoding.DecodeString(key); err != nil || len(data) != 32 {
			t.Fatal("invalid header key format")
		}
		previous = key
	}
	w.kind = "main"
	if _, err := w.perform(req, nil); !errors.Is(err, errCommand) {
		t.Fatal("generation should be restricted to the editor")
	}
}

func TestWindowHostGeometry(t *testing.T) {
	if unsafe.Sizeof(winMessage{}) != 48 || unsafe.Sizeof(windowClass{}) != 80 || unsafe.Sizeof(monitor{}) != 40 || unsafe.Sizeof(minMax{}) != 40 || unsafe.Sizeof(executeInfo{}) != 112 {
		t.Fatal("incorrect Windows x64 structure layout")
	}
	for _, s := range []struct {
		dpi                     uintptr
		width, height, settings int32
	}{{96, 390, 610, 800}, {120, 488, 763, 1000}, {144, 585, 915, 1200}} {
		full := rect{-2048, 0, 0, 1600}
		if sizeFor("main", s.dpi, full) != (point{s.width, s.height}) || sizeFor("settings", s.dpi, full) != (point{s.settings, s.height}) {
			t.Fatal("window DPI", s.dpi)
		}
	}
	if sizeFor("settings", 144, rect{10, 0, 1010, 735}) != (point{1000, 735}) {
		t.Fatal("window exceeds the work area")
	}
	if dragCode("main", "move") != 2 || dragCode("main", "resize-12") != 0 || dragCode("settings", "resize-17") != 17 || dragCode("settings", "resize-18") != 0 {
		t.Fatal("only preferences accept a resize command")
	}
}

func TestAdjacentWindows(t *testing.T) {
	for _, tc := range []struct {
		name        string
		dpi         uintptr
		work, panel rect
		want, prefs rect
	}{
		{"right", 96, rect{0, 0, 2560, 1400}, rect{990, 80, 1380, 690},
			rect{990, 80, 1380, 690}, rect{1388, 80, 2188, 690}},
		{"left", 120, rect{-1920, -180, 0, 860}, rect{-503, -120, -15, 643},
			rect{-503, -120, -15, 643}, rect{-1513, -120, -513, 643}},
		{"center", 120, rect{0, 0, 1920, 1040}, rect{716, 10, 1204, 773},
			rect{422, 10, 910, 773}, rect{920, 10, 1920, 773}},
		{"more room on left", 144, rect{60, 0, 1980, 1080}, rect{800, 200, 1385, 1115},
			rect{1272, 165, 1857, 1080}, rect{60, 165, 1260, 1080}},
		{"narrow work area", 144, rect{-1536, 40, 0, 864}, rect{-1524, 0, -939, 824},
			rect{-1536, 40, -951, 864}, rect{-951, 40, 0, 864}},
		{"partially off screen", 96, rect{0, 0, 1600, 900}, rect{-200, -55, 190, 555},
			rect{0, 0, 390, 610}, rect{398, 0, 1198, 610}},
		{"actual height", 120, rect{0, 0, 1920, 1080}, rect{0, 20, 488, 782},
			rect{0, 20, 488, 782}, rect{498, 20, 1498, 782}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, prefs := adjacentWindows(tc.panel, tc.work, tc.dpi)
			if got != tc.want || prefs != tc.prefs {
				t.Fatalf("panel %v, preferences %v, want %v and %v", got, prefs, tc.want, tc.prefs)
			}
			if again, next := adjacentWindows(got, tc.work, tc.dpi); again != got || next != prefs {
				t.Fatalf("opening again shifted the windows to %v and %v", again, next)
			}
		})
	}
}

func TestKeepExitDialogsVisible(t *testing.T) {
	a := &Application{response: make(chan bool, 1)}
	a.preferences = &window{app: a, visible: true}
	a.preferences.hide()
	if !a.preferences.visible {
		t.Fatal("hid a pending exit dialog")
	}
}

func TestTrayLaunchDoesNotAllocateWebView(t *testing.T) {
	a := &Application{cfg: Config{Installed: true}, tray: &tray.Tray{}}
	a.main = &window{app: a, kind: "main"}
	a.onLaunch(model.State{Online: true, Settings: model.Settings{Minimized: true}})
	if !a.launchDone.Load() || a.main.visible || a.main.token != "" || a.main.timeout != nil || a.preferences != nil {
		t.Fatal("tray launch started the renderer")
	}
}

func TestOnlyMatchingHideReleasesPage(t *testing.T) {
	a := &Application{}
	w := &window{app: a, kind: "main", ready: true, token: "current", hideID: 2}
	a.main = w
	w.release("old", 2)
	w.release("current", 1)
	w.visible = true
	w.release("current", 2)
	if !w.ready || w.token != "current" {
		t.Fatal("a stale acknowledgement closed a reopened page")
	}
	w.visible = false
	w.release("current", 2)
	if w.ready || w.token != "" || a.main != w {
		t.Fatal("did not release the page while keeping the native tray host")
	}
}

func TestFailedDisconnectReleasesPreferences(t *testing.T) {
	stopped := errors.New("stop failed")
	a := &Application{main: &window{}, done: make(chan struct{})}
	defer close(a.done)
	a.cfg.Call = func(req model.Request) (json.RawMessage, error) {
		if req.Method != "stopAll" {
			return nil, errors.New("unexpected request")
		}
		return nil, stopped
	}
	// Drive the UI queue without a WebView. A loading window keeps commands
	// in order, just as when the user exits immediately after opening it.
	w := &window{app: a, kind: "settings"}
	a.preferences = w
	result := make(chan error, 1)
	go func() { result <- a.requestExit(true) }()
	waitFor := func(n int) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for len(w.pending) < n && time.Now().Before(deadline) {
			a.drain()
			time.Sleep(time.Millisecond)
		}
		if len(w.pending) != n {
			t.Fatalf("got %d queued commands, want %d", len(w.pending), n)
		}
	}
	waitFor(1)
	if !strings.Contains(w.pending[0], "wtConfirmClose") || a.response == nil {
		t.Fatal("exit did not consult loading Preferences")
	}
	if _, err := w.perform(params{Request: model.Request{Method: "_confirm"}, Yes: true}, nil); err != nil {
		t.Fatal(err)
	}
	a.drain()
	if !a.exitApproved || a.response != nil {
		t.Fatal("Preferences unlocked before disconnect")
	}
	if err := a.openSettings(nil); err != nil || len(w.pending) != 1 {
		t.Fatal("accepted navigation during exit")
	}
	waitFor(2)
	if !errors.Is(<-result, stopped) || a.exitApproved || a.exiting || !strings.Contains(w.pending[1], "cancelExit") {
		t.Fatal("failed exit left Preferences locked")
	}
}

func TestTrayExit(t *testing.T) {
	for _, tc := range []struct {
		active, confirm, auto bool
		answer                int32
		disconnect, proceed   bool
	}{
		{false, true, false, 0, false, true},
		{true, false, true, 0, true, true},
		{true, true, false, 6, true, true},
		{true, true, true, 7, false, true},
		{true, true, true, 2, false, false},
	} {
		st := model.State{Settings: model.Settings{ConfirmExit: tc.confirm, DisconnectOnExit: tc.auto},
			Profiles: []model.Summary{{}, {Active: tc.active}, {Active: tc.active}}}
		calls := 0
		disconnect, proceed := trayExit(st, func() int32 { calls++; return tc.answer })
		if disconnect != tc.disconnect || proceed != tc.proceed || calls > 1 || (calls == 1) != (tc.active && tc.confirm) {
			t.Errorf("exit decision %v/%v after %d prompts for %+v", disconnect, proceed, calls, tc)
		}
	}
}

func TestLaunchOnlyOnce(t *testing.T) {
	for _, tc := range []struct {
		name                            string
		delay                           time.Duration
		active, interact, wantMinimized bool
		wantStarts                      int
	}{
		{"online", 0, false, false, true, 1},
		{"already active", 0, true, false, true, 0},
		{"brief outage", time.Second, false, false, true, 1},
		{"long outage", 6 * time.Second, false, false, false, 0},
		{"user action", time.Second, false, true, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				starts := 0
				a := &Application{tray: &tray.Tray{}, done: make(chan struct{})}
				close(a.done) // No native message pump in this test.
				a.cfg = Config{Installed: true, Call: ipc.Local(func(r model.Request, _ bool) (any, error) {
					if r.Method == "start" && r.ID == "p" {
						starts++
					} else if r.Method != "select" {
						t.Errorf("unexpected launch command %s for %s", r.Method, r.ID)
					}
					return true, nil
				})}
				a.main = &window{app: a, kind: "main"}
				if tc.delay != 0 {
					a.onLaunch(model.State{})
					// The WebView fallback shows the panel before IPC recovers.
					a.main.ready, a.main.visible = true, true
					if tc.interact {
						if _, err := a.main.perform(params{Request: model.Request{Method: "select", ID: "p"}}, nil); err != nil {
							t.Fatal(err)
						}
					}
					time.Sleep(tc.delay)
				}
				st := model.State{Online: true, Selected: "p", Profiles: []model.Summary{{ID: "other"}, {ID: "p", Active: tc.active}},
					Settings: model.Settings{ConnectOnLaunch: true, Minimized: true}}
				a.onLaunch(st)
				synctest.Wait()
				a.onLaunch(st)
				synctest.Wait()
				if starts != tc.wantStarts || a.cfg.Minimized != tc.wantMinimized || a.main.ready && a.main.visible == tc.wantMinimized {
					t.Fatalf("starts=%d minimized=%t visible=%t", starts, a.cfg.Minimized, a.main.visible)
				}
			})
		})
	}
}

func TestCacheAndLocalSeparation(t *testing.T) {
	calls := 0
	app := &Application{done: make(chan struct{}), cfg: Config{Installed: true, Call: ipc.Local(func(r model.Request, _ bool) (any, error) {
		calls++
		if calls >= 4 {
			return nil, errors.New("offline")
		}
		st := model.State{Online: true, Selected: "saved", Settings: model.DefaultSettings()}
		st.Settings.Language = "ru"
		if r.Logs {
			st.Logs = []model.Entry{{Message: "synthetic-entry"}}
		}
		return st, nil
	})}}
	// No native callbacks run in this unit test.
	close(app.done)
	for i := 0; i < 2; i++ {
		if _, err := app.getState(false); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatal("two windows should share the same fresh snapshot")
	}
	if data, err := app.getState(true); err != nil || !strings.Contains(string(data), "synthetic-entry") {
		t.Fatal("no logs")
	}
	if data, err := app.getState(false); err != nil || strings.Contains(string(data), "synthetic-entry") {
		t.Fatal("logs leaked to ordinary state")
	}
	app.changed()
	if _, err := app.getState(false); err != nil || calls != 3 {
		t.Fatal("state mutation must invalidate cache")
	}
	app.changed()
	data, e := app.getState(false)
	var st model.State
	if e != nil || json.Unmarshal(data, &st) != nil || st.Online || st.Selected != "" || len(st.Profiles) != 0 {
		t.Fatal("stale connected state after losing service")
	}
	if st.Settings.Language != "ru" || app.snapshot.st.Settings.Language != "ru" {
		t.Fatal("the offline window and tray must keep the last known language")
	}
	app.cfg.Installed = false
	app.changed()
	if _, e := app.getState(false); e == nil {
		t.Fatal("standalone storage failure hidden")
	}
}

func TestHiddenWindowAndPreferencesDoNotReportVisiblePanel(t *testing.T) {
	calls := 0
	app := &Application{done: make(chan struct{}), cfg: Config{Call: ipc.Local(func(r model.Request, _ bool) (any, error) {
		calls++
		if r.Method != "state" || r.ID != "" || r.Mode != "" || r.PanelVisible {
			t.Fatal("background poll reported a visible panel")
		}
		return model.State{Online: true, Revision: "base"}, nil
	})}}
	close(app.done)
	for _, kind := range []string{"main", "settings"} {
		app.changed()
		w := window{app: app, kind: kind}
		_, err := w.perform(params{Request: model.Request{Method: "state", PanelVisible: true}}, nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 {
		t.Fatal("missing state poll")
	}
}

func TestUpdatesRequireMatchingWindowState(t *testing.T) {
	calls := 0
	app := &Application{done: make(chan struct{}), cfg: Config{Installed: true, Call: ipc.Local(func(r model.Request, _ bool) (any, error) {
		calls++
		if r.Revision == "base" {
			return model.Updates{Revision: "base", Updates: []model.Summary{}}, nil
		}
		return model.State{Online: true, Revision: "base", Selected: "selected", Settings: model.DefaultSettings()}, nil
	})}}
	close(app.done)
	check := func(revision, want string, n int) {
		t.Helper()
		data, e := app.snapshotFor(model.Request{Method: "state", Revision: revision})
		if e != nil || !strings.Contains(string(data), want) || calls != n {
			t.Fatalf("revision %q: checked %q, err=%v calls=%d", revision, want, e, calls)
		}
	}
	check("", "selected", 1)
	app.changed()
	check("base", `"updates":[]`, 2)
	check("base", `"updates":[]`, 2)
	check("from-before-service-restart", "selected", 3)
	check("", "selected", 3)
}
