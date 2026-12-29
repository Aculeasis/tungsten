//go:build windows && uitest

package desktop

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"tungsten/internal/ipc"
	"tungsten/internal/model"
	"tungsten/internal/profile"
	"tungsten/internal/service"
)

type checker struct {
	dir     string
	stage   int
	handler *webEvent
	stream  *webCOM
	current *window
	timer   *time.Timer
	panel   atomic.Uint32
}

var stages = []string{"main", "settings", "remote", "local", "split", "dpi", "advanced"}
var panelStates = []string{"main", "idle", "ready", "xray", "socks"}

func (c *checker) CapturePreviewCompleted(code uintptr) uintptr {
	c.stream.Release()
	w := c.current
	w.app.post(func() {
		if int32(code) < 0 {
			w.app.fail(fmt.Errorf("capture status %08x", code))
			return
		}
		if c.stage == 0 && int(c.panel.Load()+1) < len(panelStates) {
			// Exercise an idle interval, a ready Xray profile, its first
			// measured exchange and SOCKS5 traffic with no TCP observations.
			c.panel.Add(1)
			w.app.changed()
			w.event("state", nil)
			c.inspect(w)
			return
		}
		c.stage++
		if c.stage == len(stages) {
			c.checkUnload(w)
			return
		}
		if c.stage == 1 {
			c.panel.Store(1)
			w.app.changed()
			if e := w.app.openSettings(json.RawMessage(`{"section":"profiles"}`)); e != nil {
				w.app.fail(e)
			}
			return
		}
		if c.stage == 2 {
			// A reused window must rejoin the panel after the user moves it.
			w.setBounds(w.app.main.bounds())
			if err := w.app.openSettings(json.RawMessage(`{"section":"profiles","id":"home","tab":"remote"}`)); err != nil {
				w.app.fail(err)
				return
			}
			if !aligned(w) {
				w.app.fail(errors.New("reopened preferences did not align with the panel"))
				return
			}
			// Exercise the real resize path and a tall preferences window.
			dpi, _, _ := getDPI.Call(w.hwnd)
			setPos.Call(w.hwnd, 0, 0, 0, uintptr(px(800, dpi)), uintptr(px(1091, dpi)), 0x16)
		} else {
			w.eval(fmt.Sprintf("document.querySelectorAll('.subtabs button')[%d]?.click()", c.stage-2))
		}
		c.inspect(w)
	})
	return 0
}

// Wait for the browser process belonging to the isolated test cache, not
// just the controller pointers. Continue dispatching COM messages on the STA.
func (c *checker) checkUnload(w *window) {
	const getBrowserProcessID = 37
	var pid uint32
	if err := w.view.call(getBrowserProcessID, uintptr(unsafe.Pointer(&pid))); err != nil {
		w.app.fail(err)
		return
	}
	process, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
	if err != nil {
		w.app.fail(err)
		return
	}
	a := w.app
	a.main.event("close", nil)
	go func() {
		defer windows.CloseHandle(process)
		status, err := windows.WaitForSingleObject(process, 10000)
		a.post(func() {
			if err != nil || status != windows.WAIT_OBJECT_0 || a.main.browser != nil || a.preferences != nil {
				a.fail(fmt.Errorf("browser did not unload: status=%d err=%v panel=%t preferences=%t", status, err, a.main.browser != nil, a.preferences != nil))
				return
			}
			fmt.Println("tray: browser process exited")
			a.trayAction("settings", "")
		})
	}()
}
func aligned(w *window) bool {
	panel, prefs := w.app.main.bounds(), w.bounds()
	return panel.Top == prefs.Top && panel.Bottom == prefs.Bottom &&
		(panel.Right <= prefs.Left || prefs.Right <= panel.Left)
}

