// Command tungsten-maintenance is the non-interactive UAC helper.
// It never loads a web view, invokes a shell, or evaluates script text.
package main

import (
	"errors"
	"io"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
	"tungsten/internal/maintenance"
)

// Use the interactive desktop's owner even when Setup was elevated with
// a different administrator account. Fail closed if there is no shell.
func desktopOwner() (string, error) {
	user := windows.NewLazySystemDLL("user32.dll")
	hwnd, _, _ := user.NewProc("GetShellWindow").Call()
	var pid uint32
	user.NewProc("GetWindowThreadProcessId").Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return "", maintenance.ErrOwner
	}
	h, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if e != nil {
		return "", e
	}
	defer windows.CloseHandle(h)
	var t windows.Token
	if e = windows.OpenProcessToken(h, windows.TOKEN_QUERY, &t); e != nil {
		return "", e
	}
	defer t.Close()
	u, e := t.GetTokenUser()
	if e != nil {
		return "", e
	}
	return u.User.Sid.String(), nil
}
func execute(args []string) error {
	if len(args) != 2 {
		return maintenance.ErrUnsafe
	}
	action, arg := args[0], args[1]
	switch action {
	case "prepare", "setup":
		sid, e := desktopOwner()
		if e != nil {
			return e
		}
		return maintenance.Run(action, sid, arg)
	case "uninstall", "purge":
		return maintenance.Run(action, "", arg)
	case "install", "remove", "upgrade", "start", "restart", "repair":
		return maintenance.Run(action, arg, "")
	}
	return maintenance.ErrUnsafe
}

func exitCode(e error, stdout io.Writer) int {
	var incomplete *maintenance.PurgeIncompleteError
	switch {
	case e == nil:
		return 0
	case errors.As(e, &incomplete):
		// Inno Setup captures this one ASCII line only for an explicit purge.
		// It has a fallback location if the output pipe is unavailable.
		_, _ = io.WriteString(stdout, incomplete.BackupName+"\n")
		return 8
	case errors.Is(e, maintenance.ErrPurgeBlocked):
		return 9
	case errors.Is(e, maintenance.ErrOwner):
		return 2
	case errors.Is(e, maintenance.ErrManaged):
		return 3
	case errors.Is(e, maintenance.ErrVersion):
		return 4
	case errors.Is(e, maintenance.ErrRecovery):
		return 5
	case errors.Is(e, windows.ERROR_SHARING_VIOLATION), errors.Is(e, windows.ERROR_ALREADY_EXISTS):
		return 6
	case errors.Is(e, maintenance.ErrUnsafe):
		return 7
	default:
		return 1
	}
}

func main() {
	os.Exit(exitCode(execute(os.Args[1:]), os.Stdout))
}
