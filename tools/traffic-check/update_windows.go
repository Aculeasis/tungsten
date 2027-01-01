//go:build windows && amd64

package main

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"tungsten/internal/model"
	"tungsten/internal/release"
	"tungsten/internal/signing"
)

// Each peer has an independent trust root and signing key. A cross-profile
// dial cannot pass the handshake even if the request itself looks correct.
type mockRelease struct {
	server    *tls.Config
	roots     *x509.CertPool
	key       string
	responses map[string][]byte
}

const probeRepo = "test/tungsten"
const assetHost = "release-assets.githubusercontent.com"

func newMockRelease() (*mockRelease, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		DNSNames:     []string{"api.github.com", "github.com", assetHost, "localhost"},
		NotBefore:    now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &priv.PublicKey, priv)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	key, err := mldsa.GenerateKey(mldsa.MLDSA87())
	if err != nil {
		return nil, err
	}
	// Never use a runnable file as the test payload.
	content := make([]byte, 128<<10)
	rand.Read(content)
	copy(content, "Synthetic update")
	file := release.SetupName(model.Version)
	manifest, err := json.Marshal(release.Manifest{Repository: probeRepo, Version: model.Version, File: file, Size: int64(len(content)), SHA256: fmt.Sprintf("%x", sha256.Sum256(content))})
	if err != nil {
		return nil, err
	}
	base := "github.com/" + probeRepo + "/releases/download/v" + model.Version + "/"
	v, err := release.Parse(model.Version)
	if err != nil {
		return nil, err
	}
	page, err := json.Marshal([]release.Release{{Tag: "v" + model.Version, Prerelease: v.Beta()}})
	if err != nil {
		return nil, err
	}
	sig, err := signing.Manifest.Sign(key, manifest)
	if err != nil {
		return nil, err
	}
	return &mockRelease{
		server: &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: priv}}},
		roots:  roots, key: signing.Public(key),
		responses: map[string][]byte{
			"api.github.com/repos/" + probeRepo + "/releases?per_page=100&page=1": page,
			base + "update.json":         manifest,
			base + release.SignatureFile: sig,
			base + file:                  nil, // exercise the real redirect policy
			assetHost + "/fixture":       content,
		},
	}, nil
}

// serve handles one already-tunnelled connection. There is no system
// listener, DNS lookup, or change to the Windows trust store.
func (m *mockRelease) serve(c net.Conn) {
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	s := tls.Server(c, m.server)
	defer s.Close()
	r, err := http.ReadRequest(bufio.NewReader(s))
	if err != nil {
		return
	}
	defer r.Body.Close()
	body, ok := m.responses[r.Host+r.RequestURI]
	if !ok || r.Method != "GET" || r.Host != s.ConnectionState().ServerName {
		return
	}
	if body == nil {
		fmt.Fprintf(s, "HTTP/1.1 302 Found\r\nConnection: close\r\nLocation: https://%s/fixture\r\nContent-Length: 0\r\n\r\n", assetHost)
		return
	}
	fmt.Fprintf(s, "HTTP/1.1 200 OK\r\nConnection: close\r\nContent-Length: %d\r\n\r\n", len(body))
	_, _ = s.Write(body)
}

type updateDial func(context.Context, string) (net.Conn, error)

func (m *mockRelease) check(ctx context.Context, dial updateDial) error {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: m.roots},
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil || network != "tcp" || port != "443" || !release.UpdateHost(host) {
				return nil, release.ErrInvalid
			}
			return dial(ctx, host)
		},
	}
	defer transport.CloseIdleConnections()
	client := release.Client{Repo: probeRepo, Key: m.key, Transport: transport}
	latest, err := client.Latest(ctx, "0.0.0", "beta")
	if err != nil {
		return fmt.Errorf("check: %w", err)
	}
	if latest.Version() != model.Version {
		return errors.New("wrong mock release")
	}
	progress := 0
	d, err := client.Download(ctx, latest, func(n int) { progress = n })
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	defer os.Remove(filepath.Dir(d.Path))
	defer os.Remove(d.Path)
	if progress != 100 || d.Digest != fmt.Sprintf("%x", sha256.Sum256(m.responses[assetHost+"/fixture"])) {
		return errors.New("incomplete mock update")
	}
	return nil
}