func (c *checker) inspect(w *window) {
	selector := "#stats"
	if c.stage == 1 {
		selector = "#profile-details"
	} else if c.stage >= 2 {
		selector = fmt.Sprintf(".subtabs button:nth-child(%d).active", c.stage-1)
	}
	js := fmt.Sprintf(`(async()=>{
   let attempts=100;
   while(!document.querySelector(%q)&&--attempts>0)await new Promise(r=>setTimeout(r,25));
   const stage=%d;
   if(stage===3){
     while(!document.querySelector('[id^="derived-key-"]')?.value&&--attempts>0)await new Promise(r=>setTimeout(r,25));
   }
   if(stage===5)document.querySelector(".dpi-card:last-child .card-head")?.click();
   await new Promise(r=>setTimeout(r,140));
   const b=document.querySelector('#body'), panel=document.querySelector('#profile-content');
   const r=await window.wt("state");
   const gen=await window.wt("generate");
   const derived=await window.wt("derive",{privateKey:gen.privateKey});
   const profile=await window.wt("read",{id:"home"});
   let ok=!!attempts&&!!b&&derived.publicKey===gen.publicKey&&profile.name==="Дом";
   const helpFor=value=>document.getElementById(value.parentElement.getAttribute("aria-describedby")).textContent;
   if(stage===0&&r.selected==="home"){
     const active=!!r.profiles[0].recentTotal;
     const expectedLoss=active?"0,4%%":"—";
     while(document.querySelector('#stat-loss')?.textContent!==expectedLoss && --attempts>0)await new Promise(r=>setTimeout(r,25));
     const ping=document.querySelector('#stat-ping'), loss=document.querySelector('#stat-loss');
     while(!document.querySelector(".country-flag")?.naturalWidth&&--attempts>0)await new Promise(r=>setTimeout(r,25));
     ok=ok&&attempts>0&&document.querySelector("#external-ip")?.textContent==="203.0.113.42 (NL, Amsterdam)"
       &&ping?.textContent==="36,5 мс"&&helpFor(ping).includes("Измерено")
       &&loss?.textContent===expectedLoss&&helpFor(loss).includes("За сеанс: 0,12%%")
       &&document.querySelectorAll(".stat.moving .direction").length===(active?2:0);
   }
   if(stage===0&&r.selected!=="home"){
     const selected=r.profiles.find(p=>p.id===r.selected);
     const measured=selected.quality==="tcp";
     const ready=selected.state==="ready";
     const displayed=()=>document.querySelector(".server")?.textContent===selected.endpoint
       &&document.querySelector(".status")?.textContent===(ready?"Готов":"Подключено");
     while(!displayed()&&--attempts>0)await new Promise(r=>setTimeout(r,25));
     const ping=document.querySelector("#stat-ping"), loss=document.querySelector("#stat-loss");
     ok=ok&&attempts>0&&ping?.parentElement.textContent.includes("Ping")
       &&loss?.parentElement.textContent.includes("Таймауты TCP")
       &&ping.textContent===(measured?"42 мс":"—")&&loss.textContent===(measured?"0":"—")
       &&document.querySelector(".power").classList.contains("pending")===ready;
     if(measured) ok=ok&&helpFor(ping).includes("Измерено");
   }
   if(window.wtWindow==="settings"){
     ok=ok&&document.querySelectorAll("#wt-edges > div").length===8;
     if(stage>=2) {
       const controls=[...panel.querySelectorAll("input,textarea,select")];
       const captions=[...panel.querySelectorAll("[data-help]")];
       ok=ok&&document.querySelectorAll(".subtabs button").length===5&&controls.length>0
         &&controls.every(el=>!el.closest("[data-help],[title]"))&&captions.length>0&&captions.every(el=>{
         const tip=document.getElementById("help-"+el.dataset.help);
         return el.matches("label,span,strong")&&tip?.getAttribute("role")==="tooltip"&&tip.textContent.length>0;
       });
     }
     if(stage===3) {
       const label=panel.querySelector('label[data-help="derivedPublic"]');
       const input=label.control;
       input.dispatchEvent(new KeyboardEvent("keydown",{key:"F1",bubbles:true,cancelable:true}));
       const tip=document.getElementById(input.getAttribute("aria-describedby"));
       ok=ok&&input.readOnly&&tip.hidden&&tip.textContent.includes("[Peer]");
     }
     if(stage===5) {
       const key=await window.wt("generateHeaderKey");
       const h=document.querySelector(".header-key");
       const card=h.closest(".card-body");
       ok=ok&&atob(key).length===32&&h.querySelector("input").type==="password"
         &&h.querySelectorAll("button").length===2&&card.scrollWidth<=card.clientWidth+1;
     }
     if(stage===6) {
       const [loss,fallback]=panel.querySelectorAll(".scroll select");
       ok=ok&&loss.value==="inherit"&&fallback.value===""&&Array.from(fallback.options,o=>o.value).join(",")===",studio,work"
         &&fallback.getAttribute("aria-describedby")==="help-fallbackProfile";
     }
     if(stage===1){
       const nets=document.querySelector("#toggle-networks");
       ok=ok&&!panel.querySelector("#profile-details .btn.primary")&&nets.getBoundingClientRect().bottom<=innerHeight
         &&[...document.querySelectorAll(".profile-row .profile-kind")].map(el=>el.textContent).join(",")==="AWG,Xray,SOCKS5";
       nets.click();
       ok=ok&&nets.getAttribute("aria-expanded")==="true"&&document.querySelector("#rules-networks").innerText.includes("::/0");
       nets.click();
       document.querySelector("#profile-details").scrollTop=0;
       const saved=await window.wt("save",{mode:"text",profile:{name:"Локальный",source:profile.source}});
       const fresh=await window.wt("read",{id:saved.id});
       fresh.fields.Endpoint="192.0.2.9:51820";
       const edited=await window.wt("save",{mode:"form",profile:fresh});
       const after=await window.wt("read",{id:saved.id});
       ok=ok&&!!saved.id&&fresh.id===edited.id&&after.source.includes("192.0.2.9:51820")&&after.source.includes("#@wt:");
       const copy=await window.wt("duplicate",{id:saved.id});
       ok=ok&&await window.wt("moveProfile",{id:copy.id,beforeId:saved.id});
       await window.wt("save",{mode:"fallback",profile:{id:after.id,revision:after.revision,fallbackId:copy.id}});
       const linked=await window.wt("read",{id:saved.id});
       ok=ok&&linked.fallbackId===copy.id&&linked.source===after.source&&linked.revision!==after.revision;
       await window.wt("delete",{id:copy.id});
       ok=ok&&!(await window.wt("read",{id:saved.id})).fallbackId;
       await window.wt("delete",{id:saved.id});
     }
   }
   window.wt("_check",{ok,width:innerWidth,height:innerHeight,dpr:devicePixelRatio,overflow:(panel||b)?.scrollWidth-(panel||b)?.clientWidth});
  })().catch(()=>window.wt("_check",{ok:false}))`, selector, c.stage)
	w.eval(js)
}
func (c *checker) step(w *window, raw json.RawMessage) {
	if c.stage == len(stages) {
		if raw == nil {
			w.eval(`window.wt("state").then(()=>window.wt("_check",{ok:true}))`)
		} else if w == w.app.preferences {
			if w.app.main.token != "" {
				w.app.fail(errors.New("opening preferences started the hidden panel"))
				return
			}
			w.app.trayAction("show", "")
		} else {
			fmt.Println("reopened panel and preferences")
			// Exit while both pages still have outstanding hide requests.
			w.app.main.hide()
			w.hide()
			w.app.trayAction("quit", "")
		}
		return
	}
	if raw == nil {
		fmt.Println("loaded", w.kind)
		if c.timer == nil {
			c.timer = time.AfterFunc(32*time.Second, func() { w.app.post(func() { w.app.fail(errors.New("window check timed out")) }) })
		}
		c.inspect(w)
		return
	}
	name := stages[c.stage]
	if c.stage == 1 && !aligned(w) {
		w.app.fail(errors.New("preferences did not open beside the panel at the same height"))
		return
	}
	if c.stage == 0 {
		name = panelStates[c.panel.Load()]
	}
	fmt.Println(name, string(raw))
	var s struct {
		OK       bool
		Overflow int
	}
	if json.Unmarshal(raw, &s) != nil || !s.OK || s.Overflow > 1 {
		w.app.fail(errors.New("layout or bridge check failed on " + name))
		return
	}
	path := wide(filepath.Join(c.dir, name+".png"))
	c.current = w
	c.stream = nil
	hr, _, _ := windows.NewLazySystemDLL("shlwapi.dll").NewProc("SHCreateStreamOnFileEx").Call(uintptr(unsafe.Pointer(path)), 0x1011, 0x80, 1, 0, uintptr(unsafe.Pointer(&c.stream)))
	runtime.KeepAlive(path)
	if int32(hr) < 0 || c.stream == nil {
		w.app.fail(fmt.Errorf("stream status %08x", hr))
		return
	}
	c.handler = &webEvent{table: &resultTable, complete: c.CapturePreviewCompleted}
	if e := w.view.call(capturePreview, 0, uintptr(unsafe.Pointer(c.stream)), uintptr(unsafe.Pointer(c.handler))); e != nil {
		c.stream.Release()
		w.app.fail(e)
	}
}

