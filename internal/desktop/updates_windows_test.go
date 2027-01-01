package desktop

import (
	"context"
	"crypto/mldsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"tungsten/internal/instance"
	"tungsten/internal/model"
	"tungsten/internal/release"
	"tungsten/internal/signing"
)

type mockRelease func(*http.Request) (*http.Response, error)

func (m mockRelease) RoundTrip(req *http.Request) (*http.Response, error) { return m(req) }

func testVPNUpdater(t *testing.T) *updateManager {
	t.Helper()
	a := &Application{cfg: Config{UpdateDir: t.TempDir()}, done: make(chan struct{})}
	close(a.done)
	u := newUpdateManager(a)
	t.Cleanup(u.close)
	u.state.VPN = true
	u.client.Transport = mockRelease(func(*http.Request) (*http.Response, error) {
		t.Error("attempted direct request")
		return nil, net.ErrClosed
	})
	return u
}

func TestUpdateVPNOptionsAndRouting(t *testing.T) {
	u := testVPNUpdater(t)
	var p params
	if err := json.Unmarshal([]byte(`{"channel":"stable","interval":"daily","notify":true,"vpn":true,"vpnProfile":"two"}`), &p); err != nil {
		t.Fatal(err)
	}
	u.app.updates = u
	p.Method = "updateOptions"
	w := window{app: u.app, kind: "settings"}
	if _, err := w.maintenance(p); err != nil {
		t.Fatal(err)
	}
	reopened := newUpdateManager(u.app)
	defer reopened.close()
	if v := reopened.view(); !v.VPN || v.VPNProfile != "two" {
		t.Fatal("lost update options", v)
	}
	u.app.cfg.Call = func(req model.Request) (json.RawMessage, error) {
		if req.Method != "updateRoute" || req.ID != "two" {
			t.Fatal(req.Method, req.ID)
		}
		return json.Marshal(model.UpdateRoute{ID: req.ID, Session: "live", Name: "Example"})
	}
	dials := make(chan string, 3)
	u.dial = func(_ context.Context, id, token, host string) (net.Conn, error) {
		if id != "two" || token != "live" || u.view().Route != "Example" {
			t.Error("wrong route")
		}
		dials <- host
		return nil, net.ErrClosed
	}
	u.check(false)
	u.check(true)
	if len(dials) != 2 || <-dials != "api.github.com" || <-dials != "api.github.com" || u.view().Phase != "vpnFailed" {
		t.Fatal("automatic/manual check routing")
	}
	u.client.Key = base64.StdEncoding.EncodeToString(make([]byte, mldsa.MLDSA87PublicKeySize))
	u.found = release.Release{Tag: "v1.2.3"}
	if err := u.download(); err != nil || len(dials) != 1 || <-dials != "github.com" || u.view().Phase != "vpnFailed" {
		t.Fatal("cached download did not use the VPN", err)
	}
	if u.view().Route != "" || u.view().Available != "1.2.3" {
		t.Fatal("lost cached release after failure")
	}
}

func TestUpdateVPNRequiresExplicitDirectRoute(t *testing.T) {
	for _, tc := range []struct {
		name    string
		replies []string
		direct  bool
	}{
		{"offline", []string{`{"direct":true}`}, true},
		{"busy", []string{`{"busy":true}`, `{"direct":true}`}, true},
		{"disconnect", []string{`{"waiting":true}`, `{"direct":true}`}, false},
		{"malformed", []string{`{}`}, false},
		{"service unavailable", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := testVPNUpdater(t)
			u.app.cfg.Call = func(model.Request) (json.RawMessage, error) {
				if len(tc.replies) == 0 {
					return nil, net.ErrClosed
				}
				r := tc.replies[0]
				tc.replies = tc.replies[1:]
				return json.RawMessage(r), nil
			}
			direct := false
			u.client.Transport = mockRelease(func(*http.Request) (*http.Response, error) {
				direct = true
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("[]"))}, nil
			})
			u.check(true)
			if direct != tc.direct || (u.view().Phase == "current") != tc.direct {
				t.Fatal("unexpected route", u.view().Phase)
			}
		})
	}
}

