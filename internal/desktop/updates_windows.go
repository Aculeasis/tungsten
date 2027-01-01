package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"tungsten/internal/instance"
	"tungsten/internal/ipc"
	"tungsten/internal/locales"
	"tungsten/internal/model"
	"tungsten/internal/release"
	"tungsten/internal/signing"
)

// Preferences belong to the desktop user, independently of profile imports
// and of whether a Windows service is currently available.
type updateOptions struct {
	Channel    string `json:"channel"`
	Interval   string `json:"interval"`
	Notify     bool   `json:"notify"`
	VPN        bool   `json:"vpn"`
	VPNProfile string `json:"vpnProfile"`
}

func defaultUpdateOptions() updateOptions {
	if instance.Dev {
		return updateOptions{Channel: "stable", Interval: "never", Notify: true}
	}
	return updateOptions{Channel: "stable", Interval: "daily", Notify: true}
}

func (o updateOptions) valid() bool {
	return len(o.VPNProfile) <= 32 && (o.Channel == "stable" || o.Channel == "beta") &&
		(o.Interval == "never" || o.Interval == "daily" || o.Interval == "weekly" || o.Interval == "monthly")
}

type updateState struct {
	updateOptions
	Last       int64           `json:"last"`
	Attempt    int64           `json:"attempt"`
	Skipped    string          `json:"skipped"`
	Notified   string          `json:"notified"`
	Latest     release.Release `json:"latest"`
	Repository string          `json:"repository"`
}

func (s updateState) next() int64 {
	var period time.Duration
	switch s.Interval {
	case "daily":
		period = 24 * time.Hour
	case "weekly":
		period = 7 * 24 * time.Hour
	case "monthly":
		period = 30 * 24 * time.Hour
	default:
		return 0
	}
	return max(s.Last+int64(period/time.Second), s.Attempt+3600)
}

type updateView struct {
	updateOptions
	Last      int64  `json:"last"`
	Next      int64  `json:"next"`
	Available string `json:"available"`
	Notes     string `json:"notes"`
	Phase     string `json:"phase"`
	Progress  int    `json:"progress"`
	Signed    bool   `json:"signed"`
	Route     string `json:"route,omitempty"`
}
type updateManager struct {
	sync.Mutex
	app      *Application
	client   release.Client
	dial     func(context.Context, string, string, string) (net.Conn, error)
	handoff  func(context.Context, release.Download) (bool, error)
	state    updateState
	found    release.Release
	file     string
	phase    string
	route    string
	progress int
	ctx      context.Context
	close    context.CancelFunc
	cancel   context.CancelFunc
}

// One release comes from a page capped at 12 MiB. Bound the local cache
// as well, since it is read synchronously before the first window opens.
const maxUpdateState = 16 << 20

func readUpdateState(path string) updateState {
	defaults := updateState{updateOptions: defaultUpdateOptions()}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxUpdateState {
		return defaults
	}
	f, err := os.Open(path)
	if err != nil {
		return defaults
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxUpdateState+1))
	var state updateState
	if err != nil || len(b) > maxUpdateState || json.Unmarshal(b, &state) != nil || !state.valid() {
		return defaults
	}
	return state
}

