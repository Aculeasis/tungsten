// Package release defines the signed update format shared by the publisher
// and the Windows client. Only the two supported release channels are valid.
package release

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
)

var (
	Repository = "Aculeasis/tungsten" // overridden for tagged builds, including forks
	PublicKey  string                 // base64 Ed25519 key, never fetched from the release
	versionRE  = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-beta(?:\.(0|[1-9][0-9]*))?)?$`)
	repoRE     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]*/[a-zA-Z0-9_-][a-zA-Z0-9_.-]*$`)
	ErrInvalid = errors.New("invalid or untrusted release")
)

type Version [4]int

func Parse(s string) (Version, error) {
	var v Version
	m := versionRE.FindStringSubmatch(s)
	if m == nil {
		return v, ErrInvalid
	}
	for i := 0; i < 3; i++ {
		n, e := strconv.ParseUint(m[i+1], 10, 16)
		if e != nil {
			return v, ErrInvalid
		}
		v[i] = int(n)
	}
	// Reserve the highest component for stable and zero for bare -beta.
	v[3] = 65535
	if m[4] != "" {
		v[3] = 0
	}
	if m[5] != "" {
		n, e := strconv.ParseUint(m[5], 10, 16)
		if e != nil || n >= 65534 {
			return v, ErrInvalid
		}
		v[3] = int(n) + 1
	}
	return v, nil
}
func (v Version) Newer(than Version) bool {
	for i, n := range v {
		if n != than[i] {
			return n > than[i]
		}
	}
	return false
}
func (v Version) Beta() bool  { return v[3] != 65535 }
func ValidRepo(s string) bool { return repoRE.MatchString(s) }
func Key(s string) (ed25519.PublicKey, error) {
	b, e := base64.StdEncoding.Strict().DecodeString(s)
	if e != nil || len(b) != ed25519.PublicKeySize {
		return nil, ErrInvalid
	}
	return b, nil
}

const MaxInstaller = 512 << 20

type Manifest struct {
	Version    string `json:"version"`
	Repository string `json:"repository"`
	File       string `json:"file"`
	Size       int64  `json:"size"`
	SHA256     string `json:"sha256"`
}

func SetupName(v string) string { return "Tungsten-" + v + "-windows-amd64-setup.exe" }
func (m Manifest) Valid(repo, v string) bool {
	_, e := Parse(v)
	h, err := hex.DecodeString(m.SHA256)
	return e == nil && ValidRepo(repo) && strings.EqualFold(repo, m.Repository) && v == m.Version && m.File == SetupName(v) && m.Size > 0 && m.Size <= MaxInstaller && err == nil && len(h) == sha256.Size && m.SHA256 == strings.ToLower(m.SHA256)
}
func Verify(b, signature []byte, repo, v, key string) (Manifest, error) {
	var m Manifest
	k, err := Key(key)
	if err != nil || !ed25519.Verify(k, b, signature) || json.Unmarshal(b, &m) != nil || !m.Valid(repo, v) {
		return Manifest{}, ErrInvalid
	}
	return m, nil
}
