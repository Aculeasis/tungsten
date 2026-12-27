package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/sys/windows"
	"tungsten/internal/desktop"
	"tungsten/internal/instance"
	"tungsten/internal/ipc"
	"tungsten/internal/maintenance"
	"tungsten/internal/model"
	"tungsten/internal/service"
)

func main() {
	if err := run(); err != nil {
		desktop.Alert(err.Error())
		os.Exit(1)
	}
}
func run() error {
	local := flag.Bool("local", false, "open the local profile editor without a service")
	login := flag.Bool("login", false, "launch at sign-in")
	approve := flag.String("approve", "", "confirm profile scripts as an administrator")
	flag.Parse()
	if flag.NArg() != 0 {
		return errors.New("Неизвестный параметр запуска")
	}
	if *approve != "" {
		return desktop.Approve(*approve)
	}
	localData, e := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if e != nil {
		return e
	}
	root := filepath.Join(localData, instance.Name)
	if *login {
		if _, err := ipc.ServiceStatus(); errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return nil
		}
	}
	return desktop.Run(func() (desktop.Config, error) {
		ctx, cancel := context.WithCancel(context.Background())
		b := &backend{remote: ipc.Remote(ctx, false)}
		if err := b.open(*local); err != nil {
			cancel()
			return desktop.Config{}, err
		}
		return desktop.Config{Call: b.call, Installed: b.local == nil, Transition: b.transition,
			Close: func() {
				// Stop waiting on long remote starts before draining local writes.
				cancel()
				b.shutdown()
			},
			CacheDir: filepath.Join(root, "WebView2"), UpdateDir: root}, nil
	})
}

// Suspend document operations across the privilege change. A stopped or
// inaccessible registered service never falls back to an offline writer.
type backend struct {
	sync.RWMutex
	local  *service.Manager
	lock   *os.File
	do     ipc.Do
	remote ipc.Do
	closed bool
}

func (b *backend) open(local bool) error {
	b.do = b.remote
	if _, e := ipc.ServiceStatus(); !errors.Is(e, windows.ERROR_SERVICE_DOES_NOT_EXIST) || maintenance.HasServiceFiles() {
		if local {
			return errors.New("Используйте Tungsten без --local, пока служба установлена")
		}
		if maintenance.Inspect().Mismatch {
			b.do = func(req model.Request) (json.RawMessage, error) {
				if req.Method != "state" {
					return nil, ipc.ErrUntrusted
				}
				return json.Marshal(model.State{ServiceMismatch: true, Settings: model.DefaultSettings(), Version: model.Version, Profiles: []model.Summary{}})
			}
		}
		return nil
	}
	dir, lock, e := maintenance.OpenOffline()
	if e != nil {
		return errors.New("Хранилище профилей недоступно. Если служба установлена, запустите Tungsten без --local")
	}
	m, e := service.New(dir, "", true)
	if e != nil {
		lock.Close()
		return errors.New("Не удалось прочитать профили Tungsten")
	}
	b.local = m
	b.lock = lock
	b.do = ipc.Local(m.Call)
	return nil
}
func (b *backend) close() {
	if b.local != nil {
		b.local.Close()
		b.lock.Close()
		b.local = nil
		b.lock = nil
	}
}
func (b *backend) shutdown() {
	b.Lock()
	defer b.Unlock()
	b.closed = true
	b.close()
}
func (b *backend) call(r model.Request) (json.RawMessage, error) {
	b.RLock()
	defer b.RUnlock()
	if b.closed {
		return nil, os.ErrClosed
	}
	return b.do(r)
}
func (b *backend) transition(run func() error) error {
	b.Lock()
	defer b.Unlock()
	if b.closed {
		return os.ErrClosed
	}
	b.close()
	err := run()
	return errors.Join(err, b.open(false))
}
