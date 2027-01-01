// Command release prepares version metadata and signs the installer manifest.
package main

import (
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"tungsten/internal/model"
	"tungsten/internal/release"
	"tungsten/internal/signing"
)

func main() {
	if e := run(os.Args[1:]); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
func createSeed(path string) (*os.File, error) {
	user, e := windows.GetCurrentProcessToken().GetTokenUser()
	if e != nil {
		return nil, e
	}
	sd, e := windows.SecurityDescriptorFromString("D:P(A;;FA;;;SY)(A;;FA;;;" + user.User.Sid.String() + ")")
	if e != nil {
		return nil, e
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	name, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return nil, e
	}
	h, e := windows.CreateFile(name, windows.GENERIC_WRITE, 0, &sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if e != nil {
		return nil, e
	}
	return os.NewFile(uintptr(h), path), nil
}
func run(args []string) error {
	if len(args) == 1 && args[0] == "client-sign" {
		return signClient(os.Stdin, os.Stdout)
	}
	if len(args) == 1 && args[0] == "keygen" {
		key, e := mldsa.GenerateKey(mldsa.MLDSA87())
		if e != nil {
			return e
		}
		if e = os.MkdirAll(".private", 0700); e != nil {
			return e
		}
		file, e := createSeed(".private/update-mldsa87.key")
		if e != nil {
			return e
		}
		_, e = file.WriteString(base64.StdEncoding.EncodeToString(key.Bytes()))
		if closeErr := file.Close(); closeErr != nil {
			return closeErr
		}
		if e != nil {
			return e
		}
		fmt.Println(signing.Public(key))
		return nil
	}
	if len(args) == 0 {
		fmt.Println(model.Version)
		return nil
	}
	if len(args) < 2 {
		return release.ErrInvalid
	}
	v := args[1]
	version, e := release.Parse(v)
	if e != nil {
		return e
	}
	switch args[0] {
	case "version":
		if len(args) == 4 {
			if !release.ValidRepo(args[2]) {
				return release.ErrInvalid
			}
			if _, e = signing.ParsePublic(args[3]); e != nil {
				return e
			}
		} else if len(args) != 2 {
			return release.ErrInvalid
		}
		fmt.Printf("%d.%d.%d.%d\n", version[0], version[1], version[2], version[3])
		return nil
	case "sign":
		if len(args) != 5 {
			return release.ErrInvalid
		}
		return sign(v, args[2], args[3], args[4], os.Getenv("TUNGSTEN_MLDSA_SEED"))
	}
	return release.ErrInvalid
}

// Keep the one-build private key in this process. The helper needs the
// public key before the client (which pins the helper) can be linked.
func signClient(in io.Reader, out io.Writer) error {
	key, err := mldsa.GenerateKey(mldsa.MLDSA87())
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(out, signing.Public(key)); err != nil {
		return err
	}
	digest, err := io.ReadAll(io.LimitReader(in, sha256.Size+1))
	if err != nil || len(digest) != sha256.Size {
		return errors.New("expected a SHA-256 digest")
	}
	sig, err := signing.Client.Sign(key, digest)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, base64.StdEncoding.EncodeToString(sig))
	return err
}

// Only the published v0.3.0 updater needs this companion signature.
func legacySignature(data []byte) ([]byte, error) {
	seed, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(os.Getenv("TUNGSTEN_UPDATE_SEED")))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("missing or invalid v0.3.0 signing seed")
	}
	key := ed25519.NewKeyFromSeed(seed)
	if base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)) != os.Getenv("TUNGSTEN_UPDATE_PUBLIC_KEY") {
		return nil, errors.New("v0.3.0 signing key mismatch")
	}
	return ed25519.Sign(key, data), nil
}

func sign(v, repo, pub, dir, encoded string) error {
	seed, e := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(encoded))
	if e != nil || len(seed) != mldsa.PrivateKeySize {
		return errors.New("invalid signing seed")
	}
	key, e := mldsa.NewPrivateKey(mldsa.MLDSA87(), seed)
	if e != nil {
		return e
	}
	m := release.Manifest{Repository: repo, Version: v, File: release.SetupName(v)}
	f, e := os.Open(filepath.Join(dir, m.File))
	if e != nil {
		return e
	}
	defer f.Close()
	h := sha256.New()
	m.Size, e = io.Copy(h, io.LimitReader(f, release.MaxInstaller+1))
	if e != nil {
		return e
	}
	m.SHA256 = hex.EncodeToString(h.Sum(nil))
	b, e := json.Marshal(m)
	if e != nil {
		return e
	}
	sig, e := signing.Manifest.Sign(key, b)
	if e != nil {
		return e
	}
	if _, e = release.Verify(b, sig, repo, v, pub); e != nil {
		return e
	}
	legacy, e := legacySignature(b)
	if e != nil {
		return e
	}
	if e = os.WriteFile(filepath.Join(dir, "update.json"), b, 0644); e != nil {
		return e
	}
	if e = os.WriteFile(filepath.Join(dir, release.SignatureFile), sig, 0644); e != nil {
		return e
	}
	return os.WriteFile(filepath.Join(dir, "update.json.sig"), legacy, 0644)
}
