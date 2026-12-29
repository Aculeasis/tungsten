package desktop

import (
	"encoding/json"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"tungsten/internal/instance"
	"tungsten/internal/ipc"
	"tungsten/internal/locales"
	"tungsten/internal/model"
	"tungsten/internal/tray"
)

type Config struct {
	Call                 ipc.Do
	CacheDir             string
	UpdateDir            string
	Transition           func(func() error) error
	Close                func()
	Installed, Minimized bool
	Check                func(*window, json.RawMessage)
}
type Application struct {
	cfg                               Config
	class, title                      string
	instance, icon, brush, taskbarMsg uintptr
	windows                           map[uintptr]*window
	main, preferences                 *window
	tray                              *tray.Tray
	updates                           *updateManager
	maintenance                       sync.Mutex
	exports                           sync.WaitGroup
	last                              model.State
	lock                              sync.Mutex
	tasks                             []func()
	done                              chan struct{}
	err                               error
	exitApproved, exiting             bool
	failoverDialog                    bool
	launchDeadline                    time.Time
	launchDone                        atomic.Bool
	response                          chan bool
	serviceEvent, updateEvent         json.RawMessage
	snapshot                          struct {
		sync.Mutex
		received time.Time
		raw      json.RawMessage
		partial  string
		st       model.State
	}
}

var activeApp *Application

// Run holds the client mutex from before the first storage read until all
// writes finish. Opening a second offline editor could otherwise clean up
// profile files the first editor is still committing.
func Run(open func() (Config, error)) error {
	return runClient(instance.ClientClass, open)
}

func runClient(class string, open func() (Config, error)) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const title = instance.Name
	handle, e := windows.CreateMutex(nil, false, wide("Local\\"+class))
	if handle != 0 {
		defer windows.CloseHandle(handle)
	}
	if errors.Is(e, windows.ERROR_ALREADY_EXISTS) {
		cl, name := wide(class), wide(title)
		h, _, _ := user.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(cl)), uintptr(unsafe.Pointer(name)))
		runtime.KeepAlive(cl)
		runtime.KeepAlive(name)
		if h != 0 {
			post.Call(h, wmActivateClient, 0, 0)
		}
		return nil
	}
	if e != nil {
		return e
	}
	cfg, e := open()
	if e != nil {
		return e
	}
	if cfg.Close != nil {
		defer cfg.Close()
	}
	if cfg.Call == nil || cfg.CacheDir == "" {
		return model.Problem("profileSource")
	}
	user.NewProc("SetProcessDpiAwarenessContext").Call(^uintptr(3))
	a := &Application{cfg: cfg, windows: map[uintptr]*window{}, class: class, title: title, done: make(chan struct{})}
	activeApp = a
	defer func() { activeApp = nil }()
	a.icon, e = tray.NewIcon(32)
	if e != nil {
		return e
	}
	defer tray.DestroyIcon(a.icon)
	if e = a.register(); e != nil {
		return e
	}
	defer a.close()
	a.main, e = a.create("main")
	if e != nil {
		return e
	}
	if cfg.Check == nil {
		a.tray, e = tray.New(a.main.hwnd, a.icon, wmTray)
		if e != nil {
			return model.WrapProblem("trayUnavailable", e)
		}
	}
	if cfg.Check == nil && cfg.UpdateDir != "" {
		a.updates = newUpdateManager(a)
		defer a.updates.close()
	}
	if cfg.Installed && cfg.Check == nil {
		// Read Minimized before allocating a browser. A stalled pipe must
		// not leave a normal launch invisible.
		go func() { _, _ = a.getState(false) }()
		timer := time.AfterFunc(350*time.Millisecond, func() {
			a.post(func() {
				if !a.launchDone.Load() && !a.main.visible {
					a.main.show()
				}
			})
		})
		defer timer.Stop()
	} else {
		a.main.showOnLaunch()
	}
	if cfg.Check == nil {
		if a.updates != nil {
			go a.serviceNotice()
			go a.updates.watch()
		}
		go a.watchTray()
	}
	if e = runMessages(); e != nil {
		return e
	}
	return a.err
}

