package maintenance

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/windows/svc/mgr"
	"tungsten/internal/instance"
	"tungsten/internal/model"
	"tungsten/internal/profile"
	"tungsten/internal/storage"
)

const owner = "S-1-5-21-111-222-333-1001"

func TestBuildInstallationMode(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "setup.marker"), []byte("Tungsten Setup"), 0600); err != nil {
		t.Fatal(err)
	}
	if installedClient(dir) == instance.Dev {
		t.Fatal("only the release can be managed by Setup")
	}
	want := uint32(mgr.StartAutomatic)
	if instance.Dev {
		want = mgr.StartManual
	}
	if serviceStartType() != want {
		t.Fatal("unexpected service startup mode")
	}
}

func TestSignInFollowsPortable(t *testing.T) {
	const old = `C:\Old folder\Tungsten.exe`
	const moved = `D:\Portable\Tungsten.exe`
	const installed = `C:\Program Files\Tungsten\Tungsten.exe`
	portable := state{Mode: Portable}
	setup := state{Mode: Setup, Client: filepath.Dir(installed)}
	if loginClient(portable, moved) != moved || loginClient(setup, moved) != installed {
		t.Fatal("wrong client after moving Portable")
	}
	if !ownsLogin(portable, `"`+old+`" --login`) || !ownsLogin(setup, `"`+installed+`" --login`) ||
		ownsLogin(setup, `"`+old+`" --login`) {
		t.Fatal("wrong sign-in entry ownership")
	}
	for _, invalid := range []string{`"Tungsten.exe" --login`, `"C:\Other.exe" --login`, `"` + old + `" --login extra`, `"C:\Other.exe" "D:\Tungsten.exe" --login`} {
		if ownsLogin(portable, invalid) {
			t.Fatal("foreign sign-in entry")
		}
	}
}

