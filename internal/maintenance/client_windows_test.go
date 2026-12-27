package maintenance

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"debug/buildinfo"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tungsten/internal/instance"
)

func TestVerifyClient(t *testing.T) {
	dir, client := t.TempDir(), t.TempDir()
	path := filepath.Join(client, "Tungsten.exe")
	data := []byte("synthetic client")
	digest := sha256.Sum256(data)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	public := base64.StdEncoding.EncodeToString(der)
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	manifest, _ := json.Marshal(map[string][]byte{"clientSignature": sig})
	if err := os.WriteFile(filepath.Join(dir, "package-manifest.json"), manifest, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := verifyClient(dir, client, public); err != nil || got != hex.EncodeToString(digest[:]) {
		t.Fatal("valid client rejected", err)
	}
	if _, err := verifyClient(dir, client, ""); err == nil {
		t.Fatal("accepted missing build key")
	}
	if err := os.WriteFile(path, []byte("other build"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := verifyClient(dir, client, public); err == nil {
		t.Fatal("accepted replaced client")
	}
}

func TestPackagedClientSignature(t *testing.T) {
	dir := os.Getenv("TUNGSTEN_TEST_PACKAGE")
	if dir == "" {
		t.Skip("requires staged package")
	}
	if _, err := verifyClient(dir, dir, ClientKey); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"Tungsten.exe", Helper, "TungstenService.exe"} {
		info, err := buildinfo.ReadFile(filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		var dev bool
		for _, setting := range info.Settings {
			if setting.Key == "-tags" {
				dev = setting.Value == "tungstendev"
			}
		}
		if dev != instance.Dev {
			t.Fatalf("%s built for the wrong service", file)
		}
	}
}

func TestClientVerifier(t *testing.T) {
	if os.Getenv("TUNGSTEN_TEST_CHILD") == "1" {
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "Tungsten.exe")
	if err := os.WriteFile(path, data, 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "-test.run=^TestClientVerifier$")
	cmd.Env = append(os.Environ(), "TUNGSTEN_TEST_CHILD=1")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := uint32(cmd.Process.Pid)
	v := ClientVerifier{digest: strings.Repeat("0", 64)}
	defer v.Close()
	if v.Accept(pid) {
		t.Error("filename alone authorized a client")
	}
	hash := sha256.Sum256(data)
	v.digest = hex.EncodeToString(hash[:])
	if v.Accept(uint32(os.Getpid())) || !v.Accept(pid) || !v.Accept(pid) {
		t.Error("client identity check failed")
	}
	in.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if v.Accept(pid) {
		t.Error("cached authorization survived process exit")
	}
}