// CheckWindows runs real WebView2 content without a service, taskbar icon,
// visible test window, or any of the user's documents.
func CheckWindows(dir string) (result error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	cfg := model.DefaultSettings()
	cfg.Language = "ru"
	cfg.MultiConnect = true
	cfg.ConfirmExit = false
	placeholder := func(n byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{n}, 32)) }
	fixture, e := profile.Parse("Дом", fmt.Sprintf(`[Interface]
Address = 192.0.2.2/32
DNS = 192.0.2.53
PrivateKey = %s
Jc = 4
Jmin = 30
Jmax = 80
H1 = 101
H2 = 102
H3 = 103
H4 = 104
ContentPaddingAddition = 12
RandomTrailers = true
#@wt:BypassLanTraffic = true
[Peer]
#@wt:AllowedApps = Chat.exe, Editor.exe
PublicKey = %s
Endpoint = 192.0.2.1:51820
AllowedIPs = 0.0.0.0/0, ::/0
PersistentKeepalive = 25
`, placeholder(1), placeholder(2)))
	if e != nil {
		return e
	}
	fixture.ID = "home"
	rtt, loss := 36.5, 0.12
	st := model.State{Revision: "native-window-fixture", Online: true, Version: model.Version, Selected: fixture.ID, Settings: cfg, Profiles: []model.Summary{
		{ID: fixture.ID, Name: fixture.Name, Kind: "awg", Endpoint: "192.0.2.1:51820", State: "connected", Active: true, Since: time.Now().Unix() - 1430, Split: true, Local: true, Tx: 19813026, Rx: 87020193, TxRate: 7121, RxRate: 618200, Link: model.Link{Quality: "handshake", RTT: &rtt, RTTAt: time.Now().Unix() - 25, Loss: &loss, LossCount: 120, SampleCount: 100000, RecentCount: 12, RecentTotal: 3000}},
		{ID: "studio", Name: "Студия", Kind: "xray", Endpoint: "proxy.example:443", State: "ready", Active: true, Since: time.Now().Unix() - 10, Local: true},
		{ID: "work", Name: "Работа", Kind: "socks5", Endpoint: "relay.example:1080", State: "off", Local: true},
	}}
	st.Profiles[0].ExternalIP = &model.ExternalIP{Address: "203.0.113.42", Country: "NL", City: "Amsterdam"}
	cache, err := os.MkdirTemp(dir, "cache-")
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, removeCheckCache(dir, cache)) }()
	mgr, err := service.New(filepath.Join(cache, "editor"), "", true)
	if err != nil {
		return err
	}
	defer mgr.Close()
	c := &checker{dir: dir}
	call := ipc.Local(func(r model.Request, _ bool) (any, error) {
		switch r.Method {
		case "state":
			if mode := c.panel.Load(); mode != 0 {
				s := st
				s.Profiles = slices.Clone(st.Profiles)
				p := &s.Profiles[0]
				p.TxRate, p.RxRate, p.RecentCount, p.RecentTotal = 0, 0, 0, 0
				if mode == 1 && r.Revision == st.Revision {
					return model.Updates{Revision: st.Revision, Updates: s.Profiles[:2]}, nil
				}
				if mode >= 2 {
					s.Revision = panelStates[mode]
					s.Selected = "studio"
					if mode == 3 {
						p = &s.Profiles[1]
						p.State = "connected"
						p.Tx, p.Rx, p.TxRate, p.RxRate = 200000, 1048576, 0, 32000
						tcpRTT := 42.0
						p.Link = model.Link{Quality: "tcp", RTT: &tcpRTT, RTTAt: time.Now().Unix()}
					}
					if mode == 4 {
						s.Selected = "work"
						p = &s.Profiles[2]
						p.State, p.Active, p.Since = "connected", true, time.Now().Unix()-20
						p.Tx, p.Rx, p.TxRate, p.RxRate = 2048, 8192, 128, 512
					}
				}
				return s, nil
			}
			return st, nil
		case "read":
			if r.ID == "home" {
				return fixture, nil
			}
			return mgr.Call(r, false)
		case "save", "delete", "duplicate", "moveProfile":
			return mgr.Call(r, false)
		}
		return nil, errCommand
	})
	err = runClient(fmt.Sprint("Tungsten.Client.Check.", os.Getpid()), func() (Config, error) {
		return Config{Call: call, CacheDir: cache, Check: c.step}, nil
	})
	if c.timer != nil {
		c.timer.Stop()
	}
	if err == nil && (c.current == nil || c.current.app.main.visible || c.current.visible) {
		return errors.New("tray exit reopened a hidden window")
	}
	return err
}

// WebView2 can keep its profile open briefly after the last controller closes.
// Only remove this run's temporary folder, never the capture directory.
func removeCheckCache(dir, cache string) error {
	actual, err := filepath.EvalSymlinks(cache)
	if err != nil || !filepath.IsAbs(cache) || !strings.EqualFold(cache, actual) ||
		filepath.Dir(cache) != dir || !strings.HasPrefix(filepath.Base(cache), "cache-") {
		return errors.New("invalid UI check cache path")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		err = os.RemoveAll(cache)
		if err == nil || time.Now().After(deadline) {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
}
