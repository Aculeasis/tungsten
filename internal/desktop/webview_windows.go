package desktop

import (
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
	"github.com/wailsapp/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
	"tungsten/internal/instance"
	"tungsten/internal/locales"
	"tungsten/internal/model"
)

//go:embed web/index.html
var htmlPage string

//go:embed web/style.css
var stylesheet string

//go:embed web/tooltips.js
var tooltips string

//go:embed web/maintenance.js
var maintenanceJS string

//go:embed web/app.js
var javascript string

//go:embed web/binding.js
var binding string

const maxWindowMessage = 24 << 20

// Only the embedded document gets this unguessable per-window callback.
// WebView2 Init scripts would also run on future documents, so the bridge
// is part of the one-shot in-memory page instead.
func document(kind, token string) string {
	bridge := fmt.Sprintf("%s(%q,%q,%d,%d);", strings.TrimSpace(binding), token, kind, maxWindowMessage, model.MaxProfileBytes)
	i18n := fmt.Sprintf("const strings = %s, systemLanguage = %q;", locales.WebJSON(), locales.System())
	js := strings.Join([]string{i18n, bridge, tooltips, maintenanceJS, javascript}, "\n")
	js = strings.ReplaceAll(js, "\r\n", "\n")
	h := sha256.Sum256([]byte(js))
	page := strings.Replace(htmlPage, "script-src 'unsafe-inline'", "script-src 'sha256-"+base64.StdEncoding.EncodeToString(h[:])+"'", 1)
	page = strings.Replace(page, "<!--PRODUCT-->", instance.Name, 1)
	page = strings.Replace(page, "<!--CSS-->", stylesheet, 1)
	return strings.Replace(page, "<!--JS-->", js, 1)
}

type window struct {
	app                                        *Application
	hwnd                                       uintptr
	kind, token                                string
	browser                                    *edge.ICoreWebView2Controller
	view                                       *webCOM
	events                                     []*webEvent
	timeout                                    *time.Timer
	hideID                                     uint64
	initial, ready, visible, minimized, zoomed bool
	pending                                    []string
}

func (w *window) navigationStarting(args *webCOM) {
	address, e := args.uri()
	// NavigateToString starts with a data: URI, then commits as
	// about:blank. Only the single native initialization is permitted.
	if e != nil || !w.initial || (address != "about:blank" && !strings.HasPrefix(address, "data:text/html;")) {
		_ = args.call(cancelNavigation, 1)
	}
	w.initial = false
}
func (w *window) newWindowRequested(args *webCOM) {
	_ = args.call(handleNewWindow, 1)
}

// Use the async loader directly. Chromium.Embed pumps a nested message
// loop and retains COM references for the lifetime of the process.
func (w *window) embed() {
	var bytes [16]byte
	rand.Read(bytes[:])
	w.token = hex.EncodeToString(bytes[:])
	token := w.token
	w.timeout = time.AfterFunc(18*time.Second, func() {
		w.app.post(func() {
			if w.token == token && !w.ready {
				w.app.fail(model.Problem("webViewPage"))
			}
		})
	})
	err := webviewloader.CreateCoreWebView2EnvironmentWithOptions(w,
		webviewloader.WithUserDataFolder(w.app.cfg.CacheDir),
		webviewloader.WithAdditionalBrowserArguments("--disable-background-networking --disable-sync --no-first-run"))
	if err != nil {
		w.app.fail(model.WrapProblem("webView", err))
	}
}

func (w *window) EnvironmentCompleted(code webviewloader.HRESULT, env *webviewloader.ICoreWebView2Environment) webviewloader.HRESULT {
	if int32(code) < 0 || env == nil {
		w.app.fail(model.Problem("webViewCreate"))
		return 0
	}
	h := &webEvent{table: &controllerTable, created: w.controllerCreated}
	w.events = append(w.events, h)
	if err := (*webCOM)(unsafe.Pointer(env)).call(createController, w.hwnd, uintptr(unsafe.Pointer(h))); err != nil {
		w.app.fail(model.WrapProblem("webView", err))
	}
	return 0
}

func (w *window) controllerCreated(code uintptr, raw *webCOM) {
	if int32(code) < 0 || raw == nil {
		w.app.fail(model.Problem("webViewCreate"))
		return
	}
	w.browser = (*edge.ICoreWebView2Controller)(unsafe.Pointer(raw))
	w.browser.AddRef()
	if err := w.configure(); err != nil {
		w.app.fail(model.WrapProblem("webView", err))
	}
}

