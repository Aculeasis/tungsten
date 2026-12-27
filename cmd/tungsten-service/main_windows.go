// Command tungsten-service runs only under the Windows service controller.
package main

import (
	"encoding/json"
	"flag"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"tungsten/internal/instance"
	"tungsten/internal/ipc"
	"tungsten/internal/maintenance"
	"tungsten/internal/service"
)

type handler struct{ owner, dir string }

// The protected ownership marker persists across removal of the service.
// Never expose an existing profile store to a different login on reinstall.
func (h handler) ownsStore() bool {
	file := filepath.Join(h.dir, "install-owner.json")
	name, e := windows.UTF16PtrFromString(file)
	if e != nil {
		return false
	}
	attrs, e := windows.GetFileAttributes(name)
	if e != nil || attrs&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		return false
	}
	f, e := os.Open(file)
	if e != nil {
		return false
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 1025))
	if e != nil || len(b) > 1024 {
		return false
	}
	var marker struct {
		Schema int
		Owner  string
	}
	return json.Unmarshal(b, &marker) == nil && marker.Schema == 1 && marker.Owner == h.owner && h.owner != ""
}

func installed(dir string, root *windows.KNOWNFOLDERID) bool {
	base, e := windows.KnownFolderPath(root, 0)
	name := instance.Name
	if root == windows.FOLDERID_ProgramFiles {
		name = maintenance.ServiceDir
	}
	if e != nil || !strings.EqualFold(filepath.Clean(dir), filepath.Join(base, name)) {
		return false
	}
	for _, p := range []string{base, dir} {
		u, e := windows.UTF16PtrFromString(p)
		if e != nil {
			return false
		}
		a, e := windows.GetFileAttributes(u)
		if e != nil || a&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || a&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return false
		}
	}
	return true
}

func (h handler) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending, WaitHint: 20000}
	exe, e := os.Executable()
	if e != nil || !installed(filepath.Dir(exe), windows.FOLDERID_ProgramFiles) || !installed(h.dir, windows.FOLDERID_ProgramData) ||
		!maintenance.ServiceStore(h.dir) || !h.ownsStore() {
		return true, 1
	}
	clients, e := maintenance.NewClientVerifier(filepath.Dir(exe))
	if e != nil {
		return true, 1
	}
	defer clients.Close()
	m, e := service.New(h.dir, filepath.Join(filepath.Dir(exe), "WinDivert.dll"), false)
	if e != nil {
		return true, 2
	}
	pipes, e := ipc.Listen(h.owner, clients.Accept, m.Call)
	if e != nil {
		m.Close()
		return true, 3
	}
	go m.Run()
	running := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	status <- running
	var code uint32
serving:
	for {
		select {
		case <-pipes.Stopping():
			code = 4
			break serving
		case change, ok := <-requests:
			if !ok {
				break serving
			}
			switch change.Cmd {
			case svc.Stop, svc.Shutdown:
				break serving
			case svc.Interrogate:
				status <- running
			}
		}
	}
	stopping := svc.Status{State: svc.StopPending, WaitHint: 15000, CheckPoint: 1}
	status <- stopping
	pipes.Close()
	done := make(chan struct{})
	go func() { m.Close(); <-pipes.Done(); close(done) }()
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return code != 0, code
		case <-tick.C:
			stopping.CheckPoint++
			status <- stopping
		}
	}
}
func main() {
	// Keep endpoint lookups on service-owned sockets, which bypass capture.
	// Delegating to Windows DNS Client would send a server's own lookup
	// through the tunnel it is needed to establish.
	net.DefaultResolver.PreferGo = true
	var h handler
	flag.StringVar(&h.owner, "owner", "", "installation owner SID")
	flag.StringVar(&h.dir, "data", "", "private data directory")
	flag.Parse()
	if flag.NArg() != 0 || h.owner == "" || h.dir == "" {
		os.Exit(2)
	}
	if e := svc.Run(ipc.ServiceName, h); e != nil {
		os.Exit(1)
	}
}
