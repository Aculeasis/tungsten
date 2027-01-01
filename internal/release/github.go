package release

import (
	"context"
	"crypto/mldsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// URLs are derived exclusively from the built-in repository and parsed tag.
// Release notes are plain text. No URLs or commands come from the web view.
type Release struct {
	Tag        string `json:"tag_name"`
	Notes      string `json:"body"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
}

func (r Release) Version() string { return strings.TrimPrefix(r.Tag, "v") }

// Eligible also validates locally cached metadata before it can form a URL.
func (r Release) Eligible(current Version, channel string) bool {
	v, e := Parse(r.Version())
	return e == nil && r.Tag == "v"+r.Version() && !r.Draft && v.Beta() == r.Prerelease &&
		(channel == "beta" || channel == "stable" && !v.Beta()) && v.Newer(current)
}

type Client struct {
	Repo, Key string
	Transport http.RoundTripper
	Staging   string
}

func (c Client) Page(tag string) string {
	return "https://github.com/" + c.Repo + "/releases/tag/" + tag
}
func (c Client) asset(tag, name string) string {
	return "https://github.com/" + c.Repo + "/releases/download/" + tag + "/" + name
}

// UpdateHost is the shared allowlist for HTTPS redirects and VPN dials.
func UpdateHost(host string) bool {
	switch host {
	case "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com", "api.github.com":
		return true
	}
	return false
}

func (c Client) get(ctx context.Context, url string, limit int64, w io.Writer) error {
	req, e := http.NewRequestWithContext(ctx, "GET", url, nil)
	if e != nil {
		return e
	}
	req.Header.Set("User-Agent", "Tungsten-Updater")
	if req.URL.Host == "api.github.com" {
		req.Header.Set("Accept", "application/vnd.github+json")
	}
	client := http.Client{Transport: c.Transport, Timeout: 10 * time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 || r.URL.Scheme != "https" || r.URL.User != nil || !UpdateHost(r.URL.Host) {
			return ErrInvalid
		}
		return nil
	}}
	resp, e := client.Do(req)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > limit {
		return ErrInvalid
	}
	n, e := io.Copy(w, io.LimitReader(resp.Body, limit+1))
	if n > limit {
		return ErrInvalid
	}
	return e
}
func (c Client) read(ctx context.Context, url string, size int64) ([]byte, error) {
	var b strings.Builder
	e := c.get(ctx, url, size, &b)
	return []byte(b.String()), e
}
func (c Client) Latest(ctx context.Context, current, channel string) (Release, error) {
	best, e := Parse(current)
	if e != nil || !ValidRepo(c.Repo) || (channel != "stable" && channel != "beta") {
		return Release{}, ErrInvalid
	}
	var found Release
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	for page := 1; page <= 10; page++ {
		data, e := c.read(ctx, fmt.Sprintf("https://api.github.com/repos/%s/releases?per_page=100&page=%d", c.Repo, page), 12<<20)
		if e != nil {
			return Release{}, e
		}
		var entries []Release
		if json.Unmarshal(data, &entries) != nil || entries == nil || len(entries) > 100 {
			return Release{}, ErrInvalid
		}
		for _, r := range entries {
			if !r.Eligible(best, channel) {
				continue
			}
			best, _ = Parse(r.Version())
			found = r
		}
		if len(entries) < 100 {
			break
		}
	}
	return found, nil
}

type progressWriter func(int)

func (p progressWriter) Write(b []byte) (int, error) { p(len(b)); return len(b), nil }

type Download struct{ Path, Digest string }

// The v0.3.0 signature is a separate release asset. Never fall back to it.
const SignatureFile = "update.json.mldsa87"

// Download verifies the signed manifest before requesting executable bytes.
// The caller owns the returned private temporary directory.
func (c Client) Download(ctx context.Context, r Release, progress func(int)) (Download, error) {
	v, e := Parse(r.Version())
	if e != nil || r.Tag != "v"+r.Version() || r.Prerelease != v.Beta() || !ValidRepo(c.Repo) {
		return Download{}, ErrInvalid
	}
	b, e := c.read(ctx, c.asset(r.Tag, "update.json"), 4096)
	if e != nil {
		return Download{}, e
	}
	sig, e := c.read(ctx, c.asset(r.Tag, SignatureFile), mldsa.MLDSA87SignatureSize)
	if e != nil {
		return Download{}, e
	}
	m, e := Verify(b, sig, c.Repo, r.Version(), c.Key)
	if e != nil {
		return Download{}, e
	}
	if c.Staging != "" {
		if e = os.MkdirAll(c.Staging, 0700); e != nil {
			return Download{}, e
		}
	}
	dir, e := os.MkdirTemp(c.Staging, "Tungsten-update-")
	if e != nil {
		return Download{}, e
	}
	name := filepath.Join(dir, m.File)
	ok := false
	defer func() {
		if !ok {
			os.Remove(name)
			os.Remove(dir)
		}
	}()
	f, e := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return Download{}, e
	}
	h := sha256.New()
	var total int64
	p := progressWriter(func(n int) { total += int64(n); progress(int(total * 100 / m.Size)) })
	e = c.get(ctx, c.asset(r.Tag, m.File), m.Size, io.MultiWriter(f, h, p))
	closeErr := f.Close()
	if e != nil {
		return Download{}, e
	}
	if closeErr != nil {
		return Download{}, closeErr
	}
	if total != m.Size || hex.EncodeToString(h.Sum(nil)) != m.SHA256 {
		return Download{}, ErrInvalid
	}
	if ctx.Err() != nil {
		return Download{}, ctx.Err()
	}
	ok = true
	return Download{Path: name, Digest: m.SHA256}, nil
}
