package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"tungsten/internal/release"
)

func TestSign(t *testing.T) {
	dir := t.TempDir()
	const v = "0.3.0-beta.7"
	const repo = "example/tungsten"
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	encode := base64.StdEncoding.EncodeToString
	if e := os.WriteFile(filepath.Join(dir, release.SetupName(v)), []byte("synthetic"), 0600); e != nil {
		t.Fatal(e)
	}
	if sign(v, repo, encode(make([]byte, 32)), dir, encode(key.Seed())) == nil {
		t.Fatal("key mismatch")
	}
	if e := sign(v, repo, encode(pub), dir, encode(key.Seed())); e != nil {
		t.Fatal(e)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "update.json"))
	sig, _ := os.ReadFile(filepath.Join(dir, "update.json.sig"))
	if _, e := release.Verify(b, sig, repo, v, encode(pub)); e != nil {
		t.Fatal(e)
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
