package desktop

import (
	"errors"
	"testing"

	"golang.org/x/sys/windows/registry"
	"tungsten/internal/maintenance"
	"tungsten/internal/model"
)

func TestLaunchCommandOwnership(t *testing.T) {
	const expected = `"D:\Portable folder\Tungsten.exe" --login`
	const moved = `"C:\Old folder\Tungsten.exe" --login`
	for _, tt := range []struct {
		name    string
		on      bool
		current string
		kind    uint32
		readErr error
		change  bool
		wantErr error
	}{
		{"enable", true, "", 0, registry.ErrNotExist, true, nil},
		{"missing", false, "", 0, registry.ErrNotExist, false, nil},
		{"enabled", true, expected, registry.SZ, nil, false, nil},
		{"disable", false, expected, registry.SZ, nil, true, nil},
		{"path case", false, `"d:\portable folder\Tungsten.exe" --login`, registry.SZ, nil, true, nil},
		{"moved", true, moved, registry.SZ, nil, true, nil},
		{"stale path", false, moved, registry.SZ, nil, false, errCommand},
		{"foreign type", false, expected, registry.EXPAND_SZ, nil, false, errCommand},
		{"read failed", true, "", 0, registry.ErrUnexpectedType, false, registry.ErrUnexpectedType},
	} {
		t.Run(tt.name, func(t *testing.T) {
			change, err := launchChange(tt.on, expected, tt.current, tt.kind, tt.readErr)
			if change != tt.change || !errors.Is(err, tt.wantErr) {
				t.Fatalf("change=%v, error=%v", change, err)
			}
		})
	}
}

func TestLaunchPreservesForeignCommands(t *testing.T) {
	const expected = `"C:\Demo\Tungsten.exe" --login`
	for _, value := range []string{
		"", `"Tungsten.exe" --login`, `C:\Demo\Tungsten.exe --login`,
		`"C:\Demo\Other.exe" --login`, `"C:\Other.exe" "C:\Demo\Tungsten.exe" --login`,
		expected + " extra", `"C:\Demo\Tungsten.exe" --LOGIN`,
	} {
		if maintenance.LoginCommandPath(value) != "" {
			t.Fatal("foreign command accepted")
		}
		for _, on := range []bool{false, true} {
			if change, err := launchChange(on, expected, value, registry.SZ, nil); change || err == nil {
				t.Fatal("would modify a foreign sign-in command")
			}
		}
	}
}

func TestLaunchAfterLostReply(t *testing.T) {
	for _, previous := range []bool{false, true} {
		old := model.State{Online: true, Settings: model.Settings{Launch: previous}}
		committed := model.State{Online: true, Settings: model.Settings{Launch: !previous}}
		local := model.State{Revision: "local", Settings: model.Settings{Launch: !previous}}
		for _, unavailable := range []model.State{{}, local} {
			if syncLaunch(&old, &unavailable) || launchAfterError(&unavailable, previous) != previous {
				t.Fatal("offline settings changed the sign-in entry")
			}
			if !syncLaunch(&unavailable, &old) || !syncLaunch(&unavailable, &committed) {
				t.Fatal("reconnect skipped sign-in reconciliation")
			}
		}
		if launchAfterError(&committed, previous) != committed.Settings.Launch {
			t.Fatal("lost reply rolled back an already confirmed commit")
		}
		if launchAfterError(&old, previous) != previous || !syncLaunch(&old, &committed) {
			t.Fatal("late commit missed after rollback")
		}
		if syncLaunch(&committed, &committed) {
			t.Fatal("unchanged snapshot would rewrite the sign-in entry")
		}
	}
}
