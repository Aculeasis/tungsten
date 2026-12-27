//go:build !windows

package storage

import (
	"errors"
	"os"
)

func isReparse(info os.FileInfo) bool  { return info.Mode()&os.ModeSymlink != 0 }
func protect([]byte) ([]byte, error)   { return nil, errors.New("DPAPI requires Windows") }
func unprotect([]byte) ([]byte, error) { return nil, errors.New("DPAPI requires Windows") }