func TestOwnershipAndUpgradePolicy(t *testing.T) {
	portable := state{Mode: Portable, Owner: owner, Version: "1.2.3-beta.1"}
	installed := state{Mode: Setup, Owner: owner, Version: "1.2.3", Client: `C:\Program Files\Tungsten`}
	for _, tc := range []struct {
		existing                      state
		action, user, client, version string
		want                          error
	}{
		{state{}, "install", owner, "", "1.2.3", nil},
		{portable, "upgrade", owner, "", "1.2.3", nil},
		{portable, "upgrade", owner, "", "1.2.2", ErrVersion},
		{portable, "setup", owner, installed.Client, "1.2.3", nil},
		{portable, "remove", owner + "2", "", "1.2.3", ErrOwner},
		{portable, "purge", owner, installed.Client, "1.2.3", ErrManaged},
		{installed, "remove", owner, "", "1.2.3", ErrManaged},
		{installed, "upgrade", owner, "", "1.2.4", ErrManaged},
		{installed, "repair", owner, "", "1.2.3", ErrManaged},
		{installed, "setup", owner, installed.Client, "1.2.3-beta.2", ErrVersion},
		{installed, "setup", owner, installed.Client, "1.2.4", nil},
		{installed, "uninstall", owner, installed.Client, "1.2.3", nil},
		{installed, "purge", owner, `D:\Other`, "1.2.3", ErrManaged},
		{portable, "arbitrary", owner, "", "1.2.3", ErrUnsafe},
	} {
		if e := policy(tc.existing, tc.existing.Mode != "", tc.action, tc.user, tc.client, tc.version); !errors.Is(e, tc.want) {
			t.Error(tc.action, e, tc.want)
		}
	}
	for _, s := range []Status{{Mode: Setup, Action: "remove", Removable: true}, {Mode: Portable, Managed: true, Action: "install", Removable: true}, {Mode: Portable}} {
		for _, op := range []string{"", "install", "remove", "repair", "upgrade", "start", "restart", "setup", "uninstall"} {
			if s.Allows(op) {
				t.Fatalf("unexpected action %s", op)
			}
		}
	}
}
func TestStoreTransition(t *testing.T) {
	for _, encrypted := range []bool{false, true} {
		dir := t.TempDir()
		p, e := profile.Parse("Example", "outbounds:\n  - protocol: socks\n    settings:\n      address: proxy.example\n      port: 1080\n")
		if e != nil {
			t.Fatal(e)
		}
		p.ID = storage.NewID()
		d := storage.Data{Settings: model.DefaultSettings(), Profiles: []model.Profile{p}, Selected: p.ID, Approvals: map[string]string{p.ID: strings.Repeat("a", 64)}}
		d.Settings.Encryption = encrypted
		if e = storage.Save(dir, d); e != nil {
			t.Fatal(e)
		}
		if e = validateStore(dir); e != nil {
			t.Fatal(e)
		}
		saved, e := storage.Load(dir)
		if e != nil || len(saved.Approvals) > 0 || saved.Selected != p.ID || saved.Settings.Encryption != encrypted || len(saved.Profiles) != 1 || saved.Profiles[0].Source != p.Source {
			t.Fatal("lost profile or kept approval", e)
		}
		if e = createRecord(dir, owner); e != nil {
			t.Fatal(e)
		}
		if verifyOwner(dir, owner) != nil || verifyOwner(dir, owner+"1") == nil {
			t.Fatal("owner check")
		}
	}
}
func TestSwapAndPinnedFile(t *testing.T) {
	for _, broken := range []bool{false, true} {
		dir := filepath.Join(t.TempDir(), "target")
		s := newSwap(dir)
		if e := os.Mkdir(dir, 0700); e != nil {
			t.Fatal(e)
		}
		old := filepath.Join(dir, stateFile)
		if e := writeNew(old, []byte("original")); e != nil {
			t.Fatal(e)
		}
		digest := sha256.Sum256([]byte("original"))
		unlock, err := LockExecutable(old, hex.EncodeToString(digest[:]))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.Rename(dir, dir+".moved"); err == nil {
			t.Fatal("verified parent replaced")
		}
		unlock()
		f, e := VerifyFile(old, hex.EncodeToString(digest[:]))
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(old, []byte("modified"), 0600); e == nil {
			t.Fatal("unlocked during verification")
		}
		f.Close()
		if _, e = VerifyFile(old, strings.Repeat("a", 64)); e == nil {
			t.Fatal("wrong digest accepted")
		}
		if !broken {
			if e = os.Mkdir(s.stage, 0700); e != nil {
				t.Fatal(e)
			}
		}
		if e = s.apply(true, true); (e != nil) != broken {
			t.Fatal(e)
		}
		if e = s.rollback(); e != nil {
			t.Fatal(e)
		}
		b, e := os.ReadFile(old)
		if e != nil || string(b) != "original" {
			t.Fatal("rollback lost original", e)
		}
		if e = writeNew(filepath.Join(dir, "other.txt"), []byte("keep")); e != nil {
			t.Fatal(e)
		}
		if cleanFlat(dir, serviceFile) == nil {
			t.Fatal("unexpected file removed")
		}
		if _, e = os.Stat(old); e != nil {
			t.Fatal("partial cleanup")
		}
	}
}

func TestPurgeBlockedBeforeMove(t *testing.T) {
	s := newSwap(filepath.Join(t.TempDir(), "Tungsten"))
	if err := os.Mkdir(s.dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := createRecord(s.dir, owner); err != nil {
		t.Fatal(err)
	}
	lock, err := pin(filepath.Join(s.dir, ownerFile), false)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		if err := s.beginPurge(); !errors.Is(err, ErrPurgeBlocked) || s.saved {
			t.Fatalf("blocked purge moved the store or returned the wrong error: %v", err)
		}
		if time.Since(start) != 700*time.Millisecond || verifyOwner(s.dir, owner) != nil {
			t.Fatal("blocked purge did not retry or preserve the original store")
		}
		time.AfterFunc(150*time.Millisecond, func() { lock.Close() })
		if err := s.beginPurge(); err != nil || verifyOwner(s.backup, owner) != nil {
			t.Fatalf("did not recover from a temporary lock: %v", err)
		}
		if err := s.rollback(); err != nil || verifyOwner(s.dir, owner) != nil {
			t.Fatalf("could not restore the store before commit: %v", err)
		}
	})
}

