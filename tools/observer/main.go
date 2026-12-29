// Command observer prepares a disposable copy of the pinned AmneziaWG
// module. It adds measurement hooks and adapts the Windows data path without
// changing the wire protocol or writing into GOMODCACHE.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const path = "github.com/amnezia-vpn/amneziawg-go/v3"
const version = "v3.1.20261221"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) != 1 {
		return fmt.Errorf("run go run ./tools/observer from the repository root")
	}
	var module struct {
		Dir, Version string
		Replace      *json.RawMessage
	}
	b, err := exec.Command("go", "list", "-mod=readonly", "-m", "-json", path).Output()
	if err != nil {
		return fmt.Errorf("go list: %w", err)
	}
	if err = json.Unmarshal(b, &module); err != nil || module.Version != version || module.Dir == "" || module.Replace != nil {
		return fmt.Errorf("observer requires pinned %s %s", path, version)
	}
	root, e := filepath.Abs("build")
	if e != nil {
		return e
	}
	if e = os.MkdirAll(root, 0700); e != nil {
		return e
	}
	if actual, e := filepath.EvalSymlinks(root); e != nil || !strings.EqualFold(actual, root) {
		return fmt.Errorf("unexpected build directory link")
	}
	return prepare(root, module.Dir)
}

func prepare(root, source string) (err error) {
	dir, e := os.MkdirTemp(root, "observer-")
	if e != nil {
		return e
	}
	// The build script learns the directory only after a successful run.
	// On failure remove just this invocation's private staging directory.
	defer func() {
		if err == nil {
			return
		}
		actual, e := filepath.EvalSymlinks(dir)
		if e != nil || !filepath.IsAbs(root) || !strings.EqualFold(actual, dir) || filepath.Dir(dir) != root {
			return
		}
		err = errors.Join(err, os.RemoveAll(dir))
	}()
	copyDir := filepath.Join(dir, "amneziawg")
	if e = os.CopyFS(copyDir, os.DirFS(source)); e != nil {
		return e
	}
	if e = prepareBinds(copyDir); e != nil {
		return e
	}
	if e = insert(copyDir, "device/peer.go", "bd681c83a32efe59b190c26699958a56412ada6f911474367a5a9642dfa73e0c",
		"type Peer struct {\n", "type Peer struct {\n\ttungstenRX atomic.Pointer[func(uint32, uint64)]\n",
		"\n// ObserveInbound receives only an epoch ID and an accepted sequence number.\nfunc (p *Peer) ObserveInbound(fn func(uint32, uint64)) { p.tungstenRX.Store(&fn) }\n"+
			"\nfunc (p *Peer) LatestHandshakeNano() int64 { return p.lastHandshakeNano.Load() }\n"); e != nil {
		return e
	}
	if e = insert(copyDir, "device/receive.go", "7c6fc340ca7d3fbc5fb60dde0a3921505b12d37078218eb886b02d60f6cbafdc",
		"\t\t\tvalidTailPacket = i\n", "\t\t\tif observe := peer.tungstenRX.Load(); observe != nil { (*observe)(elem.keypair.localIndex, elem.counter) }\n\t\t\tvalidTailPacket = i\n", "",
		headerImport, localHeaderCipher("packet")); e != nil {
		return e
	}
	if e = insert(copyDir, "device/send.go", "0829e075f86659e0a779b697f827898befdd81593fd4ed2381f2af170649c60d",
		"", "", "", headerImport, localHeaderCipher("crypt")); e != nil {
		return e
	}
	// The stock netstack hides its gVisor link and reports the startup
	// MTU forever. Read the link's synchronized value and change it under
	// the device state lock so shutdown cannot race the update.
	if e = insert(copyDir, "tun/netstack/tun.go", "a5c29a6d68b63012d012a2c978fbfff9e144407fb0a75215593f77781802fe82",
		"return tun.mtu, nil", "return int(tun.ep.MTU()), nil",
		`
func (tun *netTun) SetLinkMTU(n int) { tun.ep.SetMTU(uint32(n)) }

// Keep the receive queue accessible to the relay without exposing the stack.
func (n *Net) NewRelayEndpoint(addr netip.AddrPort, proto tcpip.TransportProtocolNumber, q *waiter.Queue) (tcpip.Endpoint, tcpip.FullAddress, tcpip.Error) {
	full, network := convertToFullAddr(addr)
	ep, err := n.stack.NewEndpoint(proto, network, q)
	return ep, full, err
}

// Use the original packet queue directly. Called once before the device starts.
func (tun *netTun) SetWriteNotify(n channel.Notification) *channel.Endpoint {
	tun.ep.RemoveNotify(tun.notifyHandle)
	tun.notifyHandle = tun.ep.AddNotify(n)
	return tun.ep
}
`,
		// Match the intercepted stack's Windows clock resolution. Release the
		// read view and retain only references held by InjectInbound.
		[2]string{"opts := stack.Options{", "opts := stack.Options{ClockResolution: 500*time.Microsecond,"},
		[2]string{"n, err := view.Read(buf[0][offset:])", "n, err := view.Read(buf[0][offset:])\n\tview.Release()"},
		[2]string{"\t\tdefault:\n\t\t\treturn 0, syscall.EAFNOSUPPORT\n\t\t}", "\t\tdefault:\n\t\t\tpkb.DecRef()\n\t\t\treturn 0, syscall.EAFNOSUPPORT\n\t\t}\n\t\tpkb.DecRef()"}); e != nil {
		return e
	}
	if e = insert(copyDir, "device/tun.go", "07b7909374728724d021f090eb8fe2fb0f2e0ab05846a5a691b351cb7eedf5f5",
		"", "", `
func (d *Device) SetTunnelMTU(n int) bool {
	d.state.Lock()
	defer d.state.Unlock()
	link, ok := d.tun.device.(interface{ SetLinkMTU(int) })
	if !ok || d.isClosed() || n <= 0 || n > MaxContentSize {
		return false
	}
	d.tun.mtu.Store(int32(n))
	link.SetLinkMTU(n)
	return true
}
`); e != nil {
		return e
	}
	// Go embeds the replacement path in both EXEs, even with -trimpath.
	// Point the temporary modfile to a content-addressed, verified tree
	// so repeated builds do not depend on the name of the staging area.
	stable, e := pinTree(root, copyDir)
	if e != nil {
		return e
	}
	for _, ext := range []string{"mod", "sum"} {
		data, e := os.ReadFile("go." + ext)
		if e != nil {
			return e
		}
		if ext == "mod" {
			// Relative module paths are relative to the main go.mod, even when
			// -modfile is used. Keep generated files independent of user paths.
			data = append(data, []byte("\nreplace "+path+" => ./build/"+filepath.Base(stable)+"\n")...)
		}
		if e = os.WriteFile(filepath.Join(dir, "observer."+ext), data, 0600); e != nil {
			return e
		}
	}
	_, err = fmt.Println(filepath.Join(dir, "observer.mod"))
	return err
}