// Only the primary instance may apply launch settings. A second invocation
// merely brings the existing control window to the front.
func (a *Application) onLaunch(st model.State) {
	if a.launchDone.Load() || !a.cfg.Installed || a.cfg.Check != nil {
		return
	}
	if !st.Online {
		// Allow the next poll to recover a startup IPC failure, without
		// turning a later service restart into an automatic connection.
		if a.launchDeadline.IsZero() {
			a.launchDeadline = time.Now().Add(5 * time.Second)
		}
		return
	}
	if a.launchDone.Swap(true) {
		return
	}
	inTime := a.launchDeadline.IsZero() || time.Now().Before(a.launchDeadline)
	a.cfg.Minimized = inTime && st.Settings.Minimized
	if !a.main.visible || a.cfg.Minimized {
		a.main.showOnLaunch()
	}
	if !inTime || !st.Settings.ConnectOnLaunch {
		return
	}
	for _, p := range st.Profiles {
		if p.ID == st.Selected && !p.Active {
			go func() {
				_, _ = a.cfg.Call(model.Request{Method: "start", ID: p.ID})
				a.changed()
			}()
			return
		}
	}
}

func (a *Application) close() {
	close(a.done)
	if a.tray != nil {
		a.tray.Close()
		a.tray = nil
	}
	for _, w := range []*window{a.preferences, a.main} {
		if w != nil {
			delete(a.windows, w.hwnd)
			w.dispose()
		}
	}
	cl := wide(a.class)
	user.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(cl)), a.instance)
	runtime.KeepAlive(cl)
	if a.brush != 0 {
		gdi.NewProc("DeleteObject").Call(a.brush)
	}
	// Complete accepted writes, including temporary-file cleanup, before exit.
	a.exports.Wait()
}
func (a *Application) quit() {
	if a.exiting {
		return
	}
	a.exiting = true
	user.NewProc("PostQuitMessage").Call(0)
}
func (a *Application) fail(e error) {
	a.err = errors.New(locales.ErrorText(e, a.last.Settings.Language))
	a.quit()
}

// Schedule a bounded amount of work on the STA. Never send Go pointers
// to the Windows message queue or run file IO on the browser callback.
func (a *Application) post(fn func()) {
	a.lock.Lock()
	select {
	case <-a.done:
		a.lock.Unlock()
		return
	default:
	}
	notify := len(a.tasks) == 0
	a.tasks = append(a.tasks, fn)
	a.lock.Unlock()
	if notify {
		post.Call(a.main.hwnd, wmDispatch, 0, 0)
	}
}
func (a *Application) drain() {
	a.lock.Lock()
	work := a.tasks
	a.tasks = nil
	a.lock.Unlock()
	for _, fn := range work {
		if !a.exiting {
			fn()
		}
	}
}
func (a *Application) ui(fn func() error) error {
	result := make(chan error, 1)
	a.post(func() { result <- fn() })
	select {
	case e := <-result:
		return e
	case <-a.done:
		return model.Problem("windowClosed")
	}
}
func (a *Application) openSettings(data json.RawMessage) error {
	if a.exitApproved || a.response != nil {
		return nil
	}
	if a.preferences == nil {
		w, e := a.create("settings")
		if e != nil {
			return e
		}
		a.preferences = w
	}
	if a.preferences.ready {
		a.showSettings()
	} else {
		a.preferences.show()
	}
	a.preferences.event("open", data)
	return nil
}

// Called on the UI thread. Hidden windows refresh when shown.
func (a *Application) refreshVisible(except *window) {
	for _, w := range []*window{a.main, a.preferences} {
		if w != nil && w != except && w.visible && !w.minimized {
			w.event("state", nil)
		}
	}
}

