package desktop

import (
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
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
	browser                                    *edge.Chromium
	view                                       *webCOM
	nav, popup                                 *webEvent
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
func (w *window) embed() error {
	var bytes [16]byte
	rand.Read(bytes[:])
	w.token = hex.EncodeToString(bytes[:])
	b := edge.NewChromium()
	b.DataPath = w.app.cfg.CacheDir
	b.AdditionalBrowserArgs = []string{"--disable-background-networking", "--disable-sync", "--no-first-run"}
	b.SetErrorCallback(func(e error) { w.app.fail(model.WrapProblem("webView", e)) })
	b.SetGlobalPermission(edge.CoreWebView2PermissionStateDeny)
	b.MessageCallback = func(msg string, _ *edge.ICoreWebView2, args *edge.ICoreWebView2WebMessageReceivedEventArgs) {
		origin, e := args.GetSource()
		if e != nil || origin != "about:blank" || len(msg) > maxWindowMessage {
			return
		}
		// Leave the WebView2 callback before making COM calls or showing a
		// dialog. JSON decoding and file or service work happen off-thread.
		go w.receive(msg)
	}
	b.ProcessFailedCallback = func(_ *edge.ICoreWebView2, _ *edge.ICoreWebView2ProcessFailedEventArgs) {
		w.app.post(func() {
			w.app.fail(model.Problem("webViewStopped"))
		})
	}
	if !b.Embed(w.hwnd) {
		return model.Problem("webViewCreate")
	}
	w.browser = b
	if controller := b.GetController().GetICoreWebView2Controller3(); controller != nil {
		_ = controller.PutShouldDetectMonitorScaleChanges(true)
		controller.Vtbl.Release.Call(uintptr(unsafe.Pointer(controller)))
	}
	s, e := b.GetSettings()
	if e != nil {
		return e
	}
	for _, disable := range []func(bool) error{s.PutAreDevToolsEnabled, s.PutIsStatusBarEnabled, s.PutAreDefaultContextMenusEnabled, s.PutAreHostObjectsAllowed, s.PutIsZoomControlEnabled, s.PutAreDefaultScriptDialogsEnabled, s.PutAreBrowserAcceleratorKeysEnabled, s.PutIsPinchZoomEnabled, s.PutIsSwipeNavigationEnabled} {
		if e := disable(false); e != nil {
			return e
		}
	}
	_ = b.PutIsGeneralAutofillEnabled(false)
	_ = b.PutIsPasswordAutosaveEnabled(false)
	b.SetBackgroundColour(34, 35, 35, 255)
	view, e := b.GetController().GetCoreWebView2()
	if e != nil {
		return e
	}
	w.view = (*webCOM)(unsafe.Pointer(view))
	if w.nav, e = w.view.on(addNavigationStarting, w.navigationStarting); e != nil {
		return e
	}
	if w.popup, e = w.view.on(addNewWindowRequested, w.newWindowRequested); e != nil {
		return e
	}
	w.initial = true
	b.Resize()
	b.NavigateToString(document(w.kind, w.token))
	return nil
}

func (w *window) dispose() {
	if b := w.browser; b != nil {
		b.ShuttingDown()
		if w.view != nil {
			w.view.Release()
		}
		c := (*webCOM)(unsafe.Pointer(b.GetController()))
		_ = c.call(closeController)
		b.GetController().Release()
		w.browser = nil
	}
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
	w.browser.Eval(command)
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
	if w == w.app.main {
		if w.app.cfg.Installed && !w.app.launchDone.Load() && w.app.cfg.Check == nil {
			// Don't leave the window invisible if the service never responds.
			time.AfterFunc(350*time.Millisecond, func() {
				w.app.post(func() {
					if !w.app.launchDone.Load() && !w.visible {
						w.show()
					}
				})
			})
		} else {
			w.showOnLaunch()
		}
	} else {
		w.app.showSettings()
	}
	for _, s := range w.pending {
		w.browser.Eval(s)
	}
	w.pending = nil
	if fn := w.app.cfg.Check; fn != nil {
		fn(w, nil)
	}
}
func (w *window) answer(id uint64, value json.RawMessage, e error) {
	if len(value) == 0 || e != nil {
		value = json.RawMessage("null")
	}
	w.app.post(func() {
		if w.browser != nil {
			encoded, _ := json.Marshal(locales.ErrorText(e, w.app.last.Settings.Language))
			js := fmt.Sprintf("window._wt%s?.(%d,%s,%s)", w.token, id, value, encoded)
			w.browser.Eval(js)
		}
	})
}