func newUpdateManager(a *Application) *updateManager {
	u := &updateManager{app: a, file: filepath.Join(a.cfg.UpdateDir, "updates.json"), client: release.Client{Repo: release.Repository, Key: release.PublicKey}, dial: ipc.DialUpdate}
	u.ctx, u.close = context.WithCancel(context.Background())
	u.handoff = func(ctx context.Context, file release.Download) (bool, error) {
		return a.confirmExit(func() error { return a.launchSetup(ctx, file) })
	}
	u.client.Staging = filepath.Join(a.cfg.UpdateDir, "Updates")
	u.state = readUpdateState(u.file)
	if u.state.Repository != u.client.Repo {
		u.state = updateState{updateOptions: u.state.updateOptions}
	}
	current, _ := release.Parse(model.Version)
	if u.state.Skipped != u.state.Latest.Tag && u.state.Latest.Eligible(current, u.state.Channel) {
		u.found = u.state.Latest
		u.phase = "available"
	}
	return u
}
func (u *updateManager) save() error {
	if e := os.MkdirAll(filepath.Dir(u.file), 0700); e != nil {
		return e
	}
	u.state.Repository = u.client.Repo
	b, e := json.Marshal(u.state)
	if e != nil {
		return e
	}
	if len(b) > maxUpdateState {
		return model.Problem("updateCacheLimit")
	}
	f, e := os.CreateTemp(filepath.Dir(u.file), "update-*.tmp")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(b)
	if err := f.Close(); err != nil {
		return err
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), u.file)
}
func (u *updateManager) view() updateView {
	u.Lock()
	defer u.Unlock()
	s := u.state
	_, keyErr := signing.ParsePublic(u.client.Key)
	return updateView{s.updateOptions, s.Last, s.next(), u.found.Version(), u.found.Notes, u.phase, u.progress, keyErr == nil, u.route}
}
func (u *updateManager) publish() {
	if u.app == nil {
		return
	}
	b, _ := json.Marshal(map[string]string{"available": u.view().Available})
	u.app.post(func() {
		u.app.updateEvent = b
		if u.app.main.ready {
			u.app.main.event("update", b)
		}
		if w := u.app.preferences; w != nil {
			w.event("update", b)
		}
	})
}
func (u *updateManager) busy() bool {
	return u.phase == "checking" || u.phase == "downloading" || u.phase == "launching"
}
func (u *updateManager) options(o updateOptions) error {
	defer u.publish()
	u.Lock()
	defer u.Unlock()
	if u.busy() || !o.valid() {
		return errCommand
	}
	old := u.state
	u.state.updateOptions = o
	if old.Channel != o.Channel {
		u.state = updateState{updateOptions: o}
	}
	if e := u.save(); e != nil {
		u.state = old
		return e
	}
	if old.Channel != o.Channel {
		u.found = release.Release{}
		u.phase = ""
	} else if u.phase == "vpnFailed" && (old.VPN != o.VPN || old.VPNProfile != o.VPNProfile) {
		u.phase = ""
	}
	return nil
}
func (u *updateManager) watch() {
	u.publish()
	// Setup may still have the installer open when it relaunches the
	// client. Retry cleanup after the installer has had time to exit.
	deferCleanup := true
	t := time.NewTimer(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-u.ctx.Done():
			return
		case <-t.C:
			if deferCleanup {
				deferCleanup = !u.cleanDownloads()
			}
			if u.client.Repo != "" {
				u.check(false)
			}
			t.Reset(time.Minute)
		}
	}
}

// Return false only when an in-flight operation prevented the cleanup pass.
func (u *updateManager) cleanDownloads() bool {
	u.Lock()
	defer u.Unlock()
	if u.busy() {
		return false
	}
	if u.client.Staging == "" {
		return true
	}
	base, e := os.OpenRoot(u.client.Staging)
	if e != nil {
		return true
	}
	defer base.Close()
	dirs, _ := fs.ReadDir(base.FS(), ".")
	for _, d := range dirs {
		if !d.IsDir() || !strings.HasPrefix(d.Name(), "Tungsten-update-") {
			continue
		}
		folder, e := base.OpenRoot(d.Name())
		if e != nil {
			continue
		}
		files, _ := fs.ReadDir(folder.FS(), ".")
		for _, f := range files {
			v := strings.TrimSuffix(strings.TrimPrefix(f.Name(), "Tungsten-"), "-windows-amd64-setup.exe")
			if _, err := release.Parse(v); err == nil && f.Type().IsRegular() && f.Name() == release.SetupName(v) {
				_ = folder.Remove(f.Name())
			}
		}
		folder.Close()
		_ = base.Remove(d.Name())
	}
	return true
}

var errUpdateVPN = errors.New("update tunnel unavailable")

// Ask the service once per operation, including a download from a cached
// release. Once a tunnel starts connecting we must not fall back to Windows
// if it vanishes while we wait.
func (u *updateManager) updateRoute(ctx context.Context, preferred string) (model.UpdateRoute, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	waiting := false
	for ctx.Err() == nil {
		data, err := u.app.cfg.Call(model.Request{Method: "updateRoute", ID: preferred})
		var route model.UpdateRoute
		if err != nil || json.Unmarshal(data, &route) != nil || ctx.Err() != nil {
			break
		}
		if route.Direct {
			if waiting || route.Waiting || route.Busy || route.ID != "" || route.Session != "" {
				break
			}
			return route, nil
		}
		if !route.Waiting && !route.Busy {
			if route.ID == "" || route.Session == "" {
				break
			}
			return route, nil
		}
		waiting = waiting || route.Waiting
		select {
		case <-ctx.Done():
		case <-time.After(500 * time.Millisecond):
		}
	}
	return model.UpdateRoute{}, errUpdateVPN
}

func (u *updateManager) requestClient(ctx context.Context, opts updateOptions) (release.Client, error) {
	client := u.client
	if !opts.VPN {
		return client, nil
	}
	route, err := u.updateRoute(ctx, opts.VPNProfile)
	if err != nil || route.Direct {
		return client, err
	}
	u.Lock()
	u.route = route.Name
	u.Unlock()
	u.publish()
	// TLS, redirects and signature verification stay in the desktop. A new
	// pool per operation keeps every GitHub request on this session, without
	// using a system proxy or resolving the destination on the host.
	transport := &http.Transport{
		TLSHandshakeTimeout: 10 * time.Second,
		DialContext: func(dialCtx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil || network != "tcp" || port != "443" || !release.UpdateHost(host) {
				return nil, release.ErrInvalid
			}
			// net/http can detach a pending dial from the request context.
			dialCtx, cancel := context.WithCancel(dialCtx)
			defer cancel()
			stop := context.AfterFunc(ctx, cancel)
			defer stop()
			conn, err := u.dial(dialCtx, route.ID, route.Session, host)
			if err != nil {
				return nil, errUpdateVPN
			}
			return conn, nil
		},
	}
	context.AfterFunc(ctx, transport.CloseIdleConnections)
	client.Transport = transport
	return client, nil
}

