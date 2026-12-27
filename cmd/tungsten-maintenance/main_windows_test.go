package main

import (
	"errors"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
	"tungsten/internal/maintenance"
)

func TestExitCode(t *testing.T) {
	const backup = "Tungsten.backup.0123456789abcdef0123456789abcdef"
	for _, tc := range []struct {
		err  error
		code int
		out  string
	}{
		{nil, 0, ""},
		{errors.New("other error"), 1, ""},
		{maintenance.ErrOwner, 2, ""},
		{maintenance.ErrManaged, 3, ""},
		{maintenance.ErrVersion, 4, ""},
		{maintenance.ErrRecovery, 5, ""},
		{windows.ERROR_SHARING_VIOLATION, 6, ""},
		{windows.ERROR_ALREADY_EXISTS, 6, ""},
		{maintenance.ErrUnsafe, 7, ""},
		{&maintenance.PurgeIncompleteError{BackupName: backup}, 8, backup + "\n"},
		{maintenance.ErrPurgeBlocked, 9, ""},
	} {
		var out strings.Builder
		if got := exitCode(tc.err, &out); got != tc.code || out.String() != tc.out {
			t.Errorf("expected exit code %d, got %d with %d bytes of output", tc.code, got, out.Len())
		}
	}
}
