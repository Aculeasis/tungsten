package release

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

	"tungsten/internal/signing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (rt roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return rt(req) }
func response(body string) *http.Response {
	return &http.Response{StatusCode: 200, ContentLength: int64(len(body)), Body: io.NopCloser(strings.NewReader(body))}
}

const repo = "example/tungsten"

func TestOrdering(t *testing.T) {
	versions := []string{"0.1.0", "0.1.1-beta", "0.1.1-beta.0", "0.1.1-beta.2", "0.1.1-beta.10", "0.1.1", "0.10.0-beta.1", "1.0.0"}
	var last Version
	for _, s := range versions {
		v, e := Parse(s)
		if e != nil || !v.Newer(last) || last.Newer(v) || v.Newer(v) {
			t.Fatal(s)
		}
		last = v
	}
	for _, s := range []string{"1", "1.0.1-beta.01", "01.2.3", "1.2.3-rc", "1.2.3.4", "1.0.0-beta.", "1.0.0-beta.65534", "65536.0.0", "1.0.0/..", "1.2.3\n"} {
		if _, e := Parse(s); e == nil {
			t.Error(s)
		}
	}
}
func TestChannelAndPagination(t *testing.T) {
	page := make([]Release, 100)
	page[0] = Release{Tag: "v10.0.0", Draft: true}
	page[1] = Release{Tag: "v9.0.0", Prerelease: true}
	page[2] = Release{Tag: "v8.0.0-beta"}
	page[3] = Release{Tag: "v1.1.0-beta.10", Prerelease: true}
	page[4] = Release{Tag: "v1.1.0-beta.2", Prerelease: true}
	page[5] = Release{Tag: "v0.9.9"}
	page[6] = Release{Tag: "v2.0.0-rc", Prerelease: true}
	pages, _ := json.Marshal(page)
	c := Client{Repo: repo, Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.github.com" || req.URL.Path != "/repos/"+repo+"/releases" {
			t.Fatal(req.URL)
		}
		switch req.URL.Query().Get("page") {
		case "1":
			return response(string(pages)), nil
		case "2":
			return response(`[{"tag_name":"v1.0.0","body":"<test>"}]`), nil
		}
		t.Fatal("unexpected page")
		return nil, nil
	})}
	for _, tc := range []struct{ current, channel, want string }{
		{"0.9.0", "stable", "v1.0.0"}, {"1.0.0-beta.5", "stable", "v1.0.0"},
		{"1.0.0", "beta", "v1.1.0-beta.10"}, {"1.1.0-beta.2", "stable", ""}, {"1.1.0", "beta", ""},
	} {
		r, e := c.Latest(t.Context(), tc.current, tc.channel)
		if e != nil || r.Tag != tc.want {
			t.Fatal(tc, r, e)
		}
	}
}
func TestDownload(t *testing.T) {
	key, err := mldsa.GenerateKey(mldsa.MLDSA87())
	if err != nil {
		t.Fatal(err)
	}
	fixture := "synthetic binary fixture"
	digest := sha256.Sum256([]byte(fixture))
	m := Manifest{Version: "1.2.3", File: SetupName("1.2.3"), Size: int64(len(fixture)), SHA256: hex.EncodeToString(digest[:]), Repository: repo}
	for _, tc := range []string{"ok", "bad signature", "wrong key", "missing signature", "long signature", "wrong version", "bad hash", "too long", "oversize", "path", "repository", "cancel", "redirect"} {
		t.Run(tc, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("TMP", tmp)
			t.Setenv("TEMP", tmp)
			t.Setenv("TMPDIR", tmp)
			content := fixture
			doc := m
			switch tc {
			case "wrong version":
				doc.Version = "0.9.0"
			case "bad hash":
				content = strings.ToUpper(content)
			case "too long":
				content += "!"
			case "oversize":
				doc.Size = MaxInstaller + 1
			case "path":
				doc.File = "../bad.exe"
			case "repository":
				doc.Repository = "example/unknown"
			}
			b, _ := json.Marshal(doc)
			sig, err := signing.Manifest.Sign(key, b)
			if err != nil {
				t.Fatal(err)
			}
			if tc == "bad signature" {
				sig[0] ^= 1
			}
			if tc == "long signature" {
				sig = append(sig, 0)
			}
			k := key
			if tc == "wrong key" {
				k, err = mldsa.GenerateKey(mldsa.MLDSA87())
				if err != nil {
					t.Fatal(err)
				}
			}
			requested := false
			c := Client{Repo: repo, Key: signing.Public(k), Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
				if req.URL.Scheme != "https" || req.URL.Host != "github.com" {
					t.Fatal("unexpected request")
				}
				switch filepath.Base(req.URL.Path) {
				case "update.json":
					if tc == "redirect" {
						r := response("")
						r.StatusCode = 302
						r.Header = http.Header{"Location": []string{"https://example.invalid"}}
						return r, nil
					}
					return response(string(b)), nil
				case "update.json.mldsa87":
					if tc == "missing signature" {
						return &http.Response{StatusCode: 404, Body: http.NoBody}, nil
					}
					return response(string(sig)), nil
				case m.File:
					requested = true
					return response(content), nil
				}
				t.Fatalf("unrecognized asset")
				return nil, nil
			})}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var percent int
			got, e := c.Download(ctx, Release{Tag: "v1.2.3"}, func(n int) {
				percent = n
				if tc == "cancel" {
					cancel()
				}
			})
			if tc == "ok" {
				if e != nil {
					t.Fatal(e)
				}
				data, e := os.ReadFile(got.Path)
				if e != nil || string(data) != fixture || got.Digest != m.SHA256 || percent != 100 {
					t.Fatal("wrong download")
				}
				return
			}
			if e == nil || got.Path != "" {
				t.Fatal("accepted invalid download")
			}
			if tc == "cancel" && !errors.Is(e, context.Canceled) {
				t.Fatal(e)
			}
			if requested && tc != "cancel" && tc != "too long" && tc != "bad hash" {
				t.Fatal("fetched installer before verification")
			}
			if files, _ := os.ReadDir(tmp); len(files) > 0 {
				t.Fatal("temporary download leaked")
			}
		})
	}
}