func (a *Application) changed() {
	a.snapshot.Lock()
	a.snapshot.received = time.Time{}
	a.snapshot.Unlock()
}
func (a *Application) getState(logs bool) (json.RawMessage, error) {
	return a.snapshotFor(model.Request{Method: "state", Logs: logs})
}
func (a *Application) snapshotFor(req model.Request) (json.RawMessage, error) {
	a.snapshot.Lock()
	defer a.snapshot.Unlock()
	logs, revision := req.Logs, req.Revision
	// A second window can be behind the first one, particularly if it was
	// hidden during an edit. Never give it an update without the matching base.
	if revision != a.snapshot.st.Revision {
		revision = ""
	}
	if !logs && !req.PanelVisible && (a.snapshot.partial == "" || a.snapshot.partial == revision) && time.Since(a.snapshot.received) < 150*time.Millisecond {
		return a.snapshot.raw, nil
	}
	req.Revision = revision
	data, e := a.cfg.Call(req)
	var reply struct {
		model.State
		Updates []model.Summary `json:"updates"`
	}
	if e != nil {
		if !a.cfg.Installed && a.cfg.Transition == nil {
			return nil, e
		}
		// Never claim that a disconnected GUI knows which profiles are active.
		reply.State = model.State{Settings: model.DefaultSettings(), Profiles: []model.Summary{}, Version: model.Version}
		// Keep the tray and existing and newly opened windows in the same language.
		if language := a.snapshot.st.Settings.Language; language != "" {
			reply.Settings.Language = language
		}
		data, _ = json.Marshal(reply.State)
	} else if json.Unmarshal(data, &reply) != nil {
		return nil, model.Problem("invalidResponse")
	}
	st := reply.State
	// Only a full snapshot carries the language. Compact updates refer
	// to its revision, including when another window changes the language.
	profiles, language := st.Profiles, st.Settings.Language
	if reply.Updates != nil {
		if revision == "" || revision != st.Revision || len(reply.Updates) > model.MaxActive {
			return nil, model.Problem("staleState")
		}
		profiles, language = reply.Updates, a.snapshot.st.Settings.Language
	}
	translated := false
	for i := range profiles {
		p := &profiles[i]
		if p.Problem != nil {
			p.Error = locales.ErrorText(p.Problem, language)
			p.Problem = nil
			translated = true
		}
	}
	if translated {
		if reply.Updates != nil {
			data, e = json.Marshal(model.Updates{Revision: st.Revision, Updates: reply.Updates, Logs: st.Logs, LogRevision: st.LogRevision})
		} else {
			data, e = json.Marshal(st)
		}
		if e != nil {
			return nil, e
		}
	}
	if !logs {
		a.snapshot.received = time.Now()
		a.snapshot.raw = data
		a.snapshot.partial = ""
		if reply.Updates != nil {
			a.snapshot.partial = revision
		}
	} else if a.snapshot.st.Revision != st.Revision {
		a.snapshot.received = time.Time{}
	}
	// The tray depends on profile identities and connection states. Any
	// change to those returns a full snapshot and updates the native UI.
	if reply.Updates != nil {
		return data, nil
	}
	st.Logs = nil
	// Reconcile sign-in after reconnecting, moving Portable or switching to
	// Setup, and when a settings change commits after its reply was lost.
	if a.cfg.Check == nil && a.cfg.Transition != nil && syncLaunch(&a.snapshot.st, &st) {
		_ = setLaunch(st.Settings.Launch)
	}
	a.snapshot.st = st
	a.post(func() {
		a.last = st
		if a.tray != nil {
			a.tray.Update(st)
			a.showFailoverError(st)
		}
		a.onLaunch(st)
	})
	return data, nil
}

func failoverMessage(st model.State, event model.FailoverEvent) string {
	var from, to string
	for _, p := range st.Profiles {
		switch p.ID {
		case event.FromID:
			from = model.ProfileLabel(p.Name, p.Kind)
		case event.ToID:
			to = model.ProfileLabel(p.Name, p.Kind)
		}
	}
	lang := st.Settings.Language
	return locales.Format(lang, "dialog.failover", from, to, locales.ErrorText(event.Problem, lang))
}

// A hidden panel may have no browser. Show one real Windows dialog at a
// time, independently of balloon preferences. Never block the state poll
// or the UI thread on dismissal or IPC.
func (a *Application) showFailoverError(st model.State) {
	if a.failoverDialog || len(st.FailoverErrors) == 0 || a.exitApproved {
		return
	}
	event := st.FailoverErrors[0]
	message := failoverMessage(st, event)
	a.failoverDialog = true
	go func() {
		// MB_ICONERROR | MB_SETFOREGROUND | MB_TOPMOST
		shown := nativeDialog(0, message, 0x50010) != 0
		for {
			if shown {
				if _, err := a.cfg.Call(model.Request{Method: "ackFailover", ID: event.ID}); err == nil {
					// Queue any in-flight snapshot before releasing the dialog.
					a.changed()
					break
				}
			}
			// A temporary IPC failure must not block a second queued error.
			// Retry only the acknowledgement if the user already saw it.
			select {
			case <-a.done:
				return
			case <-time.After(3 * time.Second):
			}
			if !shown {
				break
			}
		}
		a.post(func() {
			a.failoverDialog = false
			// A full state with another error may already have arrived.
			if pending := a.last.FailoverErrors; len(pending) > 0 && (!shown || pending[0].ID != event.ID) {
				a.showFailoverError(a.last)
			}
		})
	}()
}