func (w *window) configure() error {
	if c := w.browser.GetICoreWebView2Controller3(); c != nil {
		_ = c.PutBoundsMode(edge.COREWEBVIEW2_BOUNDS_MODE_USE_RAW_PIXELS)
		_ = c.PutShouldDetectMonitorScaleChanges(true)
		(*webCOM)(unsafe.Pointer(c)).Release()
	}
	if c := w.browser.GetICoreWebView2Controller2(); c != nil {
		_ = c.PutDefaultBackgroundColor(edge.COREWEBVIEW2_COLOR{R: 34, G: 35, B: 35, A: 255})
		(*webCOM)(unsafe.Pointer(c)).Release()
	}
	view, err := w.browser.GetCoreWebView2()
	if err != nil {
		return err
	}
	w.view = (*webCOM)(unsafe.Pointer(view))
	s, err := view.GetSettings()
	if err != nil {
		return err
	}
	defer s.Release()
	for _, disable := range []func(bool) error{s.PutAreDevToolsEnabled, s.PutIsStatusBarEnabled, s.PutAreDefaultContextMenusEnabled, s.PutAreHostObjectsAllowed, s.PutIsZoomControlEnabled, s.PutAreDefaultScriptDialogsEnabled, s.PutAreBrowserAcceleratorKeysEnabled, s.PutIsPinchZoomEnabled, s.PutIsSwipeNavigationEnabled} {
		if e := disable(false); e != nil {
			return e
		}
	}
	if passwords := s.GetICoreWebView2Settings4(); passwords != nil {
		_ = passwords.PutIsGeneralAutofillEnabled(false)
		_ = passwords.PutIsPasswordAutosaveEnabled(false)
		(*webCOM)(unsafe.Pointer(passwords)).Release()
	}
	token := w.token
	for _, event := range []struct {
		slot    int
		handler func(*webCOM)
	}{
		{addNavigationStarting, w.navigationStarting},
		{addNewWindowRequested, w.newWindowRequested},
		{addPermissionRequested, func(args *webCOM) { _ = args.call(putPermissionState, uintptr(edge.CoreWebView2PermissionStateDeny)) }},
		{addProcessFailed, func(*webCOM) {
			w.app.post(func() {
				if w.token == token {
					w.app.fail(model.Problem("webViewStopped"))
				}
			})
		}},
		{addWebMessageReceived, w.messageReceived},
	} {
		h, e := w.view.on(event.slot, event.handler)
		if e != nil {
			return e
		}
		w.events = append(w.events, h)
	}
	w.initial = true
	w.resize()
	return view.NavigateToString(document(w.kind, token))
}

func (w *window) messageReceived(raw *webCOM) {
	args := (*edge.ICoreWebView2WebMessageReceivedEventArgs)(unsafe.Pointer(raw))
	origin, err := args.GetSource()
	if err != nil || origin != "about:blank" {
		return
	}
	msg, err := args.TryGetWebMessageAsString()
	if err == nil && len(msg) <= maxWindowMessage {
		go w.receive(msg, w.token)
	}
}

func (w *window) resize() {
	var r rect
	if ok, _, _ := user.NewProc("GetClientRect").Call(w.hwnd, uintptr(unsafe.Pointer(&r))); ok != 0 {
		_ = (*webCOM)(unsafe.Pointer(w.browser)).call(putBounds, uintptr(unsafe.Pointer(&r)))
	}
}

func (w *window) eval(js string) {
	if w.view == nil {
		return
	}
	err := (*edge.ICoreWebView2)(unsafe.Pointer(w.view)).ExecuteScript(js, nil)
	if err != nil && !errors.Is(err, windows.ERROR_IO_PENDING) {
		w.app.fail(model.WrapProblem("webView", err))
	}
}

func (w *window) unload() {
	if w.timeout != nil {
		w.timeout.Stop()
		w.timeout = nil
	}
	w.ready = false
	w.token = ""
	w.pending = nil
	if c := w.browser; c != nil {
		w.browser = nil
		_ = (*webCOM)(unsafe.Pointer(c)).call(closeController)
		if w.view != nil {
			w.view.Release()
			w.view = nil
		}
		c.Release()
		runtime.KeepAlive(w.events)
		w.events = nil
	}
}

func (w *window) dispose() {
	w.unload()
	user.NewProc("DestroyWindow").Call(w.hwnd)
}

func (w *window) event(kind string, data json.RawMessage) {
	if len(data) == 0 {
		data = json.RawMessage("{}")
	}
	w.evalWhenReady(fmt.Sprintf("window.wtEvent(%q,%s)", kind, data))
}

func (w *window) evalWhenReady(command string) {
	if !w.ready {
		w.pending = append(w.pending, command)
		return
	}
	w.eval(command)
}
func (w *window) showOnLaunch() {
	if w.app.cfg.Minimized && w.app.tray != nil {
		w.hide()
		return
	}
	w.show()
}
func (w *window) loaded() {
	if w.ready {
		return
	}
	w.ready = true
	w.timeout.Stop()
	if w == w.app.main {
		if w.app.serviceEvent != nil {
			w.event("service", w.app.serviceEvent)
		}
		if w.app.updateEvent != nil {
			w.event("update", w.app.updateEvent)
		}
		if w.visible {
			w.show()
		}
	} else if w.visible {
		w.app.showSettings()
	}
	for _, s := range w.pending {
		w.eval(s)
	}
	w.pending = nil
	if fn := w.app.cfg.Check; fn != nil {
		fn(w, nil)
	}
}
func (w *window) answer(token string, id uint64, value json.RawMessage, e error) {
	if len(value) == 0 || e != nil {
		value = json.RawMessage("null")
	}
	w.app.post(func() {
		if w.token == token && w.browser != nil {
			encoded, _ := json.Marshal(locales.ErrorText(e, w.app.last.Settings.Language))
			js := fmt.Sprintf("window._wt%s?.(%d,%s,%s)", w.token, id, value, encoded)
			w.eval(js)
		}
	})
}
