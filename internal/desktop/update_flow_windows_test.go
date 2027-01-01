package desktop

import (
	"context"
	"crypto/mldsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tungsten/internal/release"
	"tungsten/internal/signing"
)

const flowVersion = "65535.0.0"
const flowRepo = "example/tungsten"
const flowContent = "synthetic installer"

type updateFlow struct {
	manager  *updateManager
	digest   string
	requests []string
	reading  chan struct{}
}

func newUpdateFlow(t *testing.T, mode string) *updateFlow {
	t.Helper()
	key, err := mldsa.GenerateKey(mldsa.MLDSA87())
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(flowContent))
	digest := hex.EncodeToString(hash[:])
	name := release.SetupName(flowVersion)
	doc, err := json.Marshal(release.Manifest{
		Repository: flowRepo, Version: flowVersion, File: name,
		Size: int64(len(flowContent)), SHA256: digest,
	})
	if err != nil {
		t.Fatal(err)
	}
	signature, err := signing.Manifest.Sign(key, doc)
	if err != nil {
		t.Fatal(err)
	}
	if mode == "signature" {
		signature[0] ^= 1
	}
	a := &Application{cfg: Config{UpdateDir: t.TempDir()}, done: make(chan struct{})}
	close(a.done)
	u := newUpdateManager(a)
	t.Cleanup(u.close)
	u.client.Repo = flowRepo
	u.client.Key = signing.Public(key)
	f := &updateFlow{manager: u, digest: digest, reading: make(chan struct{})}
	u.handoff = func(context.Context, release.Download) (bool, error) {
		t.Error("unexpected handoff")
		return false, errors.New("unexpected handoff")
	}
	// All requests are answered in memory. An unexpected destination is rejected.
	u.client.Transport = mockRelease(func(req *http.Request) (*http.Response, error) {
		if req.URL.Scheme != "https" || (req.URL.Host != "github.com" && req.URL.Host != "api.github.com") {
			t.Errorf("unexpected destination %s", req.URL.Host)
			return nil, context.Canceled
		}
		f.requests = append(f.requests, req.URL.Path)
		var body io.ReadCloser
		switch {
		case req.URL.Host == "api.github.com" && strings.HasSuffix(req.URL.Path, "/releases"):
			body = io.NopCloser(strings.NewReader(`[{"tag_name":"v65535.0.0","body":"synthetic notes"}]`))
		case strings.HasSuffix(req.URL.Path, "/update.json"):
			body = io.NopCloser(strings.NewReader(string(doc)))
		case strings.HasSuffix(req.URL.Path, "/"+release.SignatureFile):
			body = io.NopCloser(strings.NewReader(string(signature)))
		case strings.HasSuffix(req.URL.Path, "/"+name):
			switch mode {
			case "cancel":
				body = &interruptedInstaller{ctx: req.Context(), reading: f.reading}
			case "digest":
				body = io.NopCloser(strings.NewReader(strings.ToUpper(flowContent)))
			default:
				body = io.NopCloser(strings.NewReader(flowContent))
			}
		default:
			t.Errorf("unexpected request %s", req.URL.Path)
			return nil, context.Canceled
		}
		return &http.Response{StatusCode: http.StatusOK, Body: body}, nil
	})
	return f
}

type interruptedInstaller struct {
	ctx     context.Context
	reading chan struct{}
	sent    bool
}

func (r *interruptedInstaller) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true
		return copy(p, "partial"), nil
	}
	close(r.reading)
	<-r.ctx.Done()
	return 0, r.ctx.Err()
}

func (*interruptedInstaller) Close() error { return nil }

func TestUpdateFlow(t *testing.T) {
	setupErr := errors.New("synthetic setup failure")
	for _, tc := range []struct {
		name     string
		mode     string
		accept   bool
		err      error
		phase    string
		handoff  bool
		requests int
	}{
		{"accepted", "", true, nil, "launching", true, 4},
		{"declined", "", false, nil, "available", true, 4},
		{"setup failed", "", false, setupErr, "available", true, 4},
		{"bad signature", "signature", false, nil, "untrusted", false, 3},
		{"bad digest", "digest", false, nil, "untrusted", false, 4},
		{"cancelled", "cancel", false, nil, "available", false, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUpdateFlow(t, tc.mode)
			u := f.manager
			calls := 0
			var path string
			if tc.handoff {
				u.handoff = func(_ context.Context, file release.Download) (bool, error) {
					calls++
					path = file.Path
					if v := u.view(); v.Phase != "launching" || v.Progress != 100 {
						t.Errorf("handoff state: %+v", v)
					}
					b, err := os.ReadFile(path)
					if err != nil || string(b) != flowContent || file.Digest != f.digest || filepath.Base(path) != release.SetupName(flowVersion) {
						t.Errorf("invalid handoff: %+v, %v", file, err)
					}
					return tc.accept, tc.err
				}
			}
			u.check(true)
			if v := u.view(); v.Phase != "available" || v.Available != flowVersion || v.Notes != "synthetic notes" {
				t.Fatalf("check: %+v", v)
			}
			var err error
			if tc.mode == "cancel" {
				done := make(chan error, 1)
				go func() { done <- u.download() }()
				select {
				case <-f.reading:
				case <-time.After(5 * time.Second):
					t.Fatal("download did not reach installer")
				}
				if v := u.view(); v.Phase != "downloading" || v.Progress <= 0 || v.Progress >= 100 {
					t.Errorf("partial progress: %+v", v)
				}
				u.cancelDownload()
				select {
				case err = <-done:
				case <-time.After(5 * time.Second):
					t.Fatal("download did not stop")
				}
			} else {
				err = u.download()
			}
			if !errors.Is(err, tc.err) {
				t.Fatalf("download error: %v, want %v", err, tc.err)
			}
			if (calls == 1) != tc.handoff || len(f.requests) != tc.requests {
				t.Fatalf("handoff calls %d, requests %v", calls, f.requests)
			}
			if v := u.view(); v.Phase != tc.phase || v.Available != flowVersion {
				t.Fatalf("final state: %+v", v)
			}
			if tc.accept {
				if _, err := os.Stat(path); err != nil {
					t.Fatalf("handoff file missing: %v", err)
				}
			} else if files, err := os.ReadDir(u.client.Staging); err != nil {
				if !os.IsNotExist(err) || tc.mode != "signature" {
					t.Fatalf("staging: %v", err)
				}
			} else if len(files) != 0 {
				t.Fatalf("staging not cleaned: %v", files)
			}
		})
	}
}