func TestPurgeStoreCleanup(t *testing.T) {
	const profileName = "p-0123456789abcdef0123456789abcdef.yaml"
	for _, tc := range []struct {
		name        string
		extra       string
		lock        bool
		unlockAfter time.Duration
		incomplete  bool
	}{
		{name: "normal"},
		{name: "short lock", lock: true, unlockAfter: 150 * time.Millisecond},
		{name: "persistent lock", lock: true, incomplete: true},
		{name: "unknown file", extra: "notes.txt", incomplete: true},
		{name: "service file in data folder", extra: "WinDivert.dll", incomplete: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "Tungsten")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if err := createRecord(dir, owner); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"index.json", profileName, tc.extra} {
				if name != "" {
					if err := writeNew(filepath.Join(dir, name), []byte("marker")); err != nil {
						t.Fatal(err)
					}
				}
			}
			s := newSwap(dir)
			if err := s.beginPurge(); err != nil {
				t.Fatal(err)
			}
			synctest.Test(t, func(t *testing.T) {
				if tc.lock {
					f, err := pin(filepath.Join(s.backup, profileName), false)
					if err != nil {
						t.Fatal(err)
					}
					defer f.Close()
					if tc.unlockAfter > 0 {
						time.AfterFunc(tc.unlockAfter, func() { f.Close() })
					}
				}
				start := time.Now()
				err := s.finishStore(true)
				elapsed := time.Since(start)
				if (!tc.lock && elapsed != 0) || (tc.lock && (elapsed < 150*time.Millisecond || elapsed > time.Second)) {
					t.Fatalf("unexpected retry time %s", elapsed)
				}
				if _, e := os.Stat(dir); !errors.Is(e, os.ErrNotExist) {
					t.Fatal("restored store after a committed purge")
				}
				if !tc.incomplete {
					if err != nil {
						t.Fatal(err)
					}
					if _, e := os.Stat(s.backup); !errors.Is(e, os.ErrNotExist) {
						t.Fatal("purge left a backup")
					}
					return
				}
				var left *PurgeIncompleteError
				if !errors.As(err, &left) || left.BackupName != filepath.Base(s.backup) {
					t.Fatalf("missing or incorrect purge warning: %v", err)
				}
				remaining := []string{profileName}
				if tc.extra != "" {
					remaining = append(remaining, tc.extra, "index.json")
				}
				for _, name := range remaining {
					if b, err := os.ReadFile(filepath.Join(s.backup, name)); err != nil || string(b) != "marker" {
						t.Fatal("expected retained data")
					}
				}
			})
		})
	}
}

func TestOfflineDirectoryACL(t *testing.T) {
	sid, e := SID()
	if e != nil {
		t.Fatal(e)
	}
	dir := filepath.Join(t.TempDir(), "private")
	if e = privateDir(dir, offlineACL(sid)); e != nil {
		t.Fatal(e)
	}
	if e = protected(dir, sid, privateMask); e != nil {
		t.Fatal(e)
	}
	if e = protected(dir, "", privateMask); e == nil {
		t.Fatal("trusted user-writable store")
	}
	if ServiceStore(dir) {
		t.Fatal("service accepted offline directory")
	}
	if e = writeNew(filepath.Join(dir, "index.json"), []byte("synthetic")); e != nil {
		t.Fatal(e)
	}
	if e = copyFile(filepath.Join(dir, "index.json"), filepath.Join(dir, "copy"), 128, sid); e != nil {
		t.Fatal(e)
	}
	if e = grantOffline(dir, sid); e != nil {
		t.Fatal(e)
	}
}