// Use a synthetic HTTPS endpoint for the GitHub hosts, including the asset
// redirect. The returned bytes are verified and never executed.
func TestVPNDownloadUsesOneSessionAcrossRedirects(t *testing.T) {
	u := testVPNUpdater(t)
	key, err := mldsa.GenerateKey(mldsa.MLDSA87())
	if err != nil {
		t.Fatal(err)
	}
	u.client.Key = signing.Public(key)
	content := "synthetic installer"
	hash := sha256.Sum256([]byte(content))
	name := release.SetupName("1.2.3")
	doc, _ := json.Marshal(release.Manifest{Repository: u.client.Repo, Version: "1.2.3", File: name, Size: int64(len(content)), SHA256: hex.EncodeToString(hash[:])})
	sig, err := signing.Manifest.Sign(key, doc)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch filepath.Base(r.URL.Path) {
		case "update.json":
			w.Write(doc)
		case release.SignatureFile:
			w.Write(sig)
		case name:
			http.Redirect(w, r, "https://release-assets.githubusercontent.com/asset", http.StatusFound)
		case "asset":
			io.WriteString(w, content)
		default:
			t.Error("unexpected asset")
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	u.app.cfg.Call = func(model.Request) (json.RawMessage, error) {
		return json.Marshal(model.UpdateRoute{ID: "one", Session: "current", Name: "Test"})
	}
	var hosts sync.Map
	u.dial = func(ctx context.Context, id, token, host string) (net.Conn, error) {
		if id != "one" || token != "current" {
			return nil, errors.New("changed route")
		}
		hosts.Store(host, true)
		return (&net.Dialer{}).DialContext(ctx, "tcp", server.Listener.Addr().String())
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client, err := u.requestClient(ctx, u.state.updateOptions)
	if err != nil {
		t.Fatal(err)
	}
	tr := client.Transport.(*http.Transport)
	if tr.Proxy != nil {
		t.Fatal("system proxy enabled")
	}
	tr.TLSClientConfig = server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	tr.TLSClientConfig.ServerName = "example.com"
	file, err := client.Download(ctx, release.Release{Tag: "v1.2.3"}, func(int) {})
	if err != nil {
		t.Fatal(err)
	}
	if file.Digest != hex.EncodeToString(hash[:]) {
		t.Fatal("bad download")
	}
	for _, host := range []string{"github.com", "release-assets.githubusercontent.com"} {
		if _, ok := hosts.Load(host); !ok {
			t.Fatal("missing tunneled host", host)
		}
	}
}

func TestUpdateCacheReadLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "updates.json")
	b := []byte(`{"channel":"beta","interval":"never","notify":false}`)
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	if s := readUpdateState(path); s.Channel != "beta" || s.Interval != "never" {
		t.Fatal("valid update preferences were lost")
	}
	// Whitespace keeps the entire file valid JSON. A reader that simply
	// truncates or accepts only the first JSON object would miss the limit.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	chunk := strings.Repeat(" ", 64<<10)
	for range maxUpdateState / len(chunk) {
		if _, err := f.WriteString(chunk); err != nil {
			f.Close()
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if s := readUpdateState(path); s.updateOptions != defaultUpdateOptions() {
		t.Fatal("oversized update metadata was used")
	}
}

func TestShutdownDoesNotRecordFailedUpdateCheck(t *testing.T) {
	a := &Application{cfg: Config{UpdateDir: t.TempDir()}, done: make(chan struct{})}
	close(a.done)
	u := newUpdateManager(a)
	defer u.close()
	u.client.Transport = mockRelease(func(req *http.Request) (*http.Response, error) {
		u.close()
		return nil, req.Context().Err()
	})
	u.check(true)
	if u.ctx.Err() == nil || u.state.Attempt != 0 || u.state.Last != 0 {
		t.Fatal("shutdown changed the next check time")
	}
	if _, err := os.Stat(u.file); !os.IsNotExist(err) {
		t.Fatal("shutdown overwrote update preferences")
	}
}

func TestDesktopUpdates(t *testing.T) {
	a := &Application{cfg: Config{UpdateDir: t.TempDir()}, done: make(chan struct{})}
	close(a.done)
	u := newUpdateManager(a)
	defer u.close()
	interval := "daily"
	if instance.Dev {
		interval = "never"
	}
	if s := u.view(); s.Channel != "stable" || s.Interval != interval || !s.Notify {
		t.Fatal(s)
	}
	if e := u.options(updateOptions{Channel: "invalid", Interval: "daily", Notify: true}); e == nil {
		t.Fatal("invalid options accepted")
	}
	if e := u.options(updateOptions{Channel: "beta", Interval: "never"}); e != nil {
		t.Fatal(e)
	}
	requests := 0
	u.client = release.Client{Repo: release.Repository, Transport: mockRelease(func(req *http.Request) (*http.Response, error) {
		requests++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`[{"tag_name":"v42.0.0-beta.3","prerelease":true}]`))}, nil
	})}
	u.check(false)
	if requests != 0 {
		t.Fatal("disabled check")
	}
	u.check(true)
	if v := u.view(); v.Available != "42.0.0-beta.3" || v.Last == 0 || v.Next != 0 {
		t.Fatal(v)
	}
	cached := newUpdateManager(a)
	defer cached.close()
	if cached.view().Available != "42.0.0-beta.3" {
		t.Fatal("lost available release on restart")
	}
	if e := u.skip(); e != nil {
		t.Fatal(e)
	}
	second := newUpdateManager(a)
	defer second.close()
	if second.state.Skipped != "v42.0.0-beta.3" || second.view().Notify || second.view().Channel != "beta" {
		t.Fatal("lost preference")
	}
	second.client = u.client
	second.state.Interval = "weekly"
	second.state.Last = 0
	second.state.Attempt = 0
	second.check(false)
	if second.view().Available != "" || second.view().Phase != "skipped" {
		t.Fatal("skip ignored")
	}
	second.check(false)
	if requests != 2 {
		t.Fatal("schedule ignored")
	}
	second.check(true)
	if second.view().Available == "" {
		t.Fatal("manual request cannot see skipped version")
	}
	if e := second.options(updateOptions{Channel: "stable", Interval: "monthly"}); e != nil {
		t.Fatal(e)
	}
	if second.view().Available != "" || second.state.Skipped != "" {
		t.Fatal("stale channel")
	}
	second.check(true)
	v := second.view()
	if v.Available != "" || v.Phase != "current" || v.Next-v.Last != int64(30*24*time.Hour/time.Second) {
		t.Fatal(v)
	}
}
func TestMaintenanceAccess(t *testing.T) {
	w := &window{app: &Application{}, kind: "main"}
	for _, method := range []string{"manageService", "installUpdate", "updateOptions", "openRelease", "skipUpdate", "cancelUpdate"} {
		if _, e := w.perform(params{Request: model.Request{Method: method}}, nil); e == nil {
			t.Fatal("permitted main window", method)
		}
	}
}

func TestDownloadCleanup(t *testing.T) {
	u := newUpdateManager(&Application{cfg: Config{UpdateDir: t.TempDir()}})
	defer u.close()
	d := filepath.Join(u.client.Staging, "Tungsten-update-5555")
	if e := os.MkdirAll(d, 0700); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(d, release.SetupName("0.3.0-beta.2"))
	other := filepath.Join(d, "other.exe")
	for _, name := range []string{path, other} {
		if e := os.WriteFile(name, []byte("synthetic"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	u.phase = "downloading"
	if u.cleanDownloads() {
		t.Fatal("a busy client discarded its cleanup request")
	}
	if _, e := os.Stat(path); e != nil {
		t.Fatal(e)
	}
	u.phase = ""
	if !u.cleanDownloads() {
		t.Fatal("cleanup did not finish")
	}
	if _, e := os.Stat(path); !os.IsNotExist(e) {
		t.Fatal("installer retained")
	}
	if _, e := os.Stat(other); e != nil {
		t.Fatal("other file removed")
	}
}