func (a *Application) watchTray() {
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-a.done:
			return
		case <-tick.C:
			a.snapshot.Lock()
			due := time.Since(a.snapshot.received) > 2*time.Second
			revision := a.snapshot.st.Revision
			a.snapshot.Unlock()
			if due {
				_, _ = a.snapshotFor(model.Request{Method: "state", Revision: revision})
			}
		}
	}
}

func (a *Application) trayAction(action, id string) {
	a.launchDone.Store(true)
	switch action {
	case "":
		return
	case "show":
		a.main.show()
	case "settings", "logs":
		name := "profiles"
		if action == "logs" {
			name = "logs"
		}
		args, _ := json.Marshal(map[string]string{"section": name})
		if err := a.openSettings(args); err != nil {
			Alert(locales.ErrorText(err, a.last.Settings.Language))
		}
	case "quit":
		// The panel can be hidden or minimized. Keep it that way even
		// when a disconnect decision is needed.
		disconnect, proceed := trayExit(a.last, func() int32 {
			return nativeDialog(a.main.hwnd, a.lang("exitQuestion"), 0x123)
		})
		if proceed {
			go func() {
				if err := a.requestExit(disconnect); err != nil {
					a.post(func() { Alert(locales.ErrorText(err, a.last.Settings.Language)) })
				}
			}()
		}
	case "start", "stop", "stopAll", "select":
		switching := (action == "select" || action == "start") && !a.last.Settings.MultiConnect && a.last.Selected != id && hasActive(a.last)
		if (action == "stop" || action == "stopAll" || switching) && a.last.Settings.ConfirmDisconnect {
			prompt := a.lang("disconnectQuestion")
			if switching {
				prompt = a.lang("switchQuestion")
			}
			if action == "stopAll" {
				prompt = a.lang("tray.disconnectAllQuestion")
			}
			if nativeDialog(a.main.hwnd, prompt, 0x124) != 6 {
				return
			}
		}
		go func() {
			_, err := a.cfg.Call(model.Request{Method: action, ID: id})
			a.changed()
			a.post(func() {
				if err != nil {
					Alert(locales.ErrorText(err, a.last.Settings.Language))
				}
				a.refreshVisible(nil)
			})
		}()
	}
}
func hasActive(st model.State) bool {
	for _, p := range st.Profiles {
		if p.Active {
			return true
		}
	}
	return false
}

func trayExit(st model.State, confirm func() int32) (disconnect, proceed bool) {
	if st.Settings.ConfirmExit && hasActive(st) {
		switch confirm() {
		case 6: // IDYES
			return true, true
		case 7: // IDNO
			return false, true
		default:
			return false, false
		}
	}
	return st.Settings.DisconnectOnExit, true
}

// Run off the UI thread since confirmExit posts work to that thread.
func (a *Application) requestExit(disconnect bool) error {
	_, err := a.confirmExit(func() error {
		if !disconnect {
			return nil
		}
		_, err := a.cfg.Call(model.Request{Method: "stopAll"})
		return err
	})
	return err
}

// lang uses the most recent snapshot applied on the UI thread.
func (a *Application) lang(key string) string {
	return locales.Text(a.last.Settings.Language, key)
}

// Keep Preferences locked from the final draft check until stopAll or the
// Setup handoff finishes. A failed operation must leave the editor usable.
func (a *Application) confirmExit(prepare func() error) (bool, error) {
	reply := make(chan bool, 1)
	e := a.ui(func() error {
		if a.exitApproved || a.response != nil {
			return model.Problem("pendingAction")
		}
		w := a.preferences
		if w == nil {
			a.exitApproved = true
			reply <- true
			return nil
		}
		a.response = reply
		w.evalWhenReady(`(async()=>{let yes=false;try{yes=await window.wtConfirmClose()}finally{window.wt("_confirm",{yes})}})()`)
		return nil
	})
	if e != nil {
		return false, e
	}
	select {
	case ok := <-reply:
		if !ok {
			return false, nil
		}
	case <-a.done:
		return false, nil
	}
	if err := prepare(); err != nil {
		a.post(func() {
			a.exitApproved = false
			a.showFailoverError(a.last)
			if w := a.preferences; w != nil {
				w.event("cancelExit", nil)
			}
		})
		return false, err
	}
	a.post(a.quit)
	return true, nil
}