func updateFailure(err error) string {
	if errors.Is(err, errUpdateVPN) {
		return "vpnFailed"
	}
	return "failed"
}

func (u *updateManager) check(manual bool) {
	u.Lock()
	next := u.state.next()
	if u.busy() || !manual && (next == 0 || time.Now().Unix() < next) {
		u.Unlock()
		return
	}
	opts := u.state.updateOptions
	u.phase = "checking"
	u.progress = 0
	u.Unlock()
	u.publish()
	defer u.publish()
	ctx, cancel := context.WithCancel(u.ctx)
	defer cancel()
	client, e := u.requestClient(ctx, opts)
	var r release.Release
	if e == nil {
		r, e = client.Latest(ctx, model.Version, opts.Channel)
	}
	u.Lock()
	defer u.Unlock()
	u.route = ""
	// Closing the app mid-request is not a failed check. Don't delay the
	// next startup check or overwrite preferences after the window exits.
	if u.ctx.Err() != nil {
		return
	}
	u.state.Attempt = time.Now().Unix()
	u.phase = updateFailure(e)
	if e == nil {
		u.state.Latest = r
		u.state.Last = u.state.Attempt
		u.phase = "current"
		u.found = release.Release{}
		if r.Tag != "" {
			if !manual && u.state.Skipped == r.Tag {
				u.phase = "skipped"
			} else {
				u.found = r
				u.phase = "available"
				if !manual && u.state.Notify && u.state.Notified != r.Tag {
					u.state.Notified = r.Tag
					u.app.post(func() {
						if tr := u.app.tray; tr != nil {
							text := locales.Format(u.app.last.Settings.Language, "tray.update", r.Version())
							go tr.Notify(text)
						}
					})
				}
			}
		}
	}
	_ = u.save()
}
func (u *updateManager) skip() error {
	defer u.publish()
	u.Lock()
	defer u.Unlock()
	if u.busy() || u.found.Tag == "" {
		return errCommand
	}
	old := u.state.Skipped
	u.state.Skipped = u.found.Tag
	if e := u.save(); e != nil {
		u.state.Skipped = old
		return e
	}
	u.found = release.Release{}
	u.phase = "skipped"
	return nil
}
func (u *updateManager) open(hwnd uintptr) error {
	u.Lock()
	defer u.Unlock()
	if u.found.Tag == "" {
		return errCommand
	}
	return openPage(hwnd, u.client.Page(u.found.Tag))
}
func (u *updateManager) cancelDownload() {
	u.Lock()
	defer u.Unlock()
	if u.phase == "downloading" && u.cancel != nil {
		u.cancel()
	}
}
func (u *updateManager) download() error {
	u.Lock()
	if _, e := signing.ParsePublic(u.client.Key); e != nil || u.busy() || u.found.Tag == "" {
		u.Unlock()
		return errCommand
	}
	ctx, cancel := context.WithCancel(u.ctx)
	u.cancel = cancel
	u.phase = "downloading"
	u.progress = 0
	r := u.found
	opts := u.state.updateOptions
	u.Unlock()
	u.publish()
	defer u.publish()
	defer cancel()
	client, e := u.requestClient(ctx, opts)
	var file release.Download
	if e == nil {
		file, e = client.Download(ctx, r, func(percent int) { u.Lock(); u.progress = percent; u.Unlock() })
	}
	handedOff := false
	if file.Path != "" {
		// Once Setup has taken over, it can still need the original archive.
		// Its process waiter or the restarted client will clean up.
		defer func() {
			if !handedOff {
				_ = os.Remove(file.Path)
				_ = os.Remove(filepath.Dir(file.Path))
			}
		}()
	}
	u.Lock()
	u.cancel = nil
	u.route = ""
	if ctx.Err() != nil {
		u.phase = "available"
		u.Unlock()
		return nil
	}
	if e != nil {
		u.phase = updateFailure(e)
		if errors.Is(e, release.ErrInvalid) {
			u.phase = "untrusted"
		}
		u.Unlock()
		return nil
	}
	u.phase = "launching"
	u.Unlock()
	u.publish()
	ok, e := u.handoff(ctx, file)
	u.Lock()
	defer u.Unlock()
	if e != nil || !ok {
		u.phase = "available"
		return e
	}
	handedOff = true
	return nil
}
