package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tungsten/internal/release"
	"tungsten/internal/signing"
)

func TestSign(t *testing.T) {
	dir := t.TempDir()
	const v = "0.3.0-beta.7"
	const repo = "example/tungsten"
	legacy, oldKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := mldsa.GenerateKey(mldsa.MLDSA87())
	if err != nil {
		t.Fatal(err)
	}
	pub := signing.Public(key)
	encode := base64.StdEncoding.EncodeToString
	t.Setenv("TUNGSTEN_UPDATE_PUBLIC_KEY", encode(legacy))
	t.Setenv("TUNGSTEN_UPDATE_SEED", encode(oldKey.Seed()))
	t.Setenv("TUNGSTEN_MLDSA_SEED", encode(key.Bytes()))
	if e := os.WriteFile(filepath.Join(dir, release.SetupName(v)), []byte("synthetic"), 0600); e != nil {
		t.Fatal(e)
	}
	if sign(v, repo, pub, dir, encode(make([]byte, mldsa.PrivateKeySize))) == nil {
		t.Fatal("key mismatch")
	}
	if e := run([]string{"sign", v, repo, pub, dir}); e != nil {
		t.Fatal(e)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "update.json"))
	sig, _ := os.ReadFile(filepath.Join(dir, "update.json.mldsa87"))
	if _, e := release.Verify(b, sig, repo, v, pub); e != nil {
		t.Fatal(e)
	}
	oldSig, _ := os.ReadFile(filepath.Join(dir, "update.json.sig"))
	if len(oldSig) != ed25519.SignatureSize || !ed25519.Verify(legacy, b, oldSig) {
		t.Fatal("v0.3.0 cannot verify the same manifest")
	}
	if _, e := release.Verify(b, oldSig, repo, v, pub); e == nil {
		t.Fatal("new client accepted the legacy signature")
	}
	if _, e := release.Verify(b, oldSig, repo, v, encode(legacy)); e == nil {
		t.Fatal("new client accepted the legacy key")
	}
	b[0] ^= 1
	if signing.Manifest.Verify(pub, b, sig) || ed25519.Verify(legacy, b, oldSig) {
		t.Fatal("modified manifest accepted")
	}
	t.Setenv("TUNGSTEN_UPDATE_PUBLIC_KEY", "")
	if err := run([]string{"sign", v, repo, pub, dir}); err == nil {
		t.Fatal("missing v0.3.0 key ignored")
	}
}

func TestSignClient(t *testing.T) {
	digest := sha256.Sum256([]byte("synthetic client"))
	var out bytes.Buffer
	if err := signClient(bytes.NewReader(digest[:]), &out); err != nil {
		t.Fatal(err)
	}
	public, encoded, ok := strings.Cut(strings.TrimSpace(out.String()), "\n")
	sig, err := base64.StdEncoding.DecodeString(encoded)
	if !ok || err != nil || !signing.Client.Verify(public, digest[:], sig) {
		t.Fatal("invalid build signature")
	}
	if signing.Manifest.Verify(public, digest[:], sig) {
		t.Fatal("accepted a signature for the wrong purpose")
	}
	if err := signClient(bytes.NewReader(digest[:31]), &out); err == nil {
		t.Fatal("signed an incomplete digest")
	}
}

func TestKeyFileCreation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "example.key")
	f, e := createSeed(path)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.WriteString("synthetic"); e != nil {
		t.Fatal(e)
	}
	if e = f.Close(); e != nil {
		t.Fatal(e)
	}
	if _, e = createSeed(path); e == nil {
		t.Fatal("overwrote key")
	}
	if b, e := os.ReadFile(path); e != nil || string(b) != "synthetic" {
		t.Fatal("key lost")
	}
}
