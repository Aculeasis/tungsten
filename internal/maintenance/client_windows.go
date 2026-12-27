package maintenance

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/sys/windows"
)

// ClientKey is the per-build public key embedded in the maintenance helper.
var ClientKey string

func clientHash(path string) (string, error) {
	f, err := pin(path, false)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, 128<<20+1))
	if err != nil || n == 0 || n > 128<<20 {
		return "", ErrUnsafe
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

var runningClientHash = sync.OnceValue(func() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	hash, _ := clientHash(exe)
	return hash
})

// Trust only the signature of the actual client file, never the editable
// manifest's list of hashes. Setup stages its helper in a separate directory.
func verifyClient(dir, client, public string) (string, error) {
	f, err := pin(filepath.Join(dir, "package-manifest.json"), false)
	if err != nil {
		return "", err
	}
	defer f.Close()
	var manifest struct{ ClientSignature string }
	data, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if err != nil || len(data) > 1<<20 || json.Unmarshal(data, &manifest) != nil {
		return "", ErrUnsafe
	}
	sig, err := base64.StdEncoding.DecodeString(manifest.ClientSignature)
	if err != nil {
		return "", ErrUnsafe
	}
	der, err := base64.StdEncoding.DecodeString(public)
	if err != nil {
		return "", ErrUnsafe
	}
	key, err := x509.ParsePKIXPublicKey(der)
	pub, ok := key.(*ecdsa.PublicKey)
	if err != nil || !ok || pub.Curve != elliptic.P256() {
		return "", ErrUnsafe
	}
	digest, err := clientHash(filepath.Join(client, "Tungsten.exe"))
	if err != nil {
		return "", err
	}
	raw, _ := hex.DecodeString(digest)
	if !ecdsa.VerifyASN1(pub, raw, sig) {
		return "", ErrUnsafe
	}
	return digest, nil
}

// The service reads only the protected installation record, never a hash
// supplied by the process connecting to the pipe.
func InstalledClientHash(dir string) (string, error) {
	cfg, err := loadState(dir)
	if err != nil || len(cfg.ClientHash) != sha256.Size*2 {
		return "", ErrUnsafe
	}
	if _, err := hex.DecodeString(cfg.ClientHash); err != nil {
		return "", ErrUnsafe
	}
	return cfg.ClientHash, nil
}

// Each request opens a new pipe. Cache a successful check only while the
// original process is alive, not for the lifetime of a numeric PID.
type ClientVerifier struct {
	mu      sync.Mutex
	digest  string
	pid     uint32
	process windows.Handle
}

func NewClientVerifier(dir string) (*ClientVerifier, error) {
	digest, err := InstalledClientHash(dir)
	if err != nil {
		return nil, err
	}
	return &ClientVerifier{digest: digest}, nil
}

func (v *ClientVerifier) Close() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.process != 0 {
		windows.CloseHandle(v.process)
		v.process = 0
	}
}

func alive(h windows.Handle) bool {
	result, err := windows.WaitForSingleObject(h, 0)
	return err == nil && result == uint32(windows.WAIT_TIMEOUT)
}

func (v *ClientVerifier) Accept(pid uint32) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.process != 0 && v.pid == pid && alive(v.process) {
		return true
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return false
	}
	defer func() {
		if process != 0 {
			windows.CloseHandle(process)
		}
	}()
	buf := make([]uint16, 32768)
	size := uint32(len(buf))
	if windows.QueryFullProcessImageName(process, 0, &buf[0], &size) != nil {
		return false
	}
	path := windows.UTF16ToString(buf[:size])
	volume := filepath.VolumeName(path)
	if len(volume) != 2 || volume[1] != ':' || !strings.EqualFold(filepath.Base(path), "Tungsten.exe") {
		return false
	}
	root, err := windows.UTF16PtrFromString(volume + `\`)
	if err != nil {
		return false
	}
	switch windows.GetDriveType(root) {
	case windows.DRIVE_FIXED, windows.DRIVE_REMOVABLE:
	default:
		return false
	}
	unlock, err := LockExecutable(path, v.digest)
	if err != nil {
		return false
	}
	defer unlock()
	if !alive(process) {
		return false
	}
	if v.process != 0 {
		windows.CloseHandle(v.process)
	}
	v.pid, v.process = pid, process
	process = 0
	return true
}