var headerImport = [2]string{
	`"golang.org/x/crypto/chacha20poly1305"`,
	`"golang.org/x/crypto/chacha20"
	"golang.org/x/crypto/chacha20poly1305"`,
}

// Keep the lifetime of the AWG header cipher within one packet. The upstream
// HeaderProtectionCipher returns a pointer across a non-inlinable call, which
// forces one heap allocation on every send and receive. Use the same library
// constructor under the same read lock at the two hot call sites. Handshakes
// on the send side still use the original helper.
func localHeaderCipher(buf string) [2]string {
	salt := buf + "[:HeaderCipherNonceSize]"
	return [2]string{
		"\t\t\tcip, err := device.HeaderProtectionCipher(" + salt + ")",
		`			var cip *chacha20.Cipher
			var err error
			device.headerProtection.RLock()
			if !device.headerProtection.key.IsZero() {
				cip, err = chacha20.NewUnauthenticatedCipher(device.headerProtection.key[:], ` + salt + `)
			}
			device.headerProtection.RUnlock()`,
	}
}

func treeHash(dir string) (string, error) {
	h := sha256.New()
	err := fs.WalkDir(os.DirFS(dir), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("unexpected file type in AmneziaWG source tree")
		}
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s\x00%x\n", name, sha256.Sum256(b))
		return nil
	})
	return hex.EncodeToString(h.Sum(nil)), err
}

func pinTree(root, stage string) (string, error) {
	// Only the freshly copied directory inside our own staging area can
	// be moved or discarded. Never walk or write to the module cache.
	actual, err := filepath.EvalSymlinks(stage)
	if err != nil || !strings.EqualFold(actual, stage) || !filepath.IsAbs(root) ||
		filepath.Dir(filepath.Dir(stage)) != root || filepath.Base(stage) != "amneziawg" ||
		!strings.HasPrefix(filepath.Base(filepath.Dir(stage)), "observer-") {
		return "", fmt.Errorf("invalid observer staging path")
	}
	digest, err := treeHash(stage)
	if err != nil {
		return "", err
	}
	stable := filepath.Join(root, "amneziawg-"+digest[:24])
	if os.Rename(stage, stable) == nil {
		return stable, nil
	}
	info, err := os.Lstat(stable)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("cannot prepare the AmneziaWG build directory")
	}
	if got, err := treeHash(stable); err != nil || got != digest {
		return "", fmt.Errorf("modified AmneziaWG build directory: %s", stable)
	}
	if err := os.RemoveAll(stage); err != nil {
		return "", err
	}
	return stable, nil
}

func insert(root, name, sum, anchor, change, suffix string, more ...[2]string) error {
	p := filepath.Join(root, name)
	data, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	h := sha256.Sum256(data)
	if hex.EncodeToString(h[:]) != sum || (anchor != "" && bytes.Count(data, []byte(anchor)) != 1) {
		return fmt.Errorf("%s changed, review the AmneziaWG integration before upgrading", name)
	}
	if anchor != "" {
		data = bytes.Replace(data, []byte(anchor), []byte(change), 1)
	}
	for _, edit := range more {
		from := []byte(edit[0])
		if len(from) == 0 || bytes.Count(data, from) != 1 {
			return fmt.Errorf("unexpected source in %s, review the AmneziaWG integration", name)
		}
		data = bytes.Replace(data, from, []byte(edit[1]), 1)
	}
	return os.WriteFile(p, append(data, suffix...), 0600)
}
